package delivery

// The store's side of the Interfaces section, as a client: the content id of
// a bundle, the string the maintainer signs for each request, and the
// requests themselves.

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// The refs of a host's bundle.
const (
	ConfigRef  = "refs/config/host"
	SecretsRef = "refs/secrets/host"
	UsersRef   = "refs/users/"
	TagsRef    = "refs/tags/"
)

// BundleRefs are the refs a host's bundle holds, each with its object: the
// host's two branches, each listed user's branch as delivered (its floor or
// later), and the tag object of the manifest.
func BundleRefs(host, config, secrets, tag string, users []Floor) map[string]string {
	refs := map[string]string{
		ConfigRef:                  config,
		SecretsRef:                 secrets,
		TagsRef + TagPrefix + host: tag,
	}
	for _, u := range users {
		refs[UsersRef+u.User] = u.Commit
	}
	return refs
}

// ContentID names what a bundle holds, whatever its ciphertext: the
// lowercase hex SHA-256 of the lines "<refname> <object id>\n" of its refs,
// sorted bytewise, followed by "recipient <age1…>\n", the host's bundle
// recipient. The same commits encrypted again have the same id; a new
// bundle key makes a new one.
func ContentID(refs map[string]string, recipient string) string {
	lines := make([]string, 0, len(refs))
	for ref, obj := range refs {
		lines = append(lines, ref+" "+obj+"\n")
	}
	sort.Strings(lines)
	h := sha256.New()
	for _, l := range lines {
		io.WriteString(h, l)
	}
	io.WriteString(h, "recipient "+recipient+"\n")
	return hex.EncodeToString(h.Sum(nil))
}

