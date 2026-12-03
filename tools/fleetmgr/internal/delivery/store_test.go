package delivery

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// The content id is the SHA-256 of the sorted ref lines, then the recipient:
// written out here by hand.
func TestContentIDIsTheSortedRefLinesAndTheRecipient(t *testing.T) {
	refs := BundleRefs("desk1", cfg, sec, "5555555555555555555555555555555555555555",
		[]Floor{{"bob", ub}, {"alice", ua}})
	text := "refs/config/host " + cfg + "\n" +
		"refs/secrets/host " + sec + "\n" +
		"refs/tags/delivery/desk1 5555555555555555555555555555555555555555\n" +
		"refs/users/alice " + ua + "\n" +
		"refs/users/bob " + ub + "\n" +
		"recipient age1example\n"
	sum := sha256.Sum256([]byte(text))
	if got := ContentID(refs, "age1example"); got != hex.EncodeToString(sum[:]) {
		t.Errorf("content id %s, want %s", got, hex.EncodeToString(sum[:]))
	}
	if ContentID(refs, "age1other") == ContentID(refs, "age1example") {
		t.Error("a new recipient keeps the content id")
	}
}

func TestSignedStringIsExactlyTheFieldsOnTheirLines(t *testing.T) {
	r := Request{Method: "PUT", Hostname: "store.example.org", Path: "/v1/upload/" + id,
		BodySHA256: strings.Repeat("a", 64), ContentID: strings.Repeat("b", 64), ManifestTime: "2026-12-02T12:00:00Z",
		Time: "2026-12-02T12:00:05Z", Nonce: strings.Repeat("c", 32)}
	s, err := r.SignedString()
	if err != nil {
		t.Fatal(err)
	}
	want := "fleet-store-v1\nPUT\nstore.example.org\n/v1/upload/" + id + "\n" + strings.Repeat("a", 64) + "\n" +
		strings.Repeat("b", 64) + "\n2026-12-02T12:00:00Z\n2026-12-02T12:00:05Z\n" + strings.Repeat("c", 32) + "\n"
	if s != want {
		t.Errorf("signed string:\n%q\nwant\n%q", s, want)
	}
	check := Request{Method: "POST", Hostname: "store.example.org", Path: "/v1/check", BodySHA256: strings.Repeat("a", 64),
		ContentID: "-", ManifestTime: "-", Time: "2026-12-02T12:00:05Z", Nonce: strings.Repeat("c", 32)}
	if _, err := check.SignedString(); err != nil {
		t.Errorf("the check's string: %v", err)
	}
	for name, bad := range map[string]func(*Request){
		"GET":                 func(r *Request) { r.Method = "GET" },
		"a newline in a name": func(r *Request) { r.Hostname = "store.example.org\nPUT" },
		"another path":        func(r *Request) { r.Path = "/v1/bundles/" + id },
		"a dot-dot path":      func(r *Request) { r.Path = "/v1/upload/../" + id },
		"a short hash":        func(r *Request) { r.BodySHA256 = "abc" },
		"a time in a zone":    func(r *Request) { r.Time = "2026-12-02T12:00:05+01:00" },
		"a short nonce":       func(r *Request) { r.Nonce = "abc" },
		"no time":             func(r *Request) { r.Time = "-" },
	} {
		b := r
		bad(&b)
		if _, err := b.SignedString(); err == nil {
			t.Errorf("%s: signed", name)
		}
	}
}

func TestSignatureLineIsTheArmoursBase64OnOneLine(t *testing.T) {
	line, err := SignatureLine("-----BEGIN SSH SIGNATURE-----\nU1NI\nU0lH\n-----END SSH SIGNATURE-----\n")
	if err != nil || line != "U1NIU0lH" {
		t.Errorf("%q %v", line, err)
	}
	if _, err := SignatureLine("U1NIU0lH"); err == nil {
		t.Error("took a signature without its armour")
	}
}

