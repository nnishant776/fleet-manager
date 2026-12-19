package flows

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/delivery"
	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/delivery/ocitest"
	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/engine"
)

// dispatchCall is the request that starts the inventory's workflow.
const dispatchCall = "POST /repos/example-org/inventory/actions/workflows/deliver.yml/dispatches"

// ociStub answers deliver's question of nix, the hosts' settings; it runs
// everything else for real.
type ociStub struct {
	settings string
}

func (self ociStub) Run(ctx context.Context, spec engine.Spec) (engine.Result, error) {
	switch spec.Name {
	case "nix":
		return engine.Result{Stdout: self.settings}, nil
	}
	return engine.Exec{}.Run(ctx, spec)
}

// ociRun is deliver against a registry stand-in: its address, the
// settings' maxBytes (0 for none given), and GitHub's API, which records what
// it was asked.
type ociRun struct {
	f        *dlFixture
	reg      *ocitest.Registry
	maxBytes int64
	settings string // the settings nix answers, when not the registry's host
	gh       *fakeGitHub
	// leaving: the host's definition no longer sets conf.fleet.delivery.url.
	leaving bool
	// wrap, when set, makes the runner of a run from the stub deliver would use.
	wrap func(ociStub) engine.Runner
}

func newOCIRun(t *testing.T) (*dlFixture, *ociRun) {
	t.Helper()
	needTools(t, "age", "age-keygen")
	f := newDLFixture(t)
	reg := ocitest.New(t, "example-org/fleet-delivery")
	reg.Users["maintainer"] = "registry-password-1"
	reg.Users["ci-bot"] = "ghs_job_token_2"
	withStore(t, reg.Srv)
	oldGitHub := githubRegistry
	githubRegistry = reg.Host()
	t.Cleanup(func() { githubRegistry = oldGitHub })
	deliveryNow = func() time.Time { return f.now }
	// Neither credential is set unless a test sets it.
	for _, k := range []string{"FLEETMGR_REGISTRY_USERNAME", "FLEETMGR_REGISTRY_PASSWORD", "GITHUB_ACTOR", "GITHUB_TOKEN"} {
		t.Setenv(k, "")
	}
	return f, &ociRun{f: f, reg: reg, gh: newFakeGitHub(t)}
}

