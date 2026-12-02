package store

import (
	"bytes"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	jose "github.com/go-jose/go-jose/v4"
)

const testHost = "store.example.org"

// clock is a settable time.
type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *clock) add(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

func randomHex(t *testing.T, n int) string {
	t.Helper()
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		t.Fatal(err)
	}
	return hex.EncodeToString(b)
}

func sha(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

// sshKey is a key ssh-keygen made, with its public line.
type sshKey struct {
	path string
	pub  string // "<type> <base64>"
}

func newSSHKey(t *testing.T, name string) sshKey {
	t.Helper()
	if _, err := exec.LookPath("ssh-keygen"); err != nil {
		t.Skip("ssh-keygen is not on PATH")
	}
	p := filepath.Join(t.TempDir(), name)
	if out, err := exec.Command("ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-C", name, "-f", p).CombinedOutput(); err != nil {
		t.Fatalf("ssh-keygen: %v\n%s", err, out)
	}
	pub, err := os.ReadFile(p + ".pub")
	if err != nil {
		t.Fatal(err)
	}
	f := strings.Fields(string(pub))
	return sshKey{path: p, pub: f[0] + " " + f[1]}
}

// signRaw signs message in namespace ns, and gives the armour's base64 on
// one line, as X-Fleet-Signature carries it.
func (k sshKey) signRaw(t *testing.T, ns string, message []byte) string {
	t.Helper()
	cmd := exec.Command("ssh-keygen", "-Y", "sign", "-n", ns, "-f", k.path)
	cmd.Stdin = bytes.NewReader(message)
	var out, errOut bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errOut
	if err := cmd.Run(); err != nil {
		t.Fatalf("ssh-keygen -Y sign: %v\n%s", err, errOut.String())
	}
	s := strings.TrimSpace(out.String())
	s = strings.TrimPrefix(s, armourBegin)
	s = strings.TrimSuffix(s, armourEnd)
	return strings.Join(strings.Fields(s), "")
}

func writeFile(t *testing.T, path, data string) string {
	t.Helper()
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// ageBody is a body that starts as an age file does.
func ageBody(t *testing.T, size int) []byte {
	t.Helper()
	b := []byte(ageHeader + "-> X25519 " + randomHex(t, 16) + "\n")
	for len(b) < size {
		b = append(b, randomHex(t, 32)...)
	}
	return b[:size]
}

// issuer is a stand-in for GitHub's OIDC issuer: discovery and keys over
// HTTPS, and tokens signed with its RSA key.
type issuer struct {
	srv     *httptest.Server
	key     *rsa.PrivateKey
	kid     string
	fetches int
	mu      sync.Mutex
	down    bool
}

func newIssuer(t *testing.T) *issuer {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	is := &issuer{key: key, kid: "key-1"}
	mux := http.NewServeMux()
	mux.HandleFunc("/.well-known/openid-configuration", func(w http.ResponseWriter, r *http.Request) {
		is.mu.Lock()
		down := is.down
		is.mu.Unlock()
		if down {
			http.Error(w, "down", http.StatusServiceUnavailable)
			return
		}
		json.NewEncoder(w).Encode(map[string]string{"issuer": is.srv.URL, "jwks_uri": is.srv.URL + "/keys"})
	})
	// A discovery document under another path that names the root issuer.
	mux.HandleFunc("/liar/.well-known/openid-configuration", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]string{"issuer": is.srv.URL, "jwks_uri": is.srv.URL + "/keys"})
	})
	mux.HandleFunc("/keys", func(w http.ResponseWriter, r *http.Request) {
		is.mu.Lock()
		is.fetches++
		kid := is.kid
		is.mu.Unlock()
		w.Header().Set("Cache-Control", "max-age=3600")
		json.NewEncoder(w).Encode(jose.JSONWebKeySet{Keys: []jose.JSONWebKey{
			{Key: &is.key.PublicKey, KeyID: kid, Algorithm: "RS256", Use: "sig"},
		}})
	})
	is.srv = httptest.NewTLSServer(mux)
	t.Cleanup(is.srv.Close)
	return is
}

func (is *issuer) setDown(down bool) {
	is.mu.Lock()
	defer is.mu.Unlock()
	is.down = down
}

func (is *issuer) fetchCount() int {
	is.mu.Lock()
	defer is.mu.Unlock()
	return is.fetches
}

const testWorkflow = "example-org/inventory/.github/workflows/deliver.yml@refs/heads/main"

