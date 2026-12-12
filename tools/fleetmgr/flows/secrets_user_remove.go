package flows

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/engine"
	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/fleetmgr"
	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/secrets"
)

// SecretsUserRemove deletes a user's file from a host's branch, once
// nothing on the host needs it.
var SecretsUserRemove = &engine.Flow{
	Path:  []string{"secrets", "user-remove"},
	Title: "Remove a user's file from a host's branch",
	Short: "Delete users/<user>/<host>.yaml once the host no longer needs it",
	Long: "Deletes users/<user>/<host>.yaml from the host's branch, host/<host>, commits, and pushes the branch\n" +
		"after asking. A host whose secrets come from a file it no longer finds decrypts none of them, so the file\n" +
		"is removed only once nothing needs it. It refuses support's file on a host whose support keys come from\n" +
		"its secrets, a file the host's definition still declares secrets from, and a file the system the host\n" +
		"runs, or boots into next, still decrypts secrets from, which it reads over SSH as support. Each refusal\n" +
		"says what to change first. A user that the host lists keeps their file on their own branch: retire\n" +
		"them with fleetmgr secrets user-retire instead.",
	Example: "  fleetmgr secrets user-remove olduser pi1\n  fleetmgr secrets user-remove olduser pi1 --address 192.0.2.10",
	Args:    []string{"user", "host"},
	Inputs: []engine.Input{
		secrets.RepoInput, secrets.UserName(), knownHost(), fleetmgr.FlakeInput,
		{
			Name:    "address",
			Prompt:  "Address to reach the host at",
			Help:    "A name or IP address for SSH; defaults to the host's name",
			Default: func(x *engine.Ctx) (string, error) { return x.Value("host"), nil },
		},
		{
			Name:    "login",
			Prompt:  "Account to log in to the host as",
			Help:    "The account to read the host's systems as; support by default, which has sudo without a password",
			Default: func(*engine.Ctx) (string, error) { return "support", nil },
		},
		inventoryInput,
	},
	Needs: []string{"git", "nix", "ssh"},
	Steps: []engine.Step{
		secrets.Open(true),
		secrets.ExistingBranch("host '{{.host}}' is not enrolled: it has no branch to remove a file from", true),
		{
			Title: "Look up users/{{.user}}/{{.host}}.yaml",
			Why:   "The file must be on host/{{.host}}. A user that hosts/{{.host}}.yaml lists keeps their file on their own branch, user/<user>, which this command does not touch.",
			Do:    engine.Func(lookUpRemovedFile),
		},
		{
			Title: "Check it is not support's login",
			Why:   "On a host whose support keys come from its secrets (conf.fleet.support.keysFromSecrets), support's file holds the keys support logs in with. Without it, no one can reach the host to put it back.",
			Do:    engine.Func(refuseSupportFile),
		},
		{
			Title: "Check {{.host}}'s definition",
			Why:   "A secret the definition declares from the file would be missing on the next switch, and sops-nix then installs none of the host's secrets.",
			Do:    engine.Func(refuseDeclaredFile),
		},
		{
			Title: "Check what {{.host}} runs",
			Why: "The system {{.host}} runs, and the one it boots into next, decrypt the secrets they were built with on every activation and boot. " +
				"While one of them still decrypts a secret from the file, removing it would cost the host all its secrets on the next boot. Read over SSH as {{.login}}, with nothing forwarded.",
			Do: engine.Func(refuseFileInUse),
		},
		secrets.OpenWork(),
		{
			Title: "Remove users/{{.user}}/{{.host}}.yaml",
			Why:   "In the worktree of host/{{.host}}; the commit records the removal.",
			Do:    engine.Cmd("rm", "--", "users/{{.user}}/{{.host}}.yaml").In("{{.work}}").OK("removed"),
		},
		secrets.Commit("user-remove: {{.user}} on {{.host}}", "users/{{.user}}/{{.host}}.yaml"),
		secrets.CloseWork(),
		{
			Title: "Push host/{{.host}}",
			Why:   "{{.host}} drops the file on its next sync, which checks the commit is signed by an allowed key.",
			Do:    secrets.PushBranch(),
		},
		deliverPushedStep(pushedHost),
	},
}

// lookUpRemovedFile checks the branch holds the user's file and does not
// list the user.
func lookUpRemovedFile(x *engine.Ctx) error {
	user, host, ref := x.Value("user"), x.Value("host"), x.Value("ref")
	listed, err := secrets.ListedUsers(x.Value("host_file"))
	if err != nil {
		return fmt.Errorf("hosts/%s.yaml on %s: %w", host, ref, err)
	}
	if slices.Contains(listed, user) {
		return fmt.Errorf("hosts/%s.yaml lists %s, whose file for %s is on their own branch, user/%s: "+
			"take the user's accounts out of the host's definition, then retire the user with fleetmgr secrets user-retire %s", host, user, host, user, user)
	}
	rel := userFilePath(user, host)
	if !hasPath(x, ref, rel) {
		return fmt.Errorf("host/%s holds no %s: there is nothing to remove", host, rel)
	}
	x.UI.OK(rel + " is on host/" + host + ", and the host does not list " + user)
	return nil
}

