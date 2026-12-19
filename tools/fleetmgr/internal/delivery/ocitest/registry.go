// Package ocitest is a stand-in for an OCI registry, for tests only: the
// subset of the distribution API delivery's client speaks, over TLS, with a
// Bearer token service (or Basic), blob uploads, and manifests by tag. It
// checks each manifest pushed as a fleetmgr delivery, keeps every version
// with who pushed it, and logs every request, so tests can tell what went
// where. Knobs make it misbehave in the ways the client must refuse.
package ocitest

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path"
	"regexp"
	"strconv"
	"strings"
	"sync"
)

// Version is one manifest pushed under a tag, read.
type Version struct {
	Seq          int64
	ContentID    string
	ManifestTime string
	Layer        string // its digest
	Size         int64  // the layer's
	Identity     string // the user who pushed it
	Manifest     []byte
}

// Registry is the stand-in.
type Registry struct {
	Srv        *httptest.Server
	Repository string
	// Users are the credentials it takes, by username.
	Users map[string]string
	// Basic makes it ask for Basic instead of a Bearer token.
	Basic bool
	// Realm, when set, is the realm its challenge names instead of its own
	// /token.
	Realm string
	// Location, when set, gives the Location of an upload instead of its own.
	Location func(own string) string
	// RedirectManifests answers every manifest GET with a redirect.
	RedirectManifests bool
	// AnonymousPull lets a token without credentials pull (true by default).
	AnonymousPull bool
	// Open asks for nothing: anyone may pull and push, as a registry
	// without authentication.
	Open bool

	mu        sync.Mutex
	blobs     map[string][]byte
	manifests map[string][]byte // by tag, and by digest
	versions  map[string][]Version
	tokens    map[string]grant
	uploads   map[string]string // upload id -> identity
	log       []string
	faults    []*fault
}

type grant struct {
	identity string
	push     bool
}

// New starts a stand-in for the repository, closed when the test ends.
func New(t interface{ Cleanup(func()) }, repository string) *Registry {
	r := &Registry{Repository: repository, Users: map[string]string{}, AnonymousPull: true,
		blobs: map[string][]byte{}, manifests: map[string][]byte{}, versions: map[string][]Version{},
		tokens: map[string]grant{}, uploads: map[string]string{}}
	r.Srv = httptest.NewTLSServer(http.HandlerFunc(r.serve))
	t.Cleanup(r.Srv.Close)
	return r
}

// Host is the registry's host and port.
func (self *Registry) Host() string { return self.Srv.Listener.Addr().String() }

// Address is the oci:// address of its repository.
func (self *Registry) Address() string {
	return (&url.URL{Scheme: "oci", Host: self.Host()}).JoinPath(self.Repository).String()
}

// Log is every request it saw: "METHOD path [who]".
func (self *Registry) Log() []string {
	self.mu.Lock()
	defer self.mu.Unlock()
	return append([]string(nil), self.log...)
}

// Versions are the versions pushed under tag, oldest first.
func (self *Registry) Versions(tag string) []Version {
	self.mu.Lock()
	defer self.mu.Unlock()
	return append([]Version(nil), self.versions[tag]...)
}

// Blob is a blob it holds, or nil.
func (self *Registry) Blob(digest string) []byte {
	self.mu.Lock()
	defer self.mu.Unlock()
	return self.blobs[digest]
}

// Put stores a manifest under tag as if pushed, without checking it, and
// the blobs given: for tests that need the registry to hold something odd.
func (self *Registry) Put(tag string, manifest []byte, blobs ...[]byte) {
	self.mu.Lock()
	defer self.mu.Unlock()
	for _, b := range blobs {
		self.blobs[digestOf(b)] = b
	}
	self.manifests[tag] = manifest
	self.manifests[digestOf(manifest)] = manifest
	var doc manifestDoc
	if json.Unmarshal(manifest, &doc) == nil && len(doc.Layers) == 1 {
		seq, _ := strconv.ParseInt(doc.Annotations["dev.fleetmgr.seq"], 10, 64)
		self.versions[tag] = append(self.versions[tag], Version{Seq: seq, ContentID: doc.Annotations["dev.fleetmgr.content-id"],
			ManifestTime: doc.Annotations["dev.fleetmgr.manifest-time"], Layer: doc.Layers[0].Digest, Size: doc.Layers[0].Size,
			Identity: "put", Manifest: manifest})
	}
}