// SHA256 is the lowercase hex SHA-256 of data.
func SHA256(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// The forms of a signed request's fields.
var (
	methodRe = regexp.MustCompile(`^(PUT|POST)$`)
	nameRe   = regexp.MustCompile(`^[a-z0-9]([a-z0-9.-]*[a-z0-9])?$`)
	pathRe   = regexp.MustCompile(`^(/v1/(upload|retire|revive)/[0-9a-f]{32}|/v1/check)$`)
	hash64Re = regexp.MustCompile(`^[0-9a-f]{64}$`)
	nonceRe  = regexp.MustCompile(`^[0-9a-f]{32}$`)
)

// Request is what the maintainer signs for one request to the store. A field
// that does not apply is "-".
type Request struct {
	Method       string // PUT or POST
	Hostname     string // the store's hostname, never the Host header
	Path         string // /v1/upload/<id>, /v1/check, /v1/retire/<id>, /v1/revive/<id>
	BodySHA256   string // of the body, or -
	ContentID    string // or -
	ManifestTime string // the tagger date of the manifest inside, or -
	Time         string // when it is signed
	Nonce        string // 32 hex, random
}

// SignedString is the request as it is signed: a fixed first line, then each
// field on a line of its own, each line ending in LF, each field checked
// against its form first.
func (r Request) SignedString() (string, error) {
	check := func(name, v string, re *regexp.Regexp, dash bool) error {
		if dash && v == "-" || re.MatchString(v) {
			return nil
		}
		return fmt.Errorf("the request's %s %q is not of its form", name, v)
	}
	for _, c := range []struct {
		name, v string
		re      *regexp.Regexp
		dash    bool
	}{
		{"method", r.Method, methodRe, false},
		{"hostname", r.Hostname, nameRe, false},
		{"path", r.Path, pathRe, false},
		{"body hash", r.BodySHA256, hash64Re, true},
		{"content id", r.ContentID, hash64Re, true},
		{"manifest time", r.ManifestTime, timeRe, true},
		{"time", r.Time, timeRe, false},
		{"nonce", r.Nonce, nonceRe, false},
	} {
		if err := check(c.name, c.v, c.re, c.dash); err != nil {
			return "", err
		}
	}
	return strings.Join([]string{"fleet-store-v1", r.Method, r.Hostname, r.Path, r.BodySHA256, r.ContentID,
		r.ManifestTime, r.Time, r.Nonce}, "\n") + "\n", nil
}

// NewNonce is 32 random hex digits.
func NewNonce() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

// SignatureLine is an armoured SSH signature as X-Fleet-Signature carries it:
// the base64 between the armour's first and last lines, on one line.
func SignatureLine(armoured string) (string, error) {
	text := strings.TrimSpace(armoured)
	body, ok := strings.CutPrefix(text, "-----BEGIN SSH SIGNATURE-----")
	if !ok {
		return "", errors.New("the signature is not an armoured SSH signature")
	}
	body, ok = strings.CutSuffix(body, "-----END SSH SIGNATURE-----")
	if !ok {
		return "", errors.New("the signature is not an armoured SSH signature")
	}
	line := strings.Join(strings.Fields(body), "")
	if _, err := base64.StdEncoding.DecodeString(line); err != nil || line == "" {
		return "", errors.New("the signature's armour does not hold base64")
	}
	return line, nil
}

// Auth gives a request its identity: the maintainer's signature, or CI's
// token.
type Auth interface {
	authorize(ctx context.Context, req *http.Request, r Request) error
}

// Signed is the maintainer's identity: each request signed with the key that
// signs commits, in the namespace fleet-store.
type Signed struct {
	Principal string                            // the key's label in the signers file
	Sign      func(text string) (string, error) // the armoured signature of text
	Now       func() time.Time
}

func (s Signed) authorize(_ context.Context, req *http.Request, r Request) error {
	now := time.Now
	if s.Now != nil {
		now = s.Now
	}
	var err error
	r.Time = FormatTime(now())
	if r.Nonce, err = NewNonce(); err != nil {
		return err
	}
	text, err := r.SignedString()
	if err != nil {
		return err
	}
	sig, err := s.Sign(text)
	if err != nil {
		return err
	}
	line, err := SignatureLine(sig)
	if err != nil {
		return err
	}
	req.Header.Set("X-Fleet-Principal", s.Principal)
	req.Header.Set("X-Fleet-Time", r.Time)
	req.Header.Set("X-Fleet-Nonce", r.Nonce)
	req.Header.Set("X-Fleet-Signature", line)
	return nil
}

// Token is CI's identity: a GitHub Actions OIDC token, a new one for each
// request, since the store takes each token once.
type Token struct {
	Get func(ctx context.Context, audience string) (string, error)
}

func (t Token) authorize(ctx context.Context, req *http.Request, r Request) error {
	tok, err := t.Get(ctx, "fleet-store:"+r.Hostname)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+tok)
	return nil
}

// GitHubToken asks GitHub Actions for an OIDC token with the audience, from
// ACTIONS_ID_TOKEN_REQUEST_URL and ACTIONS_ID_TOKEN_REQUEST_TOKEN, which a job
// with permissions id-token: write has.
func GitHubToken(client *http.Client) func(ctx context.Context, audience string) (string, error) {
	return func(ctx context.Context, audience string) (string, error) {
		where, bearer := os.Getenv("ACTIONS_ID_TOKEN_REQUEST_URL"), os.Getenv("ACTIONS_ID_TOKEN_REQUEST_TOKEN")
		if where == "" || bearer == "" {
			return "", errors.New("no OIDC token to be had: --ci runs in a GitHub Actions job with permissions id-token: write " +
				"(ACTIONS_ID_TOKEN_REQUEST_URL and ACTIONS_ID_TOKEN_REQUEST_TOKEN are not set)")
		}
		u, err := url.Parse(where)
		if err != nil || u.Scheme != "https" {
			return "", errors.New("ACTIONS_ID_TOKEN_REQUEST_URL is not an https:// address")
		}
		q := u.Query()
		q.Set("audience", audience)
		u.RawQuery = q.Encode()
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
		if err != nil {
			return "", err
		}
		req.Header.Set("Authorization", "bearer "+bearer)
		res, err := client.Do(req)
		if err != nil {
			return "", fmt.Errorf("asking GitHub for an OIDC token: %w", err)
		}
		defer res.Body.Close()
		body, _ := io.ReadAll(io.LimitReader(res.Body, 1<<20))
		if res.StatusCode != http.StatusOK {
			return "", fmt.Errorf("asking GitHub for an OIDC token: %s", res.Status)
		}
		var doc struct {
			Value string `json:"value"`
		}
		if err := json.Unmarshal(body, &doc); err != nil || doc.Value == "" {
			return "", errors.New("GitHub's answer holds no OIDC token")
		}
		return doc.Value, nil
	}
}

