package flows

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/engine"
	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/fleetmgr"
	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/trust"
	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/ui"
)

// repoWorld is a signing key, and file:// origins that the key signs for,
// with real git; state and data folders of its own.
type repoWorld struct {
	t    *testing.T
	root string
	key  string
	pub  string // the key's allowed_signers line
	out  *bytes.Buffer
}

func newRepoWorld(t *testing.T) *repoWorld {
	t.Helper()
	for _, tool := range []string{"git", "ssh-keygen"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip("no " + tool)
		}
	}
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	w := &repoWorld{t: t, root: t.TempDir(), out: &bytes.Buffer{}}
	w.key = filepath.Join(w.root, "key")
	if out, err := exec.Command("ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-C", "t@test", "-f", w.key).CombinedOutput(); err != nil {
		t.Fatalf("ssh-keygen: %v\n%s", err, out)
	}
	data, _ := os.ReadFile(w.key + ".pub")
	f := strings.Fields(string(data))
	w.pub = "t@test namespaces=\"git\" " + f[0] + " " + f[1] + "\n"
	return w
}

func (self *repoWorld) git(dir string, args ...string) string {
	self.t.Helper()
	cfg := []string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@test", "-c", "gpg.format=ssh",
		"-c", "user.signingKey=" + self.key + ".pub", "-c", "commit.gpgsign=true"}
	out, err := exec.Command("git", append(cfg, args...)...).CombinedOutput()
	if err != nil {
		self.t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return strings.TrimSpace(string(out))
}

// origin makes a bare repository called name, with a work repository beside
// it; main holds a commit (with fleet/allowed_signers when withSigners) and
// host/nas another. It returns the address and the work folder.
func (self *repoWorld) origin(name string, withSigners bool) (address, work string) {
	self.t.Helper()
	bare := filepath.Join(self.root, name, name+".git")
	work = filepath.Join(self.root, name, "work")
	if out, err := exec.Command("git", "init", "-q", "--bare", "-b", "main", bare).CombinedOutput(); err != nil {
		self.t.Fatalf("%v\n%s", err, out)
	}
	if out, err := exec.Command("git", "init", "-q", "-b", "main", work).CombinedOutput(); err != nil {
		self.t.Fatalf("%v\n%s", err, out)
	}
	address = "file://" + bare
	self.git(work, "remote", "add", "origin", address)
	if withSigners {
		_ = os.MkdirAll(filepath.Join(work, "fleet"), 0o755)
		_ = os.WriteFile(filepath.Join(work, "fleet", "allowed_signers"), []byte(self.pub), 0o644)
		self.git(work, "add", "fleet/allowed_signers")
	}
	self.git(work, "commit", "-q", "--allow-empty", "-m", "main")
	self.git(work, "switch", "-q", "-c", "host/nas")
	self.git(work, "commit", "-q", "--allow-empty", "-m", "nas")
	self.git(work, "switch", "-q", "main")
	self.git(work, "push", "-q", "origin", "main", "host/nas")
	return address, work
}

func (self *repoWorld) ctx(opts engine.Options) *engine.Ctx {
	self.out.Reset()
	return &engine.Ctx{Context: context.Background(), UI: ui.NewWith(self.out, nil), Runner: engine.Exec{}, Options: opts,
		Values: map[string]string{}, Stdin: strings.NewReader(""), LookPath: exec.LookPath}
}

func (self *repoWorld) add(address string, extra map[string]string) error {
	flags := map[string]string{"url": address, "signing-key": self.key, "git-name": "Tester", "git-email": "tester@example.org"}
	for k, v := range extra {
		flags[k] = v
	}
	return engine.RunWith(self.ctx(engine.Options{Yes: true}), RepoAdd, flags)
}

