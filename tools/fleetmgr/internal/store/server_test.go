package store

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"
)

func seqOf(t *testing.T, rec *httptest.ResponseRecorder) int {
	t.Helper()
	var v struct {
		Seq int `json:"seq"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &v); err != nil {
		t.Fatalf("body %q: %v", rec.Body.String(), err)
	}
	return v.Seq
}

func (h *harness) get(id string, header http.Header) *httptest.ResponseRecorder {
	return h.do(req{method: "GET", target: "/v1/bundles/" + id, header: header})
}

func TestUploadByEachIdentity(t *testing.T) {
	h := newHarness(t)
	id := randomHex(t, 16)
	cid1, cid2, cid3 := randomHex(t, 32), randomHex(t, 32), randomHex(t, 32)
	mt := h.manifestTime(-time.Hour)

	body := ageBody(t, 300)
	rec := h.do(h.put(id, body, cid1, mt))
	expect(t, rec, http.StatusCreated)
	if seqOf(t, rec) != 1 {
		t.Fatalf("seq %s", rec.Body.String())
	}
	// The same content again, encrypted anew: nothing is written.
	expect(t, h.do(h.put(id, ageBody(t, 300), cid1, mt)), http.StatusNoContent)

	// CI adds a version with a token; the same content again is 204.
	body2 := ageBody(t, 400)
	rec = h.do(h.ciPut(id, body2, cid2, mt, h.goodToken()))
	expect(t, rec, http.StatusCreated)
	if seqOf(t, rec) != 2 {
		t.Fatalf("seq %s", rec.Body.String())
	}
	expect(t, h.do(h.ciPut(id, ageBody(t, 400), cid2, mt, h.goodToken())), http.StatusNoContent)

	// CI on a forge without OIDC signs as the ci principal.
	body3 := ageBody(t, 500)
	rec = h.do(h.signed(h.ciKey, "ci", Signed{Method: "PUT", Path: "/v1/upload/" + id,
		BodySHA256: sha(body3), ContentID: cid3, ManifestTime: mt}, body3))
	expect(t, rec, http.StatusCreated)

	rec = h.get(id, nil)
	expect(t, rec, http.StatusOK)
	if rec.Body.String() != string(body3) || rec.Header().Get("ETag") != `"`+sha(body3)+`"` || rec.Header().Get("X-Fleet-Seq") != "3" {
		t.Fatalf("read %v", rec.Header())
	}

	dir := filepath.Join(h.cfg.DataDir, id)
	names := listDir(t, dir)
	want := []string{
		".lock",
		fmt.Sprintf("00000001-%s.age", sha(body)), "00000001.meta",
		fmt.Sprintf("00000002-%s.age", sha(body2)), "00000002.meta",
		fmt.Sprintf("00000003-%s.age", sha(body3)), "00000003.meta",
	}
	sort.Strings(want)
	if strings.Join(names, " ") != strings.Join(want, " ") {
		t.Fatalf("files %v\nwant %v", names, want)
	}
	m, err := readMeta(dir, 2)
	if err != nil {
		t.Fatal(err)
	}
	if m.ContentID != cid2 || m.ManifestTime != mt || m.Size != 400 || !strings.HasPrefix(m.Identity, "github-actions repository_id=1001") {
		t.Fatalf("meta %+v", m)
	}
	if m, _ := readMeta(dir, 1); !strings.HasPrefix(m.Identity, "maint@example.org SHA256:") {
		t.Fatalf("meta %+v", m)
	}
}

func listDir(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	sort.Strings(names)
	return names
}

func TestSignedRequestRefusals(t *testing.T) {
	h := newHarness(t)
	id, other := randomHex(t, 16), randomHex(t, 16)
	mt := h.manifestTime(0)
	body := ageBody(t, 200)
	put := func(s Signed) req {
		if s.Method == "" {
			s.Method = "PUT"
		}
		if s.Path == "" {
			s.Path = "/v1/upload/" + id
		}
		if s.BodySHA256 == "" {
			s.BodySHA256 = sha(body)
		}
		if s.ContentID == "" {
			s.ContentID = randomHex(t, 32)
		}
		if s.ManifestTime == "" {
			s.ManifestTime = mt
		}
		return h.signed(h.maint, "maint@example.org", s, body)
	}

	// Replayed: the same request twice.
	r := put(Signed{})
	expect(t, h.do(r), http.StatusCreated)
	expect(t, h.do(r), http.StatusUnauthorized)

	now := h.clock.now()
	expect(t, h.do(put(Signed{Time: now.Add(-301 * time.Second).Format(time.RFC3339)})), http.StatusUnauthorized)
	expect(t, h.do(put(Signed{Time: now.Add(301 * time.Second).Format(time.RFC3339)})), http.StatusUnauthorized)
	expect(t, h.do(put(Signed{Time: now.Add(-299 * time.Second).Format(time.RFC3339)})), http.StatusCreated)

	// Another hostname: a request made for a test store.
	expect(t, h.do(put(Signed{Host: "test-store.example.org"})), http.StatusUnauthorized)

	// Another path: signed for one id, sent to another.
	r = put(Signed{})
	r.target = "/v1/upload/" + other
	expect(t, h.do(r), http.StatusUnauthorized)
	if _, err := os.Lstat(filepath.Join(h.cfg.DataDir, other)); err == nil {
		t.Fatal("a refused request made a directory")
	}

	// A body that is not the signed hash.
	r = put(Signed{})
	r.body = ageBody(t, 200)
	expect(t, h.do(r), http.StatusUnprocessableEntity)

	// A signed header changed after signing.
	r = put(Signed{})
	r.header.Set("X-Fleet-Content-ID", randomHex(t, 32))
	expect(t, h.do(r), http.StatusUnauthorized)
	r = put(Signed{})
	r.header.Set("X-Fleet-Manifest-Time", h.manifestTime(time.Hour))
	expect(t, h.do(r), http.StatusUnauthorized)

	// Another principal, a key not in the file, no signature at all.
	r = put(Signed{})
	r.header.Set("X-Fleet-Principal", "ci")
	expect(t, h.do(r), http.StatusUnauthorized)
	stranger := newSSHKey(t, "stranger")
	expect(t, h.do(h.signed(stranger, "maint@example.org", Signed{Method: "PUT", Path: "/v1/upload/" + id,
		BodySHA256: sha(body), ContentID: randomHex(t, 32), ManifestTime: mt}, body)), http.StatusUnauthorized)
	r = put(Signed{})
	r.header.Del("X-Fleet-Signature")
	expect(t, h.do(r), http.StatusUnauthorized)

	// Both a token and a signature; a repeated header; a malformed time.
	r = put(Signed{})
	r.header.Set("Authorization", "Bearer "+h.goodToken())
	expect(t, h.do(r), http.StatusUnauthorized)
	r = put(Signed{})
	r.header.Add("X-Fleet-Nonce", randomHex(t, 16))
	expect(t, h.do(r), http.StatusBadRequest)
	r = put(Signed{})
	r.header.Set("X-Fleet-Time", "yesterday")
	expect(t, h.do(r), http.StatusBadRequest)
	r = put(Signed{})
	r.header.Del("X-Fleet-Manifest-Time")
	expect(t, h.do(r), http.StatusBadRequest)

	// Signed before the service started, though within the window.
	h.w.started = now
	expect(t, h.do(put(Signed{Time: now.Add(-time.Second).Format(time.RFC3339)})), http.StatusUnauthorized)
	expect(t, h.do(put(Signed{Time: now.Format(time.RFC3339)})), http.StatusCreated)
}

func TestTokenRefusalsThroughTheStore(t *testing.T) {
	h := newHarness(t)
	id := randomHex(t, 16)
	mt := h.manifestTime(0)
	expect(t, h.do(h.put(id, ageBody(t, 100), randomHex(t, 32), mt)), http.StatusCreated)

	tok := h.goodToken()
	expect(t, h.do(h.ciPut(id, ageBody(t, 100), randomHex(t, 32), mt, tok)), http.StatusCreated)
	// The same token again, for any upload.
	expect(t, h.do(h.ciPut(id, ageBody(t, 100), randomHex(t, 32), mt, tok)), http.StatusUnauthorized)

	claims := h.issuer.claims(t, h.clock.now())
	claims["repository_id"] = "1003"
	expect(t, h.do(h.ciPut(id, ageBody(t, 100), randomHex(t, 32), mt, h.issuer.token(t, claims))), http.StatusUnauthorized)
	claims = h.issuer.claims(t, h.clock.now())
	claims["exp"] = h.clock.now().Add(-time.Minute).Unix()
	expect(t, h.do(h.ciPut(id, ageBody(t, 100), randomHex(t, 32), mt, h.issuer.token(t, claims))), http.StatusUnauthorized)
	none := unsignedToken(map[string]any{"alg": "none", "kid": h.issuer.kid}, h.issuer.claims(t, h.clock.now()), nil)
	expect(t, h.do(h.ciPut(id, ageBody(t, 100), randomHex(t, 32), mt, none)), http.StatusUnauthorized)
	r := h.ciPut(id, ageBody(t, 100), randomHex(t, 32), mt, h.goodToken())
	r.header.Set("Authorization", "Basic "+h.goodToken())
	expect(t, h.do(r), http.StatusUnauthorized)

	// A store with no OIDC takes no token.
	h.w.tokens = nil
	expect(t, h.do(h.ciPut(id, ageBody(t, 100), randomHex(t, 32), mt, h.goodToken())), http.StatusUnauthorized)
}

func TestBodyRefusals(t *testing.T) {
	h := newHarness(t)
	h.cfg.Limits.MaxBodyBytes = 1000
	id := randomHex(t, 16)
	mt := h.manifestTime(0)

	expect(t, h.do(h.put(id, ageBody(t, 1001), randomHex(t, 32), mt)), http.StatusRequestEntityTooLarge)
	// Sent without a length: the limit stops the stream.
	r := h.put(id, ageBody(t, 2000), randomHex(t, 32), mt)
	hr := httptest.NewRequest(r.method, r.target, strings.NewReader(string(r.body)))
	hr.ContentLength = -1
	for k, v := range r.header {
		hr.Header[k] = v
	}
	rec := httptest.NewRecorder()
	h.handler.ServeHTTP(rec, hr)
	expect(t, rec, http.StatusRequestEntityTooLarge)

	notAge := []byte("-----BEGIN AGE ENCRYPTED FILE-----\nYWdl\n")
	expect(t, h.do(h.put(id, notAge, randomHex(t, 32), mt)), http.StatusUnprocessableEntity)
	expect(t, h.do(h.put(id, []byte("age-encryption.org/v1"), randomHex(t, 32), mt)), http.StatusUnprocessableEntity)
	expect(t, h.do(h.put(id, ageBody(t, 1000), randomHex(t, 32), mt)), http.StatusCreated)

	// Nothing of the refused bodies is left behind.
	for _, n := range listDir(t, filepath.Join(h.cfg.DataDir, id)) {
		if strings.HasPrefix(n, ".tmp-") {
			t.Fatalf("left %s", n)
		}
	}
}

func TestCIMayNotCreateRetireOrRevive(t *testing.T) {
	h := newHarness(t)
	id := randomHex(t, 16)
	mt := h.manifestTime(0)
	expect(t, h.do(h.ciPut(id, ageBody(t, 100), randomHex(t, 32), mt, h.goodToken())), http.StatusForbidden)
	if _, err := os.Lstat(filepath.Join(h.cfg.DataDir, id)); err == nil {
		t.Fatal("CI made an id's directory")
	}
	body := ageBody(t, 100)
	expect(t, h.do(h.signed(h.ciKey, "ci", Signed{Method: "PUT", Path: "/v1/upload/" + id,
		BodySHA256: sha(body), ContentID: randomHex(t, 32), ManifestTime: mt}, body)), http.StatusForbidden)

	expect(t, h.do(h.put(id, ageBody(t, 100), randomHex(t, 32), mt)), http.StatusCreated)
	for _, action := range []string{"retire", "revive"} {
		hd := http.Header{}
		hd.Set("Authorization", "Bearer "+h.goodToken())
		expect(t, h.do(req{method: "POST", target: "/v1/" + action + "/" + id, header: hd}), http.StatusForbidden)
		expect(t, h.do(h.signed(h.ciKey, "ci", Signed{Method: "POST", Path: "/v1/" + action + "/" + id,
			BodySHA256: "-", ContentID: "-", ManifestTime: "-"}, nil)), http.StatusForbidden)
	}
	if _, err := os.Lstat(filepath.Join(h.cfg.DataDir, id, "retired")); err == nil {
		t.Fatal("CI retired an id")
	}
}

func TestManifestTimeOrder(t *testing.T) {
	h := newHarness(t)
	id := randomHex(t, 16)
	t0 := h.manifestTime(-time.Hour)
	expect(t, h.do(h.put(id, ageBody(t, 100), randomHex(t, 32), t0)), http.StatusCreated)
	// CI fetched before the maintainer published: an older manifest.
	expect(t, h.do(h.ciPut(id, ageBody(t, 100), randomHex(t, 32), h.manifestTime(-2*time.Hour), h.goodToken())), http.StatusConflict)
	// The same manifest with a user's newer branch: stored.
	expect(t, h.do(h.ciPut(id, ageBody(t, 100), randomHex(t, 32), t0, h.goodToken())), http.StatusCreated)
	expect(t, h.do(h.put(id, ageBody(t, 100), randomHex(t, 32), h.manifestTime(0))), http.StatusCreated)
	expect(t, h.do(h.ciPut(id, ageBody(t, 100), randomHex(t, 32), t0, h.goodToken())), http.StatusConflict)
	expect(t, h.do(h.put(id, ageBody(t, 100), randomHex(t, 32), t0)), http.StatusConflict)
}

func TestRoomAndVersionLimits(t *testing.T) {
	h := newHarness(t)
	id := randomHex(t, 16)
	mt := h.manifestTime(0)

	h.free = 2<<30 - 1
	expect(t, h.do(h.put(id, ageBody(t, 100), randomHex(t, 32), mt)), http.StatusInsufficientStorage)
	h.free = 2<<30 + 1000
	expect(t, h.do(h.put(id, ageBody(t, 2000), randomHex(t, 32), mt)), http.StatusInsufficientStorage)
	h.free = 100 << 30

	h.cfg.Limits.CIMaxVersions = 3
	expect(t, h.do(h.put(id, ageBody(t, 100), randomHex(t, 32), mt)), http.StatusCreated)
	expect(t, h.do(h.ciPut(id, ageBody(t, 100), randomHex(t, 32), mt, h.goodToken())), http.StatusCreated)
	expect(t, h.do(h.ciPut(id, ageBody(t, 100), randomHex(t, 32), mt, h.goodToken())), http.StatusCreated)
	expect(t, h.do(h.ciPut(id, ageBody(t, 100), randomHex(t, 32), mt, h.goodToken())), http.StatusInsufficientStorage)
	// The maintainer is not held to it.
	expect(t, h.do(h.put(id, ageBody(t, 100), randomHex(t, 32), mt)), http.StatusCreated)

	id2 := randomHex(t, 16)
	h.cfg.Limits.CIMaxBytes = 1500
	expect(t, h.do(h.put(id2, ageBody(t, 1000), randomHex(t, 32), mt)), http.StatusCreated)
	expect(t, h.do(h.ciPut(id2, ageBody(t, 400), randomHex(t, 32), mt, h.goodToken())), http.StatusCreated)
	expect(t, h.do(h.ciPut(id2, ageBody(t, 400), randomHex(t, 32), mt, h.goodToken())), http.StatusInsufficientStorage)
}

func TestRouting(t *testing.T) {
	h := newHarness(t)
	id := randomHex(t, 16)
	expect(t, h.do(h.put(id, ageBody(t, 100), randomHex(t, 32), h.manifestTime(0))), http.StatusCreated)
	cases := []struct {
		method, target string
		code           int
		allow          string
	}{
		{"DELETE", "/v1/bundles/" + id, 405, "GET, HEAD"},
		{"PATCH", "/v1/bundles/" + id, 405, "GET, HEAD"},
		{"PUT", "/v1/bundles/" + id, 405, "GET, HEAD"},
		{"POST", "/v1/bundles/" + id, 405, "GET, HEAD"},
		{"GET", "/v1/upload/" + id, 405, "PUT"},
		{"DELETE", "/v1/upload/" + id, 405, "PUT"},
		{"POST", "/v1/upload/" + id, 405, "PUT"},
		{"GET", "/v1/check", 405, "POST"},
		{"GET", "/v1/retire/" + id, 405, "POST"},
		{"PUT", "/v1/revive/" + id, 405, "POST"},
		{"GET", "/", 404, ""},
		{"GET", "/v1/bundles", 404, ""},
		{"GET", "/v1/bundles/", 404, ""},
		{"GET", "/v1/bundles/" + id + "/", 404, ""},
		{"GET", "/v1/bundles/" + id + "/x", 404, ""},
		{"GET", "/v1/bundles/" + strings.ToUpper(id), 404, ""},
		{"GET", "/v1/bundles/" + id[:31], 404, ""},
		{"GET", "/v1/bundles/" + id + "0", 404, ""},
		{"GET", "/v1/bundles/" + id + "?x=1", 404, ""},
		{"GET", "/v1/bundles/" + id + "?", 404, ""},
		{"GET", "/v1/bundles/../bundles/" + id, 404, ""},
		{"GET", "/v1/bundles/" + id + "/..", 404, ""},
		{"GET", "/v1/bundles/..%2F" + id, 404, ""},
		{"GET", "/v1/bundles%2F" + id, 404, ""},
		{"GET", "/v1/bundles/%30123456789abcdef0123456789abcdef", 404, ""},
		{"GET", "//v1/bundles/" + id, 404, ""},
		{"GET", "/v1//bundles/" + id, 404, ""},
		{"GET", "/v1/./bundles/" + id, 404, ""},
		{"PUT", "/v1/upload/..", 404, ""},
		{"PUT", "/v1/upload/not-an-id", 404, ""},
		{"POST", "/v1/retire/" + id + "/", 404, ""},
		{"GET", "/v2/bundles/" + id, 404, ""},
		{"GET", "http://" + testHost + "/v1/bundles/" + id, 404, ""},
	}
	for _, c := range cases {
		rec := h.do(req{method: c.method, target: c.target})
		if rec.Code != c.code {
			t.Errorf("%s %s: %d, want %d", c.method, c.target, rec.Code, c.code)
			continue
		}
		if c.allow != "" && rec.Header().Get("Allow") != c.allow {
			t.Errorf("%s %s: Allow %q", c.method, c.target, rec.Header().Get("Allow"))
		}
		var e map[string]string
		if json.Unmarshal(rec.Body.Bytes(), &e) != nil || e["error"] == "" || len(e) != 1 {
			t.Errorf("%s %s: body %q", c.method, c.target, rec.Body.String())
		}
	}

	// Over a real connection, as cloudflared sends them: OPTIONS * and
	// CONNECT are not answered by net/http's own handlers.
	srv := httptest.NewUnstartedServer(h.handler)
	srv.Config = (&Server{handler: h.handler, log: h.w.log}).HTTPServer()
	srv.Start()
	defer srv.Close()
	for _, line := range []string{"OPTIONS * HTTP/1.1", "CONNECT " + testHost + ":443 HTTP/1.1", "GET /v1/bundles/" + id + "/../" + id + " HTTP/1.1"} {
		if code := rawStatus(t, srv.Listener.Addr().String(), line); code != 404 && code != 405 {
			t.Errorf("%s: %d", line, code)
		}
	}
}

func rawStatus(t *testing.T, addr, line string) int {
	t.Helper()
	c, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	fmt.Fprintf(c, "%s\r\nHost: %s\r\nConnection: close\r\n\r\n", line, testHost)
	resp, err := http.ReadResponse(bufio.NewReader(c), nil)
	if err != nil {
		t.Fatalf("%s: %v", line, err)
	}
	resp.Body.Close()
	return resp.StatusCode
}

func TestReads(t *testing.T) {
	h := newHarness(t)
	id := randomHex(t, 16)
	mt := h.manifestTime(0)
	b1, b2 := ageBody(t, 100), ageBody(t, 200)
	expect(t, h.do(h.put(id, b1, randomHex(t, 32), mt)), http.StatusCreated)
	expect(t, h.do(h.put(id, b2, randomHex(t, 32), mt)), http.StatusCreated)

	rec := h.get(id, nil)
	expect(t, rec, http.StatusOK)
	etag := `"` + sha(b2) + `"`
	for k, v := range map[string]string{
		"ETag": etag, "X-Fleet-Seq": "2", "Cache-Control": "no-store", "Content-Type": "application/octet-stream",
		"X-Content-Type-Options": "nosniff", "Accept-Ranges": "none", "Content-Length": "200",
	} {
		if got := rec.Header().Get(k); got != v {
			t.Errorf("%s: %q, want %q", k, got, v)
		}
	}
	if rec.Body.String() != string(b2) {
		t.Fatal("not the newest version")
	}

	for _, inm := range []string{etag, "W/" + etag, `"x", ` + etag, "*"} {
		rec := h.get(id, http.Header{"If-None-Match": {inm}})
		expect(t, rec, http.StatusNotModified)
		if rec.Body.Len() != 0 || rec.Header().Get("ETag") != etag {
			t.Fatalf("304 for %q: %v %q", inm, rec.Header(), rec.Body.String())
		}
	}
	expect(t, h.get(id, http.Header{"If-None-Match": {`"` + sha(b1) + `"`}}), http.StatusOK)

	// Range is ignored: the whole file.
	rec = h.get(id, http.Header{"Range": {"bytes=0-9"}})
	expect(t, rec, http.StatusOK)
	if rec.Body.Len() != 200 {
		t.Fatalf("%d bytes for a range", rec.Body.Len())
	}

	rec = h.do(req{method: "HEAD", target: "/v1/bundles/" + id})
	expect(t, rec, http.StatusOK)
	if rec.Body.Len() != 0 || rec.Header().Get("Content-Length") != "200" {
		t.Fatalf("HEAD: %v %d", rec.Header(), rec.Body.Len())
	}

	// Unknown, empty and retired ids: the same 404.
	empty := randomHex(t, 16)
	if err := os.Mkdir(filepath.Join(h.cfg.DataDir, empty), 0o750); err != nil {
		t.Fatal(err)
	}
	expect(t, h.do(h.mark("retire", id)), http.StatusNoContent)
	var bodies []string
	for _, x := range []string{randomHex(t, 16), empty, id} {
		rec := h.get(x, nil)
		expect(t, rec, http.StatusNotFound)
		bodies = append(bodies, rec.Body.String())
	}
	if bodies[0] != bodies[1] || bodies[1] != bodies[2] {
		t.Fatalf("404 bodies differ: %q", bodies)
	}

	// A symlink planted in an id's directory is not served.
	id3 := randomHex(t, 16)
	os.Mkdir(filepath.Join(h.cfg.DataDir, id3), 0o750)
	os.Symlink("/etc/passwd", filepath.Join(h.cfg.DataDir, id3, "00000001-"+strings.Repeat("a", 64)+".age"))
	expect(t, h.get(id3, nil), http.StatusNotFound)
}

func TestRetireThenRevive(t *testing.T) {
	h := newHarness(t)
	id := randomHex(t, 16)
	mt := h.manifestTime(0)
	body := ageBody(t, 100)
	expect(t, h.do(h.put(id, body, randomHex(t, 32), mt)), http.StatusCreated)

	expect(t, h.do(h.mark("retire", id)), http.StatusNoContent)
	expect(t, h.do(h.mark("retire", id)), http.StatusNoContent)
	expect(t, h.get(id, nil), http.StatusNotFound)
	expect(t, h.do(h.put(id, ageBody(t, 100), randomHex(t, 32), mt)), http.StatusForbidden)
	expect(t, h.do(h.ciPut(id, ageBody(t, 100), randomHex(t, 32), mt, h.goodToken())), http.StatusForbidden)

	expect(t, h.do(h.mark("revive", id)), http.StatusNoContent)
	expect(t, h.do(h.mark("revive", id)), http.StatusNoContent)
	rec := h.get(id, nil)
	expect(t, rec, http.StatusOK)
	if rec.Body.String() != string(body) {
		t.Fatal("revived id serves another version")
	}
	expect(t, h.do(h.put(id, ageBody(t, 100), randomHex(t, 32), mt)), http.StatusCreated)

	// Retiring an id that has never had a version keeps it retired.
	fresh := randomHex(t, 16)
	expect(t, h.do(h.mark("retire", fresh)), http.StatusNoContent)
	expect(t, h.do(h.put(fresh, ageBody(t, 100), randomHex(t, 32), mt)), http.StatusForbidden)
	expect(t, h.do(h.mark("revive", randomHex(t, 16))), http.StatusNoContent)

	// retire and revive take no body and no content headers.
	r := h.mark("retire", id)
	r.body = []byte("x")
	expect(t, h.do(r), http.StatusBadRequest)
	r = h.mark("retire", id)
	r.header.Set("X-Fleet-Content-ID", randomHex(t, 32))
	expect(t, h.do(r), http.StatusBadRequest)
}

func (h *harness) checkReq(items any, token string) req {
	body, _ := json.Marshal(map[string]any{"items": items})
	if token != "" {
		hd := http.Header{}
		hd.Set("Authorization", "Bearer "+token)
		return req{method: "POST", target: "/v1/check", body: body, header: hd}
	}
	return h.signed(h.maint, "maint@example.org", Signed{Method: "POST", Path: "/v1/check",
		BodySHA256: sha(body), ContentID: "-", ManifestTime: "-"}, body)
}

func TestCheck(t *testing.T) {
	h := newHarness(t)
	mt := h.manifestTime(0)
	same, changed, retired, unknown := randomHex(t, 16), randomHex(t, 16), randomHex(t, 16), randomHex(t, 16)
	cSame, cChanged := randomHex(t, 32), randomHex(t, 32)
	expect(t, h.do(h.put(same, ageBody(t, 100), cSame, mt)), http.StatusCreated)
	expect(t, h.do(h.put(changed, ageBody(t, 100), cChanged, mt)), http.StatusCreated)
	expect(t, h.do(h.put(retired, ageBody(t, 100), randomHex(t, 32), mt)), http.StatusCreated)
	expect(t, h.do(h.mark("retire", retired)), http.StatusNoContent)
	items := []map[string]string{
		{"id": same, "content_id": cSame},
		{"id": changed, "content_id": randomHex(t, 32)},
		{"id": retired, "content_id": randomHex(t, 32)},
		{"id": unknown, "content_id": randomHex(t, 32)},
	}
	want := fmt.Sprintf(`{"changed":["%s"],"unknown":["%s","%s"]}`, changed, retired, unknown)
	for _, token := range []string{"", h.goodToken()} {
		rec := h.do(h.checkReq(items, token))
		expect(t, rec, http.StatusOK)
		if strings.TrimSpace(rec.Body.String()) != want {
			t.Fatalf("check: %s\nwant %s", rec.Body.String(), want)
		}
	}
	rec := h.do(h.checkReq([]any{}, ""))
	expect(t, rec, http.StatusOK)
	if strings.TrimSpace(rec.Body.String()) != `{"changed":[],"unknown":[]}` {
		t.Fatalf("empty check: %s", rec.Body.String())
	}

	r := h.checkReq(items, "")
	r.body = append(r.body, ' ')
	expect(t, h.do(r), http.StatusUnprocessableEntity)
	r = h.checkReq(items, "")
	r.header.Del("X-Fleet-Content-SHA256")
	expect(t, h.do(r), http.StatusBadRequest)
	many := make([]map[string]string, maxCheckItems+1)
	for i := range many {
		many[i] = map[string]string{"id": same, "content_id": cSame}
	}
	expect(t, h.do(h.checkReq(many, "")), http.StatusBadRequest)
	expect(t, h.do(h.checkReq([]map[string]string{{"id": same, "content_id": cSame, "extra": "x"}}, "")), http.StatusBadRequest)
	expect(t, h.do(h.checkReq([]map[string]string{{"id": "../x", "content_id": cSame}}, "")), http.StatusBadRequest)
	expect(t, h.do(h.checkReq(nil, h.goodToken())), http.StatusOK)
}

func TestRateLimits(t *testing.T) {
	h := newHarness(t)
	h.cfg.Limits.PerMinute = 3
	h.cfg.Limits.UnverifiedPerMinute = 2
	id := randomHex(t, 16)
	for range 3 {
		expect(t, h.do(h.mark("revive", id)), http.StatusNoContent)
	}
	expect(t, h.do(h.mark("revive", id)), http.StatusTooManyRequests)
	h.clock.add(time.Minute)
	expect(t, h.do(h.mark("revive", id)), http.StatusNoContent)

	// Two requests whose identity fails, from one address: the third is
	// refused before its signature is checked, good or not; another
	// address is not.
	bad := func() req {
		r := h.mark("revive", id)
		r.header.Set("X-Fleet-Principal", "ci")
		r.header.Set("CF-Connecting-IP", "192.0.2.7")
		return r
	}
	expect(t, h.do(bad()), http.StatusUnauthorized)
	expect(t, h.do(bad()), http.StatusUnauthorized)
	good := h.mark("revive", id)
	good.header.Set("CF-Connecting-IP", "192.0.2.7")
	expect(t, h.do(good), http.StatusTooManyRequests)
	good = h.mark("revive", id)
	good.header.Set("CF-Connecting-IP", "192.0.2.8")
	expect(t, h.do(good), http.StatusNoContent)
}

func TestLogsHoldNoSecrets(t *testing.T) {
	h := newHarness(t)
	id := randomHex(t, 16)
	mt := h.manifestTime(0)
	body := ageBody(t, 300)
	r := h.put(id, body, randomHex(t, 32), mt)
	expect(t, h.do(r), http.StatusCreated)
	expect(t, h.do(r), http.StatusUnauthorized)
	tok := h.goodToken()
	ci := h.ciPut(id, ageBody(t, 300), randomHex(t, 32), mt, tok)
	expect(t, h.do(ci), http.StatusCreated)
	expect(t, h.do(ci), http.StatusUnauthorized)
	claims := h.issuer.claims(t, h.clock.now())
	claims["ref"] = "refs/heads/dev"
	badTok := h.issuer.token(t, claims)
	expect(t, h.do(h.ciPut(id, ageBody(t, 300), randomHex(t, 32), mt, badTok)), http.StatusUnauthorized)

	logs := h.logs.String()
	for name, secret := range map[string]string{
		"token":             tok,
		"token's payload":   strings.Split(tok, ".")[1],
		"token's signature": strings.Split(tok, ".")[2],
		"refused token":     strings.Split(badTok, ".")[2],
		"signature":         r.header.Get("X-Fleet-Signature")[20:80],
		"body":              string(body[30:60]),
	} {
		if strings.Contains(logs, secret) {
			t.Errorf("the log holds the %s", name)
		}
	}
	for _, want := range []string{"principal=maint@example.org", "key=SHA256:", "repository_id=1001", "jti=", "run_id=77", "run_attempt=1", "job_workflow_ref=" + testWorkflow, "content_id=", "seq=2", "bytes=300", "status=401"} {
		if !strings.Contains(logs, want) {
			t.Errorf("the log lacks %q:\n%s", want, logs)
		}
	}
}

func TestConcurrentUploadsGetTheirOwnNumbers(t *testing.T) {
	h := newHarness(t)
	id := randomHex(t, 16)
	mt := h.manifestTime(0)
	expect(t, h.do(h.put(id, ageBody(t, 100), randomHex(t, 32), mt)), http.StatusCreated)
	const n = 8
	reqs := make([]req, n)
	for i := range reqs {
		reqs[i] = h.put(id, ageBody(t, 100), randomHex(t, 32), mt)
	}
	seqs := make([]int, n)
	var wg sync.WaitGroup
	for i := range reqs {
		wg.Go(func() {
			rec := h.do(reqs[i])
			if rec.Code == http.StatusCreated {
				json.Unmarshal(rec.Body.Bytes(), &struct{ Seq *int }{&seqs[i]})
			}
		})
	}
	wg.Wait()
	sort.Ints(seqs)
	for i, s := range seqs {
		if s != i+2 {
			t.Fatalf("sequence numbers %v", seqs)
		}
	}
}

func TestFileModes(t *testing.T) {
	h := newHarness(t)
	id := randomHex(t, 16)
	expect(t, h.do(h.put(id, ageBody(t, 100), randomHex(t, 32), h.manifestTime(0))), http.StatusCreated)
	expect(t, h.do(h.mark("retire", id)), http.StatusNoContent)
	dir := filepath.Join(h.cfg.DataDir, id)
	filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		info, _ := d.Info()
		want := fs.FileMode(0o640)
		if d.IsDir() {
			want = fs.ModeDir | 0o750
		}
		// The test's umask may take more away, never add.
		if info.Mode()&^want != 0 {
			t.Errorf("%s: %v", p, info.Mode())
		}
		return nil
	})
}

func TestPrune(t *testing.T) {
	h := newHarness(t)
	id := randomHex(t, 16)
	mt := h.manifestTime(0)
	var last []byte
	for range 5 {
		last = ageBody(t, 100)
		expect(t, h.do(h.put(id, last, randomHex(t, 32), mt)), http.StatusCreated)
	}
	dir := filepath.Join(h.cfg.DataDir, id)
	old := writeFile(t, filepath.Join(dir, ".tmp-old"), "x")
	os.Chtimes(old, time.Now().Add(-2*time.Hour), time.Now().Add(-2*time.Hour))
	writeFile(t, filepath.Join(dir, ".tmp-fresh"), "x")
	// Version 4 lost, its .meta left behind.
	four, _ := filepath.Glob(filepath.Join(dir, "00000004-*.age"))
	if len(four) != 1 || os.Remove(four[0]) != nil {
		t.Fatalf("version 4: %v", four)
	}

	if err := Prune(h.cfg.DataDir, 2, time.Now()); err != nil {
		t.Fatal(err)
	}
	var ages, metas []string
	for _, n := range listDir(t, dir) {
		switch {
		case strings.HasSuffix(n, ".age"):
			ages = append(ages, n[:8])
		case strings.HasSuffix(n, ".meta"):
			metas = append(metas, n[:8])
		case n == ".tmp-old":
			t.Error("a stale temporary file is left")
		}
	}
	// 4 was removed by hand; 5 and 3 are the two newest.
	if strings.Join(ages, " ") != "00000003 00000005" || strings.Join(metas, " ") != "00000003 00000005" {
		t.Fatalf("after prune: versions %v, metas %v", ages, metas)
	}
	if _, err := os.Lstat(filepath.Join(dir, ".tmp-fresh")); err != nil {
		t.Error("a fresh temporary file was removed")
	}
	rec := h.get(id, nil)
	expect(t, rec, http.StatusOK)
	if rec.Body.String() != string(last) {
		t.Fatal("prune changed the newest version")
	}
	// Numbers go on from the highest ever given.
	rec = h.do(h.put(id, ageBody(t, 100), randomHex(t, 32), mt))
	expect(t, rec, http.StatusCreated)
	if seqOf(t, rec) != 6 {
		t.Fatalf("seq %s", rec.Body.String())
	}
}
