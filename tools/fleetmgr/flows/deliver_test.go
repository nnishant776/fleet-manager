package flows

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/delivery"
	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/engine"
)

// standIn is a store that answers as the Interfaces section says, and checks
// what a real one checks of each request: a maintainer's signature, verified
// with ssh-keygen against a signers file in the namespace fleet-store, over
// the string it rebuilds itself from the request and its own hostname; or a
// token it issued for its audience, taken once. It also stands in for
// GitHub's token endpoint.
type standIn struct {
	t        *testing.T
	srv      *httptest.Server
	signers  string
	mu       sync.Mutex
	versions map[string][]standInVersion
	issued   map[string]bool
	strings  []string // the signed strings it verified
	log      []string
	retired  map[string]bool // ids retired, and not revived since
}

type standInVersion struct {
	body             []byte
	contentID, mtime string
	identity         string
}

var hex32 = regexp.MustCompile(`^/v1/(bundles|upload)/([0-9a-f]{32})$`)

// marked is a retire or a revive.
var marked = regexp.MustCompile(`^/v1/(retire|revive)/([0-9a-f]{32})$`)

func newStandIn(t *testing.T, allowedSigners string) *standIn {
	t.Helper()
	s := &standIn{t: t, versions: map[string][]standInVersion{}, issued: map[string]bool{}}
	data, err := os.ReadFile(allowedSigners)
	if err != nil {
		t.Fatal(err)
	}
	s.signers = filepath.Join(t.TempDir(), "store_signers")
	// As the store's module derives it: the same keys, in its own namespace.
	if err := os.WriteFile(s.signers, []byte(strings.ReplaceAll(string(data), `namespaces="git"`, `namespaces="fleet-store"`)), 0o644); err != nil {
		t.Fatal(err)
	}
	s.srv = httptest.NewTLSServer(http.HandlerFunc(s.serve))
	t.Cleanup(s.srv.Close)
	return s
}

func (s *standIn) refuse(w http.ResponseWriter, status int, reason string) {
	s.log = append(s.log, fmt.Sprintf("-> %d %s", status, reason))
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(map[string]string{"error": reason})
}

// identity checks who sent the request, before the body is read.
func (s *standIn) identity(r *http.Request, bodySHA, contentID, mtime string) (string, error) {
	if tok, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer "); ok {
		if !s.issued[tok] {
			return "", errors.New("token not issued, or used")
		}
		delete(s.issued, tok)
		return "ci", nil
	}
	req := delivery.Request{Method: r.Method, Hostname: "127.0.0.1", Path: r.URL.Path, BodySHA256: bodySHA,
		ContentID: contentID, ManifestTime: mtime, Time: r.Header.Get("X-Fleet-Time"), Nonce: r.Header.Get("X-Fleet-Nonce")}
	text, err := req.SignedString()
	if err != nil {
		return "", err
	}
	line := r.Header.Get("X-Fleet-Signature")
	var armour strings.Builder
	armour.WriteString("-----BEGIN SSH SIGNATURE-----\n")
	for len(line) > 70 {
		armour.WriteString(line[:70] + "\n")
		line = line[70:]
	}
	armour.WriteString(line + "\n-----END SSH SIGNATURE-----\n")
	sig := filepath.Join(s.t.TempDir(), "sig")
	if err := os.WriteFile(sig, []byte(armour.String()), 0o644); err != nil {
		return "", err
	}
	cmd := exec.Command("ssh-keygen", "-Y", "verify", "-n", "fleet-store", "-f", s.signers, "-I", r.Header.Get("X-Fleet-Principal"), "-s", sig)
	cmd.Stdin = strings.NewReader(text)
	if out, err := cmd.CombinedOutput(); err != nil {
		return "", fmt.Errorf("signature: %v: %s", err, out)
	}
	s.strings = append(s.strings, text)
	return "maintainer", nil
}

