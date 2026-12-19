package flows

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/engine"
	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/fleetmgr"
	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/gitrepo"
	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/run"
	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/secrets"
	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/trust"
)

// The key that signs your commits changes the way support's does: the new
// key is added beside the old one, used once it is trusted everywhere, and
// the old one is removed last, so that no commit you sign is ever refused.
//
// Two lists trust it. The inventory's fleet/allowed_signers is the one
// hosts check the commits they fetch against, the inventory's and the
// secrets repository's, in the configuration they run: a host takes a new
// key only once it runs a configuration that lists it. fleet-manager's
// fleet/allowed_signers lists the keys that sign its own commits, which a pin
// checks one by one. Your own copy of each list (fleetmgr trust) is what
// fleetmgr checks against on this machine.
//
// signing-key add changes the inventory's list in a commit signed by your
// current key, pushes and publishes it, and updates your copy; fleet-manager's
// list changes through a branch and a pull request you merge, and your copy
// of it with fleetmgr repo sync once it is merged. signing-key use switches
// your clones and checkouts to the new key once both copies list it and
// every host runs a configuration that does. signing-key remove takes a key
// out of both lists, never the last one and never one a checkout still signs
// with.

// signingKeys is what a run of signing-key add, use or remove finds, step by
// step: each step is a method, and what one finds for the steps after it is a
// field.
type signingKeys struct {
	keyType    string // the type of the key's public half, "" while the key is not there
	keyBlob    string // its key, base64
	keyFp      string // its fingerprint
	signerLine string // its line for the signers files, once there is a label
	fmMain     string // the commit of fleet-manager's main the change is cut from
	committed  bool   // the change to the inventory's list is committed
}

// fleetManagerURL is fleet-manager's address: a checkout given as
// fleet-manager's must fetch from it, and your copy of its keys is kept by
// it. Tests change it.
var fleetManagerURL = fleetmgr.UpstreamURL

var signingKindInput = engine.Input{Name: "kind", Prompt: "Kind of new key",
	Help: "hardware (a FIDO2 security key: a touch for every commit, its PIN when you load it into your agent), " +
		"software (Ed25519, with a passphrase) or pq (post-quantum, ML-DSA-44 with Ed25519, with a passphrase); hardware by default",
	Pattern: `^(hardware|software|pq)$`, Default: func(*engine.Ctx) (string, error) { return "hardware", nil }}

var signerLabelInput = engine.Input{Name: "label", Prompt: "Label for the key in the signers files",
	Help: "Free text that git does not compare with anything, in one word, such as your forge's noreply address; " +
		"the inventory checkout's user.email by default",
	Pattern: `^[^\s"#]+$`,
	Default: func(x *engine.Ctx) (string, error) {
		if v, err := engine.Silently(x, nil, "git", "-C", x.Value("flake"), "config", "user.email"); err == nil && v != "" {
			return v, nil
		}
		return "maintainer", nil
	}}

var fleetManagerInput = engine.Input{Name: "fleet-manager", Prompt: "Your checkout of fleet-manager", Optional: true,
	Help: "A checkout of fleet-manager, whose fleet/allowed_signers changes too, through a branch and a pull request you merge; " +
		"by default this directory or /etc/nixos, if either is one; none leaves fleet-manager's list as it is",
	Default: func(x *engine.Ctx) (string, error) {
		for _, d := range []string{".", "/etc/nixos"} {
			if fleetManagerCheckout(x, d) == nil {
				return filepath.Abs(d)
			}
		}
		return "", nil
	},
	Resolve: func(x *engine.Ctx, v string) (string, error) {
		if v == "" {
			return "", nil
		}
		abs, err := filepath.Abs(v)
		if err != nil {
			return "", err
		}
		return abs, fleetManagerCheckout(x, abs)
	}}

// fleetManagerCheckout says why dir is not a checkout of fleet-manager, or
// nil if it is one: it has fleet/allowed_signers and fetches from
// fleet-manager's address.
func fleetManagerCheckout(x *engine.Ctx, dir string) error {
	if !fileExists(filepath.Join(dir, "fleet", "allowed_signers")) {
		return fmt.Errorf("%s has no fleet/allowed_signers, so it is not a checkout of fleet-manager", dir)
	}
	origin, err := engine.Silently(x, nil, "git", "-C", dir, "remote", "get-url", "origin")
	if err != nil || origin == "" {
		return fmt.Errorf("%s has no origin", dir)
	}
	a, err1 := trust.RepoID(origin)
	b, err2 := trust.RepoID(fleetManagerURL)
	if err1 != nil || err2 != nil || !strings.EqualFold(a, b) {
		return fmt.Errorf("%s fetches %s, not fleet-manager (%s)", dir, origin, fleetManagerURL)
	}
	return nil
}

