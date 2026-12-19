package flows

// fleetmgr host deliver, part 3 of delivery through a registry: for each host
// whose conf.fleet.delivery.url is set, the manifest (deliver_manifest.go),
// then the bundle of its two branches, its users' branches and the manifest,
// encrypted to the host's bundle key alone, and the push to its registry
// (deliver_oci.go): by CI with its own token, or by the maintainer's run;
// when the registry asks it for credentials it does not have, it starts the
// inventory's workflow, which pushes. A batch check first reads each host's
// tag, so a run where nothing changed costs one request per host.

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/delivery"
	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/engine"
	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/fleetmgr"
	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/gitrepo"
	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/trust"
)

// HostDeliver signs, builds and uploads the delivery hosts' bundles.
var HostDeliver = &engine.Flow{
	Path:  []string{"host", "deliver"},
	Title: "Deliver hosts through their registry, or over SSH",
	Short: "Sign each delivery host's manifest, and push its bundle, encrypted to its bundle key, to its registry, or send it over SSH",
	Long: "For hosts whose conf.fleet.delivery.url is set, which fetch from an oci:// registry instead of\n" +
		"the forge. For each, fleetmgr fetches its branch of the inventory, its branch of the\n" +
		"secrets and its users' branches, checks the manifest, the tag delivery/<host>, and signs\n" +
		"and pushes a new one when a tip moved or it runs out within half its window. It reads\n" +
		"each host's tag at the registry, and for those that changed builds a bundle with exactly\n" +
		"the four kinds of ref, pads it, encrypts it to the host's bundle key alone, and pushes it\n" +
		"as a version of the tag named after the host's id. One line per host says what became of\n" +
		"it: delivered <seq> <size>, unchanged, left to the inventory's workflow, started on\n" +
		"<owner>/<name>, or skipped: <reason>. It exits 0 when every host was delivered,\n" +
		"unchanged or left to the workflow, 2 when any was skipped, and 1 on an error.\n\n" +
		"--renew signs every manifest anew, reading every tip; run it weekly. --ci is the\n" +
		"inventory's CI job: it never signs a manifest, skips a host whose manifest does not name\n" +
		"the tips (the maintainer's next host deliver does), and asks nothing.\n\n" +
		"In CI, fleetmgr pushes to ghcr.io with the job's GITHUB_ACTOR and GITHUB_TOKEN, and to any\n" +
		"other registry with FLEETMGR_REGISTRY_USERNAME and FLEETMGR_REGISTRY_PASSWORD. Your host deliver signs\n" +
		"and pushes the manifests as always, then pushes the bundles itself, with FLEETMGR_REGISTRY_*\n" +
		"when set; when the registry asks for credentials it does not have, it starts the\n" +
		"inventory's workflow, deliver.yml, through the forge's API with the token in\n" +
		"FLEETMGR_FORGE_TOKEN, and the workflow pushes them with its job's own credentials, and\n" +
		"says so: you need no registry credentials. fleetmgr starts the workflow for an inventory\n" +
		"whose origin is on github.com (export FLEETMGR_FORGE_TOKEN=$(gh auth token)); for an\n" +
		"inventory elsewhere it skips such hosts, and you set FLEETMGR_REGISTRY_USERNAME and\n" +
		"FLEETMGR_REGISTRY_PASSWORD to push from your run.\n\n" +
		"A host whose definition no longer sets conf.fleet.delivery.url, but which has a manifest, is\n" +
		"moving back to the forge: the commit that unsets it reaches it only in a delivery. Your host deliver\n" +
		"(--all, or the host named) makes it a last one, with the registry and the id of its manifest, which it\n" +
		"still has, and says so. Its manifest stays while that delivery is inside its window, signed anew\n" +
		"only when a tip moves, never for time alone; a run that finds it past its window with nothing new\n" +
		"deletes delivery/<host> on origin, but only once its registry holds the last delivery; if it\n" +
		"never got there, a new manifest is signed. Later runs skip the host.\n" +
		"CI pushes the last delivery under that manifest, as for any host, and never signs or deletes one.\n" +
		"A leaving host whose enrollment record names no deploy keys gets no last delivery, as it would have\n" +
		"nothing to fetch from the forge with: fleetmgr host enroll <host> --forge makes and registers them first, then sends it.\n\n" +
		"A host whose registry changed (its own conf.fleet.delivery.url, or the fleet's deliveryUrl it takes), with the same id,\n" +
		"is moving: it fetches from the registry its manifest names until it runs the configuration that names the new\n" +
		"one, and refuses a manifest that names another. So its deliveries keep going to the registry its manifest names,\n" +
		"with the tips of now, which carry the change, and the run says so; CI pushes them there too. --moved, with the\n" +
		"hosts named, says they have switched: their manifests are signed for the new registry, and their files go there.\n" +
		"fleetmgr host enroll <host> gives it once it has seen the switch, and checks the host takes its delivery there.\n\n" +
		"--protocol says how the files go. oci, the default, is all of the above. ssh is the escape hatch\n" +
		"when the registry fails: no registry is asked, and for each host the file is built as for the\n" +
		"registry, copied as support into the host's inbox (/var/lib/fleet-sync/delivery/inbox), and\n" +
		"the host's sync started, which reads it with no network and checks it as it checks a download.\n" +
		"The run then checks that the host took that file. file writes each host's file, <id>.age, to\n" +
		"--out, for an install from a file, carried on a stick: add --delivery-file <path> to install\n" +
		"prep's line. With ssh and file, a fetch that fails uses what the clones have, and a manifest\n" +
		"that cannot be pushed to origin is delivered anyway and kept as pending: the next host deliver,\n" +
		"of any protocol, pushes it first.\n" +
		"--ci goes only with oci.",
	Example: "  fleetmgr host deliver desk1 --flake inventory --repo secrets\n" +
		"  fleetmgr host deliver --all --renew --flake inventory\n" +
		"  fleetmgr host deliver --all --ci\n" +
		"  fleetmgr host deliver desk1 --protocol ssh\n" +
		"  fleetmgr host deliver laptop3 --protocol file --out /media/stick",
	Args: []string{"host"},
	Rest: true,
	Inputs: []engine.Input{
		fleetmgr.FlakeInput,
		{Name: "host", Prompt: "Hosts to deliver", Help: "A host to deliver",
			Many: true, Optional: true, Pattern: `^[a-z0-9][a-z0-9-]{0,62}$`},
		{Name: "all", Prompt: "Deliver every host that has a registry?", Help: "Every host whose conf.fleet.delivery.url is set", Bool: true},
		{Name: "renew", Prompt: "Sign every manifest anew?", Help: "Sign each manifest anew, with every tip read now, though nothing moved; run it weekly", Bool: true},
		{Name: "ci", Prompt: "Run as the inventory's CI job?",
			Help: "Push with the job's own credentials (GITHUB_ACTOR and GITHUB_TOKEN for ghcr.io, FLEETMGR_REGISTRY_USERNAME and FLEETMGR_REGISTRY_PASSWORD for another registry), never sign a manifest, skip a host whose manifest is behind, and ask nothing", Bool: true},
		{Name: "protocol", Prompt: "How should the files go?", OneOf: []string{"oci", "ssh", "file"},
			Help:    "oci: push to the hosts' registries; ssh: copy each into its host's inbox as support, and sync it; file: write each to --out",
			Default: func(*engine.Ctx) (string, error) { return "oci", nil }},
		{Name: "out", Prompt: "Directory to write the files to", Optional: true,
			Help: "With --protocol file, and only with it: the directory each host's file, <id>.age, is written to"},
		movedInput,
		deliveryRepoInput,
	},
	Needs:   []string{"git", "nix", "age", "ssh-keygen"},
	Cleanup: func(x *engine.Ctx) { forgetDeliveryRun(x) },
	Steps: []engine.Step{
		cloneSync,
		signersCheck,
		{
			Title: "Read which hosts deliver through a registry",
			Why:   "From each host's conf.fleet.delivery: its registry, its id and its manifest's window. A host named that has no registry is skipped.",
			Do:    engine.Func(deliverStart),
		},
		{
			Title: "Check the inventory checkout",
			Why: "The hosts' settings are read from it, so it must hold no uncommitted change, and its newest commit must be signed by a key you trust. " +
				"Manifests and commits are checked against your own copy of its keys; CI, which has none, takes the file of the main it checked out.",
			Do: engine.Func(deliverCheckSource),
		},
		{
			Title: "Fetch the hosts' branches and their manifests",
			Why: "From both repositories, every object checked: each host's branch of the inventory and of the secrets, its users' branches, and the tags delivery/<host>. " +
				"The host's bundle key comes from its enrollment record, as bundle_recipient; a host whose record has none is skipped. The record's age_recipient must be one its secrets file is encrypted to.",
			When: deliverHasHosts,
			Do:   engine.Func(func(x *engine.Ctx) error { return runOf(x).fetchAll() }),
		},
		{
			Title: "Check or sign each host's manifest",
			Why: "A manifest names the host's two branches and its users' branches as floors, and runs out after its window. " +
				"You sign a new one when a tip moved, --renew asks, or it runs out within half its window; CI never signs, and skips a host whose manifest is behind.",
			When: deliverHasHosts,
			Do:   engine.Func(func(x *engine.Ctx) error { return runOf(x).manifests() }),
		},
		{
			Title: "Read each host's tag at its registry",
			Why: "The tag's manifest names the content id of the version there; the content id names the commits and the bundle key its bundle would be encrypted to. " +
				"Only the hosts whose version holds something else are built and pushed. " +
				"A version under a newer manifest than this one is left alone, and the host skipped.",
			When: overRegistry(deliverHasHosts),
			Do:   engine.Func(func(x *engine.Ctx) error { return runOf(x).checkRegistries() }),
		},
		{
			Title: "Build, encrypt and upload the changed hosts' bundles",
			Why: "In a fresh bare repository: exactly the host's refs, with their full history, bundled and checked, then padded and encrypted with age to the host's bundle key alone. " +
				"Each push gives the version three annotations: the content id, the manifest's signing time and the next sequence number. " +
				"A host whose registry asks for credentials this run does not have is left to the inventory's workflow.",
			When: overRegistry(deliverHasHosts),
			Do:   engine.Func(func(x *engine.Ctx) error { return runOf(x).uploadAll() }),
		},
		{
			Title: "Build and encrypt each host's file, and write it",
			Why: "As for the registry: exactly the host's refs, with their full history, bundled and checked, then padded and encrypted with age to the host's bundle key alone. " +
				"Each is written to --out as <id>.age, the host's id, which names no host.",
			When: byProtocol("file", deliverHasHosts),
			Do:   engine.Func(func(x *engine.Ctx) error { return runOf(x).writeFiles() }),
		},
		{
			Title: "Build and encrypt each host's file, and send it to the host over SSH",
			Why: "As for the registry, built and encrypted to the host's bundle key alone. As support, with no agent forwarded: the file goes into the host's inbox, " +
				"/var/lib/fleet-sync/delivery/inbox, which only root can write to, and the host's sync is started. It reads the file with no network, checks it as it checks a download, " +
				"and removes it. The run then reads the host's freshness record, to see that it took this file, and what it runs.",
			When: byProtocol("ssh", deliverHasHosts),
			Do:   engine.Func(func(x *engine.Ctx) error { return runOf(x).sendAll() }),
		},
		deliverWorkflowStep,
		{
			Title: "Report",
			Why:   "One line per host: delivered <seq> <size>, unchanged, left to the inventory's workflow, started on <owner>/<name>, delivered over SSH <size>, written <path> <size>, or skipped: <reason>.",
			Do:    engine.Func(func(x *engine.Ctx) error { return runOf(x).report() }),
		},
	},
}