func (self *ociRun) deliver(flags map[string]string) error {
	f := self.f
	f.t.Helper()
	f.out.Reset()
	s := map[string]any{"url": self.reg.Address(), "id": dlID, "windowDays": 14, "secretsUrl": nil}
	if self.maxBytes > 0 {
		s["maxBytes"] = self.maxBytes
	}
	settings, _ := json.Marshal(map[string]any{"desk1": s})
	if self.leaving {
		settings = []byte(`{"desk1":null}`)
	} else if self.settings != "" {
		settings = []byte(self.settings)
	}
	x := f.ctx()
	stub := ociStub{settings: string(settings)}
	x.Runner = stub
	if self.wrap != nil {
		x.Runner = self.wrap(stub)
	}
	x.LookPath = func(tool string) (string, error) {
		if tool == "nix" {
			return "/stub/" + tool, nil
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
	return engine.RunWith(x, HostDeliver, all)
}

// githubOrigin makes the inventory's origin a GitHub address, which git
// rewrites to the fixture's bare repository.
func (self *dlFixture) githubOrigin() {
	self.git(self.inv, "remote", "set-url", "origin", "https://github.com/example-org/inventory")
	self.git(self.inv, "config", "url."+self.invAddr+".insteadOf", "https://github.com/example-org/inventory")
}

func (self *ociRun) newest(t *testing.T) ocitest.Version {
	t.Helper()
	vs := self.reg.Versions(dlID)
	if len(vs) == 0 {
		t.Fatalf("the registry has no version\n%s\n%v", self.f.out, self.reg.Log())
	}
	return vs[len(vs)-1]
}

// The maintainer with registry credentials pushes the bundle as a version
// of desk1's tag: the artifact, its annotations, the age file of the padded
// bundle with exactly desk1's refs. A run with nothing new reads the tag
// once and pushes nothing. No credential is shown.
func TestDeliverPushesToARegistryWithCredentials(t *testing.T) {
	f, o := newOCIRun(t)
	t.Setenv("FLEETMGR_REGISTRY_USERNAME", "maintainer")
	t.Setenv("FLEETMGR_REGISTRY_PASSWORD", "registry-password-1")
	if err := o.deliver(map[string]string{"host": "desk1", "yes": "true"}); err != nil {
		t.Fatalf("%v\n%s\n%v", err, f.out, o.reg.Log())
	}
	v := o.newest(t)
	body := o.reg.Blob(v.Layer)
	if v.Seq != 1 || v.Identity != "maintainer" || v.ManifestTime != delivery.FormatTime(f.now) ||
		!strings.Contains(f.out.String(), fmt.Sprintf("desk1: delivered 1 %d", len(body))) || int64(len(body)) != v.Size {
		t.Errorf("version %+v, %d bytes:\n%s", v, len(body), f.out)
	}
	tagObj := f.git(f.invOrigin, "rev-parse", "refs/tags/delivery/desk1")
	want := delivery.BundleRefs("desk1", f.tip(f.invOrigin, "host/desk1"), f.tip(f.secOrigin, "host/desk1"), tagObj,
		[]delivery.Floor{{User: "bob", Commit: f.tip(f.secOrigin, "user/bob")}, {User: "alice", Commit: f.tip(f.secOrigin, "user/alice")}})
	f.padded(body)
	if err := sameRefs(f.openFile(body), want); err != nil {
		t.Errorf("the bundle: %v", err)
	}
	if v.ContentID != delivery.ContentID(want, f.bundleRecipient) {
		t.Errorf("content id %s", v.ContentID)
	}
	_, tag := f.originTag()
	if tag.Manifest.Store != o.reg.Address() {
		t.Errorf("the manifest names %s", tag.Manifest.Store)
	}
	var doc map[string]any
	json.Unmarshal(v.Manifest, &doc)
	if doc["artifactType"] != "application/vnd.fleetmgr.delivery.v1" || len(doc["annotations"].(map[string]any)) != 3 {
		t.Errorf("manifest %s", v.Manifest)
	}
	n := len(o.reg.Log())
	f.now = f.now.Add(time.Hour)
	if err := o.deliver(map[string]string{"host": "desk1", "yes": "true"}); err != nil {
		t.Fatalf("%v\n%s", err, f.out)
	}
	if !strings.Contains(f.out.String(), "desk1: unchanged") || len(o.reg.Versions(dlID)) != 1 {
		t.Errorf("a run with nothing new pushed:\n%s", f.out)
	}
	for _, l := range o.reg.Log()[n:] {
		if !strings.HasPrefix(l, "GET /v2/example-org/fleet-delivery/manifests/") && !strings.HasPrefix(l, "GET /token") {
			t.Errorf("a run with nothing new sent %s", l)
		}
	}
	if strings.Contains(f.out.String(), "registry-password-1") || strings.Contains(f.out.String(), "tok-") {
		t.Errorf("a credential is shown:\n%s", f.out)
	}
}

// The maintainer without credentials signs and pushes the manifest, then
// starts the inventory's workflow; CI pushes with GITHUB_ACTOR and
// GITHUB_TOKEN, the first version too, then a user's push, and skips a host
// whose manifest is behind.
func TestTheWorkflowPushesForTheMaintainer(t *testing.T) {
	f, o := newOCIRun(t)
	f.githubOrigin()
	if err := o.deliver(map[string]string{"host": "desk1", "yes": "true"}); err != nil {
		t.Fatalf("%v\n%s\n%v", err, f.out, o.reg.Log())
	}
	if got := o.gh.Calls(); len(got) != 1 || got[0] != dispatchCall {
		t.Errorf("the forge was asked %v", got)
	}
	if !strings.Contains(flat(f.out.String()), "desk1: left to the inventory's workflow, started on example-org/inventory") {
		t.Errorf("does not say the workflow pushes:\n%s", f.out)
	}
	if len(o.reg.Versions(dlID)) != 0 {
		t.Error("pushed without credentials")
	}
	tag := f.git(f.invOrigin, "rev-parse", "refs/tags/delivery/desk1")

	// The workflow: CI with the job's token.
	t.Setenv("GITHUB_ACTOR", "ci-bot")
	t.Setenv("GITHUB_TOKEN", "ghs_job_token_2")
	if err := o.deliver(map[string]string{"all": "true", "ci": "true"}); err != nil {
		t.Fatalf("%v\n%s\n%v", err, f.out, o.reg.Log())
	}
	if v := o.newest(t); v.Seq != 1 || v.Identity != "ci-bot" {
		t.Errorf("CI's first version %+v\n%s", v, f.out)
	}
	alice := f.commitOn(f.sec, "user/alice", "alice's change")
	if err := o.deliver(map[string]string{"all": "true", "ci": "true"}); err != nil {
		t.Fatalf("%v\n%s", err, f.out)
	}
	v := o.newest(t)
	if v.Seq != 2 || v.Identity != "ci-bot" || f.openFile(o.reg.Blob(v.Layer))["refs/users/alice"] != alice {
		t.Errorf("CI did not deliver alice's push: %+v\n%s", v, f.out)
	}
	if f.git(f.invOrigin, "rev-parse", "refs/tags/delivery/desk1") != tag {
		t.Error("CI changed the manifest")
	}
	if err := o.deliver(map[string]string{"all": "true", "ci": "true"}); err != nil || !strings.Contains(f.out.String(), "desk1: unchanged") {
		t.Errorf("CI with nothing new: %v\n%s", err, f.out)
	}
	f.commitOn(f.sec, "host/desk1", "a secret")
	err := o.deliver(map[string]string{"all": "true", "ci": "true"})
	var exit *ExitError
	if !errors.As(err, &exit) || exit.Code != 2 || len(o.reg.Versions(dlID)) != 2 {
		t.Errorf("CI with the manifest behind: %v\n%s", err, f.out)
	}
	if strings.Contains(f.out.String(), "ghs_job_token_2") || len(o.gh.Calls()) != 1 {
		t.Errorf("CI showed its token, or asked the forge:\n%s\n%v", f.out, o.gh.Calls())
	}
}

// GITHUB_TOKEN goes to GitHub's registry and no other: CI pushing elsewhere
// needs FLEETMGR_REGISTRY_*, and sends nothing without.
func TestGitHubsTokenGoesToGitHubsRegistryOnly(t *testing.T) {
	f, o := newOCIRun(t)
	t.Setenv("FLEETMGR_REGISTRY_USERNAME", "maintainer")
	t.Setenv("FLEETMGR_REGISTRY_PASSWORD", "registry-password-1")
	if err := o.deliver(map[string]string{"host": "desk1", "yes": "true"}); err != nil {
		t.Fatalf("%v\n%s", err, f.out)
	}
	f.commitOn(f.sec, "user/alice", "alice's change")
	githubRegistry = "ghcr.io"
	t.Setenv("FLEETMGR_REGISTRY_USERNAME", "")
	t.Setenv("FLEETMGR_REGISTRY_PASSWORD", "")
	t.Setenv("GITHUB_ACTOR", "ci-bot")
	t.Setenv("GITHUB_TOKEN", "ghs_job_token_2")
	n := len(o.reg.Log())
	err := o.deliver(map[string]string{"all": "true", "ci": "true"})
	if err == nil || !strings.Contains(flat(f.out.String()), "no credentials to push to "+o.reg.Host()) {
		t.Errorf("CI pushed to another registry with GitHub's token: %v\n%s", err, f.out)
	}
	for _, l := range o.reg.Log()[n:] {
		if strings.HasPrefix(l, "GET /token [authorized]") || strings.HasPrefix(l, "PUT ") {
			t.Errorf("CI sent %s", l)
		}
	}
	if len(o.reg.Versions(dlID)) != 1 {
		t.Error("CI pushed")
	}
	// One of the two is a mistake, said as such.
	t.Setenv("FLEETMGR_REGISTRY_USERNAME", "maintainer")
	if err := o.deliver(map[string]string{"all": "true", "ci": "true"}); err == nil || !strings.Contains(flat(f.out.String()), "set both, or neither") {
		t.Errorf("half the credentials: %v\n%s", err, f.out)
	}
}

// A registry that asks for no credentials takes the maintainer's push
// without any: deliver pushes itself and starts no workflow.
func TestDeliverPushesToAnOpenRegistryWithoutCredentials(t *testing.T) {
	f, o := newOCIRun(t)
	f.githubOrigin()
	o.reg.Open = true
	o.reg.Location = func(own string) string { return o.reg.Srv.URL + own }
	if err := o.deliver(map[string]string{"host": "desk1", "yes": "true"}); err != nil {
		t.Fatalf("%v\n%s\n%v", err, f.out, o.reg.Log())
	}
	f.now = f.now.Add(time.Hour)
	f.commitOn(f.sec, "user/alice", "alice's change")
	if err := o.deliver(map[string]string{"host": "desk1", "yes": "true"}); err != nil {
		t.Fatalf("%v\n%s", err, f.out)
	}
	v := o.newest(t)
	if v.Seq != 2 || v.Identity != "anonymous" || len(o.gh.Calls()) != 0 ||
		!strings.Contains(f.out.String(), fmt.Sprintf("desk1: delivered 2 %d", v.Size)) {
		t.Errorf("version %+v, forge %v:\n%s", v, o.gh.Calls(), f.out)
	}
	var doc struct {
		Annotations map[string]string `json:"annotations"`
	}
	json.Unmarshal(v.Manifest, &doc)
	if len(doc.Annotations) != 3 || doc.Annotations["dev.fleetmgr.seq"] != "2" || doc.Annotations["dev.fleetmgr.content-id"] != v.ContentID ||
		doc.Annotations["dev.fleetmgr.manifest-time"] != delivery.FormatTime(f.now) {
		t.Errorf("annotations %v", doc.Annotations)
	}
	for _, l := range o.reg.Log() {
		if strings.HasSuffix(l, "[authorized]") {
			t.Errorf("sent credentials: %s", l)
		}
	}
}

// Without a GitHub origin, or when the forge's API fails, the workflow is not
// started: the host is skipped (exit 2), with the page to start it on.
func TestTheWorkflowNotStartedSkipsTheHost(t *testing.T) {
	f, o := newOCIRun(t)
	err := o.deliver(map[string]string{"host": "desk1", "yes": "true"})
	var exit *ExitError
	if !errors.As(err, &exit) || exit.Code != 2 || len(o.gh.Calls()) != 0 ||
		!strings.Contains(flat(f.out.String()), "is not a repository on github.com, where the workflow runs") {
		t.Errorf("an origin not on GitHub: %v %v\n%s", err, o.gh.Calls(), f.out)
	}
	f.githubOrigin()
	o.gh.Fail = http.StatusNotFound
	f.commitOn(f.sec, "user/alice", "alice's change")
	err = o.deliver(map[string]string{"host": "desk1", "yes": "true"})
	if !errors.As(err, &exit) || exit.Code != 2 || len(o.gh.Calls()) != 1 ||
		!strings.Contains(flat(f.out.String()), "was not started: ") ||
		!strings.Contains(flat(f.out.String()), "start it on https://github.com/example-org/inventory/actions/workflows/deliver.yml") {
		t.Errorf("the dispatch failing: %v %v\n%s", err, o.gh.Calls(), f.out)
	}
}

// Without a token in FLEETMGR_FORGE_TOKEN the workflow is not started and the
// forge is not called: the host is skipped (exit 2), with the page to start
// it on.
func TestTheWorkflowWithoutATokenSkipsTheHost(t *testing.T) {
	f, o := newOCIRun(t)
	t.Setenv("FLEETMGR_FORGE_TOKEN", "")
	f.githubOrigin()
	err := o.deliver(map[string]string{"host": "desk1", "yes": "true"})
	var exit *ExitError
	if !errors.As(err, &exit) || exit.Code != 2 || len(o.gh.Calls()) != 0 ||
		!strings.Contains(flat(f.out.String()), "no token in FLEETMGR_FORGE_TOKEN") ||
		!strings.Contains(flat(f.out.String()), "or start it on https://github.com/example-org/inventory/actions/workflows/deliver.yml") {
		t.Errorf("no token: %v %v\n%s", err, o.gh.Calls(), f.out)
	}
}

// A registry's version under a newer manifest than this run's is left
// alone, and the host skipped, as the registry's 409.
func TestDeliverSkipsAHostBehindItsRegistry(t *testing.T) {
	f, o := newOCIRun(t)
	t.Setenv("FLEETMGR_REGISTRY_USERNAME", "maintainer")
	t.Setenv("FLEETMGR_REGISTRY_PASSWORD", "registry-password-1")
	if err := o.deliver(map[string]string{"host": "desk1", "yes": "true"}); err != nil {
		t.Fatalf("%v\n%s", err, f.out)
	}
	v := o.newest(t)
	layer := delivery.Descriptor{MediaType: delivery.OCILayerType, Digest: v.Layer, Size: v.Size}
	later, _ := delivery.OCIManifest(layer, strings.Repeat("e", 64), f.now.Add(48*time.Hour), 9)
	o.reg.Put(dlID, later)
	f.now = f.now.Add(time.Hour)
	f.commitOn(f.sec, "user/alice", "alice's change")
	err := o.deliver(map[string]string{"host": "desk1", "yes": "true"})
	var exit *ExitError
	if !errors.As(err, &exit) || exit.Code != 2 ||
		!strings.Contains(flat(f.out.String()), "desk1: skipped: its registry holds version 9, under a manifest signed at") {
		t.Errorf("behind: %v\n%s", err, f.out)
	}
	if n := len(o.reg.Versions(dlID)); n != 2 {
		t.Errorf("%d versions: pushed over a newer one", n)
	}
}

// The padding goes when it would pass maxBytes; past it even so, the host
// would refuse the file, and deliver does.
func TestDeliverDropsThePaddingOverMaxBytes(t *testing.T) {
	f, o := newOCIRun(t)
	t.Setenv("FLEETMGR_REGISTRY_USERNAME", "maintainer")
	t.Setenv("FLEETMGR_REGISTRY_PASSWORD", "registry-password-1")
	o.maxBytes = 60000
	if err := o.deliver(map[string]string{"host": "desk1", "yes": "true"}); err != nil {
		t.Fatalf("%v\n%s", err, f.out)
	}
	body := o.reg.Blob(o.newest(t).Layer)
	if len(body) > 60000 || !strings.Contains(flat(f.out.String()), "it goes without the padding") {
		t.Errorf("%d bytes:\n%s", len(body), f.out)
	}
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "b.age"), body, 0o600)
	plain, err := exec.Command("age", "-d", "-i", f.bundleKey, filepath.Join(dir, "b.age")).Output()
	if err != nil {
		t.Fatal(err)
	}
	if b, err := delivery.Unpad(plain); err != nil || len(plain) != len(delivery.PadLine(int64(len(b))))+len(b) {
		t.Errorf("the plaintext is not the line and the bundle alone: %d bytes, %v", len(plain), err)
	}
	o.maxBytes = 100
	f.commitOn(f.sec, "user/alice", "alice's change")
	err = o.deliver(map[string]string{"host": "desk1", "yes": "true"})
	if err == nil || !strings.Contains(flat(f.out.String()), "even without padding, more than conf.fleet.delivery.maxBytes, 100") ||
		len(o.reg.Versions(dlID)) != 1 {
		t.Errorf("over maxBytes: %v\n%s", err, f.out)
	}
}

