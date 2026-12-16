package flows

// fleetmgr deliver, part 3 of delivery through a store: for each host whose
// conf.fleet.delivery.url is set, the manifest (deliver_manifest.go), then
// the bundle of its two branches, its users' branches and the manifest,
// encrypted to the host's bundle key alone, and the upload to its store, signed by the
// maintainer or carrying CI's OIDC token. A batch check first asks each
// store which hosts changed, so a run where nothing did costs one request.
// A host whose address is an oci:// registry goes there instead
// (deliver_oci.go): pushed by CI with its own token, or by the maintainer's
// run; when the registry asks it for credentials it does not have, it
// starts the inventory's workflow, which pushes.

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/delivery"
	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/engine"
	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/fleetmgr"
)

// Deliver signs, builds and uploads the delivery hosts' bundles.
var Deliver = &engine.Flow{
	Path:  []string{"deliver"},
	Title: "Deliver hosts through their store",
	Short: "Sign each delivery host's manifest, and upload its bundle, encrypted to its bundle key, to its store",
	Long: "For hosts whose conf.fleet.delivery.url is set, which fetch from a store instead of\n" +
		"the forge. For each, fleetmgr fetches its branch of the inventory, its branch of the\n" +
		"secrets and its users' branches, checks the manifest, the tag delivery/<host>, and signs\n" +
		"and pushes a new one when a tip moved or it runs out within half its window. It asks\n" +
		"each store which hosts changed, and for those builds a bundle with exactly the four\n" +
		"kinds of ref, encrypts it to the host's bundle key alone, and uploads it, each\n" +
		"request signed with your signing key. One line per host says what became of it:\n" +
		"delivered <seq> <size>, unchanged, left to the inventory's workflow, started on\n" +
		"<owner>/<name>, or skipped: <reason>. It exits 0 when every host was delivered,\n" +
		"unchanged or left to the workflow, 2 when any was skipped, and 1 on an error.\n\n" +
		"--renew signs every manifest anew, reading every tip; run it weekly. --ci is the\n" +
		"inventory's CI job: it authenticates with GitHub Actions' OIDC token, never signs a\n" +
		"manifest, skips a host whose manifest does not name the tips (the maintainer's next\n" +
		"deliver does), and asks nothing.\n\n" +
		"A host whose conf.fleet.delivery.url is an oci://<registry>/<repository> gets its bundle\n" +
		"there instead, as a version of the tag named after its id, padded like every bundle. CI\n" +
		"pushes it with GITHUB_ACTOR and GITHUB_TOKEN to ghcr.io (no OIDC), or with\n" +
		"FLEETMGR_REGISTRY_USERNAME and FLEETMGR_REGISTRY_PASSWORD elsewhere. Your deliver signs\n" +
		"and pushes the manifests as always, then pushes the bundles itself, with FLEETMGR_REGISTRY_*\n" +
		"when set; when the registry asks for credentials it does not have, as GitHub's does, it\n" +
		"starts the inventory's workflow (gh workflow run deliver.yml), which pushes them with its own\n" +
		"token, and says so: you need no registry token.\n\n" +
		"A host whose definition no longer sets conf.fleet.delivery.url, but which has a manifest, is\n" +
		"moving back to the forge: the commit that unsets it reaches it only in a delivery. Your deliver\n" +
		"(--all, or the host named) makes it a last one, with the store and the id of its manifest, which it\n" +
		"still has, and says so. Its manifest stays while that delivery is inside its window, signed anew\n" +
		"only when a tip moves, never for time alone; a run that finds it past its window with nothing new\n" +
		"deletes delivery/<host> on origin; at an oci:// registry, only once the registry holds the\n" +
		"last delivery, and a new manifest is signed if it never got there. Later runs skip the host.\n" +
		"CI pushes the last delivery under that manifest, as for any host, and never signs or deletes one.",
	Example: "  fleetmgr deliver desk1 --flake inventory --repo secrets\n" +
		"  fleetmgr deliver --all --renew --flake inventory\n" +
		"  fleetmgr deliver --all --ci",
	Args: []string{"host"},
	Rest: true,
	Inputs: []engine.Input{
		fleetmgr.FlakeInput,
		{Name: "host", Prompt: "Hosts to deliver", Help: "A host to deliver",
			Many: true, Optional: true, Pattern: `^[a-z0-9][a-z0-9-]{0,62}$`},
		{Name: "all", Prompt: "Deliver every host that has a store?", Help: "Every host whose conf.fleet.delivery.url is set", Bool: true},
		{Name: "renew", Prompt: "Sign every manifest anew?", Help: "Sign each manifest anew, with every tip read now, though nothing moved; run it weekly", Bool: true},
		{Name: "ci", Prompt: "Run as the inventory's CI job?",
			Help: "Authenticate with GitHub Actions' OIDC token (GITHUB_TOKEN for an oci:// registry on ghcr.io), never sign a manifest, skip a host whose manifest is behind, and ask nothing", Bool: true},
		deliveryRepoInput,
	},
	Needs:   []string{"git", "nix", "age", "ssh-keygen"},
	Cleanup: func(x *engine.Ctx) { forgetDeliveryRun(x) },
	Steps: []engine.Step{
		{
			Title: "Read which hosts deliver through a store",
			Why:   "From each host's conf.fleet.delivery: its store, its id and its manifest's window. A host named that has no store is skipped.",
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
			Title: "Ask each store which hosts changed",
			Why: "One request per store, with each host's content id, which names the commits and the bundle key its bundle would be encrypted to; " +
				"for an oci:// registry, one read of each host's tag, whose manifest names its content id. " +
				"Only the hosts whose newest version holds something else are built and uploaded. " +
				"A registry's version under a newer manifest than this one is left alone, and the host skipped.",
			When: deliverHasHosts,
			Do:   engine.Func(func(x *engine.Ctx) error { return runOf(x).checkStores() }),
		},
		{
			Title: "Build, encrypt and upload the changed hosts' bundles",
			Why: "In a fresh bare repository: exactly the host's refs, with their full history, bundled and checked, then padded and encrypted with age to the host's bundle key alone. " +
				"Each upload names the bundle's hash and content id, and the manifest's signing time; to a registry, as the version's annotations, with the next sequence number. " +
				"A host whose registry asks for credentials this run does not have is left to the inventory's workflow.",
			When: deliverHasHosts,
			Do:   engine.Func(func(x *engine.Ctx) error { return runOf(x).uploadAll() }),
		},
		deliverWorkflowStep,
		{
			Title: "Report",
			Why:   "One line per host: delivered <seq> <size>, unchanged, left to the inventory's workflow, started on <owner>/<name>, or skipped: <reason>.",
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

// deliveryHTTP is the client deliver talks to stores and GitHub with; tests
// set it.
var deliveryHTTP = func() *http.Client { return &http.Client{Timeout: 5 * time.Minute} }

func deliverStart(x *engine.Ctx) error {
	r := runOf(x)
	r.flake, r.repo = x.Value("flake"), x.Value("repo")
	r.ci, r.renew, r.all = x.Value("ci") == "true", x.Value("renew") == "true", x.Value("all") == "true"
	r.now = deliveryNow().UTC().Truncate(time.Second)
	hosts, all := strings.Fields(x.Value("host")), x.Value("all") == "true"
	switch {
	case r.ci && r.renew:
		return errors.New("--ci never signs a manifest, so it cannot --renew one")
	case len(hosts) == 0 && !all:
		return errors.New("name the hosts to deliver, or give --all")
	case len(hosts) > 0 && all:
		return errors.New("name hosts, or give --all, not both")
	}
	if r.ci {
		// CI is a job, not a person: nothing to ask.
		x.Options.Yes = true
	}
	settings, err := readDeliverySettings(x, r.flake)
	if err != nil {
		return err
	}
	r.addHosts(settings, hosts, all)
	if all && len(r.hosts) == 0 {
		x.UI.OK("no host delivers through a store")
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
	path, _, err := fleetmgr.TrustedSigners(origin)
	switch {
	case err == nil:
		r.signers = path
	case r.ci && errors.Is(err, fleetmgr.ErrNoSignersCopy):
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
	if _, err := gitRead(r.flake, "status", "--porcelain", "--untracked-files=no").Expect(func(res engine.Result) error {
		if strings.TrimSpace(res.Stdout) != "" {
			return errors.New("the checkout has uncommitted changes: the hosts' settings are read from it, so commit or discard them")
		}
		return nil
	}).OK("no uncommitted changes").Run(x); err != nil {
		return err
	}
	_, err = gitRead(r.flake, "-c", "gpg.ssh.allowedSignersFile="+r.signers, "verify-commit", "HEAD").
		Explain(func(engine.Result) string {
			return "the checkout's newest commit is not signed by a key you trust (" + r.signers + ")"
		}).OK("its newest commit is signed by a key you trust").Run(x)
	return err
}

// auth is how this run proves who it is to a store.
func (r *deliveryRun) auth() (delivery.Auth, error) {
	if r.ci {
		return delivery.Token{Get: delivery.GitHubToken(deliveryHTTP())}, nil
	}
	key, cleanup, err := signingKeyFile(r.x, r.flake)
	if err != nil {
		return nil, err
	}
	r.cleanups = append(r.cleanups, cleanup)
	principal, err := principalOf(r.x, r.flake, r.signers)
	if err != nil {
		return nil, err
	}
	x := r.x
	return delivery.Signed{
		Principal: principal,
		Now:       deliveryNow,
		Sign: func(text string) (string, error) {
			x.Values["request_text"] = text
			res, err := engine.Cmd("ssh-keygen", "-Y", "sign", "-n", "fleet-store", "-f", key).
				StdinFrom("request_text").StdinNote("the request").ReadOnly().Quiet().
				OK("signed the request").Run(x)
			return res.Stdout, err
		},
	}, nil
}

// signingKeyFile is the key user.signingKey names in dir, as a file
// ssh-keygen -f takes: the public key, whose private half the agent holds
// (or the file beside it), as git signs with it.
func signingKeyFile(x *engine.Ctx, dir string) (string, func(), error) {
	v, err := engine.Silently(x, nil, "git", "-C", dir, "config", "user.signingKey")
	if err != nil || v == "" {
		return "", nil, fmt.Errorf("%s has no user.signingKey: run fleetmgr setup, which sets the key that signs commits and requests", dir)
	}
	if line, ok := strings.CutPrefix(v, "key::"); ok {
		f, err := os.CreateTemp("", "fleetmgr-key-*.pub")
		if err != nil {
			return "", nil, err
		}
		_, err = f.WriteString(line + "\n")
		f.Close()
		if err != nil {
			os.Remove(f.Name())
			return "", nil, err
		}
		return f.Name(), func() { os.Remove(f.Name()) }, nil
	}
	if rest, ok := strings.CutPrefix(v, "~/"); ok {
		home, _ := os.UserHomeDir()
		v = filepath.Join(home, rest)
	}
	if !strings.HasSuffix(v, ".pub") && fileExists(v+".pub") {
		v += ".pub"
	}
	if !fileExists(v) {
		return "", nil, fmt.Errorf("user.signingKey in %s names %s, which does not exist", dir, v)
	}
	return v, func() {}, nil
}

// principalOf is the label your signing key has in the signers file, which
// the store's signers file shares: the first of its principals.
func principalOf(x *engine.Ctx, dir, signers string) (string, error) {
	mine := yourSigningKey(x, dir)
	data, err := os.ReadFile(signers)
	if err != nil {
		return "", err
	}
	keys, err := fleetmgr.ParseSigners(data)
	if err != nil {
		return "", fmt.Errorf("%s: %w", signers, err)
	}
	for _, k := range keys {
		if mine != "" && k.Blob == mine {
			p, _, _ := strings.Cut(k.Label, ",")
			return p, nil
		}
	}
	return "", fmt.Errorf("your signing key is not in %s, so the store would refuse what it signs", signers)
}

// storeOf is the client for a host's store.
func (r *deliveryRun) storeOf(base string) (*delivery.Client, error) {
	if c, ok := r.stores[base]; ok {
		return c, nil
	}
	if r.authz == nil {
		a, err := r.auth()
		if err != nil {
			return nil, err
		}
		r.authz = a
	}
	c, err := delivery.NewClient(deliveryHTTP(), base, r.authz)
	if err != nil {
		return nil, err
	}
	if r.stores == nil {
		r.stores = map[string]*delivery.Client{}
	}
	r.stores[base] = c
	return c, nil
}

// refsOf are the refs h's bundle holds, as this run would build it.
func (r *deliveryRun) refsOf(h *deliveryHost) map[string]string {
	return delivery.BundleRefs(h.name, h.config, h.secrets, h.tagObj, h.users)
}

// checkStores asks each store, once, which of its hosts' newest versions
// hold other content than this run would upload. Ids a store does not know
// yet are the maintainer's to make; CI skips them.
func (r *deliveryRun) checkStores() error {
	x := r.x
	byStore := map[string][]*deliveryHost{}
	var stores []string
	for _, h := range r.live() {
		h.contentID = delivery.ContentID(r.refsOf(h), h.recipient)
		if _, ok := byStore[h.settings.URL]; !ok {
			stores = append(stores, h.settings.URL)
		}
		byStore[h.settings.URL] = append(byStore[h.settings.URL], h)
	}
	if x.Options.DryRun {
		for _, h := range r.live() {
			h.outcome, h.reason = "dry", "dry run: the store is not asked, and nothing is uploaded"
		}
		x.UI.Skip("dry run: the stores are not asked")
		return nil
	}
	for _, base := range stores {
		hosts := byStore[base]
		if delivery.IsOCI(base) {
			if err := r.checkRegistry(base, hosts); err != nil {
				return err
			}
			continue
		}
		var items []delivery.Item
		for _, h := range hosts {
			items = append(items, delivery.Item{ID: h.settings.ID, ContentID: h.contentID})
		}
		x.UI.Command(fmt.Sprintf("POST %s/v1/check   # %d host(s)", strings.TrimRight(base, "/"), len(items)))
		c, err := r.storeOf(base)
		var changed, unknown []string
		if err == nil {
			changed, unknown, err = c.Check(x.Context, items)
		}
		if err != nil {
			if x.Context.Err() != nil || errors.Is(err, engine.ErrStopped) {
				return err
			}
			for _, h := range hosts {
				r.fail(h, fmt.Errorf("asking %s: %w", base, err))
			}
			continue
		}
		n := 0
		for _, h := range hosts {
			switch {
			case slices.Contains(unknown, h.settings.ID) && r.ci:
				r.skip(h, "its store has no version of its id yet; the maintainer's deliver uploads the first")
			case slices.Contains(unknown, h.settings.ID), slices.Contains(changed, h.settings.ID):
				h.upload = true
				n++
			default:
				h.outcome = "unchanged"
			}
		}
		x.UI.OK(fmt.Sprintf("%s: %d of %d changed", base, n, len(hosts)))
	}
	return nil
}

// uploadAll builds, encrypts and uploads the bundle of each host that
// changed.
func (r *deliveryRun) uploadAll() error {
	x := r.x
	var hosts []*deliveryHost
	for _, h := range r.live() {
		if h.upload {
			hosts = append(hosts, h)
		}
	}
	if len(hosts) == 0 {
		x.UI.OK("no host's bundle changed")
		return nil
	}
	for _, h := range hosts {
		body, err := r.build(h)
		if err != nil {
			if x.Context.Err() != nil || errors.Is(err, engine.ErrStopped) {
				return err
			}
			r.fail(h, err)
			continue
		}
		if delivery.IsOCI(h.settings.URL) {
			if err := r.pushOCI(h, body); err != nil {
				return err
			}
			continue
		}
		c, err := r.storeOf(h.settings.URL)
		if err != nil {
			r.fail(h, err)
			continue
		}
		x.UI.Command(fmt.Sprintf("PUT %s/v1/upload/%s   # %d bytes, content id %s", c.Base, h.settings.ID, len(body), h.contentID))
		if ok, err := x.Approve("Upload " + h.name + "'s bundle?"); !ok || err != nil {
			return err
		}
		seq, err := c.Upload(x.Context, h.settings.ID, body, h.contentID, h.tag.Tagger)
		if err != nil {
			if x.Context.Err() != nil {
				return err
			}
			r.fail(h, fmt.Errorf("uploading to %s: %w", c.Base, err))
			continue
		}
		if seq == 0 {
			h.outcome = "unchanged"
			x.UI.OK(h.name + ": the store has this content already")
			continue
		}
		h.outcome, h.seq, h.size = "delivered", seq, int64(len(body))
		x.UI.OK(fmt.Sprintf("%s: version %d, %d bytes", h.name, seq, len(body)))
	}
	return nil
}

func (r *deliveryRun) cleanup() {
	for _, c := range r.cleanups {
		c()
	}
	r.cleanups = nil
}

// build makes h's bundle in a fresh bare repository, with exactly its refs and
// their full history, checks it, and encrypts it to the host. It returns the
// encrypted file.
func (r *deliveryRun) build(h *deliveryHost) ([]byte, error) {
	x := r.x
	for _, dir := range []string{r.flake, h.repo} {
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
	inventory, err := filepath.Abs(r.flake)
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
		_, err := gitRead(bare, append([]string{"-c", "fetch.fsckObjects=true", "-c", "gpg.format=ssh", "fetch", "-q", "--no-tags", from}, refspecs...)...).
			OK("fetched from " + from).Run(x)
		return err
	}
	if err := fetch(inventory, "refs/remotes/origin/host/"+h.name+":"+delivery.ConfigRef,
		"refs/fleet/delivery/"+h.name+":"+delivery.TagsRef+delivery.TagPrefix+h.name); err != nil {
		return nil, err
	}
	specs := []string{"refs/remotes/origin/host/" + h.name + ":" + delivery.SecretsRef}
	for _, u := range h.users {
		specs = append(specs, "refs/remotes/origin/user/"+u.User+":"+delivery.UsersRef+u.User)
	}
	if err := fetch(secretsRepo, specs...); err != nil {
		return nil, err
	}
	want := r.refsOf(h)
	var names []string
	for ref := range want {
		names = append(names, ref)
	}
	sort.Strings(names)
	if _, err := gitRead(bare, append([]string{"bundle", "create", "-q", file}, names...)...).OK("bundled " + strconv.Itoa(len(names)) + " refs").Run(x); err != nil {
		return nil, err
	}
	if _, err := gitRead(bare, "bundle", "verify", "-q", file).OK("the bundle checks").Run(x); err != nil {
		return nil, err
	}
	res, err := gitRead(bare, "bundle", "list-heads", file).OK("listed its refs").Run(x)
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
	return r.seal(h, file)
}

// seal encrypts the bundle at file to h alone, padded (internal/delivery,
// pad.go): the line fleetmgr-delivery-v1 <length>, the bundle, then zeros up
// to its padded size. When that would make the file larger than the host
// takes (conf.fleet.delivery.maxBytes), it is sealed without the zeros; when
// even that is, the host would refuse it, and so does this.
func (r *deliveryRun) seal(h *deliveryHost, file string) ([]byte, error) {
	x := r.x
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
func (r *deliveryRun) report() error {
	x := r.x
	skipped, failed := 0, 0
	var lines []string
	for _, h := range r.hosts {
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
			line := h.name + ": left to the inventory's workflow, started on " + r.workflowRepo
			if h.leaving {
				line += ", for its last delivery: it moves back to the forge"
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
		return fmt.Errorf("%d of %d hosts failed", failed, len(r.hosts))
	case skipped > 0:
		return &ExitError{Code: 2, Err: fmt.Errorf("%d of %d hosts were skipped", skipped, len(r.hosts))}
	}
	return nil
}

// ExitError ends fleetmgr with an exit status of its own.
type ExitError struct {
	Code int
	Err  error
}

func (e *ExitError) Error() string { return e.Err.Error() }
func (e *ExitError) Unwrap() error { return e.Err }

// ExitCode is the status fleetmgr exits with.
func (e *ExitError) ExitCode() int { return e.Code }

// deliverHosts is the whole of deliver from Go, for publish: the manifests,
// the check, the uploads and the lines, for hosts already chosen.
func (r *deliveryRun) deliverHosts() error {
	if err := r.fetchAll(); err != nil {
		return err
	}
	if err := r.manifests(); err != nil {
		return err
	}
	if err := r.checkStores(); err != nil {
		return err
	}
	if err := r.uploadAll(); err != nil {
		return err
	}
	if err := r.startWorkflow(); err != nil {
		return err
	}
	return r.report()
}