func digestOf(b []byte) string {
	sum := sha256.Sum256(b)
	return "sha256:" + hex.EncodeToString(sum[:])
}

type descriptor struct {
	MediaType string `json:"mediaType"`
	Digest    string `json:"digest"`
	Size      int64  `json:"size"`
}

type manifestDoc struct {
	SchemaVersion int               `json:"schemaVersion"`
	MediaType     string            `json:"mediaType"`
	ArtifactType  string            `json:"artifactType"`
	Config        descriptor        `json:"config"`
	Layers        []descriptor      `json:"layers"`
	Annotations   map[string]string `json:"annotations"`
}

var (
	manifestPath = regexp.MustCompile(`^/v2/(.+)/manifests/([A-Za-z0-9_][A-Za-z0-9._-]{0,127}|sha256:[0-9a-f]{64})$`)
	blobPath     = regexp.MustCompile(`^/v2/(.+)/blobs/(sha256:[0-9a-f]{64})$`)
	uploadsPath  = regexp.MustCompile(`^/v2/(.+)/blobs/uploads/$`)
	uploadPath   = regexp.MustCompile(`^/v2/(.+)/blobs/uploads/([0-9a-f]{32})$`)
	hex64        = regexp.MustCompile(`^[0-9a-f]{64}$`)
	timeRe       = regexp.MustCompile(`^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}Z$`)
)

func randomHex() string {
	b := make([]byte, 16)
	rand.Read(b)
	return hex.EncodeToString(b)
}

func fail(w http.ResponseWriter, status int, code string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	fmt.Fprintf(w, `{"errors":[{"code":%q,"message":%q}]}`, code, strings.ToLower(code))
}

// who is the request's identity, "" for none, and whether it may push.
func (self *Registry) who(req *http.Request) (string, bool, bool) {
	auth := req.Header.Get("Authorization")
	if self.Basic {
		u, p, ok := req.BasicAuth()
		if !ok {
			return "", false, false
		}
		if want, known := self.Users[u]; known && want == p {
			return u, true, true
		}
		return "", false, false
	}
	tok, ok := strings.CutPrefix(auth, "Bearer ")
	if !ok {
		return "", false, false
	}
	g, ok := self.tokens[tok]
	return g.identity, g.push, ok
}

func (self *Registry) challenge(w http.ResponseWriter, push bool) {
	if self.Basic {
		w.Header().Set("WWW-Authenticate", `Basic realm="registry"`)
	} else {
		realm := self.Realm
		if realm == "" {
			realm, _ = url.JoinPath(self.Srv.URL, "token")
		}
		scope := "repository:" + self.Repository + ":pull"
		if push {
			scope += ",push"
		}
		w.Header().Set("WWW-Authenticate", fmt.Sprintf(`Bearer realm=%q,service="registry.example.org",scope=%q`, realm, scope))
	}
	fail(w, http.StatusUnauthorized, "UNAUTHORIZED")
}