// The run each deliver keeps between its steps.
var (
	deliveryRunsMu sync.Mutex
	deliveryRuns   = map[*engine.Ctx]*deliveryRun{}
)

func runOf(x *engine.Ctx) *deliveryRun {
	deliveryRunsMu.Lock()
	defer deliveryRunsMu.Unlock()
	if r, ok := deliveryRuns[x]; ok {
		return r
	}
	r := &deliveryRun{x: x}
	deliveryRuns[x] = r
	return r
}

func forgetDeliveryRun(x *engine.Ctx) {
	deliveryRunsMu.Lock()
	defer deliveryRunsMu.Unlock()
	if r, ok := deliveryRuns[x]; ok {
		r.cleanup()
	}
	delete(deliveryRuns, x)
}

func deliverHasHosts(x *engine.Ctx) (bool, string) {
	r := runOf(x)
	// --all looks for manifests left, too, once fetched.
	if len(r.live()) == 0 && !(r.all && !r.fetched) {
		return false, "no host is left to deliver"
	}
	return true, ""
}

// deliveryHTTP is the client deliver talks to registries with; tests
// set it.
var deliveryHTTP = func() *http.Client { return &http.Client{Timeout: 5 * time.Minute} }

func deliverStart(x *engine.Ctx) error {
	r := runOf(x)
	r.flake, r.repo = x.Value("flake"), x.Value("repo")
	r.ci, r.renew, r.all = x.Value("ci") == "true", x.Value("renew") == "true", x.Value("all") == "true"
	r.moved = x.Value("moved") == "true"
	r.protocol, r.out = x.Value("protocol"), x.Value("out")
	if r.protocol == "" {
		r.protocol = "oci"
	}
	r.now = deliveryNow().UTC().Truncate(time.Second)
	hosts, all := strings.Fields(x.Value("host")), x.Value("all") == "true"
	switch {
	case r.ci && r.renew:
		return errors.New("--ci never signs a manifest, so it cannot --renew one")
	case r.moved && (all || r.ci):
		return errMovedAll
	case len(hosts) == 0 && !all:
		return errors.New("name the hosts to deliver, or give --all")
	case len(hosts) > 0 && all:
		return errors.New("name hosts, or give --all, not both")
	case r.ci && r.protocol != "oci":
		return errors.New("--ci pushes to the registry: it goes only with --protocol oci")
	case r.protocol == "file" && r.out == "":
		return errors.New("--protocol file writes each host's file to a directory: give it with --out")
	case r.protocol != "file" && r.out != "":
		return errors.New("--out is where --protocol file writes the files: it goes only with that")
	}
	if r.ci {
		// CI is a job, not a person: nothing to ask.
		x.AgreeToAll()
	}
	settings, err := readDeliverySettings(x, r.flake)
	if err != nil {
		return err
	}
	r.addHosts(settings, hosts, all)
	if all && len(r.hosts) == 0 {
		x.UI.OK("no host delivers through a registry")
	}
	return nil
}

