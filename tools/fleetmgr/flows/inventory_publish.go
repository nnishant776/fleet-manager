package flows

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/engine"
	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/fleetmgr"
	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/gitrepo"
	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/inventory"
	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/trust"
)

// InventoryPublish cuts each host's own files from a private inventory's
// main into the branch that host fetches, host/<name> (lib.mkFleet's
// hostBranches), so that no host gets the others' definitions. A branch has
// a history of its own: each publish adds one signed commit on top of the
// branch's last, so hosts' protection against older commits holds per
// branch. Only a main whose newest commit you trust is published, and only
// on top of branch commits you trust.
var InventoryPublish = &engine.Flow{
	Path:  []string{"inventory", "publish"},
	Title: "Publish each host's branch from the inventory",
	Short: "Cut each host's own files from main into its branch, host/<name>, signed, and push them",
	Long: "For an inventory whose lib.mkFleet sets hostBranches = true. Each host fetches only\n" +
		"its branch, host/<name>, which holds flake.nix, flake.lock, fleet/, the host's\n" +
		"folder, its users' folders and the paths listed as shared, and nothing of the\n" +
		"other hosts. fleetmgr checks that main's newest commit is signed by a key you trust\n" +
		"and pushed, cuts each branch from it without touching the checkout, evaluates it,\n" +
		"and adds a signed commit to every branch whose files changed. Then it pushes them,\n" +
		"once you approve. A branch whose newest commit no key you trust signed is not\n" +
		"published on. With --sync, each host whose branch was pushed then syncs at once,\n" +
		"and fleetmgr checks that it runs the commit just pushed.\n\n" +
		"A host whose conf.fleet.delivery.url is set fetches from a registry instead, and takes only\n" +
		"what a manifest you signed for it names, the tag delivery/<host>. For each such host it\n" +
		"publishes, fleetmgr signs and pushes a new manifest when its branch, its branch of the\n" +
		"secrets or its users' branches moved. Hosts without a registry are not touched. A host with a manifest\n" +
		"whose definition no longer sets the url gets a last delivery, as fleetmgr host deliver says.",
	Example: "  fleetmgr inventory publish --flake ~/Projects/inventory\n" +
		"  fleetmgr inventory publish nas1 --flake ~/Projects/inventory\n" +
		"  fleetmgr inventory publish --flake ~/Projects/inventory --sync",
	Args: []string{"host"},
	Inputs: []engine.Input{
		fleetmgr.FlakeInput,
		{Name: "host", Prompt: "Hosts to publish", Help: "A host to publish; give --host more than once for several; all of them by default",
			Many: true, Optional: true},
		{Name: "no-check", Prompt: "Skip evaluating each branch?", Help: "Do not evaluate each branch before publishing it, as on a machine without Nix", Bool: true},
		syncInput,
		deliveryRepoInput,
	},
	Needs: []string{"git", "nix", "tar"},
	Steps: []engine.Step{
		cloneSync,
		signersCheck,
		{
			Title: "Check main's newest commit",
			Why:   "Every branch is cut from it, so it must be signed by a key you trust and pushed, and the checkout clean.",
			Do:    engine.Func(checkPublishSource),
		},
		{
			Title: "Cut each host's branch",
			Why:   "With the host's own files only. A branch whose files did not change gets no commit.",
			Do:    engine.Func(cutHostBranches),
		},
		{
			Title: "Push the branches",
			Why:   "Hosts fetch their branch on their next sync. A push that is not a fast-forward is refused: then someone else changed the branch.",
			Do:    engine.Func(pushHostBranches),
		},
		deliverPublishedStep,
		syncPublishedStep,
	},
}