func (self *Registry) serve(w http.ResponseWriter, req *http.Request) {
	self.mu.Lock()
	defer self.mu.Unlock()
	line := req.Method + " " + req.URL.Path
	if req.Header.Get("Authorization") != "" {
		line += " [authorized]"
	}
	self.log = append(self.log, line)
	p := req.URL.Path
	if self.fault(w, p) {
		return
	}
	if p == "/token" {
		self.token(w, req)
		return
	}
	if strings.HasPrefix(p, "/elsewhere") {
		fail(w, http.StatusTeapot, "NOT_FOLLOWED")
		return
	}
	var repo string
	for _, re := range []*regexp.Regexp{manifestPath, blobPath, uploadsPath, uploadPath} {
		if m := re.FindStringSubmatch(p); m != nil {
			repo = m[1]
		}
	}
	if repo != self.Repository {
		fail(w, http.StatusNotFound, "NAME_UNKNOWN")
		return
	}
	writes := req.Method == http.MethodPut || req.Method == http.MethodPost
	identity, push, known := self.who(req)
	if self.Open {
		identity, push, known = "anonymous", true, true
	}
	// Bearer: every request carries a token, an anonymous one to pull.
	// Basic: a pull needs none, unless AnonymousPull is off.
	if !known && (!self.Basic || writes || !self.AnonymousPull) {
		self.challenge(w, writes)
		return
	}
	if writes && !push {
		self.challenge(w, true)
		return
	}
	switch m := manifestPath.FindStringSubmatch(p); {
	case m != nil && (req.Method == http.MethodGet || req.Method == http.MethodHead):
		if self.RedirectManifests {
			http.Redirect(w, req, path.Join("/elsewhere", p), http.StatusTemporaryRedirect)
			return
		}
		body, ok := self.manifests[m[2]]
		if !ok {
			fail(w, http.StatusNotFound, "MANIFEST_UNKNOWN")
			return
		}
		w.Header().Set("Content-Type", "application/vnd.oci.image.manifest.v1+json")
		w.Header().Set("Docker-Content-Digest", digestOf(body))
		w.Header().Set("Content-Length", strconv.Itoa(len(body)))
		if req.Method == http.MethodGet {
			w.Write(body)
		}
		return
	case m != nil && req.Method == http.MethodPut:
		body, _ := io.ReadAll(io.LimitReader(req.Body, 1<<20))
		v, err := self.check(body)
		if err != "" {
			fail(w, http.StatusBadRequest, err)
			return
		}
		vs := self.versions[m[2]]
		v.Identity = identity
		self.versions[m[2]] = append(vs, v)
		self.manifests[m[2]] = body
		self.manifests[digestOf(body)] = body
		w.Header().Set("Docker-Content-Digest", digestOf(body))
		w.WriteHeader(http.StatusCreated)
		return
	}
	if m := blobPath.FindStringSubmatch(p); m != nil && (req.Method == http.MethodGet || req.Method == http.MethodHead) {
		b, ok := self.blobs[m[2]]
		if !ok {
			fail(w, http.StatusNotFound, "BLOB_UNKNOWN")
			return
		}
		w.Header().Set("Content-Length", strconv.Itoa(len(b)))
		w.Header().Set("Docker-Content-Digest", m[2])
		if req.Method == http.MethodGet {
			w.Write(b)
		}
		return
	}
	if uploadsPath.MatchString(p) && req.Method == http.MethodPost {
		id := randomHex()
		self.uploads[id] = identity
		own := (&url.URL{Path: path.Join("/v2", self.Repository, "blobs", "uploads", id),
			RawQuery: url.Values{"_state": {"opaque/state"}}.Encode()}).String()
		if self.Location != nil {
			own = self.Location(own)
		}
		w.Header().Set("Location", own)
		w.WriteHeader(http.StatusAccepted)
		return
	}
	if m := uploadPath.FindStringSubmatch(p); m != nil && req.Method == http.MethodPut {
		if _, ok := self.uploads[m[2]]; !ok || req.URL.Query().Get("_state") != "opaque/state" {
			fail(w, http.StatusNotFound, "BLOB_UPLOAD_UNKNOWN")
			return
		}
		delete(self.uploads, m[2])
		body, _ := io.ReadAll(io.LimitReader(req.Body, 64<<20))
		d := req.URL.Query().Get("digest")
		if d != digestOf(body) {
			fail(w, http.StatusBadRequest, "DIGEST_INVALID")
			return
		}
		self.blobs[d] = body
		w.Header().Set("Docker-Content-Digest", d)
		w.WriteHeader(http.StatusCreated)
		return
	}
	fail(w, http.StatusNotFound, "UNSUPPORTED")
}