// deliverCheckSource checks the checkout the settings were read from, and
// finds the keys manifests and commits are checked against.
func deliverCheckSource(x *engine.Ctx) error {
	r := runOf(x)
	origin, err := fleetmgr.OriginOf(x, r.flake)
	if err != nil {
		return err
	}
	r.origin = origin
	path, _, err := trust.Signers(origin)
	switch {
	case err == nil:
		r.signers = path
	case r.ci && errors.Is(err, trust.ErrNoSignersCopy):
		// The job checked out main, which only the maintainer writes to, and
		// runs the fleetmgr it pins: its keys are the ones the job trusts.
		// Absolute: git takes a relative one from inside the repository.
		if r.signers, err = filepath.Abs(filepath.Join(r.flake, "fleet", "allowed_signers")); err != nil {
			return err
		}
		if !fileExists(r.signers) {
			return fmt.Errorf("%s has no fleet/allowed_signers to check manifests against", r.flake)
		}
		x.UI.Note("No copy of the keys for this inventory is kept here, as in a CI job: manifests are checked against " + r.signers + ".")
	default:
		if r.signers, err = trustedSignersFor(x, origin, r.flake); err != nil {
			return err
		}
	}
	if _, err := fleetmgr.GitRead(r.flake, "status", "--porcelain", "--untracked-files=no").Expect(func(res engine.Result) error {
		if strings.TrimSpace(res.Stdout) != "" {
			return errors.New("the checkout has uncommitted changes: the hosts' settings are read from it, so commit or discard them")
		}
		return nil
	}).OK("no uncommitted changes").Run(x); err != nil {
		return err
	}
	_, err = fleetmgr.GitRead(r.flake, gitrepo.VerifyCommit(r.signers, "HEAD")...).
		Explain(func(engine.Result) string {
			return "the checkout's newest commit is not signed by a key you trust (" + r.signers + ")"
		}).OK("its newest commit is signed by a key you trust").Run(x)
	return err
}