// What the client refuses, through deliver: the host fails, and nothing is
// pushed.
func TestDeliverRefusesARegistryThatMisbehaves(t *testing.T) {
	for name, c := range map[string]struct {
		set  func(*ocitest.Registry)
		want string
	}{
		"a realm on another host": {func(r *ocitest.Registry) {
			r.Realm = strings.Replace(r.Srv.URL, "127.0.0.1", "localhost", 1) + "/token"
		}, "is not https:// on 127.0.0.1: refused"},
		"an http:// realm": {func(r *ocitest.Registry) {
			r.Realm = strings.Replace(r.Srv.URL, "https://", "http://", 1) + "/token"
		}, "uses http"},
		"an upload Location on another host": {func(r *ocitest.Registry) {
			r.Location = func(own string) string { return "https://localhost:" + strings.Split(r.Host(), ":")[1] + own }
		}, "on a different host than the registry"},
		"a redirect on an API call": {func(r *ocitest.Registry) { r.RedirectManifests = true }, "refused: the registry API needs none"},
	} {
		t.Run(name, func(t *testing.T) {
			f, o := newOCIRun(t)
			t.Setenv("FLEETMGR_REGISTRY_USERNAME", "maintainer")
			t.Setenv("FLEETMGR_REGISTRY_PASSWORD", "registry-password-1")
			c.set(o.reg)
			err := o.deliver(map[string]string{"host": "desk1", "yes": "true"})
			if err == nil || !strings.Contains(flat(f.out.String()), c.want) || len(o.reg.Versions(dlID)) != 0 {
				t.Errorf("%v\n%s\n%v", err, f.out, o.reg.Log())
			}
			for _, l := range o.reg.Log() {
				if strings.Contains(l, "/elsewhere") || strings.HasPrefix(l, "PUT /v2/example-org/fleet-delivery/blobs/uploads/") ||
					o.reg.Realm != "" && strings.HasPrefix(l, "GET /token") {
					t.Errorf("sent %s", l)
				}
			}
		})
	}
}