func (s *standIn) serve(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.log = append(s.log, r.Method+" "+r.URL.Path)
	m := hex32.FindStringSubmatch(r.URL.Path)
	switch {
	case r.Method == "GET" && r.URL.Path == "/token":
		if r.Header.Get("Authorization") != "bearer ask-github" || r.URL.Query().Get("audience") != "fleet-store:127.0.0.1" {
			s.refuse(w, 403, "not for this audience")
			return
		}
		tok := fmt.Sprintf("jwt-%d", len(s.log))
		s.issued[tok] = true
		json.NewEncoder(w).Encode(map[string]string{"value": tok})
	case r.Method == "POST" && r.URL.Path == "/v1/check":
		if _, err := s.identity(r, r.Header.Get("X-Fleet-Content-SHA256"), "-", "-"); err != nil {
			s.refuse(w, 401, err.Error())
			return
		}
		body, _ := io.ReadAll(r.Body)
		if sum := sha256.Sum256(body); hex.EncodeToString(sum[:]) != r.Header.Get("X-Fleet-Content-SHA256") {
			s.refuse(w, 422, "hash")
			return
		}
		var doc struct {
			Items []delivery.Item `json:"items"`
		}
		if err := json.Unmarshal(body, &doc); err != nil {
			s.refuse(w, 400, "malformed")
			return
		}
		out := map[string][]string{"changed": {}, "unknown": {}}
		for _, it := range doc.Items {
			vs := s.versions[it.ID]
			switch {
			case len(vs) == 0:
				out["unknown"] = append(out["unknown"], it.ID)
			case vs[len(vs)-1].contentID != it.ContentID:
				out["changed"] = append(out["changed"], it.ID)
			}
		}
		json.NewEncoder(w).Encode(out)
	case r.Method == "PUT" && m != nil && m[1] == "upload":
		h := r.Header
		who, err := s.identity(r, h.Get("X-Fleet-Content-SHA256"), h.Get("X-Fleet-Content-ID"), h.Get("X-Fleet-Manifest-Time"))
		if err != nil {
			s.refuse(w, 401, err.Error())
			return
		}
		vs := s.versions[m[2]]
		if who == "ci" && len(vs) == 0 {
			s.refuse(w, 403, "CI cannot create an id")
			return
		}
		body, _ := io.ReadAll(r.Body)
		if sum := sha256.Sum256(body); hex.EncodeToString(sum[:]) != h.Get("X-Fleet-Content-SHA256") || !strings.HasPrefix(string(body), "age-encryption.org/v1\n") {
			s.refuse(w, 422, "not age, or the hash")
			return
		}
		if len(vs) > 0 && vs[len(vs)-1].contentID == h.Get("X-Fleet-Content-ID") {
			w.WriteHeader(204)
			return
		}
		if len(vs) > 0 && h.Get("X-Fleet-Manifest-Time") < vs[len(vs)-1].mtime {
			s.refuse(w, 409, "older manifest")
			return
		}
		s.versions[m[2]] = append(vs, standInVersion{body, h.Get("X-Fleet-Content-ID"), h.Get("X-Fleet-Manifest-Time"), who})
		w.WriteHeader(201)
		fmt.Fprintf(w, `{"seq":%d}`, len(vs)+1)
	case r.Method == "POST" && marked.MatchString(r.URL.Path):
		if _, err := s.identity(r, "-", "-", "-"); err != nil {
			s.refuse(w, 401, err.Error())
			return
		}
		mk := marked.FindStringSubmatch(r.URL.Path)
		if s.retired == nil {
			s.retired = map[string]bool{}
		}
		s.retired[mk[2]] = mk[1] == "retire"
		w.WriteHeader(204)
	case (r.Method == "GET" || r.Method == "HEAD") && m != nil && m[1] == "bundles":
		vs := s.versions[m[2]]
		if len(vs) == 0 || s.retired[m[2]] {
			s.refuse(w, 404, "not found")
			return
		}
		v := vs[len(vs)-1]
		sum := sha256.Sum256(v.body)
		w.Header().Set("ETag", `"`+hex.EncodeToString(sum[:])+`"`)
		w.Header().Set("X-Fleet-Seq", fmt.Sprint(len(vs)))
		w.Header().Set("Content-Length", fmt.Sprint(len(v.body)))
		if r.Method == "GET" {
			w.Write(v.body)
		}
	default:
		s.refuse(w, 404, "no such path")
	}
}