// refuseSupportFile refuses support's file on a host whose support keys come
// from its secrets.
func refuseSupportFile(x *engine.Ctx) error {
	user, host := x.Value("user"), x.Value("host")
	res, err := fleetmgr.Nix("eval", "--json", x.Value("flake")+"#nixosConfigurations."+host+".config.conf.fleet.support",
		"--apply", "s: { inherit (s) user keysFromSecrets; }").ReadOnly().Quiet().Run(x)
	if err != nil {
		return err
	}
	var support struct {
		User            string `json:"user"`
		KeysFromSecrets bool   `json:"keysFromSecrets"`
	}
	if x.Options.DryRun && strings.TrimSpace(res.Stdout) == "" {
		return nil
	}
	if err := json.Unmarshal([]byte(res.Stdout), &support); err != nil {
		return fmt.Errorf("could not read conf.fleet.support of %s: %w", host, err)
	}
	if user == support.User && support.KeysFromSecrets {
		return fmt.Errorf("users/%s/%s.yaml holds the keys support logs in to %s with (conf.fleet.support.keysFromSecrets): "+
			"removing it would lock support out. To change support's keys, use fleetmgr support-key rotate or fleetmgr secrets user-keys; "+
			"to remove the file, turn support off in %s's definition first (conf.fleet.support.enable = false), let %s switch to it, and run this again",
			user, host, host, host, host)
	}
	if user == support.User {
		x.UI.OK(user + " is the support account, but its keys do not come from the secrets on " + host)
	} else {
		x.UI.OK(user + " is not the support account (" + support.User + ")")
	}
	return nil
}

// refuseDeclaredFile refuses a file the host's definition still declares
// secrets from.
func refuseDeclaredFile(x *engine.Ctx) error {
	user, host := x.Value("user"), x.Value("host")
	res, err := fleetmgr.Nix("eval", "--json", x.Value("flake")+"#nixosConfigurations."+host+".config.sops.secrets",
		"--apply", "builtins.mapAttrs (_: s: { inherit (s) sopsFile key; })").ReadOnly().Quiet().Run(x)
	if err != nil {
		return err
	}
	if x.Options.DryRun && strings.TrimSpace(res.Stdout) == "" {
		return nil
	}
	var declared map[string]declaredSecret
	if err := json.Unmarshal([]byte(res.Stdout), &declared); err != nil {
		return fmt.Errorf("could not read the secrets the definition of %s declares: %w", host, err)
	}
	suffix := "/secrets/" + userFilePath(user, host)
	var names []string
	for name, s := range declared {
		if strings.HasSuffix(s.SopsFile, suffix) {
			names = append(names, name)
		}
	}
	if len(names) > 0 {
		slices.Sort(names)
		return fmt.Errorf("the definition of %s still declares secrets from users/%s/%s.yaml: %s. "+
			"Take them out first (conf.users.accounts.%s and its secrets options, or the sops.secrets that name the file), "+
			"commit and push the change, let %s switch to it, and run this again",
			host, user, host, strings.Join(names, ", "), user, host)
	}
	x.UI.OK("the definition of " + host + " declares no secret from users/" + user + "/" + host + ".yaml")
	return nil
}

// fileInUseScript prints, for the system the host runs and the one it boots
// into next, whether one of the sops-nix manifests it activates with names
// the user's file: "yes", "no", or "unknown" when it has no activate script,
// or names a manifest that is not there, then the link and the system. The user and host are names (their
// inputs' patterns), safe to put in the script as they are.
const fileInUseScript = `sudo -n sh -c 'f=/secrets/users/{{.user}}/{{.host}}.yaml\"
for s in /run/current-system /nix/var/nix/profiles/system; do
  t="$(readlink -f "$s")"
  if [ -z "$t" ] || [ ! -f "$t/activate" ]; then echo "unknown $s $t"; continue; fi
  used=no
  for m in $(grep -ohE "/nix/store/[0-9a-z]{32}-manifest(-for-users)?[.]json" "$t/activate" "$t"/etc/systemd/system/sops-install-secrets*.service 2>/dev/null | sort -u); do
    if [ ! -r "$m" ]; then [ "$used" = yes ] || used=unknown
    elif grep -qF -- "$f" "$m"; then used=yes; fi
  done
  echo "$used $s $t"
done'`

// refuseFileInUse refuses a file the system the host runs, or boots into
// next, still decrypts secrets from.
func refuseFileInUse(x *engine.Ctx) error {
	host := x.Value("host")
	res, err := engine.Cmd("ssh",
		"-o", "ForwardAgent=no", "-o", "BatchMode=yes", "-o", "ConnectTimeout=10",
		"{{.login}}@{{.address}}", fileInUseScript).
		Explain(fleetmgr.SSHTrouble("{{.login}}")).ReadOnly().Quiet().Run(x)
	if err != nil {
		return fmt.Errorf("could not read the systems of %s, so the file stays: %w", host, err)
	}
	if x.Options.DryRun && strings.TrimSpace(res.Stdout) == "" {
		return nil
	}
	which := map[string]string{"/run/current-system": "the system it runs", "/nix/var/nix/profiles/system": "the system it boots into next"}
	var using, unknown []string
	seen := 0
	for _, line := range strings.Split(strings.TrimSpace(res.Stdout), "\n") {
		f := strings.Fields(line)
		if len(f) < 2 || which[f[1]] == "" {
			continue
		}
		seen++
		switch f[0] {
		case "yes":
			using = append(using, which[f[1]])
		case "no":
			x.UI.OK(which[f[1]] + " decrypts no secret from it")
		default:
			unknown = append(unknown, which[f[1]])
		}
	}
	if seen != 2 {
		return fmt.Errorf("%s did not say which systems it runs and boots into, so the file stays", host)
	}
	if len(unknown) > 0 {
		return fmt.Errorf("could not tell whether %s on %s needs the file, so it stays", strings.Join(unknown, " and "), host)
	}
	if len(using) > 0 {
		verb := "decrypts"
		if len(using) > 1 {
			verb = "decrypt"
		}
		return fmt.Errorf("%s on %s still %s secrets from users/%s/%s.yaml. Once its definition no longer declares them, "+
			"let %s switch to it and make it the boot default (its next sync, or fleetmgr host sync %s), then run this again",
			strings.Join(using, " and "), host, verb, x.Value("user"), host, host, host)
	}
	return nil
}