func checkPublishSource(x *engine.Ctx) error {
	flake := x.Value("flake")
	if _, err := os.Stat(filepath.Join(flake, ".git")); err != nil {
		return fmt.Errorf("%s is not a git checkout of the inventory", flake)
	}
	if _, err := fleetmgr.GitRead("{{.flake}}", "remote", "get-url", "origin").Capture("origin").OK("the checkout fetches {{.origin}}").Run(x); err != nil {
		return err
	}
	signers, err := trustedSignersFor(x, x.Value("origin"), flake)
	if err != nil {
		return err
	}
	x.Values["signers"] = signers
	steps := []*engine.Command{
		fleetmgr.GitRead("{{.flake}}", "status", "--porcelain", "--untracked-files=no").Expect(func(r engine.Result) error {
			if strings.TrimSpace(r.Stdout) != "" {
				return errors.New("the checkout has uncommitted changes: branches are cut from a commit, so commit or discard them")
			}
			return nil
		}).OK("no uncommitted changes"),
		fleetmgr.GitRead("{{.flake}}", "rev-parse", "HEAD").Capture("main_rev").OK("its newest commit is {{.main_rev}}"),
		fleetmgr.GitRead("{{.flake}}", gitrepo.VerifyCommit("{{.signers}}", "HEAD")...).
			Explain(func(engine.Result) string {
				return "the newest commit, {{.main_rev}}, is not signed by a key you trust ({{.signers}})"
			}).OK("{{.main_rev}} is signed by a key you trust"),
		fleetmgr.GitRead("{{.flake}}", "branch", "-r", "--contains", "HEAD").Expect(func(r engine.Result) error {
			if strings.TrimSpace(r.Stdout) == "" {
				return errors.New("the newest commit is on no branch of the remote: push it first, so that what hosts get is on main too")
			}
			return nil
		}).OK("pushed"),
		engine.Cmd("nix", inventory.LayoutArgs("{{.flake}}")...).ReadOnly().Quiet().Capture("layout").OK("read the inventory's layout"),
		// Every host's accounts, whose folders its branch gets.
		engine.Cmd("nix", "eval", "--json", "{{.flake}}#nixosConfigurations",
			"--apply", "cs: builtins.mapAttrs (_: c: builtins.attrNames c.config.conf.users.accounts) cs").
			ReadOnly().Quiet().Capture("nixos_accounts").OK("read the hosts' accounts"),
		// The branches as the remote has them, to build on.
		fleetmgr.GitRead("{{.flake}}", "fetch", "-q", "origin", "+refs/heads/host/*:refs/remotes/origin/host/*").OK("fetched the hosts' branches"),
	}
	for _, c := range steps {
		if _, err := c.Run(x); err != nil {
			return err
		}
	}
	// An inventory without Macs has no darwinConfigurations: that is no
	// Macs, while any other failure is one.
	if res, err := engine.Cmd("nix", "eval", "--json", "{{.flake}}#darwinConfigurations",
		"--apply", "cs: builtins.mapAttrs (_: c: builtins.attrNames c.config.conf.users.accounts) cs").
		ReadOnly().Quiet().Capture("darwin_accounts").OK("read the Macs' accounts").Run(x); err != nil {
		if !strings.Contains(res.Stderr, "does not provide attribute") {
			return err
		}
		x.UI.Skip("the inventory has no Macs: it has no darwinConfigurations")
		x.Values["darwin_accounts"] = "{}"
	}
	// Signed is not enough: an old main, served again, is signed too.
	if err := fleetmgr.CheckTrusted(x, flake, x.Value("origin"), "main", x.Value("main_rev")); err != nil {
		return err
	}
	if x.Options.DryRun {
		return nil
	}
	l, err := inventory.ParseLayout(x.Value("layout"))
	if err != nil {
		return err
	}
	if !l.HostBranches {
		return errors.New("the inventory's lib.mkFleet does not set hostBranches = true, so its hosts fetch main, not branches of their own")
	}
	return nil
}

// hostAccounts is every host the inventory builds, with its accounts.
func hostAccounts(x *engine.Ctx) (map[string][]string, map[string]string, error) {
	accounts, kind := map[string][]string{}, map[string]string{}
	for _, k := range []string{"nixos", "darwin"} {
		var m map[string][]string
		if err := json.Unmarshal([]byte(x.Value(k+"_accounts")), &m); err != nil {
			return nil, nil, fmt.Errorf("%sConfigurations: %w", k, err)
		}
		for h, a := range m {
			accounts[h], kind[h] = a, k
		}
	}
	return accounts, kind, nil
}

// sliceTree builds the tree of host's branch from commit rev with a scratch
// index, leaving the checkout as it is, and returns it.
func sliceTree(x *engine.Ctx, rev, host string, l inventory.Layout, accounts []string) (string, error) {
	hosts, err := l.HostsDir()
	if err != nil {
		return "", err
	}
	paths := []string{"flake.nix", "flake.lock", "fleet", path.Join(hosts, host)}
	if l.Users != nil {
		users, err := inventory.CleanDir("users", *l.Users)
		if err != nil {
			return "", err
		}
		for _, u := range accounts {
			p := path.Join(users, u)
			if _, err := engine.Silently(x, nil, "git", "-C", x.Value("flake"), "cat-file", "-e", rev+":"+p); err == nil {
				paths = append(paths, p)
			}
		}
	}
	for _, p := range l.Shared {
		if _, err := engine.Silently(x, nil, "git", "-C", x.Value("flake"), "cat-file", "-e", rev+":"+p); err != nil {
			return "", fmt.Errorf("%s, listed as shared, is not in %s", p, rev)
		}
		paths = append(paths, p)
	}
	listing, err := engine.Silently(x, nil, "git", append([]string{"-C", x.Value("flake"), "ls-tree", "-r", rev, "--"}, paths...)...)
	if err != nil {
		return "", err
	}
	dir, err := os.MkdirTemp("", "fleetmgr-publish-*")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(dir)
	index := []string{"GIT_INDEX_FILE=" + filepath.Join(dir, "index")}
	x.Values["slice_listing"] = listing + "\n"
	if _, err := engine.Cmd("git", "-C", "{{.flake}}", "update-index", "--index-info").Env(index...).
		StdinFrom("slice_listing").StdinNote("the listing of " + host + "'s files").ReadOnly().Quiet().OK("listed " + host + "'s files").Run(x); err != nil {
		return "", err
	}
	tree, err := engine.Silently(x, index, "git", "-C", x.Value("flake"), "write-tree")
	if err != nil {
		return "", err
	}
	return tree, nil
}