// nixStub answers deliver's one question of nix, the hosts' settings, and
// runs everything else for real.
type nixStub struct{ settings string }

func (n nixStub) Run(ctx context.Context, s engine.Spec) (engine.Result, error) {
	if s.Name == "nix" {
		return engine.Result{Stdout: n.settings}, nil
	}
	return engine.Exec{}.Run(ctx, s)
}

func needTools(t *testing.T, tools ...string) {
	t.Helper()
	for _, tool := range tools {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip("no " + tool)
		}
	}
}

// deliver runs fleetmgr deliver on the fixture, against the stand-in.
func (f *dlFixture) deliver(s *standIn, flags map[string]string) error {
	f.t.Helper()
	f.out.Reset()
	settings, _ := json.Marshal(map[string]any{"desk1": map[string]any{"url": s.srv.URL, "id": dlID, "windowDays": 14, "secretsUrl": nil}})
	x := f.ctx()
	x.Runner = nixStub{string(settings)}
	x.LookPath = func(tool string) (string, error) {
		if tool == "nix" {
			return "/stub/nix", nil
		}
		return exec.LookPath(tool)
	}
	all := map[string]string{"flake": f.inv, "repo": f.sec}
	for k, v := range flags {
		all[k] = v
	}
	if all["dry-run"] == "true" {
		x.Options.DryRun = true
		delete(all, "dry-run")
	}
	return engine.RunWith(x, Deliver, all)
}

func (s *standIn) newest(t *testing.T) standInVersion {
	t.Helper()
	vs := s.versions[dlID]
	if len(vs) == 0 {
		t.Fatal("the store has no version")
	}
	return vs[len(vs)-1]
}

// open decrypts a version with desk1's identity, takes the bundle out of its
// padding as hosts do, and lists the bundle's refs.
func (f *dlFixture) open(v standInVersion) map[string]string {
	f.t.Helper()
	return f.openFile(v.body)
}

func (f *dlFixture) openFile(body []byte) map[string]string {
	f.t.Helper()
	dir := f.t.TempDir()
	sealed, padded, plain := filepath.Join(dir, "b.age"), filepath.Join(dir, "b.padded"), filepath.Join(dir, "b.bundle")
	os.WriteFile(sealed, body, 0o600)
	if out, err := exec.Command("age", "-d", "-i", f.bundleKey, "-o", padded, sealed).CombinedOutput(); err != nil {
		f.t.Fatalf("desk1's bundle key cannot decrypt it: %v\n%s", err, out)
	}
	data, _ := os.ReadFile(padded)
	bundle, err := delivery.Unpad(data)
	if err != nil {
		f.t.Fatalf("the padding: %v", err)
	}
	os.WriteFile(plain, bundle, 0o600)
	f.git("", "init", "-q", "--bare", filepath.Join(dir, "r.git"))
	refs := map[string]string{}
	for _, line := range strings.Split(f.git(filepath.Join(dir, "r.git"), "bundle", "list-heads", plain), "\n") {
		obj, ref, _ := strings.Cut(line, " ")
		refs[ref] = obj
	}
	return refs
}

func withStore(t *testing.T, srv *httptest.Server) {
	old := deliveryHTTP
	deliveryHTTP = srv.Client
	t.Cleanup(func() { deliveryHTTP = old })
	oldNow := deliveryNow
	t.Cleanup(func() { deliveryNow = oldNow })
}