// A store that answers as the Interfaces say, enough to see what the client
// sends and how it reads the answers.
func stubStore(t *testing.T, seen *[]*http.Request) *httptest.Server {
	return httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		r.Body = io.NopCloser(strings.NewReader(string(body)))
		*seen = append(*seen, r)
		switch {
		case r.Method == "GET" && r.URL.Path == "/token":
			if r.Header.Get("Authorization") != "bearer ask" || r.URL.Query().Get("audience") != "fleet-store:127.0.0.1" {
				w.WriteHeader(403)
				return
			}
			json.NewEncoder(w).Encode(map[string]string{"value": "jwt-1"})
		case r.Method == "POST" && r.URL.Path == "/v1/check":
			w.Header().Set("Content-Type", "application/json")
			io.WriteString(w, `{"changed":["`+id+`"],"unknown":[]}`)
		case r.Method == "PUT" && r.URL.Path == "/v1/upload/"+id:
			if r.Header.Get("X-Fleet-Content-ID") == strings.Repeat("d", 64) {
				w.WriteHeader(204)
				return
			}
			if r.Header.Get("X-Fleet-Manifest-Time") == "2020-01-01T00:00:00Z" {
				w.WriteHeader(409)
				io.WriteString(w, `{"error":"older manifest"}`)
				return
			}
			w.WriteHeader(201)
			io.WriteString(w, `{"seq":7}`)
		case r.Method == "HEAD" && r.URL.Path == "/v1/bundles/"+id:
			w.Header().Set("ETag", `"`+strings.Repeat("e", 64)+`"`)
			w.Header().Set("X-Fleet-Seq", "7")
			w.Header().Set("Content-Length", "9000000")
		default:
			w.WriteHeader(404)
		}
	}))
}

func TestTheClientSendsAndReadsWhatTheInterfacesSay(t *testing.T) {
	var seen []*http.Request
	srv := stubStore(t, &seen)
	defer srv.Close()
	var signed []string
	auth := Signed{Principal: "me@example.org", Now: func() time.Time { return time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC) },
		Sign: func(text string) (string, error) {
			signed = append(signed, text)
			return "-----BEGIN SSH SIGNATURE-----\nU1NI\n-----END SSH SIGNATURE-----\n", nil
		}}
	c, err := NewClient(srv.Client(), srv.URL, auth)
	if err != nil {
		t.Fatal(err)
	}
	changed, unknown, err := c.Check(context.Background(), []Item{{ID: id, ContentID: strings.Repeat("a", 64)}})
	if err != nil || len(changed) != 1 || len(unknown) != 0 {
		t.Fatalf("check: %v %v %v", changed, unknown, err)
	}
	r := seen[0]
	body, _ := io.ReadAll(r.Body)
	if string(body) != `{"items":[{"id":"`+id+`","content_id":"`+strings.Repeat("a", 64)+`"}]}` {
		t.Errorf("check body %s", body)
	}
	lines := strings.Split(signed[0], "\n")
	if len(lines) != 10 || lines[1] != "POST" || lines[2] != "127.0.0.1" || lines[3] != "/v1/check" ||
		lines[4] != SHA256(body) || lines[5] != "-" || lines[6] != "-" || lines[7] != "2026-12-02T12:00:00Z" ||
		lines[8] != r.Header.Get("X-Fleet-Nonce") || r.Header.Get("X-Fleet-Signature") != "U1NI" ||
		r.Header.Get("X-Fleet-Principal") != "me@example.org" || r.Header.Get("X-Fleet-Time") != lines[7] {
		t.Errorf("check signed %q with headers %v", signed[0], r.Header)
	}
	file := []byte("age-encryption.org/v1\nsealed")
	mt := time.Date(2026, 12, 2, 11, 0, 0, 0, time.UTC)
	seq, err := c.Upload(context.Background(), id, file, strings.Repeat("b", 64), mt)
	if err != nil || seq != 7 {
		t.Fatalf("upload: %d %v", seq, err)
	}
	r = seen[1]
	if r.Header.Get("X-Fleet-Content-SHA256") != SHA256(file) || r.Header.Get("X-Fleet-Content-ID") != strings.Repeat("b", 64) ||
		r.Header.Get("X-Fleet-Manifest-Time") != "2026-12-02T11:00:00Z" ||
		signed[1] != "fleet-store-v1\nPUT\n127.0.0.1\n/v1/upload/"+id+"\n"+SHA256(file)+"\n"+strings.Repeat("b", 64)+
			"\n2026-12-02T11:00:00Z\n2026-12-02T12:00:00Z\n"+r.Header.Get("X-Fleet-Nonce")+"\n" {
		t.Errorf("upload signed %q with headers %v", signed[1], r.Header)
	}
	if seq, err := c.Upload(context.Background(), id, file, strings.Repeat("d", 64), mt); err != nil || seq != 0 {
		t.Errorf("a 204 is unchanged: %d %v", seq, err)
	}
	_, err = c.Upload(context.Background(), id, file, strings.Repeat("b", 64), time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC))
	if se, ok := err.(*StoreError); !ok || se.Status != 409 || se.Reason != "older manifest" {
		t.Errorf("a refusal: %v", err)
	}
	v, found, err := c.Newest(context.Background(), id)
	if err != nil || !found || v.Seq != 7 || v.Size != 9000000 || v.ETag != strings.Repeat("e", 64) {
		t.Errorf("newest: %+v %v %v", v, found, err)
	}
	if _, found, err := c.Newest(context.Background(), strings.Repeat("f", 32)); err != nil || found {
		t.Errorf("an unknown id: %v %v", found, err)
	}
}

