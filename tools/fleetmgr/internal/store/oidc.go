package store

// CI's identity: a GitHub Actions OIDC token, checked with go-oidc against
// the configured issuer's keys and pinned to the inventory's delivery
// workflow on main. The keys come from the issuer's discovery document, are
// kept on disk for their HTTP lifetime, and are fetched again at most once a
// minute when a token names a key the store does not have. With no key and
// no fetch, every token is refused.

import (
	"context"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	jose "github.com/go-jose/go-jose/v4"
)

const (
	// The clock skew allowed for nbf and iat; exp is checked with none.
	tokenSkew = 60 * time.Second
	// A token valid for longer than this is refused, so a used jti need not
	// be kept for long. GitHub's are valid for minutes.
	maxTokenLife = time.Hour
	maxToken     = 8 << 10
	maxKeysBody  = 1 << 20
)

// The pins that are not configuration: a branch, run on GitHub's own
// runners, by the schedule or by hand. Not push, not pull requests.
var pinEvents = map[string]bool{"schedule": true, "workflow_dispatch": true}

const (
	pinRefType = "branch"
	pinRunner  = "github-hosted"
)

// ciIdentity is what the log keeps of an accepted token.
type ciIdentity struct {
	RepositoryID   string
	Ref            string
	JobWorkflowRef string
	RunID          string
	RunAttempt     string
	JTI            string
	Expiry         time.Time
}

type tokenVerifier interface {
	Verify(ctx context.Context, raw string) (ciIdentity, error)
}

type githubClaims struct {
	JTI               string   `json:"jti"`
	NotBefore         *float64 `json:"nbf"`
	IssuedAt          *float64 `json:"iat"`
	RepositoryID      string   `json:"repository_id"`
	RepositoryOwnerID string   `json:"repository_owner_id"`
	JobWorkflowRef    string   `json:"job_workflow_ref"`
	WorkflowRef       string   `json:"workflow_ref"`
	Ref               string   `json:"ref"`
	RefType           string   `json:"ref_type"`
	EventName         string   `json:"event_name"`
	RunnerEnvironment string   `json:"runner_environment"`
	Environment       string   `json:"environment"`
	RunID             string   `json:"run_id"`
	RunAttempt        string   `json:"run_attempt"`
}

type githubOIDC struct {
	cfg      OIDCConfig
	verifier *oidc.IDTokenVerifier
	now      func() time.Time
}

func newGitHubOIDC(cfg OIDCConfig, keys *keySet, now func() time.Time) *githubOIDC {
	return &githubOIDC{
		cfg: cfg,
		now: now,
		verifier: oidc.NewVerifier(cfg.Issuer, keys, &oidc.Config{
			ClientID:             cfg.Audience,
			SupportedSigningAlgs: []string{oidc.RS256},
			Now:                  now,
		}),
	}
}

var segment = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

// checkHeader refuses, before any key is looked up, a token that is not
// three base64url parts whose header says RS256 with a key id, and one that
// asks for anything more (crit, or keys or key URLs of its own).
func checkHeader(raw string) error {
	if len(raw) > maxToken {
		return errors.New("token too long")
	}
	parts := strings.Split(raw, ".")
	if len(parts) != 3 {
		return errors.New("token is not a signed JWT")
	}
	for _, p := range parts {
		if !segment.MatchString(p) {
			return errors.New("token is not a signed JWT")
		}
	}
	data, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return errors.New("token header")
	}
	var h map[string]json.RawMessage
	if err := json.Unmarshal(data, &h); err != nil {
		return errors.New("token header")
	}
	var alg, kid string
	if json.Unmarshal(h["alg"], &alg) != nil || alg != "RS256" {
		return errors.New("token alg is not RS256")
	}
	if json.Unmarshal(h["kid"], &kid) != nil || kid == "" {
		return errors.New("token names no key")
	}
	for _, k := range []string{"crit", "jku", "jwk", "x5u", "x5c"} {
		if _, ok := h[k]; ok {
			return fmt.Errorf("token header has %s", k)
		}
	}
	return nil
}