// The maintainer's deliver signs the manifest, builds the bundle with
// exactly desk1's refs, encrypts it to desk1 alone and uploads it, signed;
// a second run asks the store once and uploads nothing.
func TestDeliverSignsBuildsEncryptsAndUploads(t *testing.T) {
	needTools(t, "age", "age-keygen")
	f := newDLFixture(t)
	s := newStandIn(t, filepath.Join(f.inv, "fleet", "allowed_signers"))
	withStore(t, s.srv)
	deliveryNow = func() time.Time { return f.now }
	if err := f.deliver(s, map[string]string{"host": "desk1", "yes": "true"}); err != nil {
		t.Fatalf("%v\n%s\n%v", err, f.out, s.log)
	}
	v := s.newest(t)
	if v.identity != "maintainer" || !strings.Contains(f.out.String(), fmt.Sprintf("desk1: delivered 1 %d", len(v.body))) {
		t.Errorf("not delivered as the maintainer, or not reported:\n%s", f.out)
	}
	f.padded(v.body)
	refs := f.open(v)
	tagObj := f.git(f.invOrigin, "rev-parse", "refs/tags/delivery/desk1")
	want := delivery.BundleRefs("desk1", f.tip(f.invOrigin, "host/desk1"), f.tip(f.secOrigin, "host/desk1"), tagObj,
		[]delivery.Floor{{User: "bob", Commit: f.tip(f.secOrigin, "user/bob")}, {User: "alice", Commit: f.tip(f.secOrigin, "user/alice")}})
	if err := sameRefs(refs, want); err != nil {
		t.Errorf("the bundle: %v", err)
	}
	if v.contentID != delivery.ContentID(want, f.bundleRecipient) {
		t.Errorf("content id %s", v.contentID)
	}
	if v.mtime != delivery.FormatTime(f.now) {
		t.Errorf("manifest time %s", v.mtime)
	}
	// Encrypted to desk1's bundle key alone: another identity cannot open it.
	other := filepath.Join(f.root, "other.age")
	exec.Command("age-keygen", "-o", other).Run()
	sealed := filepath.Join(f.root, "v.age")
	os.WriteFile(sealed, v.body, 0o600)
	if err := exec.Command("age", "-d", "-i", other, "-o", os.DevNull, sealed).Run(); err == nil {
		t.Error("another identity decrypts it")
	}
	// The host's age key is not the bundle key: it cannot open the bundle.
	if err := exec.Command("age", "-d", "-i", f.hostKey, "-o", os.DevNull, sealed).Run(); err == nil {
		t.Error("desk1's age key decrypts it")
	}
	for _, text := range s.strings {
		if !strings.HasPrefix(text, "fleet-store-v1\n") || !strings.Contains(text, "\n127.0.0.1\n") {
			t.Errorf("signed %q", text)
		}
	}
	n := len(s.log)
	f.now = f.now.Add(time.Hour)
	if err := f.deliver(s, map[string]string{"host": "desk1", "yes": "true"}); err != nil {
		t.Fatalf("%v\n%s", err, f.out)
	}
	if !strings.Contains(f.out.String(), "desk1: unchanged") || len(s.versions[dlID]) != 1 {
		t.Errorf("a run with nothing changed uploaded:\n%s", f.out)
	}
	if got := s.log[n:]; len(got) != 1 || got[0] != "POST /v1/check" {
		t.Errorf("a run with nothing changed asked %v", got)
	}
}

// CI delivers a user's push with a token, without signing, and skips (exit
// 2) a host whose manifest is behind the secrets.
func TestCIDeliversAUsersPushAndSkipsAManifestBehind(t *testing.T) {
	needTools(t, "age", "age-keygen")
	f := newDLFixture(t)
	s := newStandIn(t, filepath.Join(f.inv, "fleet", "allowed_signers"))
	withStore(t, s.srv)
	deliveryNow = func() time.Time { return f.now }
	if err := f.deliver(s, map[string]string{"all": "true", "yes": "true"}); err != nil {
		t.Fatalf("%v\n%s", err, f.out)
	}
	tag := f.git(f.invOrigin, "rev-parse", "refs/tags/delivery/desk1")
	alice := f.commitOn(f.sec, "user/alice", "alice's change")
	t.Setenv("ACTIONS_ID_TOKEN_REQUEST_URL", s.srv.URL+"/token?api-version=2.0")
	t.Setenv("ACTIONS_ID_TOKEN_REQUEST_TOKEN", "ask-github")
	if err := f.deliver(s, map[string]string{"all": "true", "ci": "true"}); err != nil {
		t.Fatalf("%v\n%s\n%v", err, f.out, s.log)
	}
	v := s.newest(t)
	if v.identity != "ci" || len(s.versions[dlID]) != 2 || f.open(v)["refs/users/alice"] != alice {
		t.Errorf("CI did not deliver alice's push:\n%s", f.out)
	}
	if f.git(f.invOrigin, "rev-parse", "refs/tags/delivery/desk1") != tag {
		t.Error("CI changed the manifest")
	}
	f.commitOn(f.sec, "host/desk1", "a secret")
	err := f.deliver(s, map[string]string{"all": "true", "ci": "true"})
	var exit *ExitError
	if !errors.As(err, &exit) || exit.Code != 2 || !strings.Contains(f.out.String(), "desk1: skipped: its manifest names secrets") {
		t.Fatalf("CI with the manifest behind: %v\n%s", err, f.out)
	}
	if len(s.versions[dlID]) != 2 {
		t.Error("CI uploaded a bundle hosts would refuse")
	}
	// The maintainer's run catches up, and CI then has nothing to do.
	t.Setenv("ACTIONS_ID_TOKEN_REQUEST_URL", "")
	f.now = f.now.Add(time.Minute)
	if err := f.deliver(s, map[string]string{"host": "desk1", "yes": "true"}); err != nil {
		t.Fatalf("%v\n%s", err, f.out)
	}
	if len(s.versions[dlID]) != 3 || s.newest(t).identity != "maintainer" {
		t.Errorf("the maintainer did not deliver the secrets change:\n%s", f.out)
	}
}