// published is the push fleetmgr makes: one commit per branch whose files
// changed.
type published struct{ host, commit string }

func cutHostBranches(x *engine.Ctx) error {
	if x.Options.DryRun && x.Value("layout") == "" {
		x.UI.Skip("dry run: nothing read to cut branches from")
		return nil
	}
	l, err := inventory.ParseLayout(x.Value("layout"))
	if err != nil {
		return err
	}
	accounts, kind, err := hostAccounts(x)
	if err != nil {
		return err
	}
	hosts := strings.Fields(x.Value("host"))
	if len(hosts) == 0 {
		hosts = slices.Sorted(maps.Keys(accounts))
	}
	// Before any commit is made: the fleet-manager commits that a branch's pin
	// moves over are checked, each of them.
	if err := checkBranchPins(x, hosts); err != nil {
		return err
	}
	var pushes []published
	for _, h := range hosts {
		if _, ok := accounts[h]; !ok {
			return fmt.Errorf("the inventory has no host %s", h)
		}
		c, err := cutHostBranch(x, h, kind[h], l, accounts[h])
		if err != nil {
			return fmt.Errorf("%s: %w", h, err)
		}
		if c != "" {
			pushes = append(pushes, published{h, c})
		}
	}
	var lines []string
	for _, p := range pushes {
		lines = append(lines, p.commit+":refs/heads/host/"+p.host)
	}
	x.Values["publish_refs"] = strings.Join(lines, "\n")
	return nil
}

// checkBranchPins checks, for each host whose branch would pin another
// fleet-manager commit than its last one (or has no branch yet), that the new
// pin and each commit it brings are signed by a key you trust. An inventory
// that does not pin fleet-manager (fleet-manager itself) has nothing to check.
func checkBranchPins(x *engine.Ctx, hosts []string) error {
	defer releaseFleetManagerHistory(x)
	show := func(rev string) (string, error) {
		res, err := engine.Cmd("git", "-C", "{{.flake}}", "show", rev+":flake.lock").ReadOnly().Quiet().Run(x)
		return res.Stdout, err
	}
	lock, err := show(x.Value("main_rev"))
	if err != nil {
		return err
	}
	newPin, found, err := fleetManagerInLock(lock)
	if err != nil {
		return err
	}
	if !found {
		return nil
	}
	checked := map[string]bool{}
	for _, h := range hosts {
		oldPin := ""
		parent, err := engine.Silently(x, nil, "git", "-C", x.Value("flake"), "rev-parse", "-q", "--verify", "refs/remotes/origin/host/"+h+"^{commit}")
		if err == nil && parent != "" {
			if lock, err := show(parent); err == nil {
				if oldPin, _, err = fleetManagerInLock(lock); err != nil {
					oldPin = "" // its pin is not one to compare with: the record stands in
				}
			}
		}
		if oldPin == newPin {
			continue
		}
		if checked[oldPin] {
			continue
		}
		checked[oldPin] = true
		if err := verifyFleetManagerPin(x, newPin, oldPin); err != nil {
			return fmt.Errorf("host/%s would pin fleet-manager at %s: %w", h, gitrepo.Short(newPin), err)
		}
	}
	return nil
}