func (g *githubOIDC) Verify(ctx context.Context, raw string) (ciIdentity, error) {
	if err := checkHeader(raw); err != nil {
		return ciIdentity{}, err
	}
	// go-oidc checks the signature first, then iss exactly, aud, and exp.
	t, err := g.verifier.Verify(ctx, raw)
	if err != nil {
		return ciIdentity{}, err
	}
	if len(t.Audience) != 1 || t.Audience[0] != g.cfg.Audience {
		return ciIdentity{}, errors.New("token audience is not exactly the store's")
	}
	var c githubClaims
	if err := t.Claims(&c); err != nil {
		return ciIdentity{}, fmt.Errorf("token claims: %w", err)
	}
	now := g.now()
	if c.IssuedAt == nil || unix(*c.IssuedAt).After(now.Add(tokenSkew)) {
		return ciIdentity{}, errors.New("token iat is missing or in the future")
	}
	if c.NotBefore != nil && unix(*c.NotBefore).After(now.Add(tokenSkew)) {
		return ciIdentity{}, errors.New("token nbf is in the future")
	}
	if t.Expiry.After(now.Add(maxTokenLife)) {
		return ciIdentity{}, errors.New("token exp is too far ahead")
	}
	if err := pinToken(g.cfg, c); err != nil {
		return ciIdentity{}, err
	}
	return ciIdentity{
		RepositoryID:   c.RepositoryID,
		Ref:            c.Ref,
		JobWorkflowRef: c.JobWorkflowRef,
		RunID:          c.RunID,
		RunAttempt:     c.RunAttempt,
		JTI:            c.JTI,
		Expiry:         t.Expiry,
	}, nil
}

func unix(v float64) time.Time {
	return time.Unix(int64(v), 0)
}

// pinToken: every claim that says where the token was made must be the
// inventory's delivery workflow, on its main branch, run by the schedule or
// by hand, on GitHub's runners, in the delivery environment when one is
// pinned, and in none when the pin is empty. Not sub, whose form changes with
// the event and adds nothing to these.
func pinToken(cfg OIDCConfig, c githubClaims) error {
	pins := []struct{ claim, got, want string }{
		{"repository_id", c.RepositoryID, cfg.RepositoryID},
		{"repository_owner_id", c.RepositoryOwnerID, cfg.RepositoryOwnerID},
		{"job_workflow_ref", c.JobWorkflowRef, cfg.WorkflowRef},
		{"workflow_ref", c.WorkflowRef, cfg.WorkflowRef},
		{"ref", c.Ref, cfg.Ref},
		{"ref_type", c.RefType, pinRefType},
		{"runner_environment", c.RunnerEnvironment, pinRunner},
	}
	for _, p := range pins {
		if p.want == "" || p.got != p.want {
			return fmt.Errorf("token %s is not the pinned one", p.claim)
		}
	}
	// The environment is the one pin that may be empty: then the token must
	// carry none, so a store told of no environments refuses a token that
	// has one.
	if c.Environment != cfg.Environment {
		return errors.New("token environment is not the pinned one")
	}
	if !pinEvents[c.EventName] {
		return errors.New("token event_name is not schedule or workflow_dispatch")
	}
	if c.JTI == "" || len(c.JTI) > 256 {
		return errors.New("token jti")
	}
	return nil
}

// keySet is the issuer's signing keys, RSA only.
type keySet struct {
	issuer string
	client *http.Client
	cache  string // the file the keys are kept in; "" for none
	now    func() time.Time

	mu        sync.Mutex
	keys      map[string]*rsa.PublicKey
	expires   time.Time
	lastFetch time.Time
}

func newKeySet(issuer, cache string, client *http.Client, now func() time.Time) *keySet {
	k := &keySet{issuer: issuer, client: client, cache: cache, now: now}
	k.load()
	return k
}

// VerifySignature is go-oidc's KeySet: the signature of an RS256 JWS by the
// key its kid names.
func (k *keySet) VerifySignature(ctx context.Context, raw string) ([]byte, error) {
	jws, err := jose.ParseSigned(raw, []jose.SignatureAlgorithm{jose.RS256})
	if err != nil {
		return nil, err
	}
	if len(jws.Signatures) != 1 {
		return nil, errors.New("not one signature")
	}
	h := jws.Signatures[0].Protected
	if h.Algorithm != string(jose.RS256) || h.KeyID == "" {
		return nil, errors.New("not RS256 with a key id")
	}
	key, err := k.key(ctx, h.KeyID)
	if err != nil {
		return nil, err
	}
	return jws.Verify(key)
}

func (k *keySet) key(ctx context.Context, kid string) (*rsa.PublicKey, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	now := k.now()
	if now.Before(k.expires) {
		if key, ok := k.keys[kid]; ok {
			return key, nil
		}
	}
	if !k.lastFetch.IsZero() && now.Sub(k.lastFetch) < time.Minute {
		return nil, errors.New("no such key, and the keys were fetched less than a minute ago")
	}
	k.lastFetch = now
	if err := k.fetch(ctx); err != nil {
		return nil, fmt.Errorf("fetching the issuer's keys: %w", err)
	}
	if key, ok := k.keys[kid]; ok {
		return key, nil
	}
	return nil, errors.New("no such key")
}