// SigningKeyAdd makes a signing key and has both lists trust it.
var SigningKeyAdd = &engine.Flow{
	Path:  []string{"signing-key", "add"},
	Title: "Add a new key to sign commits with",
	Short: "Make a key that signs commits, and have the inventory and fleet-manager trust it beside your current one",
	Long: "Hosts build only commits signed by a key in the inventory's fleet/allowed_signers, as\n" +
		"the configuration they run has it, and pins take only fleet-manager commits signed by\n" +
		"a key in fleet-manager's. This makes a new key, unless the file is there: on a hardware\n" +
		"security key (a touch for every commit, and its PIN when you load it into your agent), or\n" +
		"a software key with a passphrase, classic (Ed25519) or post-quantum (ML-DSA-44 with\n" +
		"Ed25519). It adds the key to the inventory's list, beside the keys there, checks that\n" +
		"every host reads that list, and commits, signed with your current key. It pushes the\n" +
		"commit, publishes every host's branch, and updates your own copy of the inventory's keys.\n" +
		"With --fleet-manager it also adds the key to fleet-manager's list, in a commit on top of\n" +
		"its main pushed to a branch of its own, and opens a pull request for you to merge (through\n" +
		"the forge's API, with FLEETMGR_FORGE_TOKEN set); nothing is pushed to fleet-manager's main.\n" +
		"Your current key keeps signing until fleetmgr signing-key use, which waits until every host\n" +
		"runs the new list.\n" +
		"A hardware key is loaded into your agent by you (ssh-add -K), and its handle file is\n" +
		"deleted once your agent holds it: fleetmgr never loads a key into your agent.",
	Example: "  fleetmgr signing-key add --key ~/.ssh/fleet_signing_yubikey --kind hardware --flake inventory --fleet-manager ~/src/fleet-manager\n" +
		"  fleetmgr signing-key add --key ~/.ssh/fleet_signing_pq --kind pq --flake inventory",
	Inputs: []engine.Input{
		fleetmgr.FlakeInput,
		{Name: "key", Prompt: "Where the new key goes", Help: "A private key file; made unless it, or its .pub, is there"},
		signingKindInput,
		signerLabelInput,
		fleetManagerInput,
		syncInput,
		deliveryRepoInput,
	},
	Needs: []string{"git", "nix", "ssh-keygen", "ssh-add"},
	Steps: []engine.Step{
		cloneSync,
		signersCheck,
		checkSignersInventoryStep,
		checkFleetManagerStep,
		pinCheckStep("kind"),
		makeKeyStepFor("signing", "key", "kind",
			"A hardware key keeps its private half on the security key: making it asks for the PIN and a touch, and every signature for a touch. "+
				"A software key gets a passphrase."),
		{
			Title: "Load the new key into your agent",
			Why: "Signing then takes a touch, with the PIN asked once, when you load it. The handle file goes: with the security key and a touch it signs " +
				"without the PIN. fleetmgr never loads a key into your agent, nor picks how long your agent keeps it.",
			When: func(x *engine.Ctx) (bool, string) {
				if !isHandleFile(x.Value("key")) {
					return false, "not a handle file of a key on a security key"
				}
				return true, ""
			},
			Do: engine.Documented(func(x *engine.Ctx) error { return loadHandle(x, "key", "signs commits", nil) }, engine.Cmd("ssh-add", "-L")),
		},
		{
			Title: "Add the key to the inventory's list",
			Why: "Beside the keys there, in fleet/allowed_signers. Every host's configuration must read that file, which is checked by evaluating them. " +
				"The commit is signed with your current key, which the hosts trust already.",
			Do: engine.Func(func(x *engine.Ctx) error { return engine.State[signingKeys](x).changeInventorySigners(x, true) }),
		},
		pushSignersStep(", with the new key"),
		trustSignersCopyStep,
		publishSignersStep,
		deliverPublishedStep,
		syncPublishedStep,
		{
			Title: "Propose the key to fleet-manager",
			Why: "fleet-manager's own list changes through a pull request you merge, never by a push to its main: a commit on top of its main, in a worktree of its own, " +
				"signed with your current key and pushed to a branch of its own.",
			When: fleetManagerGiven,
			Do:   engine.Func(func(x *engine.Ctx) error { return engine.State[signingKeys](x).proposeFleetManagerSigners(x, true) }),
		},
		{
			Title: "Next",
			Why:   "Your current key signs until you switch, once the new key is trusted everywhere.",
			Do: engine.Show("Every host takes the new list at its next sync (fleetmgr host sync <host>, or --sync here). Once each host\n" +
				"runs it, and fleet-manager's list has the key (merge the pull request, then run fleetmgr repo sync), sign with it:\n" +
				"  fleetmgr signing-key use --key {{.key}} --flake {{.flake_given}}\n" +
				"Your current key stays trusted until you remove it, after that: fleetmgr signing-key remove."),
		},
	},
}

// checkSignersInventoryStep checks the inventory checkout a change to its
// list is committed on, as host new does, and reads its layout.
var checkSignersInventoryStep = engine.Step{
	Title: "Check the inventory",
	Why: "The change to its fleet/allowed_signers is a commit on top of its main, so the checkout must be clean, level with origin's main, " +
		"and that commit signed by a key you trust.",
	Required: true,
	Do: engine.Func(func(x *engine.Ctx) error {
		if err := checkInventoryCheckout(x); err != nil {
			return err
		}
		if !fileExists(filepath.Join(x.Value("flake"), "fleet", "allowed_signers")) {
			return errors.New(x.Value("flake") + " has no fleet/allowed_signers")
		}
		_, branches, err := inventoryLayout(x)
		if err != nil {
			return err
		}
		x.Values["imp_host_branches"] = fmt.Sprint(branches)
		return engine.State[signingKeys](x).readSigningKey(x)
	}),
}

// readSigningKey reads the public half of the key in the value key, if it
// is there yet: its type, key, fingerprint and the signers line for it.
func (self *signingKeys) readSigningKey(x *engine.Ctx) error {
	pub := pubOf(x.Value("key"))
	data, err := os.ReadFile(pub)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	t, blob, err := trust.PublicKey(string(data))
	if err != nil {
		return fmt.Errorf("%s: %w", pub, err)
	}
	fp, err := fingerprint(string(data))
	if err != nil {
		return err
	}
	self.keyType, self.keyBlob, self.keyFp = t, blob, fp
	if x.Value("label") != "" {
		line, err := trust.SignerLine(x.Value("label"), string(data))
		if err != nil {
			return err
		}
		self.signerLine = line
	}
	return nil
}

var checkFleetManagerStep = engine.Step{
	Title: "Check your checkout of fleet-manager",
	Why: "Its list changes in a commit cut from origin's main, which must be signed by a key you trust and on the line of the main you trusted: " +
		"you sign the commit on top of it.",
	When: fleetManagerGiven,
	Do:   engine.Func(engine.Method((*signingKeys).checkFleetManagerMain)),
}

func fleetManagerGiven(x *engine.Ctx) (bool, string) {
	if x.Value("fleet-manager") == "" {
		return false, "no checkout of fleet-manager given (--fleet-manager): its list stays as it is"
	}
	return true, ""
}