// Client talks to one store.
type Client struct {
	HTTP     *http.Client
	Base     string // the store's base address, https://…
	Hostname string // its hostname, which signed requests name
	Auth     Auth
}

// NewClient is a client of the store at base, which must be https://.
func NewClient(httpClient *http.Client, base string, auth Auth) (*Client, error) {
	u, err := url.Parse(base)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.RawQuery != "" || u.Fragment != "" {
		return nil, fmt.Errorf("%q is not a store's https:// address", base)
	}
	host := strings.ToLower(u.Hostname())
	if !nameRe.MatchString(host) {
		return nil, fmt.Errorf("%q is not a hostname a request can name", host)
	}
	return &Client{HTTP: httpClient, Base: strings.TrimRight(base, "/"), Hostname: host, Auth: auth}, nil
}

// StoreError is a refusal: the store's status and its short reason.
type StoreError struct {
	Status int
	Reason string
}

func (e *StoreError) Error() string {
	if e.Reason == "" {
		return fmt.Sprintf("the store answered %d %s", e.Status, http.StatusText(e.Status))
	}
	return fmt.Sprintf("the store answered %d %s: %s", e.Status, http.StatusText(e.Status), e.Reason)
}

func refusal(res *http.Response) error {
	body, _ := io.ReadAll(io.LimitReader(res.Body, 4096))
	var doc struct {
		Error string `json:"error"`
	}
	_ = json.Unmarshal(body, &doc)
	return &StoreError{Status: res.StatusCode, Reason: doc.Error}
}

func (c *Client) do(ctx context.Context, r Request, body []byte, headers map[string]string) (*http.Response, error) {
	r.Hostname = c.Hostname
	var reader io.Reader
	if body != nil {
		reader = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, r.Method, c.Base+r.Path, reader)
	if err != nil {
		return nil, err
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	if err := c.Auth.authorize(ctx, req, r); err != nil {
		return nil, err
	}
	return c.HTTP.Do(req)
}

// Item is one host for the batch check: its id and the content id of what
// it would get now.
type Item struct {
	ID        string `json:"id"`
	ContentID string `json:"content_id"`
}

// MaxCheck is the most items one check may ask about.
const MaxCheck = 1000

// Check asks which ids' newest versions hold other content than the items
// say (changed), and which ids have no version (unknown). The rest are
// unchanged.
func (c *Client) Check(ctx context.Context, items []Item) (changed, unknown []string, err error) {
	for start := 0; start < len(items); start += MaxCheck {
		part := items[start:min(start+MaxCheck, len(items))]
		body, err := json.Marshal(struct {
			Items []Item `json:"items"`
		}{part})
		if err != nil {
			return nil, nil, err
		}
		r := Request{Method: http.MethodPost, Path: "/v1/check", BodySHA256: SHA256(body), ContentID: "-", ManifestTime: "-"}
		res, err := c.do(ctx, r, body, map[string]string{"Content-Type": "application/json", "X-Fleet-Content-SHA256": r.BodySHA256})
		if err != nil {
			return nil, nil, err
		}
		if res.StatusCode != http.StatusOK {
			err := refusal(res)
			res.Body.Close()
			return nil, nil, err
		}
		var doc struct {
			Changed []string `json:"changed"`
			Unknown []string `json:"unknown"`
		}
		err = json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&doc)
		res.Body.Close()
		if err != nil {
			return nil, nil, fmt.Errorf("the store's answer to the check: %w", err)
		}
		changed, unknown = append(changed, doc.Changed...), append(unknown, doc.Unknown...)
	}
	return changed, unknown, nil
}