// fetch reads the discovery document, whose issuer must be the configured
// one, then its jwks_uri.
func (k *keySet) fetch(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	body, _, err := k.get(ctx, k.issuer+"/.well-known/openid-configuration")
	if err != nil {
		return err
	}
	var disc struct {
		Issuer  string `json:"issuer"`
		JWKSURI string `json:"jwks_uri"`
	}
	if err := json.Unmarshal(body, &disc); err != nil {
		return errors.New("discovery document")
	}
	if disc.Issuer != k.issuer {
		return errors.New("discovery document names another issuer")
	}
	if u, err := url.Parse(disc.JWKSURI); err != nil || u.Scheme != "https" || u.Host == "" {
		return errors.New("jwks_uri is not https")
	}
	body, life, err := k.get(ctx, disc.JWKSURI)
	if err != nil {
		return err
	}
	keys, err := parseKeys(body)
	if err != nil {
		return err
	}
	k.keys, k.expires = keys, k.now().Add(life)
	k.save(body)
	return nil
}

// get fetches a URL, at most 1 MiB, and how long the answer may be kept:
// its max-age, else one hour, between a minute and a day.
func (k *keySet) get(ctx context.Context, u string) ([]byte, time.Duration, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("Accept", "application/json")
	resp, err := k.client.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, 0, fmt.Errorf("%s answered %d", req.URL.Host, resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxKeysBody+1))
	if err != nil {
		return nil, 0, err
	}
	if len(body) > maxKeysBody {
		return nil, 0, errors.New("answer too large")
	}
	life := time.Hour
	for _, d := range strings.Split(resp.Header.Get("Cache-Control"), ",") {
		if v, ok := strings.CutPrefix(strings.TrimSpace(d), "max-age="); ok {
			if s, err := strconv.Atoi(v); err == nil {
				life = time.Duration(s) * time.Second
			}
		}
	}
	return body, min(max(life, time.Minute), 24*time.Hour), nil
}

// parseKeys keeps the RSA signing keys of a JWKS with a key id, of at least
// 2048 bits, and skips any other.
func parseKeys(body []byte) (map[string]*rsa.PublicKey, error) {
	var set struct {
		Keys []json.RawMessage `json:"keys"`
	}
	if err := json.Unmarshal(body, &set); err != nil {
		return nil, errors.New("jwks")
	}
	keys := map[string]*rsa.PublicKey{}
	for _, raw := range set.Keys {
		var meta struct {
			Kty string `json:"kty"`
			Use string `json:"use"`
			Alg string `json:"alg"`
		}
		var jwk jose.JSONWebKey
		if json.Unmarshal(raw, &meta) != nil || meta.Kty != "RSA" ||
			(meta.Use != "" && meta.Use != "sig") || (meta.Alg != "" && meta.Alg != "RS256") ||
			json.Unmarshal(raw, &jwk) != nil || jwk.KeyID == "" {
			continue
		}
		pub, ok := jwk.Key.(*rsa.PublicKey)
		if !ok || pub.N.BitLen() < 2048 {
			continue
		}
		keys[jwk.KeyID] = pub
	}
	if len(keys) == 0 {
		return nil, errors.New("jwks holds no RSA signing key")
	}
	return keys, nil
}

type keyCache struct {
	Issuer  string          `json:"issuer"`
	Expires time.Time       `json:"expires"`
	JWKS    json.RawMessage `json:"jwks"`
}

// load takes the keys kept on disk, if they are the issuer's and still
// within their lifetime.
func (k *keySet) load() {
	if k.cache == "" {
		return
	}
	data, err := os.ReadFile(k.cache)
	if err != nil {
		return
	}
	var c keyCache
	if json.Unmarshal(data, &c) != nil || c.Issuer != k.issuer || !k.now().Before(c.Expires) {
		return
	}
	if keys, err := parseKeys(c.JWKS); err == nil {
		k.keys, k.expires = keys, c.Expires
	}
}

// save keeps the keys on disk, written whole or not at all.
func (k *keySet) save(jwks []byte) {
	if k.cache == "" {
		return
	}
	data, err := json.Marshal(keyCache{Issuer: k.issuer, Expires: k.expires, JWKS: jwks})
	if err != nil {
		return
	}
	dir := filepath.Dir(k.cache)
	if os.MkdirAll(dir, 0o750) != nil {
		return
	}
	f, err := os.CreateTemp(dir, ".tmp-")
	if err != nil {
		return
	}
	f.Chmod(0o640)
	_, werr := f.Write(data)
	serr := f.Sync()
	if cerr := f.Close(); werr != nil || serr != nil || cerr != nil || os.Rename(f.Name(), k.cache) != nil {
		os.Remove(f.Name())
	}
}

// keysClient fetches the issuer's keys: a timeout, and redirects only to
// https, at most three.
func keysClient() *http.Client {
	return &http.Client{
		Timeout: 10 * time.Second,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 3 || req.URL.Scheme != "https" {
				return errors.New("redirect refused")
			}
			return nil
		},
	}
}