func gitOut(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput()
	if err != nil {
		t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return strings.TrimSpace(string(out))
}

func TestRepoAddClonesTrustsAndNamesARepositoryWithItsOwnSigners(t *testing.T) {
	w := newRepoWorld(t)
	address, work := w.origin("inventory", true)
	if err := w.add(address, nil); err != nil {
		t.Fatalf("%v\n%s", err, w.out)
	}
	id, _ := trust.RepoID(address)
	clone, _ := fleetmgr.ClonePath(address)
	if names, _ := fleetmgr.ReadNames(); names["inventory"] != id {
		t.Errorf("names = %v", names)
	}
	main := gitOut(t, work, "rev-parse", "main")
	nas := gitOut(t, work, "rev-parse", "host/nas")
	for branch, want := range map[string]string{"main": main, "host/nas": nas} {
		if got, _ := trust.ReadTrusted(address, branch); got != want {
			t.Errorf("trusted %s = %q, want %q", branch, got, want)
		}
	}
	copyPath, _ := trust.SignersCopy(address)
	if got := gitOut(t, clone, "config", "gpg.ssh.allowedSignersFile"); got != copyPath {
		t.Errorf("gpg.ssh.allowedSignersFile = %q, want %q", got, copyPath)
	}
	if data, _ := os.ReadFile(copyPath); string(data) != w.pub {
		t.Errorf("the copy is %q", data)
	}
	for k, v := range map[string]string{"gpg.format": "ssh", "user.signingKey": w.key + ".pub", "commit.gpgSign": "true", "tag.gpgSign": "true"} {
		if got := gitOut(t, clone, "config", k); got != v {
			t.Errorf("%s = %q, want %q", k, got, v)
		}
	}
	if got := gitOut(t, clone, "rev-parse", "HEAD"); got != main {
		t.Errorf("the clone is at %s, want %s", got, main)
	}
	if err := exec.Command("git", "-C", clone, "symbolic-ref", "-q", "HEAD").Run(); err == nil {
		t.Error("the clone is on a branch")
	}
	if !strings.Contains(w.out.String(), "fleetmgr inventory publish --flake inventory") {
		t.Errorf("no hint:\n%s", w.out)
	}
	// Again: nothing to do, and no complaint.
	if err := w.add(address, nil); err != nil {
		t.Fatalf("again: %v\n%s", err, w.out)
	}
	if !strings.Contains(w.out.String(), "cloned already") {
		t.Errorf("again:\n%s", w.out)
	}
	// A clone left on a branch, as git clone leaves it when the checkout
	// after it failed, is checked out the next time.
	w.git(clone, "checkout", "-q", "main")
	if err := w.add(address, nil); err != nil {
		t.Fatalf("after a failed checkout: %v\n%s", err, w.out)
	}
	if !strings.Contains(w.out.String(), "but not checked out") {
		t.Errorf("after a failed checkout:\n%s", w.out)
	}
	if err := exec.Command("git", "-C", clone, "symbolic-ref", "-q", "HEAD").Run(); err == nil {
		t.Error("the clone is still on a branch")
	}
	// The name belongs to the one repository.
	other, _ := w.origin("other", true)
	err := w.add(other, map[string]string{"name": "inventory"})
	if err == nil || !strings.Contains(w.out.String(), "inventory already names "+id) {
		t.Errorf("a taken name: %v\n%s", err, w.out)
	}
}

func TestRepoAddOfARepositoryWithoutSignersTakesAnotherNamesKeys(t *testing.T) {
	w := newRepoWorld(t)
	inv, _ := w.origin("inventory", true)
	sec, secWork := w.origin("secrets", false)
	// Its keys are another repository's: without a name for it, no.
	err := w.add(sec, nil)
	if err == nil || !strings.Contains(w.out.String(), "--signers-from") {
		t.Fatalf("no signers-from: %v\n%s", err, w.out)
	}
	if err := w.add(sec, map[string]string{"signers-from": "inventory"}); err == nil || !strings.Contains(w.out.String(), `"inventory" is not the name of a repository`) {
		t.Fatalf("unknown signers-from: %v\n%s", err, w.out)
	}
	if err := w.add(inv, nil); err != nil {
		t.Fatalf("%v\n%s", err, w.out)
	}
	// Without a terminal to choose on, it names the repositories to choose from.
	w.out.Reset()
	if err := w.add(sec, nil); err == nil || !strings.Contains(w.out.String(), "give --signers-from NAME, one of: inventory.") {
		t.Fatalf("no choices named: %v\n%s", err, w.out)
	}
	// The failed tries left a clone and no name; adding it right now finishes.
	if names, _ := fleetmgr.ReadNames(); names["secrets"] != "" {
		t.Fatalf("named before it worked: %v", names)
	}
	if err := w.add(sec, map[string]string{"signers-from": "inventory"}); err != nil {
		t.Fatalf("%v\n%s", err, w.out)
	}
	id, _ := trust.RepoID(sec)
	if names, _ := fleetmgr.ReadNames(); names["secrets"] != id {
		t.Errorf("names = %v", names)
	}
	invCopy, _ := trust.SignersCopy(inv)
	clone, _ := fleetmgr.ClonePath(sec)
	if got := gitOut(t, clone, "config", "gpg.ssh.allowedSignersFile"); got != invCopy {
		t.Errorf("gpg.ssh.allowedSignersFile = %q, want the inventory's copy %q", got, invCopy)
	}
	for _, branch := range []string{"main", "host/nas"} {
		if got, _ := trust.ReadTrusted(sec, branch); got == "" {
			t.Errorf("no record for %s", branch)
		}
	}
	if own, _ := trust.SignersCopy(sec); fileExists(own) {
		t.Error("a copy of its own was made")
	}

	// A name resolves to the clone, and the clone follows origin.
	x := w.ctx(engine.Options{Yes: true})
	got, err := fleetmgr.ResolveName(x, "repo", "secrets")
	if err != nil || got != clone || x.Values["repo_name"] != "secrets" {
		t.Fatalf("ResolveName = %q, %v, %v", got, err, x.Values)
	}
	w.git(secWork, "commit", "-q", "--allow-empty", "-m", "two")
	w.git(secWork, "push", "-q", "origin", "main")
	want := gitOut(t, secWork, "rev-parse", "main")
	if err := fleetmgr.SyncClone(x, got); err != nil {
		t.Fatalf("%v\n%s", err, w.out)
	}
	if h := gitOut(t, clone, "rev-parse", "HEAD"); h != want {
		t.Errorf("the clone is at %s, want %s", h, want)
	}
	if rec, _ := trust.ReadTrusted(sec, "main"); rec != want {
		t.Errorf("record = %s", rec)
	}
}

func TestRepoAddDryRunChangesNothing(t *testing.T) {
	w := newRepoWorld(t)
	address, _ := w.origin("inventory", true)
	err := engine.RunWith(w.ctx(engine.Options{DryRun: true}), RepoAdd, map[string]string{"url": address, "signing-key": w.key, "git-name": "Tester", "git-email": "tester@example.org"})
	if err != nil {
		t.Fatalf("%v\n%s", err, w.out)
	}
	clone, _ := fleetmgr.ClonePath(address)
	if fileExists(clone) {
		t.Error("cloned in a dry run")
	}
	if names, _ := fleetmgr.ReadNames(); len(names) != 0 {
		t.Errorf("named in a dry run: %v", names)
	}
}

func TestACommandGivenANameFirstBringsTheClonesUpToDate(t *testing.T) {
	w := newRepoWorld(t)
	address, work := w.origin("inventory", true)
	if err := w.add(address, nil); err != nil {
		t.Fatalf("%v\n%s", err, w.out)
	}
	if TrustSigners.Steps[0].Title != cloneSync.Title {
		t.Fatalf("the first step is %q", TrustSigners.Steps[0].Title)
	}
	w.git(work, "commit", "-q", "--allow-empty", "-m", "two")
	w.git(work, "push", "-q", "origin", "main")
	want := gitOut(t, work, "rev-parse", "main")
	x := w.ctx(engine.Options{Yes: true})
	if err := engine.RunWith(x, TrustSigners, map[string]string{"flake": "inventory"}); err != nil {
		t.Fatalf("%v\n%s", err, w.out)
	}
	clone, _ := fleetmgr.ClonePath(address)
	if x.Value("flake") != clone || x.Value("flake_name") != "inventory" {
		t.Errorf("values: %v", x.Values)
	}
	if h := gitOut(t, clone, "rev-parse", "HEAD"); h != want {
		t.Errorf("the clone is at %s, want %s", h, want)
	}
	if rec, _ := trust.ReadTrusted(address, "main"); rec != want {
		t.Errorf("record = %s", rec)
	}
	// A path is used as it is, and the clone step is left out of the run.
	x = w.ctx(engine.Options{Yes: true})
	if err := engine.RunWith(x, TrustSigners, map[string]string{"flake": clone}); err != nil {
		t.Fatalf("%v\n%s", err, w.out)
	}
	if strings.Contains(w.out.String(), "Bring the tool's clone up to date") || !strings.Contains(w.out.String(), "[1/3]") {
		t.Errorf("by path:\n%s", w.out)
	}
	// A word that is no name is refused before anything runs.
	err := engine.RunWith(w.ctx(engine.Options{Yes: true}), TrustSigners, map[string]string{"flake": "nothing"})
	if err == nil || !strings.Contains(err.Error(), "neither a path nor the name of a repository") {
		t.Errorf("unknown name: %v", err)
	}
}

func TestRepoListShowsNamesRecordsAndRepositoriesWithoutAName(t *testing.T) {
	w := newRepoWorld(t)
	address, _ := w.origin("inventory", true)
	if err := w.add(address, nil); err != nil {
		t.Fatalf("%v\n%s", err, w.out)
	}
	// Records for a repository that has no name.
	if err := trust.WriteTrusted("git@github.com:example-org/old.git", "main", strings.Repeat("b", 40)); err != nil {
		t.Fatal(err)
	}
	if err := engine.RunWith(w.ctx(engine.Options{Yes: true}), RepoList, nil); err != nil {
		t.Fatalf("%v\n%s", err, w.out)
	}
	clone, _ := fleetmgr.ClonePath(address)
	out := w.out.String()
	for _, want := range []string{"inventory", address, clone, "main ", "host/nas ", "Without a name", "github.com/example-org/old"} {
		if !strings.Contains(out, want) {
			t.Errorf("list lacks %q:\n%s", want, out)
		}
	}
}

// Without an address, fleetmgr repo add takes the next of your repositories that
// is not added yet, and says which: fleet-manager, whose address it knows, then
// the inventory, then the secrets repository, whose keys are the inventory's.
func TestRepoAddWithoutAnAddressTakesTheNextRepositoryAndSaysWhich(t *testing.T) {
	w := newRepoWorld(t)
	signersFrom := func(x *engine.Ctx) string {
		for _, in := range RepoAdd.Inputs {
			if in.Name == "signers-from" {
				v, err := in.Default(x)
				if err != nil {
					t.Fatal(err)
				}
				return v
			}
		}
		t.Fatal("no signers-from input")
		return ""
	}

	x := w.ctx(engine.Options{})
	if url, err := nextRepo(x); err != nil || url != fleetmgr.UpstreamURL || !strings.Contains(w.out.String(), "Adding fleet-manager first") {
		t.Fatalf("with nothing added: %q, %v\n%s", url, err, w.out)
	}

	upstream, _ := trust.RepoID(fleetmgr.UpstreamURL)
	if err := fleetmgr.SetName("fleet-manager", upstream); err != nil {
		t.Fatal(err)
	}
	x = w.ctx(engine.Options{})
	url, err := nextRepo(x)
	if err != nil || url != "" || x.Values["repo_kind"] != "your inventory repository" ||
		!strings.Contains(w.out.String(), "Added already: fleet-manager (fleet-manager).") || !strings.Contains(w.out.String(), "Next is your inventory") {
		t.Fatalf("with fleet-manager added: %q, %v, %v\n%s", url, err, x.Values, w.out)
	}
	if v := signersFrom(x); v != "" {
		t.Errorf("signers-from for the inventory = %q", v)
	}
	// Without a terminal it cannot ask, and says what it wanted.
	err = engine.RunWith(w.ctx(engine.Options{Yes: true}), RepoAdd, map[string]string{"signing-key": w.key})
	if err == nil || !strings.Contains(w.out.String(), "Next is your inventory") || !strings.Contains(err.Error(), "--url") {
		t.Fatalf("without a terminal: %v\n%s", err, w.out)
	}

	inv, _ := w.origin("inventory", true)
	if err := w.add(inv, nil); err != nil {
		t.Fatalf("%v\n%s", err, w.out)
	}
	x = w.ctx(engine.Options{})
	url, err = nextRepo(x)
	if err != nil || url != "" || x.Values["repo_kind"] != "your secrets repository" ||
		!strings.Contains(w.out.String(), "inventory (your") || !strings.Contains(w.out.String(), "Next is your secrets repository") {
		t.Fatalf("with the inventory added: %q, %v, %v\n%s", url, err, x.Values, w.out)
	}
	if v := signersFrom(x); v != "inventory" {
		t.Errorf("signers-from for the secrets repository = %q, want the inventory's name", v)
	}

	sec, _ := w.origin("secrets", false)
	if err := w.add(sec, map[string]string{"signers-from": "inventory"}); err != nil {
		t.Fatalf("%v\n%s", err, w.out)
	}
	x = w.ctx(engine.Options{})
	if _, err := nextRepo(x); err != nil || x.Values["repo_kind"] != "another repository to add" || !strings.Contains(w.out.String(), "secrets (keys from") {
		t.Fatalf("with all three added: %v, %v\n%s", err, x.Values, w.out)
	}
}

// The clone's commits are by the person adding it: the name and email git
// uses where fleetmgr runs, or the ones given; with neither, it asks, and without
// a terminal it says which flag to give, before anything is cloned.
func TestRepoAddSetsWhoCommitsInTheClone(t *testing.T) {
	w := newRepoWorld(t)
	address, _ := w.origin("inventory", true)
	if err := w.add(address, nil); err != nil {
		t.Fatalf("%v\n%s", err, w.out)
	}
	clone, _ := fleetmgr.ClonePath(address)
	if got := gitOut(t, clone, "config", "--local", "user.name"); got != "Tester" {
		t.Errorf("user.name = %q", got)
	}
	if got := gitOut(t, clone, "config", "--local", "user.email"); got != "tester@example.org" {
		t.Errorf("user.email = %q", got)
	}

	// Nowhere to take them from: no checkout here, no global settings.
	t.Chdir(t.TempDir())
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_SYSTEM", os.DevNull)
	other, _ := w.origin("other", true)
	err := engine.RunWith(w.ctx(engine.Options{Yes: true}), RepoAdd, map[string]string{"url": other, "signing-key": w.key})
	if err == nil || !strings.Contains(err.Error(), "--git-name") {
		t.Fatalf("no identity: %v\n%s", err, w.out)
	}
	if c, _ := fleetmgr.ClonePath(other); fileExists(c) {
		t.Error("cloned before it knew who commits")
	}
	// Taken from where fleetmgr runs.
	w.git(".", "init", "-q")
	w.git(".", "config", "user.name", "Here")
	w.git(".", "config", "user.email", "here@example.org")
	if err := engine.RunWith(w.ctx(engine.Options{Yes: true}), RepoAdd, map[string]string{"url": other, "signing-key": w.key}); err != nil {
		t.Fatalf("%v\n%s", err, w.out)
	}
	c, _ := fleetmgr.ClonePath(other)
	if got := gitOut(t, c, "config", "--local", "user.email"); got != "here@example.org" {
		t.Errorf("user.email from where fleetmgr runs = %q", got)
	}
}
