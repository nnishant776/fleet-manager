package store

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func newVerifier(t *testing.T, is *issuer, c *clock, cache string) (*githubOIDC, *keySet) {
	t.Helper()
	cfg := is.oidcConfig()
	keys := newKeySet(cfg.Issuer, cache, is.srv.Client(), c.now)
	return newGitHubOIDC(cfg, keys, c.now), keys
}

func TestTokenGood(t *testing.T) {
	is := newIssuer(t)
	c := &clock{t: time.Now()}
	v, _ := newVerifier(t, is, c, "")
	claims := is.claims(t, c.now())
	got, err := v.Verify(context.Background(), is.token(t, claims))
	if err != nil {
		t.Fatal(err)
	}
	if got.RepositoryID != "1001" || got.JTI != claims["jti"] || got.RunID != "77" || got.Ref != "refs/heads/main" {
		t.Fatalf("identity %+v", got)
	}
	claims["event_name"] = "workflow_dispatch"
	if _, err := v.Verify(context.Background(), is.token(t, claims)); err != nil {
		t.Fatalf("workflow_dispatch: %v", err)
	}
}

func TestTokenPins(t *testing.T) {
	is := newIssuer(t)
	c := &clock{t: time.Now()}
	v, _ := newVerifier(t, is, c, "")
	now := c.now()
	cases := map[string]func(map[string]any){
		"another repository":        func(m map[string]any) { m["repository_id"] = "1003" },
		"another owner":             func(m map[string]any) { m["repository_owner_id"] = "2003" },
		"repository id as a number": func(m map[string]any) { m["repository_id"] = 1001 },
		"another job workflow": func(m map[string]any) {
			m["job_workflow_ref"] = "example-org/inventory/.github/workflows/other.yml@refs/heads/main"
		},
		"a reusable workflow": func(m map[string]any) {
			m["job_workflow_ref"] = "example-org/tools/.github/workflows/deliver.yml@refs/heads/main"
		},
		"another caller workflow": func(m map[string]any) {
			m["workflow_ref"] = "example-org/inventory/.github/workflows/other.yml@refs/heads/main"
		},
		"workflow from another branch": func(m map[string]any) {
			m["workflow_ref"] = "example-org/inventory/.github/workflows/deliver.yml@refs/heads/dev"
			m["job_workflow_ref"] = m["workflow_ref"]
		},
		"another ref":          func(m map[string]any) { m["ref"] = "refs/heads/dev" },
		"a tag":                func(m map[string]any) { m["ref_type"] = "tag" },
		"a push":               func(m map[string]any) { m["event_name"] = "push" },
		"a pull request":       func(m map[string]any) { m["event_name"] = "pull_request_target" },
		"a self-hosted runner": func(m map[string]any) { m["runner_environment"] = "self-hosted" },
		"another environment":  func(m map[string]any) { m["environment"] = "production" },
		"no environment":       func(m map[string]any) { delete(m, "environment") },
		"another audience":     func(m map[string]any) { m["aud"] = "fleet-store:other.example.org" },
		"two audiences":        func(m map[string]any) { m["aud"] = []string{"fleet-store:" + testHost, "sts.amazonaws.com"} },
		"another issuer":       func(m map[string]any) { m["iss"] = GitHubIssuer },
		"expired":              func(m map[string]any) { m["exp"] = now.Add(-time.Second).Unix() },
		"no exp":               func(m map[string]any) { delete(m, "exp") },
		"exp far ahead":        func(m map[string]any) { m["exp"] = now.Add(2 * time.Hour).Unix() },
		"nbf ahead":            func(m map[string]any) { m["nbf"] = now.Add(2 * time.Minute).Unix() },
		"iat ahead":            func(m map[string]any) { m["iat"] = now.Add(2 * time.Minute).Unix() },
		"no iat":               func(m map[string]any) { delete(m, "iat") },
		"no jti":               func(m map[string]any) { delete(m, "jti") },
	}
	for name, change := range cases {
		claims := is.claims(t, now)
		change(claims)
		if _, err := v.Verify(context.Background(), is.token(t, claims)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	// Within the skew: nbf and iat up to a minute ahead.
	claims := is.claims(t, now)
	claims["nbf"], claims["iat"] = now.Add(50*time.Second).Unix(), now.Add(50*time.Second).Unix()
	if _, err := v.Verify(context.Background(), is.token(t, claims)); err != nil {
		t.Errorf("within the skew: %v", err)
	}
}

// With no environment pinned, a token must carry none: a store told of a
// repository with no environments does not take a token from one that has.
// With one pinned, only a token from that environment passes.
func TestTokenEnvironmentPin(t *testing.T) {
	is := newIssuer(t)
	c := &clock{t: time.Now()}
	ctx := context.Background()
	for _, tc := range []struct {
		name, pin string
		claim     any // the token's environment; nil for no claim
		ok        bool
	}{
		{"no pin, no claim", "", nil, true},
		{"no pin, an empty claim", "", "", true},
		{"no pin, the delivery environment", "", "delivery", false},
		{"pin delivery, the delivery environment", "delivery", "delivery", true},
		{"pin delivery, no claim", "delivery", nil, false},
		{"pin delivery, an empty claim", "delivery", "", false},
		{"pin delivery, another environment", "delivery", "production", false},
	} {
		cfg := is.oidcConfig()
		cfg.Environment = tc.pin
		v := newGitHubOIDC(cfg, newKeySet(cfg.Issuer, "", is.srv.Client(), c.now), c.now)
		claims := is.claims(t, c.now())
		if tc.claim == nil {
			delete(claims, "environment")
		} else {
			claims["environment"] = tc.claim
		}
		_, err := v.Verify(ctx, is.token(t, claims))
		if tc.ok && err != nil {
			t.Errorf("%s: %v", tc.name, err)
		}
		if !tc.ok && err == nil {
			t.Errorf("%s: accepted", tc.name)
		}
	}
}

func TestTokenAlgorithms(t *testing.T) {
	is := newIssuer(t)
	c := &clock{t: time.Now()}
	v, _ := newVerifier(t, is, c, "")
	claims := is.claims(t, c.now())
	ctx := context.Background()

	// alg none, with an empty signature and with one.
	none := unsignedToken(map[string]any{"alg": "none", "kid": is.kid}, claims, nil)
	if _, err := v.Verify(ctx, none); err == nil {
		t.Error("alg none: accepted")
	}
	if _, err := v.Verify(ctx, unsignedToken(map[string]any{"alg": "none", "kid": is.kid}, claims, []byte("x"))); err == nil {
		t.Error("alg none with a signature: accepted")
	}
	// HS256 keyed with the issuer's public key, the classic confusion.
	pub, _ := x509.MarshalPKIXPublicKey(&is.key.PublicKey)
	pemKey := pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: pub})
	hs := unsignedToken(map[string]any{"alg": "HS256", "kid": is.kid, "typ": "JWT"}, claims, nil)
	hs = strings.TrimSuffix(hs, ".")
	mac := hmac.New(sha256.New, pemKey)
	mac.Write([]byte(hs))
	hs += "." + base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	if _, err := v.Verify(ctx, hs); err == nil {
		t.Error("HS256: accepted")
	}
	for name, header := range map[string]map[string]any{
		"RS512":   {"alg": "RS512", "kid": is.kid},
		"no kid":  {"alg": "RS256"},
		"jwk":     {"alg": "RS256", "kid": is.kid, "jwk": map[string]any{"kty": "RSA"}},
		"jku":     {"alg": "RS256", "kid": is.kid, "jku": "https://example.org/keys"},
		"crit":    {"alg": "RS256", "kid": is.kid, "crit": []string{"exp"}},
		"alg nil": {"kid": is.kid},
	} {
		if _, err := v.Verify(ctx, unsignedToken(header, claims, []byte("signature"))); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	// A token signed by another key under the issuer's kid.
	other, _ := rsa.GenerateKey(rand.Reader, 2048)
	if _, err := v.Verify(ctx, is.tokenWith(t, claims, other, is.kid)); err == nil {
		t.Error("another key: accepted")
	}
	if _, err := v.Verify(ctx, `{"payload":"x","signatures":[]}`); err == nil {
		t.Error("JSON serialisation: accepted")
	}
}

func TestKeysFetchedAtMostOnceAMinute(t *testing.T) {
	is := newIssuer(t)
	c := &clock{t: time.Now()}
	v, _ := newVerifier(t, is, c, "")
	ctx := context.Background()
	if _, err := v.Verify(ctx, is.token(t, is.claims(t, c.now()))); err != nil {
		t.Fatal(err)
	}
	if n := is.fetchCount(); n != 1 {
		t.Fatalf("%d fetches", n)
	}
	// Unknown key ids do not make it fetch again within the minute.
	other, _ := rsa.GenerateKey(rand.Reader, 2048)
	for range 5 {
		if _, err := v.Verify(ctx, is.tokenWith(t, is.claims(t, c.now()), other, "key-2")); err == nil {
			t.Fatal("an unknown key: accepted")
		}
	}
	if n := is.fetchCount(); n != 1 {
		t.Fatalf("%d fetches within a minute", n)
	}
	// A minute on, the issuer has rotated to key-2: one fetch finds it.
	c.add(61 * time.Second)
	is.mu.Lock()
	is.key, is.kid = other, "key-2"
	is.mu.Unlock()
	if _, err := v.Verify(ctx, is.token(t, is.claims(t, c.now()))); err != nil {
		t.Fatalf("after rotation: %v", err)
	}
	if n := is.fetchCount(); n != 2 {
		t.Fatalf("%d fetches", n)
	}
}

func TestKeysKeptOnDisk(t *testing.T) {
	is := newIssuer(t)
	c := &clock{t: time.Now()}
	cache := filepath.Join(t.TempDir(), ".oidc", "jwks.json")
	v, _ := newVerifier(t, is, c, cache)
	ctx := context.Background()
	if _, err := v.Verify(ctx, is.token(t, is.claims(t, c.now()))); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(cache); err != nil || info.Mode().Perm()&^0o640 != 0 {
		t.Fatalf("the kept keys: %v %v", info, err)
	}
	// A restart with the issuer down still has the keys, for their lifetime.
	is.setDown(true)
	v2, _ := newVerifier(t, is, c, cache)
	if _, err := v2.Verify(ctx, is.token(t, is.claims(t, c.now()))); err != nil {
		t.Fatalf("from the disk: %v", err)
	}
	// Past it, with the issuer down, nothing passes.
	c.add(2 * time.Hour)
	v3, _ := newVerifier(t, is, c, cache)
	if _, err := v3.Verify(ctx, is.token(t, is.claims(t, c.now()))); err == nil {
		t.Fatal("expired keys and no fetch: accepted")
	}
	// And with no keys at all and the issuer down, nothing passes either.
	v4, _ := newVerifier(t, is, c, "")
	if _, err := v4.Verify(ctx, is.token(t, is.claims(t, c.now()))); err == nil {
		t.Fatal("no keys: accepted")
	}
}

func TestDiscoveryMustNameTheIssuer(t *testing.T) {
	is := newIssuer(t)
	c := &clock{t: time.Now()}
	cfg := is.oidcConfig()
	keys := newKeySet(cfg.Issuer+"/liar", "", is.srv.Client(), c.now)
	if _, err := keys.key(context.Background(), is.kid); err == nil || !strings.Contains(err.Error(), "another issuer") {
		t.Fatalf("a discovery document that names another issuer: %v", err)
	}
}

func TestParseKeysKeepsRSAOnly(t *testing.T) {
	body := []byte(`{"keys":[
		{"kty":"EC","kid":"ec","crv":"P-256","x":"f83OJ3D2xF1Bg8vub9tLe1gHMzV76e8Tus9uPHvRVEU","y":"x_FEzRu9m36HLN_tue659LNpXW6pCyStikYjKIWI5a0"},
		{"kty":"oct","kid":"oct","k":"c2VjcmV0"}
	]}`)
	if _, err := parseKeys(body); err == nil {
		t.Fatal("a set with no RSA key: accepted")
	}
}