func (self *signingKeys) checkFleetManagerMain(x *engine.Ctx) error {
	fm := x.Value("fleet-manager")
	if _, err := engine.Cmd("git", "-C", fm, "fetch", "-q", "origin", "+refs/heads/main:refs/remotes/origin/main").
		ReadOnly().Quiet().OK("fetched fleet-manager's main").Run(x); err != nil {
		return err
	}
	main, err := fleetmgr.CommitOf(x, fm, "refs/remotes/origin/main")
	if err != nil {
		return err
	}
	self.fmMain = main
	copyPath, _, err := trust.Signers(fleetManagerURL)
	if errors.Is(err, trust.ErrNoSignersCopy) {
		return errors.New("you trust no keys for fleet-manager yet, so its main cannot be checked: run fleetmgr repo add " +
			"(with no address it adds fleet-manager), or leave --fleet-manager out")
	}
	if err != nil {
		return err
	}
	if _, err := fleetmgr.GitRead(fm, gitrepo.VerifyCommit(copyPath, main)...).
		Explain(func(engine.Result) string {
			return "fleet-manager's main, " + gitrepo.Short(main) + ", is not signed by a key you trust (" + copyPath + "), so nothing is cut from it"
		}).OK("fleet-manager's main, " + gitrepo.Short(main) + ", is signed by a key you trust").Run(x); err != nil {
		return err
	}
	return fleetmgr.CheckTrustedLine(x, fm, fleetManagerURL, "main", main)
}