// refsOf are the refs h's bundle holds, as this run would build it.
func (self *deliveryRun) refsOf(h *deliveryHost) map[string]string {
	return delivery.BundleRefs(h.name, h.config, h.secrets, h.tagObj, h.users)
}

// checkRegistries asks each registry, once, which of its hosts' newest versions
// hold other content than this run would push.
func (self *deliveryRun) checkRegistries() error {
	x := self.x
	byRegistry := map[string][]*deliveryHost{}
	var registries []string
	for _, h := range self.live() {
		h.contentID = delivery.ContentID(self.refsOf(h), h.recipient)
		if _, ok := byRegistry[h.settings.URL]; !ok {
			registries = append(registries, h.settings.URL)
		}
		byRegistry[h.settings.URL] = append(byRegistry[h.settings.URL], h)
	}
	if x.Options.DryRun {
		for _, h := range self.live() {
			h.outcome, h.reason = "dry", "dry run: the registry is not asked, and nothing is pushed"
		}
		x.UI.Skip("dry run: the registries are not asked")
		return nil
	}
	for _, base := range registries {
		if err := self.checkRegistry(base, byRegistry[base]); err != nil {
			return err
		}
	}
	return nil
}

// uploadAll builds, encrypts and pushes the bundle of each host that
// changed.
func (self *deliveryRun) uploadAll() error {
	x := self.x
	var hosts []*deliveryHost
	for _, h := range self.live() {
		if h.upload {
			hosts = append(hosts, h)
		}
	}
	if len(hosts) == 0 {
		x.UI.OK("no host's bundle changed")
		return nil
	}
	for _, h := range hosts {
		body, err := self.build(h)
		if err != nil {
			if x.Context.Err() != nil || errors.Is(err, engine.ErrStopped) {
				return err
			}
			self.fail(h, err)
			continue
		}
		if err := self.pushOCI(h, body); err != nil {
			return err
		}
	}
	return nil
}