// A host that has no store is skipped, and deliver exits 2; --ci with
// --renew, or neither hosts nor --all, are refused before anything runs.
func TestDeliverRefusesWhatItCannotDo(t *testing.T) {
	needTools(t, "age")
	f := newDLFixture(t)
	s := newStandIn(t, filepath.Join(f.inv, "fleet", "allowed_signers"))
	withStore(t, s.srv)
	err := f.deliver(s, map[string]string{"host": "laptop3", "yes": "true"})
	var exit *ExitError
	if !errors.As(err, &exit) || exit.Code != 2 || !strings.Contains(f.out.String(), "laptop3: skipped: it does not deliver through a store") {
		t.Errorf("a host without a store: %v\n%s", err, f.out)
	}
	for _, flags := range []map[string]string{{"all": "true", "ci": "true", "renew": "true"}, {}, {"all": "true", "host": "desk1"}} {
		if err := f.deliver(s, flags); err == nil || errors.As(err, &exit) && exit.Code == 2 {
			t.Errorf("%v: %v\n%s", flags, err, f.out)
		}
	}
	if len(s.log) != 0 {
		t.Errorf("the store was asked: %v", s.log)
	}
	_ = sort.Strings
}

// sshStub answers host check's one question of the host, its delivery
// record, and runs everything else for real.
type sshStub struct{ last string }

func (s sshStub) Run(ctx context.Context, spec engine.Spec) (engine.Result, error) {
	if spec.Name == "ssh" {
		return engine.Result{Stdout: s.last}, nil
	}
	return engine.Exec{}.Run(ctx, spec)
}