// CI's requests carry a token asked for with the store's audience, a new one
// each time, and no signature.
func TestCIUploadsCarryATokenForTheStoresAudience(t *testing.T) {
	var seen []*http.Request
	srv := stubStore(t, &seen)
	defer srv.Close()
	t.Setenv("ACTIONS_ID_TOKEN_REQUEST_URL", srv.URL+"/token?api-version=2.0")
	t.Setenv("ACTIONS_ID_TOKEN_REQUEST_TOKEN", "ask")
	c, err := NewClient(srv.Client(), srv.URL, Token{Get: GitHubToken(srv.Client())})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Upload(context.Background(), id, []byte("age-encryption.org/v1\nx"), strings.Repeat("b", 64), time.Now()); err != nil {
		t.Fatal(err)
	}
	if len(seen) != 2 || seen[0].URL.Query().Get("api-version") != "2.0" {
		t.Fatalf("requests: %d", len(seen))
	}
	put := seen[1]
	if put.Header.Get("Authorization") != "Bearer jwt-1" || put.Header.Get("X-Fleet-Signature") != "" {
		t.Errorf("headers %v", put.Header)
	}
	t.Setenv("ACTIONS_ID_TOKEN_REQUEST_URL", "")
	if _, _, err := c.Check(context.Background(), []Item{{ID: id, ContentID: strings.Repeat("b", 64)}}); err == nil ||
		!strings.Contains(err.Error(), "id-token: write") {
		t.Errorf("without a token: %v", err)
	}
}

func TestNewClientTakesHTTPSOnly(t *testing.T) {
	for _, base := range []string{"http://store.example.org", "store.example.org", "https://", "https://s.example.org/?x=1"} {
		if _, err := NewClient(http.DefaultClient, base, nil); err == nil {
			t.Errorf("took %q", base)
		}
	}
	c, err := NewClient(http.DefaultClient, "https://Store.Example.org:8443/", nil)
	if err != nil || c.Hostname != "store.example.org" || c.Base != "https://Store.Example.org:8443" {
		t.Errorf("%+v %v", c, err)
	}
}

// Retire and revive are signed POSTs with no body, and "-" for the body's
// hash, the content id and the manifest time; anything but 204 is a refusal.
func TestRetireAndReviveAreSignedPostsWithNoBody(t *testing.T) {
	var got []string
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		got = append(got, r.Method+" "+r.URL.Path+" "+r.Header.Get("X-Fleet-Principal")+" "+string(body))
		if strings.HasSuffix(r.URL.Path, strings.Repeat("f", 32)) {
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"error":"no"}`))
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()
	var signed []string
	auth := Signed{Principal: "me@example.org", Now: func() time.Time { return time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC) },
		Sign: func(text string) (string, error) {
			signed = append(signed, text)
			return "-----BEGIN SSH SIGNATURE-----\nU1NI\n-----END SSH SIGNATURE-----\n", nil
		}}
	c, err := NewClient(srv.Client(), srv.URL, auth)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Retire(context.Background(), id); err != nil {
		t.Fatal(err)
	}
	if err := c.Revive(context.Background(), id); err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0] != "POST /v1/retire/"+id+" me@example.org " || got[1] != "POST /v1/revive/"+id+" me@example.org " {
		t.Errorf("requests: %q", got)
	}
	for i, what := range []string{"retire", "revive"} {
		lines := strings.Split(signed[i], "\n")
		if len(lines) != 10 || lines[1] != "POST" || lines[3] != "/v1/"+what+"/"+id || lines[4] != "-" || lines[5] != "-" || lines[6] != "-" {
			t.Errorf("%s signed %q", what, signed[i])
		}
	}
	if err := c.Retire(context.Background(), strings.Repeat("f", 32)); err == nil || !strings.Contains(err.Error(), "403") {
		t.Errorf("a refusal: %v", err)
	}
	if err := c.Retire(context.Background(), "nope"); err == nil {
		t.Error("retired an id of the wrong form")
	}
}