func (self *deliveryRun) cleanup() {
	for _, c := range self.cleanups {
		c()
	}
	self.cleanups = nil
}

// build makes h's bundle in a fresh bare repository, with exactly its refs and
// their full history, checks it, and encrypts it to the host. It returns the
// encrypted file.
func (self *deliveryRun) build(h *deliveryHost) ([]byte, error) {
	x := self.x
	for _, dir := range []string{self.flake, h.repo} {
		if out, _ := engine.Silently(x, nil, "git", "-C", dir, "rev-parse", "--is-shallow-repository"); out == "true" {
			return nil, fmt.Errorf("%s is a shallow clone, and a bundle needs the full history: fetch the rest (git -C %s fetch --unshallow)", dir, dir)
		}
	}
	dir, err := os.MkdirTemp("", "fleetmgr-bundle-*")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	bare, file := filepath.Join(dir, "scratch.git"), filepath.Join(dir, h.name+".bundle")
	// The scratch repository fetches from the two by path, from where it is.
	inventory, err := filepath.Abs(self.flake)
	if err != nil {
		return nil, err
	}
	secretsRepo, err := filepath.Abs(h.repo)
	if err != nil {
		return nil, err
	}
	if _, err := engine.Cmd("git", "init", "-q", "--bare", bare).ReadOnly().Quiet().OK("a scratch repository for " + h.name).Run(x); err != nil {
		return nil, err
	}
	fetch := func(from string, refspecs ...string) error {
		_, err := fleetmgr.GitRead(bare, append([]string{"-c", "fetch.fsckObjects=true", "-c", "gpg.format=ssh", "fetch", "-q", "--no-tags", from}, refspecs...)...).
			OK("fetched from " + from).Run(x)
		return err
	}
	// The manifest this run delivers with, which is origin's unless this run
	// signed one it could not push (deliver_local.go), under a ref of its own
	// to fetch from.
	if _, err := fleetmgr.GitRead(self.flake, "update-ref", "refs/fleet/build/"+h.name, h.tagObj).OK("noted the manifest it is built with").Run(x); err != nil {
		return nil, err
	}
	if err := fetch(inventory, "refs/remotes/origin/host/"+h.name+":"+delivery.ConfigRef,
		"refs/fleet/build/"+h.name+":"+delivery.TagsRef+delivery.TagPrefix+h.name); err != nil {
		return nil, err
	}
	specs := []string{"refs/remotes/origin/host/" + h.name + ":" + delivery.SecretsRef}
	for _, u := range h.users {
		specs = append(specs, "refs/remotes/origin/user/"+u.User+":"+delivery.UsersRef+u.User)
	}
	if err := fetch(secretsRepo, specs...); err != nil {
		return nil, err
	}
	want := self.refsOf(h)
	names := slices.Sorted(maps.Keys(want))
	if _, err := fleetmgr.GitRead(bare, append([]string{"bundle", "create", "-q", file}, names...)...).OK("bundled " + strconv.Itoa(len(names)) + " refs").Run(x); err != nil {
		return nil, err
	}
	if _, err := fleetmgr.GitRead(bare, "bundle", "verify", "-q", file).OK("the bundle checks").Run(x); err != nil {
		return nil, err
	}
	res, err := fleetmgr.GitRead(bare, "bundle", "list-heads", file).OK("listed its refs").Run(x)
	if err != nil {
		return nil, err
	}
	got := map[string]string{}
	for _, line := range strings.Split(strings.TrimSpace(res.Stdout), "\n") {
		obj, ref, ok := strings.Cut(line, " ")
		if !ok || got[ref] != "" {
			return nil, fmt.Errorf("the bundle lists %q", line)
		}
		got[ref] = obj
	}
	if err := sameRefs(got, want); err != nil {
		return nil, fmt.Errorf("the bundle does not hold exactly the host's refs: %w", err)
	}
	if err := completeBundle(file); err != nil {
		return nil, err
	}
	return self.seal(h, file)
}