// check reads a manifest pushed as a fleetmgr delivery, and says what is
// wrong with it, if anything: exactly the artifact that
// docs/delivery-internals.md describes.
func (self *Registry) check(body []byte) (Version, string) {
	var v Version
	var doc manifestDoc
	if err := json.Unmarshal(body, &doc); err != nil {
		return v, "MANIFEST_INVALID"
	}
	empty := descriptor{MediaType: "application/vnd.oci.empty.v1+json", Digest: digestOf([]byte("{}")), Size: 2}
	switch {
	case doc.SchemaVersion != 2 || doc.MediaType != "application/vnd.oci.image.manifest.v1+json":
		return v, "MANIFEST_INVALID"
	case doc.ArtifactType != "application/vnd.fleetmgr.delivery.v1" || doc.Config != empty:
		return v, "MANIFEST_INVALID"
	case len(doc.Layers) != 1 || doc.Layers[0].MediaType != "application/vnd.fleetmgr.delivery.v1.age":
		return v, "MANIFEST_INVALID"
	case self.blobs[doc.Config.Digest] == nil || int64(len(self.blobs[doc.Layers[0].Digest])) != doc.Layers[0].Size || doc.Layers[0].Size == 0:
		return v, "MANIFEST_BLOB_UNKNOWN"
	case len(doc.Annotations) != 3:
		return v, "MANIFEST_INVALID"
	}
	a := doc.Annotations
	if !hex64.MatchString(a["dev.fleetmgr.content-id"]) || !timeRe.MatchString(a["dev.fleetmgr.manifest-time"]) {
		return v, "MANIFEST_INVALID"
	}
	seq, err := strconv.ParseInt(a["dev.fleetmgr.seq"], 10, 64)
	if err != nil || seq < 1 {
		return v, "MANIFEST_INVALID"
	}
	return Version{Seq: seq, ContentID: a["dev.fleetmgr.content-id"], ManifestTime: a["dev.fleetmgr.manifest-time"],
		Layer: doc.Layers[0].Digest, Size: doc.Layers[0].Size, Manifest: body}, ""
}

// token is the token service: a token for the scope asked, pull for anyone
// (unless AnonymousPull is off), push for the users it knows.
func (self *Registry) token(w http.ResponseWriter, req *http.Request) {
	scope := req.URL.Query().Get("scope")
	if req.URL.Query().Get("service") != "registry.example.org" ||
		scope != "repository:"+self.Repository+":pull" && scope != "repository:"+self.Repository+":pull,push" {
		fail(w, http.StatusBadRequest, "SCOPE")
		return
	}
	g := grant{}
	if u, p, ok := req.BasicAuth(); ok {
		if want, known := self.Users[u]; !known || want != p {
			fail(w, http.StatusUnauthorized, "DENIED")
			return
		}
		g = grant{identity: u, push: strings.HasSuffix(scope, ",push")}
	} else if !self.AnonymousPull {
		fail(w, http.StatusUnauthorized, "DENIED")
		return
	}
	tok := "tok-" + randomHex()
	self.tokens[tok] = g
	json.NewEncoder(w).Encode(map[string]string{"token": tok})
}

// fault is a planned misbehaviour: the next n requests whose path holds
// path get status (with Retry-After, when set), or the connection closed.
type fault struct {
	path       string
	status     int
	retryAfter string
	drop       bool
	n          int
}

// FailNext answers the next n requests whose path contains path with
// status, and with a Retry-After header when retryAfter is not empty.
func (self *Registry) FailNext(path string, status int, retryAfter string, n int) {
	self.mu.Lock()
	defer self.mu.Unlock()
	self.faults = append(self.faults, &fault{path: path, status: status, retryAfter: retryAfter, n: n})
}

// DropNext closes the connection of the next n requests whose path
// contains path, without an answer.
func (self *Registry) DropNext(path string, n int) {
	self.mu.Lock()
	defer self.mu.Unlock()
	self.faults = append(self.faults, &fault{path: path, drop: true, n: n})
}

// Count is how many requests it saw whose "METHOD path" line starts with
// prefix, e.g. "PUT /v2/".
func (self *Registry) Count(prefix string) int {
	self.mu.Lock()
	defer self.mu.Unlock()
	n := 0
	for _, l := range self.log {
		if strings.HasPrefix(l, prefix) {
			n++
		}
	}
	return n
}

// fault plays the first planned misbehaviour that fits the path, and says
// whether it did. The caller holds the lock.
func (self *Registry) fault(w http.ResponseWriter, path string) bool {
	for _, f := range self.faults {
		if f.n < 1 || !strings.Contains(path, f.path) {
			continue
		}
		f.n--
		if f.drop {
			if h, ok := w.(http.Hijacker); ok {
				if c, _, err := h.Hijack(); err == nil {
					c.Close()
				}
			}
			return true
		}
		if f.retryAfter != "" {
			w.Header().Set("Retry-After", f.retryAfter)
		}
		fail(w, f.status, "UNAVAILABLE")
		return true
	}
	return false
}
