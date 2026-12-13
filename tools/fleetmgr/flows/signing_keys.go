package flows

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/engine"
	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/fleetmgr"
	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/secrets"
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
	a, err1 := fleetmgr.RepoID(origin)
	b, err2 := fleetmgr.RepoID(fleetManagerURL)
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
		"its main pushed to a branch of its own, and opens a pull request for you to merge (with gh,\n" +
		"when it is set up); nothing is pushed to fleet-manager's main. Your current key keeps\n" +
		"signing until fleetmgr signing-key use, which waits until every host runs the new list.\n" +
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
			Do: engine.Func(func(x *engine.Ctx) error { return changeInventorySigners(x, true) }),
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
			Do:   engine.Func(func(x *engine.Ctx) error { return proposeFleetManagerSigners(x, true) }),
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
		return readSigningKey(x)
	}),
}

// readSigningKey reads the public half of the key in the value key, if it
// is there yet: its type, key, fingerprint and the signers line for it.
func readSigningKey(x *engine.Ctx) error {
	pub := pubOf(x.Value("key"))
	data, err := os.ReadFile(pub)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	t, blob, err := fleetmgr.PublicKey(string(data))
	if err != nil {
		return fmt.Errorf("%s: %w", pub, err)
	}
	fp, err := fingerprint(string(data))
	if err != nil {
		return err
	}
	x.Values["key_type"], x.Values["key_blob"], x.Values["key_fp"] = t, blob, fp
	if x.Value("label") != "" {
		line, err := fleetmgr.SignerLine(x.Value("label"), string(data))
		if err != nil {
			return err
		}
		x.Values["signer_line"] = line
	}
	return nil
}

var checkFleetManagerStep = engine.Step{
	Title: "Check your checkout of fleet-manager",
	Why: "Its list changes in a commit cut from origin's main, which must be signed by a key you trust and on the line of the main you trusted: " +
		"you sign the commit on top of it.",
	When: fleetManagerGiven,
	Do:   engine.Func(checkFleetManagerMain),
}

func fleetManagerGiven(x *engine.Ctx) (bool, string) {
	if x.Value("fleet-manager") == "" {
		return false, "no checkout of fleet-manager given (--fleet-manager): its list stays as it is"
	}
	return true, ""
}

func checkFleetManagerMain(x *engine.Ctx) error {
	fm := x.Value("fleet-manager")
	if _, err := engine.Cmd("git", "-C", fm, "fetch", "-q", "origin", "+refs/heads/main:refs/remotes/origin/main").
		ReadOnly().Quiet().OK("fetched fleet-manager's main").Run(x); err != nil {
		return err
	}
	main, err := fleetmgr.CommitOf(x, fm, "refs/remotes/origin/main")
	if err != nil {
		return err
	}
	x.Values["fm_main"] = main
	copyPath, _, err := fleetmgr.TrustedSigners(fleetManagerURL)
	if errors.Is(err, fleetmgr.ErrNoSignersCopy) {
		return errors.New("you trust no keys for fleet-manager yet, so its main cannot be checked: run fleetmgr repo add " +
			"(with no address it adds fleet-manager), or leave --fleet-manager out")
	}
	if err != nil {
		return err
	}
	if _, err := engine.Cmd("git", "-C", fm, "-c", "gpg.ssh.allowedSignersFile="+copyPath, "verify-commit", main).ReadOnly().Quiet().
		Explain(func(engine.Result) string {
			return "fleet-manager's main, " + short(main) + ", is not signed by a key you trust (" + copyPath + "), so nothing is cut from it"
		}).OK("fleet-manager's main, " + short(main) + ", is signed by a key you trust").Run(x); err != nil {
		return err
	}
	return fleetmgr.CheckTrustedLine(x, fm, fleetManagerURL, "main", main)
}