// Upload puts a new version of id: the encrypted bundle, the content id of
// what it holds, and the signing time of its manifest. It returns the new
// version's sequence number, or 0 when the newest version holds this content
// already (204).
func (c *Client) Upload(ctx context.Context, id string, body []byte, contentID string, manifestTime time.Time) (int, error) {
	if !ValidID(id) {
		return 0, fmt.Errorf("%q is not a delivery id", id)
	}
	r := Request{Method: http.MethodPut, Path: "/v1/upload/" + id, BodySHA256: SHA256(body), ContentID: contentID,
		ManifestTime: FormatTime(manifestTime)}
	res, err := c.do(ctx, r, body, map[string]string{
		"Content-Type":           "application/octet-stream",
		"X-Fleet-Content-SHA256": r.BodySHA256,
		"X-Fleet-Content-ID":     r.ContentID,
		"X-Fleet-Manifest-Time":  r.ManifestTime,
	})
	if err != nil {
		return 0, err
	}
	defer res.Body.Close()
	switch res.StatusCode {
	case http.StatusNoContent:
		return 0, nil
	case http.StatusCreated:
		var doc struct {
			Seq int `json:"seq"`
		}
		if err := json.NewDecoder(io.LimitReader(res.Body, 4096)).Decode(&doc); err != nil || doc.Seq < 1 {
			return 0, errors.New("the store's answer to the upload holds no sequence number")
		}
		return doc.Seq, nil
	}
	return 0, refusal(res)
}

// Version is what the store says of an id's newest version.
type Version struct {
	Seq  int
	ETag string
	Size int64
}

// Newest asks for the newest version of id with HEAD, as anyone may: found is
// false for an id with no version, retired, or unknown.
func (c *Client) Newest(ctx context.Context, id string) (v Version, found bool, err error) {
	if !ValidID(id) {
		return v, false, fmt.Errorf("%q is not a delivery id", id)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodHead, c.Base+"/v1/bundles/"+id, nil)
	if err != nil {
		return v, false, err
	}
	res, err := c.HTTP.Do(req)
	if err != nil {
		return v, false, err
	}
	res.Body.Close()
	switch res.StatusCode {
	case http.StatusNotFound:
		return v, false, nil
	case http.StatusOK:
	default:
		return v, false, &StoreError{Status: res.StatusCode}
	}
	v.Seq, _ = strconv.Atoi(res.Header.Get("X-Fleet-Seq"))
	v.ETag = strings.Trim(res.Header.Get("ETag"), `"`)
	v.Size = res.ContentLength
	return v, true, nil
}

// Retire marks id retired at the store, as the maintainer only may: reads
// answer 404 and uploads are refused from then on, and its versions stay in
// the store's history. It is idempotent; Revive undoes it.
func (c *Client) Retire(ctx context.Context, id string) error { return c.mark(ctx, "retire", id) }

// Revive undoes Retire, as the maintainer only may. It is idempotent.
func (c *Client) Revive(ctx context.Context, id string) error { return c.mark(ctx, "revive", id) }

func (c *Client) mark(ctx context.Context, what, id string) error {
	if !ValidID(id) {
		return fmt.Errorf("%q is not a delivery id", id)
	}
	r := Request{Method: http.MethodPost, Path: "/v1/" + what + "/" + id, BodySHA256: "-", ContentID: "-", ManifestTime: "-"}
	res, err := c.do(ctx, r, nil, nil)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusNoContent {
		return refusal(res)
	}
	return nil
}