// seal encrypts the bundle at file to h alone, padded (internal/delivery,
// pad.go): the line fleetmgr-delivery-v1 <length>, the bundle, then zeros up
// to its padded size. When that would make the file larger than the host
// takes (conf.fleet.delivery.maxBytes), it is sealed without the zeros; when
// even that is, the host would refuse it, and so does this.
func (self *deliveryRun) seal(h *deliveryHost, file string) ([]byte, error) {
	x := self.x
	limit := h.settings.MaxBytes
	if limit <= 0 {
		limit = defaultMaxBytes
	}
	info, err := os.Stat(file)
	if err != nil {
		return nil, err
	}
	plain, sealed := file+".plain", file+".age"
	once := func(pad bool) ([]byte, error) {
		size, err := writePlaintext(plain, file, info.Size(), pad)
		if err != nil {
			return nil, err
		}
		how := fmt.Sprintf("padded to %d bytes", size)
		if !pad {
			how = "not padded"
		}
		if _, err := engine.Cmd("age", "-r", h.recipient, "-o", sealed, plain).ReadOnly().Quiet().
			OK("encrypted to " + h.name + "'s bundle key alone, " + how).Run(x); err != nil {
			return nil, err
		}
		body, err := os.ReadFile(sealed)
		if err != nil {
			return nil, err
		}
		if !bytes.HasPrefix(body, []byte("age-encryption.org/v1\n")) {
			return nil, errors.New("age wrote something that is not a binary age file")
		}
		return body, nil
	}
	body, err := once(true)
	if err != nil || int64(len(body)) <= limit {
		return body, err
	}
	x.UI.Note(fmt.Sprintf("%s: padded, its file is %d bytes, more than conf.fleet.delivery.maxBytes, %d: it goes without the padding.",
		h.name, len(body), limit))
	if body, err = once(false); err != nil {
		return nil, err
	}
	if int64(len(body)) > limit {
		return nil, fmt.Errorf("its file is %d bytes even without padding, more than conf.fleet.delivery.maxBytes, %d, which the host takes: "+
			"raise maxBytes, or make the bundle smaller", len(body), limit)
	}
	return body, nil
}

// writePlaintext writes to plain what age encrypts: the bundle at file, of
// size bytes, with its line, and with pad its zeros. It returns the size.
func writePlaintext(plain, file string, size int64, pad bool) (int64, error) {
	in, err := os.Open(file)
	if err != nil {
		return 0, err
	}
	defer in.Close()
	out, err := os.OpenFile(plain, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return 0, err
	}
	w := bufio.NewWriterSize(out, 1<<20)
	n, err := delivery.WritePlaintext(w, in, size, pad)
	if err == nil {
		err = w.Flush()
	}
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	return n, err
}

// sameRefs says how two sets of refs differ, if they do.
func sameRefs(got, want map[string]string) error {
	for ref, obj := range want {
		if got[ref] != obj {
			return fmt.Errorf("%s is %q, want %s", ref, got[ref], obj)
		}
	}
	for ref := range got {
		if _, ok := want[ref]; !ok {
			return fmt.Errorf("it also holds %s", ref)
		}
	}
	return nil
}