// changeInventorySigners adds the key to the inventory's fleet/allowed_signers,
// or takes it out, checks that every host's configuration reads the file as
// changed, and commits it. A list that has the key already, or does not have
// it, is left as it is.
func (self *signingKeys) changeInventorySigners(x *engine.Ctx, adding bool) error {
	if err := self.readSigningKey(x); err != nil {
		return err
	}
	path := filepath.Join(x.Value("flake"), "fleet", "allowed_signers")
	t, blob := self.keyType, self.keyBlob
	if t == "" {
		if x.Options.DryRun {
			x.UI.Skip("dry run: the key is not made, so it is not added")
			return nil
		}
		return errors.New(pubOf(x.Value("key")) + " is not there")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	keys, err := trust.ParseSigners(data)
	if err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	listed := trust.HasKey(keys, t, blob)
	var changed []byte
	var subject, body string
	switch {
	case adding && listed:
		x.UI.OK("the inventory's list has the key already, " + self.keyFp)
		return nil
	case !adding && !listed:
		x.UI.OK("the inventory's list does not have the key, " + self.keyFp)
		return nil
	case adding:
		x.UI.Text("  " + self.signerLine)
		changed = trust.WithSigner(data, self.signerLine)
		subject = "feat(fleet): trust " + x.Value("label") + "'s new signing key"
		body = "Adds " + t + " " + self.keyFp + " beside the keys there. Written by fleetmgr signing-key add, signed with a key the hosts trust already."
	default:
		var n int
		changed, n = trust.WithoutSigner(data, t, blob)
		x.UI.Text(fmt.Sprintf("  - %s %s (%d line(s))", t, self.keyFp, n))
		subject = "feat(fleet): no longer trust a signing key"
		body = "Removes " + t + " " + self.keyFp + ". Written by fleetmgr signing-key remove, signed with a key that stays."
	}
	if x.Options.DryRun {
		x.UI.Skip("dry run: " + path + " is not changed")
		return nil
	}
	if err := secrets.RestoreOnStop(x, "{{.flake}}", "fleet/allowed_signers"); err != nil {
		return err
	}
	if err := os.WriteFile(path, changed, 0o644); err != nil {
		return err
	}
	if err := checkHostsListKey(x, t, blob, adding); err != nil {
		return err
	}
	// Only this file, whatever else is staged.
	if _, err := engine.Cmd("git", "-C", "{{.flake}}", "commit", "-q", "-m", subject, "-m", body, "--", "fleet/allowed_signers").
		OK("committed: " + subject).Run(x); err != nil {
		return err
	}
	x.Settled()
	self.committed = true
	x.Kept("push signers", notPushed(subject))
	return nil
}

// hostSignersExpr is, for each host of the inventory, the text of the
// signers file its configuration checks commits against, or null.
const hostSignersExpr = `cs: builtins.mapAttrs (_: c: let f = c.config.conf.fleet.signing.allowedSignersFile; in if f == null then null else builtins.readFile f) cs`

// checkHostsListKey evaluates every host and checks that the signers file
// its configuration reads has the key (want) or not: each must read the
// inventory's file, which was just changed.
func checkHostsListKey(x *engine.Ctx, t, blob string, want bool) error {
	res, err := engine.Cmd("nix", "eval", "--json", "{{.flake}}#nixosConfigurations", "--apply", hostSignersExpr).
		ReadOnly().Quiet().OK("read each host's signers file").Run(x)
	if err != nil {
		return err
	}
	var files map[string]*string
	if err := json.Unmarshal([]byte(res.Stdout), &files); err != nil {
		return fmt.Errorf("the hosts' signers files: %w", err)
	}
	hosts := slices.Sorted(maps.Keys(files))
	var wrong []string
	checked := 0
	for _, h := range hosts {
		if files[h] == nil {
			x.UI.Note(h + " sets no conf.fleet.signing.allowedSignersFile, so it checks no signatures")
			continue
		}
		keys, err := trust.ParseSigners([]byte(*files[h]))
		if err != nil || trust.HasKey(keys, t, blob) != want {
			wrong = append(wrong, h)
			continue
		}
		checked++
	}
	if len(wrong) > 0 {
		return fmt.Errorf("the signers file of %s is not the inventory's fleet/allowed_signers, so the change would not reach it: "+
			"set its conf.fleet.signing.allowedSignersFile to the path of the inventory's file", strings.Join(wrong, ", "))
	}
	x.UI.OK(fmt.Sprintf("each host that checks signatures reads the inventory's list (%d)", checked))
	return nil
}

// pushSignersStep pushes the inventory's main once a step before committed
// a change to its list; what says which, for the title.
func pushSignersStep(what string) engine.Step {
	return engine.Step{
		Title: "Push the inventory" + what,
		Why:   "Puts the commit on origin's main, once it checks that a key you trust signed it, as hosts check. A push that is not a fast-forward is refused: then someone else pushed first. What you push is the commit you trust on main from then on.",
		When:  signersCommitted,
		Do: engine.Func(func(x *engine.Ctx) error {
			commit, err := pushInventoryMain(x)
			if err != nil {
				return err
			}
			if x.Options.DryRun {
				return nil
			}
			x.Kept("push signers", "")
			return trust.WriteTrusted(x.Value("inv_origin"), "main", commit)
		}),
	}
}

func signersCommitted(x *engine.Ctx) (bool, string) {
	switch {
	case engine.State[signingKeys](x).committed:
		return true, ""
	case x.Options.DryRun:
		return false, "dry run: nothing is committed"
	}
	return false, "the inventory's list did not change"
}

// trustSignersCopyStep takes the inventory's list as it is now into your
// copy of its keys, as fleetmgr trust signers does: only through a commit
// signed by a key the copy has already.
var trustSignersCopyStep = engine.Step{
	Title: "Update your copy of the inventory's keys",
	Why: "fleetmgr checks the inventory's commits against your own copy of its keys, which takes the change as fleetmgr trust signers does: " +
		"the commit that made it must be signed by a key the copy has already.",
	Do: engine.Func(func(x *engine.Ctx) error {
		if err := readCheckoutSigners(x); err != nil {
			return err
		}
		return keepSignersCopy(x)
	}),
}

var publishSignersStep = engine.Step{
	Title: "Publish every host's branch",
	Why:   "Each host fetches its own branch, host/<name>, which holds fleet/. Branches whose files did not change get no commit.",
	When: func(x *engine.Ctx) (bool, string) {
		if x.Value("imp_host_branches") != "true" {
			return false, fetchesMain
		}
		return true, ""
	},
	Do: engine.Func(func(x *engine.Ctx) error {
		if x.Options.DryRun {
			x.UI.Skip("dry run: each host's branch is cut and pushed once the change is on main")
			return nil
		}
		return publishHosts(x)
	}),
}

var branchUnsafe = regexp.MustCompile(`[^A-Za-z0-9]+`)

// signersBranch names the branch of fleet-manager that adds or removes the
// key with the fingerprint fp.
func signersBranch(adding bool, fp string) string {
	id := branchUnsafe.ReplaceAllString(strings.TrimPrefix(fp, "SHA256:"), "")
	if len(id) > 12 {
		id = id[:12]
	}
	if adding {
		return "signing-key/add-" + id
	}
	return "signing-key/remove-" + id
}

// proposeFleetManagerSigners proposes the change to fleet-manager's list: a
// commit on top of the main checkFleetManagerMain checked, in a worktree of
// its own, pushed to a branch of its own, and a pull request. Nothing is
// pushed to main, and your checkout is not touched.
func (self *signingKeys) proposeFleetManagerSigners(x *engine.Ctx, adding bool) error {
	if err := self.readSigningKey(x); err != nil {
		return err
	}
	fm, main := x.Value("fleet-manager"), self.fmMain
	t, blob := self.keyType, self.keyBlob
	if t == "" {
		if x.Options.DryRun {
			x.UI.Skip("dry run: the key is not made, so nothing is proposed")
			return nil
		}
		return errors.New(pubOf(x.Value("key")) + " is not there")
	}
	res, err := fleetmgr.GitIn(x, fm, "show", main+":fleet/allowed_signers")
	if err != nil {
		return fmt.Errorf("fleet-manager's main, %s, has no fleet/allowed_signers: %w", gitrepo.Short(main), err)
	}
	data := []byte(res.Stdout)
	keys, err := trust.ParseSigners(data)
	if err != nil {
		return fmt.Errorf("fleet-manager's fleet/allowed_signers: %w", err)
	}
	listed := trust.HasKey(keys, t, blob)
	if adding == listed {
		if adding {
			x.UI.OK("fleet-manager's main lists the key already")
		} else {
			x.UI.OK("fleet-manager's main does not list the key")
		}
		return nil
	}
	var changed []byte
	var subject, body string
	if adding {
		changed = trust.WithSigner(data, self.signerLine)
		subject = "feat(fleet): trust " + x.Value("label") + "'s new signing key"
		body = "Adds " + t + " " + self.keyFp + " to fleet/allowed_signers, beside the keys there. Written by fleetmgr signing-key add, signed with a key already trusted."
	} else {
		changed, _ = trust.WithoutSigner(data, t, blob)
		if left, _ := trust.ParseSigners(changed); len(left) == 0 {
			return errors.New("it is the last key in fleet-manager's fleet/allowed_signers, which is never removed")
		}
		subject = "feat(fleet): no longer trust a signing key"
		body = "Removes " + t + " " + self.keyFp + " from fleet/allowed_signers. Written by fleetmgr signing-key remove, signed with a key that stays."
	}
	branch := signersBranch(adding, self.keyFp)
	if out, _ := engine.Silently(x, nil, "git", "-C", fm, "ls-remote", "--heads", "origin", "refs/heads/"+branch); out != "" {
		x.UI.OK("origin has the branch " + branch + " already: merge its pull request")
		return nil
	}
	if x.Options.DryRun {
		x.UI.Skip("dry run: a commit on " + gitrepo.Short(main) + " would be pushed to " + branch + ", with a pull request")
		return nil
	}
	dir, err := os.MkdirTemp("", "fleetmgr-signers-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	wt := filepath.Join(dir, "fleet-manager")
	if _, err := engine.Cmd("git", "-C", fm, "worktree", "add", "-q", "--detach", wt, main).
		OK("a worktree of fleet-manager at " + gitrepo.Short(main)).Run(x); err != nil {
		return err
	}
	defer func() { _, _ = engine.Silently(x, nil, "git", "-C", fm, "worktree", "remove", "--force", wt) }()
	if err := os.WriteFile(filepath.Join(wt, "fleet", "allowed_signers"), changed, 0o644); err != nil {
		return err
	}
	if _, err := engine.Cmd("git", "-C", wt, "commit", "-q", "-m", subject, "-m", body, "--", "fleet/allowed_signers").
		OK("committed: " + subject).Run(x); err != nil {
		return err
	}
	if _, err := engine.Cmd("git", "-C", wt, "push", "origin", "HEAD:refs/heads/"+branch).OK("pushed " + branch).Run(x); err != nil {
		return err
	}
	return openPullRequest(x, fm, branch, subject, body+"\n\nMerge it on your own machine (git merge --ff-only, then push), which keeps the signature; GitHub's merge buttons drop it.")
}

// openPullRequest opens a pull request from branch to main of the
// repository the checkout fm fetches from, when the tools can ask its forge
// (forgeOf), or says where to open it.
func openPullRequest(x *engine.Ctx, fm, branch, title, body string) error {
	origin, _ := engine.Silently(x, nil, "git", "-C", fm, "remote", "get-url", "origin")
	repo, f := askableForge(x, origin)
	if f != nil {
		err := f.OpenPullRequest(x.Context, repo, "main", branch, title, body)
		if errors.Is(err, run.ErrNotRun) {
			return nil
		}
		if err == nil {
			x.UI.OK("opened the pull request; merge it on your own machine, which keeps the signature")
		}
		return err
	}
	if repo.OnGitHub() {
		x.UI.Note("Open a pull request from " + branch + " to main: https://github.com/" + repo.Slug() + "/compare/main..." + branch +
			". Merge it on your own machine (git merge --ff-only, then push), which keeps the signature.")
		return nil
	}
	x.UI.Note("Have the branch " + branch + " of " + origin + " merged into main, on your own machine (git merge --ff-only, then push), which keeps the signature.")
	return nil
}

var checkoutsInput = engine.Input{Name: "checkout", Prompt: "Other checkouts of yours", Many: true, Optional: true,
	Help: "Another checkout whose commits you sign, such as your secrets checkout; give --checkout once for each. " +
		"The inventory checkout, fleet-manager's and the tools' own clones are counted already"}

var skipHostInput = engine.Input{Name: "skip-host", Prompt: "Hosts to leave out", Many: true, Optional: true,
	Help: "A host not to check, such as one that does not sync; give it once for each. From then on it refuses every new commit, each signed with the key, " +
		"and cannot fetch the list that has it by itself: it takes a switch at its console, or a new enrollment"}

// SigningKeyUse switches to a key the fleet trusts already.
var SigningKeyUse = &engine.Flow{
	Path:  []string{"signing-key", "use"},
	Title: "Start signing commits with your new key",
	Short: "Sign with a key once both lists and every host trust it: your clones and checkouts are switched to it",
	Long: "A host checks each commit it fetches against the list of the configuration it runs, so\n" +
		"a key it does not have yet would have it refuse your commits until it caught up. This\n" +
		"checks first: that the key signs (a touch, for a key on a security key, which must be in\n" +
		"your agent), that your copies of the inventory's and fleet-manager's keys have it and\n" +
		"the inventory's main lists it, and that every host runs a configuration whose list has\n" +
		"it, by reading the commit each runs over SSH and its fleet/allowed_signers. A host that\n" +
		"does not is named, and nothing changes. Then it sets the key as user.signingKey in the\n" +
		"tools' own clones, the inventory checkout, fleet-manager's checkout and the checkouts\n" +
		"you give, each only if it signs its commits already and the keys it checks signatures\n" +
		"against have the new key. setup and repo add take the key the clones sign with from\n" +
		"then on. The old key stays trusted until fleetmgr signing-key remove.",
	Example: "  fleetmgr signing-key use --key ~/.ssh/fleet_signing_yubikey --flake inventory --fleet-manager ~/src/fleet-manager\n" +
		"  fleetmgr signing-key use --key ~/.ssh/fleet_signing_pq --flake inventory --checkout ~/src/secrets --skip-host laptop3",
	Inputs: []engine.Input{
		fleetmgr.FlakeInput,
		{Name: "key", Prompt: "The key to sign with", Help: "Its private key file, or the .pub of a key your agent holds"},
		fleetManagerInput,
		checkoutsInput,
		skipHostInput,
	},
	Needs: []string{"git", "nix", "ssh", "ssh-keygen", "ssh-add"},
	Steps: []engine.Step{
		cloneSync,
		signersCheck,
		{
			Title:    "Check the key signs",
			Why:      "A test signature, checked with the key: a key on a security key asks for a touch, and must be in your agent once its handle file is gone.",
			Required: true,
			Do:       engine.Func(engine.Method((*signingKeys).checkKeySigns)),
		},
		{
			Title:    "Check your copies of the lists have it",
			Why:      "fleetmgr checks commits against your own copies of the keys: the inventory's, which must be on its main too, and fleet-manager's, if you keep one.",
			Required: true,
			Do:       engine.Func(engine.Method((*signingKeys).checkCopiesHaveKey)),
		},
		{
			Title: "Check every host runs a list that has it",
			Why: "A host checks a new commit against the list of the configuration it runs, not the one it fetches: " +
				"each host's running commit is read over SSH, and its fleet/allowed_signers must have the key.",
			Required: true,
			Do:       engine.Func(engine.Method((*signingKeys).checkHostsRunKey)),
		},
		{
			Title: "Sign with it",
			Why: "user.signingKey in each clone and checkout that signs its commits, once the keys it checks signatures against have the new one. " +
				"Nothing else changes: the old key stays trusted.",
			Do: engine.Func(engine.Method((*signingKeys).switchSigningKey)),
		},
		{
			Title: "Next",
			Why:   "The old key is trusted until you remove it.",
			Do: engine.Show("Your commits are signed with {{.key_pub}} from now on. Once you no longer need the old key, take it out of both lists:\n" +
				"  fleetmgr signing-key remove --key <old key>.pub --flake {{.flake}}"),
		},
	},
}

// checkKeySigns signs a message with the key in the value key, as git
// does (ssh-keygen -Y sign with its .pub, which takes the private half from
// your agent or the file beside it), and checks the signature with the key.
func (self *signingKeys) checkKeySigns(x *engine.Ctx) error {
	if err := self.readSigningKey(x); err != nil {
		return err
	}
	pub, err := filepath.Abs(pubOf(x.Value("key")))
	if err != nil {
		return err
	}
	if self.keyType == "" {
		return errors.New(pub + " is not there")
	}
	x.Values["key_pub"] = pub
	line, _ := os.ReadFile(pub)
	priv := strings.TrimSuffix(pub, ".pub")
	if !fileExists(priv) && !agentHolds(x, string(line)) {
		if strings.HasPrefix(self.keyType, "sk-") {
			return errors.New("the key is on a security key and not in your agent. " + fleetmgr.LoadHint)
		}
		return errors.New("neither " + priv + " nor your agent holds the key's private half")
	}
	if x.Options.DryRun {
		x.UI.Skip("dry run: no test signature")
		return nil
	}
	dir, err := os.MkdirTemp("", "fleetmgr-signing-key-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	msg, signers := filepath.Join(dir, "message"), filepath.Join(dir, "allowed_signers")
	if err := os.WriteFile(msg, []byte("fleetmgr signing-key use: a test signature\n"), 0o600); err != nil {
		return err
	}
	if err := os.WriteFile(signers, []byte(`fleetmgr namespaces="git" `+self.keyType+" "+self.keyBlob+"\n"), 0o600); err != nil {
		return err
	}
	if _, err := engine.Cmd("ssh-keygen", "-Y", "sign", "-n", "git", "-f", pub, msg).ReadOnly().Interactive().OK("signed a test message").Run(x); err != nil {
		return err
	}
	_, err = engine.Cmd("sh", "-c", `ssh-keygen -Y verify -f "$1" -I fleetmgr -n git -s "$2" < "$3"`, "sh", signers, msg+".sig", msg).
		ReadOnly().Quiet().OK("the signature checks out with " + self.keyFp).Run(x)
	return err
}

// checkCopiesHaveKey checks your copies of the inventory's and
// fleet-manager's keys, and the inventory's main, have the key.
func (self *signingKeys) checkCopiesHaveKey(x *engine.Ctx) error {
	flake, t, blob := x.Value("flake"), self.keyType, self.keyBlob
	origin, err := engine.Silently(x, nil, "git", "-C", flake, "remote", "get-url", "origin")
	if err != nil || origin == "" {
		return fmt.Errorf("%s has no origin, so which inventory it is is not known", flake)
	}
	x.Values["inv_origin"] = origin
	copyPath, keys, err := trust.Signers(origin)
	if errors.Is(err, trust.ErrNoSignersCopy) {
		return fmt.Errorf("you trust no keys for the inventory yet: run fleetmgr trust signers --flake %s", flake)
	}
	if err != nil {
		return err
	}
	if !trust.HasKey(keys, t, blob) {
		return fmt.Errorf("your copy of the inventory's keys, %s, does not have it: run fleetmgr signing-key add first", copyPath)
	}
	x.UI.OK("your copy of the inventory's keys has it")
	if _, err := engine.Cmd("git", "-C", flake, "fetch", "-q", "origin", "+refs/heads/main:refs/remotes/origin/main").
		ReadOnly().Quiet().OK("fetched the inventory's main").Run(x); err != nil {
		return err
	}
	res, err := fleetmgr.GitIn(x, flake, "show", "refs/remotes/origin/main:fleet/allowed_signers")
	main, perr := trust.ParseSigners([]byte(res.Stdout))
	if err != nil || perr != nil || !trust.HasKey(main, t, blob) {
		return errors.New("the inventory's main does not list it: run fleetmgr signing-key add first")
	}
	x.UI.OK("the inventory's main lists it")
	fmCopy, fmKeys, err := trust.Signers(fleetManagerURL)
	switch {
	case errors.Is(err, trust.ErrNoSignersCopy):
		x.UI.Note("You trust no keys for fleet-manager, so its list is not checked.")
	case err != nil:
		return err
	case !trust.HasKey(fmKeys, t, blob):
		return fmt.Errorf("your copy of fleet-manager's keys, %s, does not have it yet, and a pin would refuse fleet-manager commits signed with it: "+
			"once fleet-manager's main lists it (merge the pull request signing-key add opened), take it with fleetmgr repo sync", fmCopy)
	default:
		x.UI.OK("your copy of fleet-manager's keys has it")
	}
	return nil
}

// checkHostsRunKey reads the commit each host runs and checks the list in
// it has the key. Hosts named in skip-host are left out, and said so.
func (self *signingKeys) checkHostsRunKey(x *engine.Ctx) error {
	flake, t, blob := x.Value("flake"), self.keyType, self.keyBlob
	hosts, err := fleetmgr.Hosts(x)
	if err != nil {
		return err
	}
	slices.Sort(hosts)
	skip := map[string]bool{}
	for _, h := range strings.Fields(x.Value("skip-host")) {
		skip[h] = true
	}
	if _, err := engine.Cmd("git", "-C", flake, "fetch", "-q", "origin", "+refs/heads/host/*:refs/remotes/origin/host/*").
		ReadOnly().Quiet().OK("fetched the hosts' branches").Run(x); err != nil {
		return err
	}
	saved := map[string]string{}
	for _, k := range []string{"host", "address", "user"} {
		saved[k] = x.Values[k]
	}
	defer func() {
		for k, v := range saved {
			x.Values[k] = v
		}
	}()
	var problems []string
	checked := 0
	for _, h := range hosts {
		if skip[h] {
			x.UI.Note(h + " is left out (--skip-host): it refuses every commit signed with the key, which is every new one, until it runs a list that has it, " +
				"which it cannot fetch by itself: it takes a switch at its console, or a new enrollment.")
			continue
		}
		x.Values["host"], x.Values["address"], x.Values["user"] = h, h, "support"
		rev, err := hostRevision(x)
		if err != nil {
			problems = append(problems, h+": what it runs could not be read ("+err.Error()+")")
			continue
		}
		if _, err := fleetmgr.CommitOf(x, flake, rev); err != nil {
			problems = append(problems, h+" runs "+gitrepo.Short(rev)+", which origin's branches do not have")
			continue
		}
		res, err := fleetmgr.GitIn(x, flake, "show", rev+":fleet/allowed_signers")
		keys, perr := trust.ParseSigners([]byte(res.Stdout))
		if err != nil || perr != nil || !trust.HasKey(keys, t, blob) {
			problems = append(problems, h+" runs "+gitrepo.Short(rev)+", whose list does not have the key yet: sync it (fleetmgr host sync "+h+")")
			continue
		}
		x.UI.OK(h + " runs " + gitrepo.Short(rev) + ", whose list has the key")
		checked++
	}
	for k := range skip {
		if !slices.Contains(hosts, k) {
			problems = append(problems, k+", given to leave out, is not a host of the inventory")
		}
	}
	if len(problems) > 0 {
		return errors.New("not every host would take commits signed with the key, so nothing is changed:\n  " + strings.Join(problems, "\n  ") +
			"\nA host that does not sync can be left out with --skip-host; it then refuses every new commit, and takes a switch at its console to catch up.")
	}
	x.UI.OK(fmt.Sprintf("every host checked runs a list with the key (%d)", checked))
	return nil
}

// signingTargets are the clones and checkouts whose signing key a switch
// changes: the tools' own clones, the inventory checkout, fleet-manager's
// checkout and those given with --checkout, each once.
func signingTargets(x *engine.Ctx) []string {
	var dirs []string
	seen := map[string]bool{}
	addDir := func(d string) {
		if d == "" {
			return
		}
		abs, err := filepath.Abs(d)
		if err != nil || seen[abs] || !fileExists(filepath.Join(abs, ".git")) {
			return
		}
		seen[abs] = true
		dirs = append(dirs, abs)
	}
	addDir(x.Value("flake"))
	addDir(x.Value("fleet-manager"))
	for _, d := range strings.Split(x.Value("checkout"), "\n") {
		addDir(strings.TrimSpace(d))
	}
	var ids []string
	if names, err := fleetmgr.ReadNames(); err == nil {
		for _, id := range names {
			ids = append(ids, id)
		}
	}
	if id, err := trust.RepoID(fleetManagerURL); err == nil {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	for _, id := range ids {
		if clone, err := fleetmgr.ClonePathOfID(id); err == nil {
			addDir(clone)
		}
	}
	return dirs
}

// homePath expands a leading ~/ as git does.
func homePath(p string) string {
	if rest, ok := strings.CutPrefix(p, "~/"); ok {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, rest)
		}
	}
	return p
}

// switchSigningKey sets the key as user.signingKey in each clone and
// checkout that signs its commits, once each checks signatures against keys
// that have it. Any that does not stops the switch before anything changes.
func (self *signingKeys) switchSigningKey(x *engine.Ctx) error {
	pub, t, blob := x.Value("key_pub"), self.keyType, self.keyBlob
	var todo, problems []string
	for _, dir := range signingTargets(x) {
		cur, _ := engine.Silently(x, nil, "git", "-C", dir, "config", "--get", "user.signingKey")
		if cur == "" {
			x.UI.Skip(dir + " does not sign its commits (no user.signingKey), so it is left as it is")
			continue
		}
		if yourSigningKey(x, dir) == blob {
			x.UI.OK(dir + " signs with it already")
			continue
		}
		file, _ := engine.Silently(x, nil, "git", "-C", dir, "config", "--get", "gpg.ssh.allowedSignersFile")
		if file == "" {
			problems = append(problems, dir+" checks signatures against no copy of keys (no gpg.ssh.allowedSignersFile): run fleetmgr trust signers --flake "+dir+" first, or leave it out")
			continue
		}
		data, err := os.ReadFile(homePath(file))
		keys, perr := trust.ParseSigners(data)
		if err != nil || perr != nil || !trust.HasKey(keys, t, blob) {
			problems = append(problems, dir+" checks signatures against "+file+", which does not have the key")
			continue
		}
		todo = append(todo, dir)
	}
	if len(problems) > 0 {
		return errors.New("nothing is switched:\n  " + strings.Join(problems, "\n  "))
	}
	if len(todo) == 0 {
		x.UI.OK("nothing to switch")
		return nil
	}
	x.UI.Text("  " + strings.Join(todo, "\n  "))
	ok, err := x.Approve(fmt.Sprintf("Sign with %s in these %d?", pub, len(todo)))
	if !ok || err != nil {
		return err
	}
	for _, dir := range todo {
		if err := setGitConfig(x, dir, "user.signingKey", pub); err != nil {
			return err
		}
	}
	x.UI.OK(fmt.Sprintf("%d clone(s) and checkout(s) sign with %s", len(todo), pub))
	return nil
}

// signingKeyInUse is the key the tools' clones sign with, as the path of
// its private half (user.signingKey without .pub), or "" when none signs:
// what setup and repo add offer, so that a key signing-key use switched to
// stays.
func signingKeyInUse(x *engine.Ctx) string {
	var ids []string
	if names, err := fleetmgr.ReadNames(); err == nil {
		for _, id := range names {
			ids = append(ids, id)
		}
	}
	slices.Sort(ids)
	if id, err := trust.RepoID(fleetmgr.UpstreamURL); err == nil {
		ids = append([]string{id}, ids...)
	}
	for _, id := range ids {
		clone, err := fleetmgr.ClonePathOfID(id)
		if err != nil || !fileExists(clone) {
			continue
		}
		if k := signingKeyOfCheckout(x, clone); k != "" {
			return k
		}
	}
	return ""
}

// signingKeyOfCheckout is the key a checkout signs with, as the path of its
// private half, or "".
func signingKeyOfCheckout(x *engine.Ctx, dir string) string {
	v, err := engine.Silently(x, nil, "git", "-C", dir, "config", "--get", "user.signingKey")
	if err != nil || v == "" || strings.HasPrefix(v, "key::") {
		return ""
	}
	return strings.TrimSuffix(homePath(v), ".pub")
}

// SigningKeyRemove takes a key out of both lists.
var SigningKeyRemove = &engine.Flow{
	Path:  []string{"signing-key", "remove"},
	Title: "Stop trusting an old signing key",
	Short: "Take a key out of the inventory's and fleet-manager's lists, once nothing you sign with uses it",
	Long: "The last step of changing your signing key, after fleetmgr signing-key use, and the way\n" +
		"to take out a key that is lost or stolen. It refuses a key that one of your clones or\n" +
		"checkouts still signs with, the last key of a list, and a change that would leave out the\n" +
		"key the change itself is signed with. Then it takes the key out of the inventory's\n" +
		"fleet/allowed_signers, checks every host reads that file, commits, signed with the key\n" +
		"you use now, pushes, updates your copy of the inventory's keys and publishes every host's\n" +
		"branch. Hosts refuse the key's commits once they run the new list. With --fleet-manager\n" +
		"it proposes the same for fleet-manager's list, in a branch and a pull request you merge.",
	Example: "  fleetmgr signing-key remove --key ~/.ssh/fleet_manager_config_signing_key.pub --flake inventory --fleet-manager ~/src/fleet-manager",
	Inputs: []engine.Input{
		fleetmgr.FlakeInput,
		{Name: "key", Prompt: "The key to take out", Help: "Its .pub, or the private key file beside it"},
		fleetManagerInput,
		checkoutsInput,
		syncInput,
		deliveryRepoInput,
	},
	Needs: []string{"git", "nix"},
	Steps: []engine.Step{
		cloneSync,
		signersCheck,
		checkSignersInventoryStep,
		checkFleetManagerStep,
		{
			Title:    "Check nothing signs with it",
			Why:      "A checkout that signs with the key would make commits nobody takes once it is gone, and a list is never left empty, nor without the key that signs the change.",
			Required: true,
			Do:       engine.Func(engine.Method((*signingKeys).checkKeyMayGo)),
		},
		{
			Title: "Take the key out of the inventory's list",
			Why:   "Every line of it in fleet/allowed_signers. Every host's configuration must read that file, which is checked by evaluating them. The commit is signed with the key you use now.",
			Do:    engine.Func(func(x *engine.Ctx) error { return engine.State[signingKeys](x).changeInventorySigners(x, false) }),
		},
		pushSignersStep(", without the key"),
		trustSignersCopyStep,
		publishSignersStep,
		deliverPublishedStep,
		syncPublishedStep,
		{
			Title: "Propose fleet-manager stops trusting it",
			Why:   "fleet-manager's own list changes through a pull request you merge, as signing-key add's change did.",
			When:  fleetManagerGiven,
			Do:    engine.Func(func(x *engine.Ctx) error { return engine.State[signingKeys](x).proposeFleetManagerSigners(x, false) }),
		},
		{
			Title: "Next",
			Why:   "Each host refuses the key's commits once it runs the new list.",
			Do: engine.Show("Every host takes the new list at its next sync (fleetmgr host sync <host>, or --sync here). Once fleet-manager's\n" +
				"pull request is merged, take it into your copy of its keys with fleetmgr repo sync. The key's files can go where\n" +
				"you keep old keys, or be deleted."),
		},
	},
}

// checkKeyMayGo refuses a key that a clone or checkout signs with, and a
// change that would leave a list empty or without the key its checkout
// signs the change with.
func (self *signingKeys) checkKeyMayGo(x *engine.Ctx) error {
	if err := self.readSigningKey(x); err != nil {
		return err
	}
	t, blob := self.keyType, self.keyBlob
	if t == "" {
		return errors.New(pubOf(x.Value("key")) + " is not there")
	}
	var problems []string
	for _, dir := range signingTargets(x) {
		if yourSigningKey(x, dir) == blob {
			problems = append(problems, dir+" signs with it: switch first, with fleetmgr signing-key use --key <another key>")
		}
	}
	check := func(what, dir string, data []byte) {
		keys, err := trust.ParseSigners(data)
		if err != nil {
			problems = append(problems, what+": "+err.Error())
			return
		}
		if !trust.HasKey(keys, t, blob) {
			x.UI.OK(what + " does not have it")
			return
		}
		var left []trust.SignerKey
		for _, k := range keys {
			if k.Type != t || k.Blob != blob {
				left = append(left, k)
			}
		}
		mine := yourSigningKey(x, dir)
		switch {
		case len(left) == 0:
			problems = append(problems, "it is the last key of "+what+", which is never left empty")
		case mine == "":
			problems = append(problems, dir+" signs with no key (user.signingKey), so the change could not be signed")
		case !slices.ContainsFunc(left, func(k trust.SignerKey) bool { return k.Blob == mine }):
			problems = append(problems, "the key "+dir+" signs with is not in "+what+", so its change would be refused")
		default:
			x.UI.OK(fmt.Sprintf("%s keeps %d key(s) without it, the one %s signs with among them", what, len(left), dir))
		}
	}
	inv, err := os.ReadFile(filepath.Join(x.Value("flake"), "fleet", "allowed_signers"))
	if err != nil {
		return err
	}
	check("the inventory's list", x.Value("flake"), inv)
	if fm := x.Value("fleet-manager"); fm != "" && self.fmMain != "" {
		res, err := fleetmgr.GitIn(x, fm, "show", self.fmMain+":fleet/allowed_signers")
		if err != nil {
			return fmt.Errorf("fleet-manager's main has no fleet/allowed_signers: %w", err)
		}
		check("fleet-manager's list", fm, []byte(res.Stdout))
	}
	if len(problems) > 0 {
		return errors.New("the key stays:\n  " + strings.Join(problems, "\n  "))
	}
	return nil
}