func (is *issuer) oidcConfig() OIDCConfig {
	return OIDCConfig{
		Issuer:            is.srv.URL,
		Audience:          "fleet-store:" + testHost,
		RepositoryID:      "1001",
		RepositoryOwnerID: "2002",
		WorkflowRef:       testWorkflow,
		Ref:               "refs/heads/main",
		Environment:       "delivery",
	}
}

// claims are a good token's, as GitHub would issue them to the delivery
// workflow's scheduled run.
func (is *issuer) claims(t *testing.T, now time.Time) map[string]any {
	return map[string]any{
		"iss":                 is.srv.URL,
		"aud":                 "fleet-store:" + testHost,
		"sub":                 "repo:example-org/inventory:environment:delivery",
		"exp":                 now.Add(5 * time.Minute).Unix(),
		"nbf":                 now.Add(-time.Minute).Unix(),
		"iat":                 now.Unix(),
		"jti":                 randomHex(t, 16),
		"repository":          "example-org/inventory",
		"repository_id":       "1001",
		"repository_owner":    "example-org",
		"repository_owner_id": "2002",
		"job_workflow_ref":    testWorkflow,
		"workflow_ref":        testWorkflow,
		"ref":                 "refs/heads/main",
		"ref_type":            "branch",
		"event_name":          "schedule",
		"runner_environment":  "github-hosted",
		"environment":         "delivery",
		"run_id":              "77",
		"run_attempt":         "1",
	}
}

func (is *issuer) token(t *testing.T, claims map[string]any) string {
	t.Helper()
	return is.tokenWith(t, claims, is.key, is.kid)
}

func (is *issuer) tokenWith(t *testing.T, claims map[string]any, key *rsa.PrivateKey, kid string) string {
	t.Helper()
	signer, err := jose.NewSigner(jose.SigningKey{Algorithm: jose.RS256, Key: jose.JSONWebKey{Key: key, KeyID: kid}},
		(&jose.SignerOptions{}).WithType("JWT"))
	if err != nil {
		t.Fatal(err)
	}
	payload, _ := json.Marshal(claims)
	jws, err := signer.Sign(payload)
	if err != nil {
		t.Fatal(err)
	}
	tok, err := jws.CompactSerialize()
	if err != nil {
		t.Fatal(err)
	}
	return tok
}

// unsignedToken is a token with the given header and an arbitrary
// signature part, for the algorithms the store must refuse.
func unsignedToken(header, claims map[string]any, sig []byte) string {
	h, _ := json.Marshal(header)
	c, _ := json.Marshal(claims)
	enc := base64.RawURLEncoding.EncodeToString
	return enc(h) + "." + enc(c) + "." + enc(sig)
}

// harness is a store with a stand-in issuer, the maintainer's key, a CI key
// for a forge without OIDC, a settable clock and a log kept in memory.
type harness struct {
	t       *testing.T
	cfg     *Config
	clock   *clock
	w       *writer
	handler http.Handler
	issuer  *issuer
	maint   sshKey
	ciKey   sshKey
	logs    *bytes.Buffer
	free    int64
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	dir := t.TempDir()
	data := filepath.Join(dir, "data")
	if err := os.Mkdir(data, 0o750); err != nil {
		t.Fatal(err)
	}
	h := &harness{t: t, maint: newSSHKey(t, "maint"), ciKey: newSSHKey(t, "ci"), issuer: newIssuer(t), logs: &bytes.Buffer{}, free: 100 << 30}
	signers := writeFile(t, filepath.Join(dir, "store_signers"),
		"maint@example.org namespaces=\"fleet-store\" "+h.maint.pub+"\n"+
			"ci namespaces=\"fleet-store\" "+h.ciKey.pub+"\n")
	oc := h.issuer.oidcConfig()
	h.cfg = &Config{Hostname: testHost, DataDir: data, SignersFile: signers, CIPrincipals: []string{"ci"}, SSHKeygen: "ssh-keygen", OIDC: &oc}
	h.cfg.Limits = Limits{PerMinute: 1000, UnverifiedPerMinute: 1000}
	h.cfg.defaults()
	if err := h.cfg.check(); err != nil {
		t.Fatal(err)
	}
	h.clock = &clock{t: time.Now().UTC().Truncate(time.Second)}
	log := slog.New(slog.NewTextHandler(&lockedWriter{w: h.logs}, nil))
	h.w = newWriter(h.cfg, h.clock.now().Add(-time.Hour), h.clock.now, sshKeygen{program: "ssh-keygen", signers: signers}, log)
	h.w.free = func(string) (int64, error) { return h.free, nil }
	keys := newKeySet(oc.Issuer, filepath.Join(data, ".oidc", "jwks.json"), h.issuer.srv.Client(), h.clock.now)
	h.w.tokens = newGitHubOIDC(oc, keys, h.clock.now)
	h.handler = routes(reader{dir: data}, h.w, log)
	return h
}