// cutHostBranch makes host's next branch commit, or returns "" when its
// files did not change.
func cutHostBranch(x *engine.Ctx, host, kind string, l inventory.Layout, accounts []string) (string, error) {
	tree, err := sliceTree(x, x.Value("main_rev"), host, l, accounts)
	if err != nil {
		return "", err
	}
	x.Values["slice_host"], x.Values["slice_tree"] = host, tree
	parent, err := engine.Silently(x, nil, "git", "-C", x.Value("flake"), "rev-parse", "-q", "--verify", "refs/remotes/origin/host/"+host+"^{commit}")
	if err == nil && parent != "" {
		x.Values["slice_parent"] = parent
		// A commit someone else pushed to the branch is not built on.
		if _, err := fleetmgr.GitRead("{{.flake}}", gitrepo.VerifyCommit("{{.signers}}", "{{.slice_parent}}")...).
			Explain(func(engine.Result) string {
				return "the newest commit of host/{{.slice_host}}, {{.slice_parent}}, is not signed by a key you trust: " +
					"someone else pushed it; look at it with git log --show-signature before publishing"
			}).Run(x); err != nil {
			return "", err
		}
		if err := fleetmgr.CheckTrusted(x, x.Value("flake"), x.Value("origin"), "host/"+host, parent); err != nil {
			return "", err
		}
		if t, _ := engine.Silently(x, nil, "git", "-C", x.Value("flake"), "rev-parse", parent+"^{tree}"); t == tree {
			x.UI.Skip("host/" + host + ": unchanged")
			return "", nil
		}
	} else {
		x.Values["slice_parent"] = ""
	}
	if x.Value("no-check") != "true" {
		if err := checkSlice(x, host, kind, tree); err != nil {
			return "", err
		}
	}
	args := []string{"-C", "{{.flake}}", "commit-tree", "{{.slice_tree}}", "-S",
		"-m", "publish: " + host, "-m", "Cut from main at {{.main_rev}}."}
	if x.Value("slice_parent") != "" {
		args = append(args, "-p", "{{.slice_parent}}")
	}
	res, err := engine.Cmd("git", args...).Quiet().OK("signed a commit for host/" + host).Run(x)
	if err != nil || x.Options.DryRun {
		return "", err
	}
	// -S signs with the checkout's own key; what is pushed becomes the
	// commit you trust on the branch, and hosts take only what a key they
	// trust signed.
	commit := strings.TrimSpace(res.Stdout)
	if _, err := fleetmgr.GitRead("{{.flake}}", gitrepo.VerifyCommit("{{.signers}}", commit)...).
		Explain(func(engine.Result) string {
			return "the commit cut for host/" + host + ", " + gitrepo.Short(commit) + ", is not signed by a key you trust ({{.signers}}), " +
				"so no host would take it: git signs it with the user.signingKey {{.flake}} sets, which must be a key of yours in that file"
		}).Run(x); err != nil {
		return "", err
	}
	return commit, nil
}

// checkSlice evaluates the host from its branch's files alone, exported to a
// scratch folder, so a file the host needs from outside its folder is caught.
func checkSlice(x *engine.Ctx, host, kind, tree string) error {
	dir, err := os.MkdirTemp("", "fleetmgr-slice-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	x.Values["slice_dir"] = dir
	if _, err := engine.Cmd("sh", "-c", `git -C "$1" archive "$2" | tar -x -C "$3"`, "sh", "{{.flake}}", "{{.slice_tree}}", "{{.slice_dir}}").
		ReadOnly().Quiet().OK("exported " + host + "'s files to evaluate them").Run(x); err != nil {
		return err
	}
	_, err = engine.Cmd("nix", "eval", "--raw", "path:{{.slice_dir}}#"+kind+"Configurations."+host+".config.system.build.toplevel.drvPath").
		ReadOnly().Quiet().
		Explain(func(engine.Result) string {
			return host + " does not build from its branch's files alone: does it use a file outside its folder? List such paths in lib.mkFleet's shared"
		}).OK(host + " builds from its branch's files alone").Run(x)
	return err
}

func pushHostBranches(x *engine.Ctx) error {
	if x.Options.DryRun {
		x.UI.Skip("dry run: nothing committed or pushed")
		return nil
	}
	refs := strings.Fields(x.Value("publish_refs"))
	if len(refs) == 0 {
		x.UI.OK("every branch is up to date")
		return nil
	}
	x.UI.Text("  " + strings.Join(refs, "\n  "))
	_, err := engine.Cmd("git", append([]string{"-C", "{{.flake}}", "push", "--atomic", "origin"}, refs...)...).OK("pushed").Run(x)
	if err != nil {
		return err
	}
	x.Values["pushed_refs"] = x.Value("publish_refs")
	// What was pushed is what you trust on those branches now.
	for _, r := range refs {
		commit, ref, _ := strings.Cut(r, ":")
		if err := trust.WriteTrusted(x.Value("origin"), strings.TrimPrefix(ref, "refs/heads/"), commit); err != nil {
			return err
		}
	}
	return nil
}

// publishHosts is fleetmgr inventory publish for the given hosts, as Go code:
// the same three steps, run one after the other, for a flow that publishes
// as its last step. It reads the inventory checkout in flake.
func publishHosts(x *engine.Ctx, hosts ...string) error {
	x.Values["host"] = strings.Join(hosts, "\n")
	for _, step := range []func(*engine.Ctx) error{checkPublishSource, cutHostBranches, pushHostBranches} {
		if err := step(x); err != nil {
			return err
		}
	}
	return nil
}