// completeBundle checks a bundle's header names no prerequisite: it carries
// the whole history of its refs.
func completeBundle(file string) error {
	f, err := os.Open(file)
	if err != nil {
		return err
	}
	defer f.Close()
	head := make([]byte, 64*1024)
	n, _ := f.Read(head)
	text, _, ok := strings.Cut(string(head[:n]), "\n\n")
	if !ok {
		return errors.New("the bundle's header has no end")
	}
	lines := strings.Split(text, "\n")
	if lines[0] != "# v2 git bundle" && lines[0] != "# v3 git bundle" {
		return fmt.Errorf("the bundle starts %q", lines[0])
	}
	for _, l := range lines[1:] {
		if strings.HasPrefix(l, "-") {
			return errors.New("the bundle needs commits it does not carry: its history is not complete")
		}
	}
	return nil
}

// eightMiB is the size over which a host's bundle is worth a warning: the
// growth the plan expects to need per-user parts or epochs before 32 MiB.
const eightMiB = 8 << 20

// report says, per host, what became of it, and ends the run with 0, 2 for a
// host skipped, or 1 for one that failed.
func (self *deliveryRun) report() error {
	x := self.x
	skipped, failed := 0, 0
	var lines []string
	for _, h := range self.hosts {
		switch h.outcome {
		case "delivered":
			line := fmt.Sprintf("%s: delivered %d %d", h.name, h.seq, h.size)
			if h.leaving {
				line += ", its last: it moves back to the forge"
			}
			lines = append(lines, line)
			if h.size > eightMiB {
				x.UI.Note(fmt.Sprintf("%s's bundle is %d bytes, over 8 MiB: hosts take up to 32 MiB by default, so watch its growth.", h.name, h.size))
			}
		case "unchanged":
			line := h.name + ": unchanged"
			if h.leaving {
				line += ", its last delivery: it moves back to the forge"
			}
			lines = append(lines, line)
		case "workflow":
			line := h.name + ": left to the inventory's workflow, started on " + self.workflowRepo
			if h.leaving {
				line += ", for its last delivery: it moves back to the forge"
			}
			lines = append(lines, line)
		case "written":
			line := fmt.Sprintf("%s: written %s %d", h.name, h.path, h.size)
			if h.leaving {
				line += ", its last: it moves back to the forge"
			}
			if h.pending {
				line += "; its manifest is not on origin yet: the next host deliver pushes it"
			}
			lines = append(lines, line)
		case "sent":
			line := fmt.Sprintf("%s: delivered over SSH %d, and it took it", h.name, h.size)
			if h.leaving {
				line += ", its last: it moves back to the forge"
			}
			if h.pending {
				line += "; its manifest is not on origin yet: the next host deliver pushes it"
			}
			lines = append(lines, line)
		case "none":
		case "moved":
			lines = append(lines, h.name+": moved back to the forge, and its manifest delivery/"+h.name+" is removed")
		case "dry":
			lines = append(lines, h.name+": "+h.reason)
		case "failed":
			lines = append(lines, h.name+": skipped: "+h.reason)
			failed++
		default:
			reason := h.reason
			if reason == "" {
				reason = "nothing became of it"
			}
			lines = append(lines, h.name+": skipped: "+reason)
			skipped++
		}
	}
	if len(lines) > 0 {
		x.UI.Text(strings.Join(lines, "\n"))
	}
	switch {
	case failed > 0:
		return fmt.Errorf("%d of %d hosts failed", failed, len(self.hosts))
	case skipped > 0:
		return &ExitError{Code: 2, Err: fmt.Errorf("%d of %d hosts were skipped", skipped, len(self.hosts))}
	}
	return nil
}

// ExitError ends fleetmgr with an exit status of its own.
type ExitError struct {
	Code int
	Err  error
}

func (self *ExitError) Error() string { return self.Err.Error() }
func (self *ExitError) Unwrap() error { return self.Err }

// ExitCode is the status fleetmgr exits with.
func (self *ExitError) ExitCode() int { return self.Code }

// deliverHosts is the whole of deliver from Go, for publish: the manifests,
// the check, the uploads and the lines, for hosts already chosen.
func (self *deliveryRun) deliverHosts() error {
	if err := self.fetchAll(); err != nil {
		return err
	}
	if err := self.manifests(); err != nil {
		return err
	}
	if err := self.checkRegistries(); err != nil {
		return err
	}
	if err := self.uploadAll(); err != nil {
		return err
	}
	if err := self.startWorkflow(); err != nil {
		return err
	}
	return self.report()
}