// changeInventorySigners adds the key to the inventory's fleet/allowed_signers,
// or takes it out, checks that every host's configuration reads the file as
// changed, and commits it. A list that has the key already, or does not have
// it, is left as it is.
func changeInventorySigners(x *engine.Ctx, adding bool) error {
	if err := readSigningKey(x); err != nil {
		return err
	}
	path := filepath.Join(x.Value("flake"), "fleet", "allowed_signers")
	t, blob := x.Value("key_type"), x.Value("key_blob")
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
	keys, err := fleetmgr.ParseSigners(data)
	if err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	listed := fleetmgr.HasKey(keys, t, blob)
	var changed []byte
	var subject, body string
	switch {
	case adding && listed:
		x.UI.OK("the inventory's list has the key already, " + x.Value("key_fp"))
		return nil
	case !adding && !listed:
		x.UI.OK("the inventory's list does not have the key, " + x.Value("key_fp"))
		return nil
	case adding:
		x.UI.Text("  " + x.Value("signer_line"))
		changed = fleetmgr.WithSigner(data, x.Value("signer_line"))
		subject = "feat(fleet): trust " + x.Value("label") + "'s new signing key"
		body = "Adds " + t + " " + x.Value("key_fp") + " beside the keys there. Written by fleetmgr signing-key add, signed with a key the hosts trust already."
	default:
		var n int
		changed, n = fleetmgr.WithoutSigner(data, t, blob)
		x.UI.Text(fmt.Sprintf("  - %s %s (%d line(s))", t, x.Value("key_fp"), n))
		subject = "feat(fleet): no longer trust a signing key"
		body = "Removes " + t + " " + x.Value("key_fp") + ". Written by fleetmgr signing-key remove, signed with a key that stays."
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
	x.Values["signers_committed"] = "true"
	x.Kept("push signers", "the commit “"+subject+"” in {{.flake}}, not pushed yet (git -C {{.flake}} push origin HEAD:refs/heads/main)")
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
	var hosts, wrong []string
	for h := range files {
		hosts = append(hosts, h)
	}
	sort.Strings(hosts)
	checked := 0
	for _, h := range hosts {
		if files[h] == nil {
			x.UI.Note(h + " sets no conf.fleet.signing.allowedSignersFile, so it checks no signatures")
			continue
		}
		keys, err := fleetmgr.ParseSigners([]byte(*files[h]))
		if err != nil || fleetmgr.HasKey(keys, t, blob) != want {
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
		Why:   "Puts the commit on origin's main. A push that is not a fast-forward is refused: then someone else pushed first. What you push is the commit you trust on main from then on.",
		When:  signersCommitted,
		Do: engine.Func(func(x *engine.Ctx) error {
			commit := ""
			if !x.Options.DryRun {
				var err error
				if commit, err = fleetmgr.CommitOf(x, x.Value("flake"), "HEAD"); err != nil {
					return err
				}
			}
			if _, err := engine.Cmd("git", "-C", "{{.flake}}", "push", "origin", "HEAD:refs/heads/main").OK("pushed").Run(x); err != nil {
				return err
			}
			if x.Options.DryRun {
				return nil
			}
			x.Kept("push signers", "")
			return fleetmgr.WriteTrusted(x.Value("inv_origin"), "main", commit)
		}),
	}
}

func signersCommitted(x *engine.Ctx) (bool, string) {
	switch {
	case x.Value("signers_committed") == "true":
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
			return false, "the inventory does not set hostBranches: its hosts fetch main"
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
func proposeFleetManagerSigners(x *engine.Ctx, adding bool) error {
	if err := readSigningKey(x); err != nil {
		return err
	}
	fm, main := x.Value("fleet-manager"), x.Value("fm_main")
	t, blob := x.Value("key_type"), x.Value("key_blob")
	if t == "" {
		if x.Options.DryRun {
			x.UI.Skip("dry run: the key is not made, so nothing is proposed")
			return nil
		}
		return errors.New(pubOf(x.Value("key")) + " is not there")
	}
	res, err := fleetmgr.GitIn(x, fm, "show", main+":fleet/allowed_signers")
	if err != nil {
		return fmt.Errorf("fleet-manager's main, %s, has no fleet/allowed_signers: %w", short(main), err)
	}
	data := []byte(res.Stdout)
	keys, err := fleetmgr.ParseSigners(data)
	if err != nil {
		return fmt.Errorf("fleet-manager's fleet/allowed_signers: %w", err)
	}
	listed := fleetmgr.HasKey(keys, t, blob)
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
		changed = fleetmgr.WithSigner(data, x.Value("signer_line"))
		subject = "feat(fleet): trust " + x.Value("label") + "'s new signing key"
		body = "Adds " + t + " " + x.Value("key_fp") + " to fleet/allowed_signers, beside the keys there. Written by fleetmgr signing-key add, signed with a key already trusted."
	} else {
		changed, _ = fleetmgr.WithoutSigner(data, t, blob)
		if left, _ := fleetmgr.ParseSigners(changed); len(left) == 0 {
			return errors.New("it is the last key in fleet-manager's fleet/allowed_signers, which is never removed")
		}
		subject = "feat(fleet): no longer trust a signing key"
		body = "Removes " + t + " " + x.Value("key_fp") + " from fleet/allowed_signers. Written by fleetmgr signing-key remove, signed with a key that stays."
	}
	branch := signersBranch(adding, x.Value("key_fp"))
	x.Values["fm_branch"] = branch
	if out, _ := engine.Silently(x, nil, "git", "-C", fm, "ls-remote", "--heads", "origin", "refs/heads/"+branch); out != "" {
		x.UI.OK("origin has the branch " + branch + " already: merge its pull request")
		return nil
	}
	if x.Options.DryRun {
		x.UI.Skip("dry run: a commit on " + short(main) + " would be pushed to " + branch + ", with a pull request")
		return nil
	}
	dir, err := os.MkdirTemp("", "fleetmgr-signers-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	wt := filepath.Join(dir, "fleet-manager")
	if _, err := engine.Cmd("git", "-C", fm, "worktree", "add", "-q", "--detach", wt, main).
		OK("a worktree of fleet-manager at " + short(main)).Run(x); err != nil {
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
// repository the checkout fm fetches from, with gh when it is installed and
// logged in, or says where to open it.
func openPullRequest(x *engine.Ctx, fm, branch, title, body string) error {
	origin, _ := engine.Silently(x, nil, "git", "-C", fm, "remote", "get-url", "origin")
	id, _ := fleetmgr.RepoID(origin)
	slug, onGitHub := strings.CutPrefix(id, "github.com/")
	if onGitHub {
		if _, err := x.LookPath("gh"); err == nil {
			if _, err := engine.Silently(x, nil, "gh", "auth", "status"); err == nil {
				_, err := engine.Cmd("gh", "pr", "create", "--repo", slug, "--base", "main", "--head", branch, "--title", title, "--body", body).
					OK("opened the pull request; merge it on your own machine, which keeps the signature").Run(x)
				return err
			}
		}
		x.UI.Note("Open a pull request from " + branch + " to main: https://github.com/" + slug + "/compare/main..." + branch +
			". Merge it on your own machine (git merge --ff-only, then push), which keeps the signature.")
		return nil
	}
	x.UI.Note("Have the branch " + branch + " of " + origin + " merged into main, on your own machine (git merge --ff-only, then push), which keeps the signature.")
	return nil
}