// host check shows a delivery host's manifest and the store's newest version
// beside what the host accepted, and warns when that version is over 8 MiB.
func TestHostCheckShowsTheStoresNewestVersionAndWarnsOver8MiB(t *testing.T) {
	needTools(t, "age", "age-keygen")
	f := newDLFixture(t)
	s := newStandIn(t, filepath.Join(f.inv, "fleet", "allowed_signers"))
	withStore(t, s.srv)
	deliveryNow = func() time.Time { return f.now }
	if err := f.deliver(s, map[string]string{"host": "desk1", "yes": "true"}); err != nil {
		t.Fatalf("%v\n%s", err, f.out)
	}
	first := s.newest(t)
	sum := sha256.Sum256(first.body)
	big := standInVersion{body: append([]byte("age-encryption.org/v1\n"), make([]byte, 9<<20)...), contentID: "x", mtime: first.mtime}
	s.versions[dlID] = append(s.versions[dlID], big)
	f.out.Reset()
	x := f.ctx()
	x.Runner = sshStub{"etag=\"" + hex.EncodeToString(sum[:]) + "\"\nseq=1\nnot_after=2026-12-16T12:00:00Z\nformat=1\n"}
	x.Values["flake"], x.Values["host"], x.Values["user"], x.Values["address"] = f.inv, "desk1", "support", "desk1"
	if hostDeliveryStep.Hide(x) {
		t.Fatal("the step is left out for a host with a manifest")
	}
	if err := checkHostDelivery(x); err != nil {
		t.Fatalf("%v\n%s", err, f.out)
	}
	out := flat(f.out.String())
	for _, want := range []string{"the store's newest version is 2", "over 8 MiB", "desk1 last accepted version 1, good until 2026-12-16T12:00:00Z; the store's newest is 2"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	x.Values["host"] = "laptop3"
	if !hostDeliveryStep.Hide(x) {
		t.Error("the step is shown for a host without a manifest")
	}
}

// A dry run looks, and changes nothing: no tag, no request to the store.
func TestADryRunOfDeliverChangesNothing(t *testing.T) {
	needTools(t, "age", "age-keygen")
	f := newDLFixture(t)
	s := newStandIn(t, filepath.Join(f.inv, "fleet", "allowed_signers"))
	withStore(t, s.srv)
	deliveryNow = func() time.Time { return f.now }
	if err := f.deliver(s, map[string]string{"host": "desk1", "dry-run": "true"}); err != nil {
		t.Fatalf("%v\n%s", err, f.out)
	}
	if _, err := exec.Command("git", "-C", f.invOrigin, "rev-parse", "-q", "--verify", "refs/tags/delivery/desk1").Output(); err == nil {
		t.Error("a dry run pushed a manifest")
	}
	if _, err := exec.Command("git", "-C", f.inv, "rev-parse", "-q", "--verify", "refs/tags/delivery/desk1").Output(); err == nil {
		t.Error("a dry run signed a manifest")
	}
	if len(s.log) != 0 {
		t.Errorf("a dry run asked the store: %v", s.log)
	}
	if !strings.Contains(f.out.String(), "desk1: dry run: its manifest would be signed and pushed") {
		t.Errorf("does not say what it would do:\n%s", f.out)
	}
}

// CI on a fresh machine keeps no copy of the keys: it checks the manifest
// against the file of the main it checked out, with paths given as typed.
func TestCIWithoutKeptKeysChecksAgainstTheCheckoutsFile(t *testing.T) {
	needTools(t, "age", "age-keygen")
	f := newDLFixture(t)
	s := newStandIn(t, filepath.Join(f.inv, "fleet", "allowed_signers"))
	withStore(t, s.srv)
	deliveryNow = func() time.Time { return f.now }
	if err := f.deliver(s, map[string]string{"host": "desk1", "yes": "true"}); err != nil {
		t.Fatalf("%v\n%s", err, f.out)
	}
	f.commitOn(f.sec, "user/alice", "alice's change")
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Setenv("ACTIONS_ID_TOKEN_REQUEST_URL", s.srv.URL+"/token?api-version=2.0")
	t.Setenv("ACTIONS_ID_TOKEN_REQUEST_TOKEN", "ask-github")
	t.Chdir(f.root)
	if err := f.deliver(s, map[string]string{"all": "true", "ci": "true", "flake": "inv", "repo": "sec"}); err != nil {
		t.Fatalf("%v\n%s", err, f.out)
	}
	if !strings.Contains(flat(f.out.String()), "manifests are checked against "+filepath.Join(f.root, "inv", "fleet", "allowed_signers")) ||
		s.newest(t).identity != "ci" {
		t.Errorf("CI on a fresh machine:\n%s", f.out)
	}
}

// padded checks a file's plaintext is padded as deliver pads it: the line,
// the bundle, then zeros to its Padmé size, at least 64 KiB.
func (f *dlFixture) padded(body []byte) {
	f.t.Helper()
	sealed := filepath.Join(f.t.TempDir(), "b.age")
	os.WriteFile(sealed, body, 0o600)
	plain, err := exec.Command("age", "-d", "-i", f.bundleKey, sealed).Output()
	if err != nil {
		f.t.Fatalf("desk1's bundle key cannot decrypt it: %v", err)
	}
	b, err := delivery.Unpad(plain)
	if err != nil || int64(len(plain)) != delivery.PaddedSize(int64(len(b))) || len(plain) < delivery.PadFloor {
		f.t.Errorf("the plaintext is %d bytes for a bundle of %d: %v", len(plain), len(b), err)
	}
}