type lockedWriter struct {
	mu sync.Mutex
	w  io.Writer
}

func (l *lockedWriter) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.w.Write(p)
}

// req is a request to the store.
type req struct {
	method string
	target string
	body   []byte
	header http.Header
}

func (h *harness) do(r req) *httptest.ResponseRecorder {
	h.t.Helper()
	hr := httptest.NewRequest(r.method, r.target, bytes.NewReader(r.body))
	if r.body == nil {
		hr = httptest.NewRequest(r.method, r.target, nil)
	}
	for k, v := range r.header {
		hr.Header[k] = v
	}
	rec := httptest.NewRecorder()
	h.handler.ServeHTTP(rec, hr)
	return rec
}

// signed is a maintainer's (or the ci key's) request: s is filled in with
// the method, the store's hostname, the path, the time and a nonce unless
// set, and signed.
func (h *harness) signed(key sshKey, principal string, s Signed, body []byte) req {
	h.t.Helper()
	if s.Host == "" {
		s.Host = testHost
	}
	if s.Time == "" {
		s.Time = h.clock.now().UTC().Format(time.RFC3339)
	}
	if s.Nonce == "" {
		s.Nonce = randomHex(h.t, 16)
	}
	msg, err := s.String()
	if err != nil {
		h.t.Fatalf("signed string: %v", err)
	}
	hd := http.Header{}
	hd.Set("X-Fleet-Signature", key.signRaw(h.t, Namespace, []byte(msg)))
	hd.Set("X-Fleet-Principal", principal)
	hd.Set("X-Fleet-Time", s.Time)
	hd.Set("X-Fleet-Nonce", s.Nonce)
	if s.BodySHA256 != "-" {
		hd.Set("X-Fleet-Content-SHA256", s.BodySHA256)
	}
	if s.ContentID != "-" {
		hd.Set("X-Fleet-Content-ID", s.ContentID)
	}
	if s.ManifestTime != "-" {
		hd.Set("X-Fleet-Manifest-Time", s.ManifestTime)
	}
	return req{method: s.Method, target: s.Path, body: body, header: hd}
}

// manifestTime is a manifest's tagger date, d after the clock's now.
func (h *harness) manifestTime(d time.Duration) string {
	return h.clock.now().Add(d).UTC().Format(time.RFC3339)
}

// put is the maintainer's upload of body to id.
func (h *harness) put(id string, body []byte, contentID, manifestTime string) req {
	return h.signed(h.maint, "maint@example.org", Signed{
		Method: "PUT", Path: "/v1/upload/" + id,
		BodySHA256: sha(body), ContentID: contentID, ManifestTime: manifestTime,
	}, body)
}

// ciPut is CI's upload with a token.
func (h *harness) ciPut(id string, body []byte, contentID, manifestTime, token string) req {
	hd := http.Header{}
	hd.Set("Authorization", "Bearer "+token)
	hd.Set("X-Fleet-Content-SHA256", sha(body))
	hd.Set("X-Fleet-Content-ID", contentID)
	hd.Set("X-Fleet-Manifest-Time", manifestTime)
	return req{method: "PUT", target: "/v1/upload/" + id, body: body, header: hd}
}

func (h *harness) mark(action, id string) req {
	return h.signed(h.maint, "maint@example.org", Signed{
		Method: "POST", Path: "/v1/" + action + "/" + id,
		BodySHA256: "-", ContentID: "-", ManifestTime: "-",
	}, nil)
}

func (h *harness) goodToken() string {
	return h.issuer.token(h.t, h.issuer.claims(h.t, h.clock.now()))
}

func expect(t *testing.T, rec *httptest.ResponseRecorder, code int) {
	t.Helper()
	if rec.Code != code {
		t.Fatalf("status %d, want %d; body %s", rec.Code, code, rec.Body.String())
	}
}

// armoured is the file ssh-keygen -Y sign wrote for message, which signs
// to blob: the same signature, armoured as ssh-keygen does it.
func (k sshKey) armoured(t *testing.T, ns string, message, blob []byte) string {
	t.Helper()
	cmd := exec.Command("ssh-keygen", "-Y", "sign", "-n", ns, "-f", k.path)
	cmd.Stdin = bytes.NewReader(message)
	out, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	// Ed25519 signatures are deterministic, so signing again gives the
	// same armour.
	if !strings.Contains(strings.Join(strings.Fields(string(out)), ""), base64.StdEncoding.EncodeToString(blob)) {
		t.Fatal("a second signature differs")
	}
	return string(out)
}