// host check reads the registry's tag anonymously: the version, its size,
// the manifest time and digest, beside what the host accepted, with the
// warning over 8 MiB.
func TestHostCheckReadsTheRegistry(t *testing.T) {
	f, o := newOCIRun(t)
	t.Setenv("FLEETMGR_REGISTRY_USERNAME", "maintainer")
	t.Setenv("FLEETMGR_REGISTRY_PASSWORD", "registry-password-1")
	if err := o.deliver(map[string]string{"host": "desk1", "yes": "true"}); err != nil {
		t.Fatalf("%v\n%s", err, f.out)
	}
	t.Setenv("FLEETMGR_REGISTRY_PASSWORD", "")
	v := o.newest(t)
	n := len(o.reg.Log())
	check := func(last string) string {
		f.out.Reset()
		x := f.ctx()
		x.Runner = sshStub{last}
		x.Values["flake"], x.Values["host"], x.Values["user"], x.Values["address"] = f.inv, "desk1", "support", "desk1"
		if hostDeliveryStep.Hide(x) {
			t.Fatal("the step is left out for a host with a manifest")
		}
		if err := checkHostDelivery(x); err != nil {
			t.Fatalf("%v\n%s", err, f.out)
		}
		return flat(f.out.String())
	}
	out := check("etag=\"" + strings.TrimPrefix(v.Layer, "sha256:") + "\"\nseq=1\nnot_after=2026-12-16T12:00:00Z\n")
	for _, want := range []string{"GET " + strings.Replace(o.reg.Address(), "oci://", "https://", 1)[:len("https://")+len(o.reg.Host())] + "/v2/example-org/fleet-delivery/manifests/" + dlID,
		fmt.Sprintf("the registry's newest version is 1, %d bytes, under a manifest signed at %s; its digest is sha256:", v.Size, delivery.FormatTime(f.now)),
		"desk1 accepted the newest version"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	for _, l := range o.reg.Log()[n:] {
		if strings.HasPrefix(l, "GET /token [authorized]") {
			t.Errorf("host check sent credentials: %v", o.reg.Log())
			break
		}
	}
	big := delivery.Descriptor{MediaType: delivery.OCILayerType, Digest: "sha256:" + hex.EncodeToString(make([]byte, 32)), Size: 9 << 20}
	m, _ := delivery.OCIManifest(big, strings.Repeat("e", 64), f.now.Add(time.Hour), 2)
	o.reg.Put(dlID, m)
	out = check("etag=\"" + strings.TrimPrefix(v.Layer, "sha256:") + "\"\nseq=1\nnot_after=2026-12-16T12:00:00Z\n")
	for _, want := range []string{"the registry's newest version is 2, 9437184 bytes", "over 8 MiB",
		"desk1 last accepted version 1, good until 2026-12-16T12:00:00Z; the registry's newest is 2"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
}

// Retiring a host on a registry deletes nothing there, and says so.
func TestRetireOnARegistry(t *testing.T) {
	f, o := newOCIRun(t)
	t.Setenv("FLEETMGR_REGISTRY_USERNAME", "maintainer")
	t.Setenv("FLEETMGR_REGISTRY_PASSWORD", "registry-password-1")
	if err := o.deliver(map[string]string{"host": "desk1", "yes": "true"}); err != nil {
		t.Fatalf("%v\n%s", err, f.out)
	}
	n := len(o.reg.Log())
	f.out.Reset()
	x := f.ctx()
	x.Values["host"], x.Values["retire_inventory"], x.Values["retire_registry"], x.Values["retire_id"] = "desk1", f.inv, o.reg.Address(), dlID
	if err := forgetRegistryTag(x); err != nil {
		t.Fatalf("%v\n%s", err, f.out)
	}
	if got := o.reg.Log()[n:]; len(got) != 0 || !strings.Contains(flat(f.out.String()), "fleetmgr registry prune deletes the version when it is older than twice the longest manifest window") {
		t.Errorf("retire sent %v:\n%s", got, f.out)
	}
	if _, err := exec.Command("git", "-C", f.inv, "rev-parse", "-q", "--verify", "refs/fleet/delivery/desk1").Output(); err == nil {
		t.Error("the manifest's copy is kept")
	}
}
