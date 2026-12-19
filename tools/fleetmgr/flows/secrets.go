package flows

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/agekey"
	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/engine"
	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/enrollment"
	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/secrets"
)

// The maintainer's secrets commands, as guided steps: hosts and users each have
// a branch, host/<name> and user/<name>, and a command works in a temporary
// worktree of it.

// enrolledHosts are the hosts that have a branch, in the clone or fetched
// from origin.
func enrolledHosts(x *engine.Ctx) ([]string, error) { return secrets.EnrolledHosts(x) }

func secretsInputs(host engine.Input, extra ...engine.Input) []engine.Input {
	return append([]engine.Input{secrets.RepoInput, secrets.RecoveryInput, host}, extra...)
}

func knownHost() engine.Input {
	h := secrets.HostName("Which host?")
	h.Choices = enrolledHosts
	return h
}

// deployKeyText shows the host's deploy keys to register. A host that takes
// deliveries has none, and the step is skipped.
func deployKeyText(extra string) engine.Step {
	return engine.Step{
		Title: "Register {{.host}}'s deploy key",
		Why:   "The host fetches this repository with it; it must be read-only.",
		When: func(x *engine.Ctx) (bool, string) {
			if x.Value("deploy_key") == "" && x.Value("config_key") == "" && !x.Options.DryRun {
				return false, "its enrollment file names no deploy keys: a host that takes deliveries has none"
			}
			return true, ""
		},
		Do: engine.Seq(
			engine.Show("Secrets deploy key of {{.host}}:\n"+
				"  {{.deploy_key}}\n\n"+
				"Register it read-only on the secrets repository (the web page, Settings -> Deploy keys,\n"+
				"is the safer route), or with:\n"+
				"  gh repo deploy-key add <file holding the key above> --title {{.host}}"+extra),
			engine.Func(configKeyText),
		),
	}
}

// configKeyText shows the host's configuration key, which enrollment files
// list since hosts have one, for a fleet whose configuration is private.
func configKeyText(x *engine.Ctx) error {
	if x.Value("config_key") == "" {
		return nil
	}
	x.UI.Blank()
	x.Say("Configuration deploy key of {{.host}}:\n" +
		"  {{.config_key}}\n\n" +
		"If its configuration repository is private (an SSH conf.fleet.repo.url),\n" +
		"register this one read-only there, the same way:\n" +
		"  gh repo deploy-key add <file holding the key above> --repo <owner>/<configuration repository> --title {{.host}}")
	return nil
}

// SecretsHostEnroll admits a new host.
var SecretsHostEnroll = &engine.Flow{
	Path:    []string{"secrets", "host-enroll"},
	Title:   "Admit a host's files only (the secrets half of host enroll)",
	Short:   "Only the secrets repository's half of fleetmgr host enroll: admit a host from an enrollment file you already have",
	Long:    "Creates the host's branch, host/<host>, with its empty encrypted file, encrypted to the host and\nyour recovery recipient, and the enrollment file as a record; commits, and shows the deploy key to\nregister. First it checks the file against the SHA-256 the installer showed (--enroll-sha256), and\nchanges nothing when they differ. A host that has its branch with this identity already is left as\nit is, except that its record is updated, in a commit of its own, when the file names a bundle key\nand the record names none or another one (the deploy keys must be the record's), or when the file\nnames no deploy keys and the record names some, as for a host whose keys were removed once it took\ndeliveries, or the other way round, as for a host that moves back to the forge. Push the branch after.\nA new host's age recipient must be post-quantum (age1pq1…), as fleetmgr-secrets-sync init makes.\nTo enroll a running host, use fleetmgr host enroll, which does this and the steps on the host.",
	Example: "  fleetmgr secrets host-enroll laptop1 --from laptop1.enroll --enroll-sha256 'sha256: 1a2b 3c4d 5e6f 7081 92a3 b4c5 d6e7 f801'\n  ssh support@laptop1 sudo cat /var/lib/fleet/laptop1.enroll | fleetmgr secrets host-enroll laptop1 --from - --enroll-sha256 1a2b3c4d5e6f708192a3b4c5d6e7f801",
	Args:    []string{"host"},
	Inputs:  secretsInputs(secrets.HostName("Which host?"), secrets.FromInput, secrets.EnrollSumInput),
	Needs:   []string{"git", "sops", "age"},
	Steps: []engine.Step{
		cloneSync,
		secrets.Open(true),
		secrets.ReadEnrollment(),
		secrets.CheckEnrollmentSumStep(),
		secrets.EnrollTarget(),
		secrets.Creating(secrets.Unlock()),
		secrets.Unless(secrets.OpenWork()),
		secrets.Creating(secrets.CreateEmpty("Create hosts/{{.host}}.yaml", "hosts/{{.host}}.yaml", "recipient")),
		secrets.Unless(secrets.WriteEnrollment()),
		secrets.Creating(retitled(secrets.Commit("host-enroll: {{.host}}", "enroll", "hosts/{{.host}}.yaml"),
			"Commit the new branch",
			"The record and the empty file, in one commit signed with your key, if this checkout signs; hosts accept only signed commits. Push the branch afterwards.")),
		secrets.Updating(retitled(secrets.Commit("host-enroll: {{.host}}, {{.record_change}}", "enroll"),
			"Commit the updated record",
			"Only for a host enrolled with this identity whose record names no bundle key, or another, or deploy keys its file no longer names, or none where its file names some: the record alone, "+
				"as host-enroll: {{.host}}, its bundle key, host-enroll: {{.host}}, its deploy keys removed, or host-enroll: {{.host}}, its deploy keys added. Push the branch afterwards.")),
		secrets.Unless(secrets.CloseWork()),
		secrets.Creating(deployKeyText("")),
	},
}

// SecretsHostRekey points a known host at a new identity.
var SecretsHostRekey = &engine.Flow{
	Path:    []string{"secrets", "host-rekey"},
	Title:   "Re-key a host's files only (the secrets half of host rekey)",
	Short:   "Only the secrets repository's half of fleetmgr host rekey: point a reinstalled host at the new key in its enrollment file",
	Long:    "For a host reinstalled with a new identity: first checks the file against the SHA-256 the installer\nshowed (--enroll-sha256), and changes nothing when they differ. Then replaces its old recipient by\nthe new one in every file of its branch, host/<host>, replaces its enrollment record, commits, and\nshows the new deploy key, unless the deploy keys are the ones the old record names. Push the branch\nafter. The new identity must be post-quantum (age1pq1…). To move a running host to a new key, use\nfleetmgr host rekey, which does this and the steps on the host.",
	Example: "  fleetmgr secrets host-rekey laptop1 --from laptop1.enroll --enroll-sha256 'sha256: 1a2b 3c4d 5e6f 7081 92a3 b4c5 d6e7 f801'",
	Args:    []string{"host"},
	Inputs:  secretsInputs(knownHost(), secrets.FromInput, secrets.EnrollSumInput),
	Needs:   []string{"git", "sops", "age"},
	Steps: []engine.Step{
		cloneSync,
		secrets.Open(true),
		secrets.ReadEnrollment(),
		secrets.CheckEnrollmentSumStep(),
		secrets.ExistingBranch("host '{{.host}}' is not enrolled; use host-enroll", true),
		{
			Title: "Check it is a new identity",
			Why: "A host that holds this identity already has nothing to re-key, and a new identity must be post-quantum. " +
				"Its deploy keys are compared with the ones the record on the branch names: when they are the same, there is no new one to register.",
			Do: engine.Func(checkNewIdentity),
		},
		secrets.Unlock(),
		{
			Title: "Re-key the files of the users {{.host}} lists",
			Why: "A user that hosts/{{.host}}.yaml lists keeps their file for {{.host}} on their own branch, user/<user>, which the host decrypts too: the old recipient is replaced by the new one there as well, one commit per user. " +
				"A file that has the new recipient already is left alone, so a run that stopped can be repeated.",
			Do: engine.Func(rekeyListedUsers),
		},
		secrets.OpenWork(),
		secrets.Rotate("Re-encrypt {{.host}}'s files to its new identity",
			"Its own file and its users' files: the old recipient is replaced by the new one, the recovery recipient stays."),
		secrets.WriteEnrollment(),
		secrets.Commit("host-rekey: {{.host}}", "enroll", "{{.files}}"),
		secrets.CloseWork(),
		newDeployKeysOnly(deployKeyText("\n\nThen delete the host's previous deploy key on the forge.")),
	},
}

// checkNewIdentity checks the enrollment file of a re-key names another
// recipient than the branch's, a post-quantum one, and notes whether its
// deploy keys are the ones the branch's record names (the value
// deploy_keys_same).
func checkNewIdentity(x *engine.Ctx) error {
	if x.Value("host_recipient") == x.Value("recipient") {
		return fmt.Errorf("host '%s' holds this identity already; nothing to re-key", x.Value("host"))
	}
	if err := secrets.RequirePostQuantum(x.Value("recipient"), secrets.HostKeyHow); err != nil {
		return err
	}
	x.UI.OK("it differs from " + agekey.Short(x.Value("host_recipient")) + ", and it is post-quantum")
	x.Values["deploy_keys_same"] = "false"
	doc, err := repoGit("show", x.Value("ref")+":enroll").RunQuiet(x)
	if err != nil {
		x.UI.Note(x.Value("branch") + " has no enrollment record, so its deploy keys are taken as new")
		return nil
	}
	was, err := enrollment.Parse(doc.Stdout)
	if err != nil {
		return fmt.Errorf("enroll on %s: %w", x.Value("branch"), err)
	}
	if was.DeployKey == x.Value("deploy_key") && was.ConfigKey == x.Value("config_key") {
		x.Values["deploy_keys_same"] = "true"
		x.UI.OK("its deploy keys are the ones the record on " + x.Value("branch") + " names")
	} else {
		x.UI.OK("its deploy keys are new")
	}
	return nil
}

// newDeployKeysOnly leaves out the step that shows the deploy keys to
// register when they are the ones registered already.
func newDeployKeysOnly(s engine.Step) engine.Step {
	s.When = func(x *engine.Ctx) (bool, string) {
		if x.Value("deploy_keys_same") == "true" {
			return false, "the deploy keys are the ones the old record names, registered already"
		}
		return true, ""
	}
	return s
}

// SecretsHostRetire removes a host and its files.
var SecretsHostRetire = &engine.Flow{
	Path:  []string{"secrets", "host-retire"},
	Title: "Retire a host from the secrets repository",
	Short: "Remove a host and its files",
	Long: "Deletes the host's branch, host/<host>, in your clone after showing what it held, and lists what\nis still to do: deleting it on the forge, and the host's deploy key. Makes no commit.\n\n" +
		"For a host that took its configuration from a registry, with the inventory known (--inventory, or the tool's clone\n" +
		"of it): first its manifest, the tag delivery/<host>, is deleted on origin, so that nothing more is delivered to\n" +
		"it; its tag stays at the registry, where deleting it needs a role nothing of the fleet holds, which the\n" +
		"run says; and the list of what to rotate includes its last file from the registry, which stays on its\n" +
		"disk.",
	Example: "  fleetmgr secrets host-retire laptop1",
	Args:    []string{"host"},
	Inputs:  []engine.Input{secrets.RepoInput, knownHost(), inventoryInput},
	Needs:   []string{"git"},
	Steps: []engine.Step{
		cloneSync,
		secrets.Open(false),
		secrets.ExistingBranch("host '{{.host}}' is not enrolled", false),
		{
			Title: "Show what host/{{.host}} holds",
			Why:   "The files that go with the branch, and whether its enrollment record names deploy keys, which the list at the end then says to delete.",
			Do: engine.Seq(
				engine.Cmd("git", "ls-tree", "-r", "--name-only", "{{.ref}}").In("{{.repo}}").ReadOnly(),
				engine.Func(retireDeployKeys),
			),
		},
		retireDeliveryTagStep,
		{
			Title: "Delete the local branch host/{{.host}}",
			Why:   "With it go the host's files and its users' files on it.",
			When: func(x *engine.Ctx) (bool, string) {
				if x.Value("ref") != "refs/heads/host/"+x.Value("host") {
					return false, "there is no local branch; only origin's copy remains"
				}
				return true, ""
			},
			Do: engine.Cmd("git", "branch", "-D", "-q", "host/{{.host}}").In("{{.repo}}").OK("deleted"),
		},
		{
			Title: "Forget the commit you trusted on host/{{.host}}",
			Why:   "The branch is going away, so the record of its last trusted commit (a file in your fleet state folder) goes too; if the host is enrolled again, its branch is trusted afresh.",
			Do: engine.Func(func(x *engine.Ctx) error {
				if err := secrets.Retired(x, "host/"+x.Value("host")); err != nil {
					return err
				}
				x.UI.OK("removed")
				return nil
			}),
		},
		retireDeliveryIDStep,
		{
			Title: "Still to do",
			Why:   "The branch is gone from your clone only. A host that fetches from the forge keeps its access until its deploy keys go.",
			Do:    engine.Func(showRetireLeft),
		},
		retireDeliveryRotateStep,
	},
}

// retireDeployKeys records, as retire_keys, whether the host's enrollment
// record names deploy keys. A branch without a record, or with one that does
// not read, is taken to have them.
func retireDeployKeys(x *engine.Ctx) error {
	x.Values["retire_keys"] = "true"
	doc, err := repoGit("show", x.Value("ref")+":enroll").RunQuiet(x)
	if err != nil {
		return nil
	}
	if e, err := enrollment.Parse(doc.Stdout); err == nil && e.DeployKey == "" && e.ConfigKey == "" {
		x.Values["retire_keys"] = "false"
		x.UI.OK("its enrollment record names no deploy keys: there are none to delete")
	}
	return nil
}

// showRetireLeft lists what is still to do once a host is retired: its
// deploy keys only when its record names some.
func showRetireLeft(x *engine.Ctx) error {
	steps := []string{"Delete the branch on the forge, which takes it away from the host:\n" +
		"       git -C {{.repo}} push origin --delete host/{{.host}}"}
	if x.Value("retire_keys") != "false" {
		steps = append(steps, "Delete the host's deploy keys on the forge; that takes effect at once.")
	}
	steps = append(steps, "Rotate what the host could decrypt, which is only its own files:\n"+
		"     its users' passwords and SSH keys on {{.host}} (revoke their public keys\n"+
		"     on the forge now) and whatever was in hosts/{{.host}}.yaml.")
	text := "{{.host}} is retired. Still to do:"
	for i, s := range steps {
		text += fmt.Sprintf("\n  %d. %s", i+1, s)
	}
	x.Say(text)
	return nil
}

func userFile() string { return "users/{{.user}}/{{.host}}.yaml" }

// shadowHash is what a password hash looks like, the same as the host's check
// of the secrets it applies (lib/secrets-sync.nix): $id$…, or ! and the like
// for a locked account.
const shadowHash = `^(\$[0-9a-z]+\$[^[:space:]]+|![^[:space:]]*)$`

// SecretsUserPassword sets a user's password on a host.
var SecretsUserPassword = &engine.Flow{
	Path:    []string{"secrets", "user-password"},
	Title:   "Set a user's password on a host",
	Short:   "Set the user's password on that host",
	Long:    "Hashes the password (yescrypt) and stores the hash in users/<user>/<host>.yaml on the host's\nbranch, host/<host>, encrypted to that host and your recovery recipient. Hosts apply it at every\nactivation. For a user the host's file lists (fleetmgr secrets user-enroll) it works on the user's branch,\nuser/<user>, instead, and a new file is encrypted to the user too. Push the branch after.\n--hash-stdin reads a hash that exists already (as /etc/shadow has it: $y$…, $6$…) from standard input and\nstores it as it is, instead of hashing a password; the person keeps the password they have.",
	Example: "  fleetmgr secrets user-password alice laptop1\n  printf %s \"$pw\" | fleetmgr secrets user-password alice laptop1 --password-stdin --yes\n  printf %s \"$hash\" | fleetmgr secrets user-password alice laptop1 --hash-stdin --yes",
	Args:    []string{"user", "host"},
	Inputs: []engine.Input{secrets.RepoInput, secrets.RecoveryInput, secrets.UserName(), knownHost(),
		// Not asked for: only --hash-stdin gives it. It comes before the
		// password, which is left out when a hash is given.
		{Name: "hash", Prompt: "Password hash", Help: "A password hash as /etc/shadow has it, such as $y$… or $6$…", Secret: true, Optional: true, Pattern: shadowHash},
		{Name: "password", Prompt: "Password for {{.user}}", Help: "Hidden as you type", Secret: true, Twice: true,
			Skip: func(x *engine.Ctx) bool { return x.Value("hash") != "" }}},
	Needs: []string{"git", "sops", "age", "mkpasswd"},
	Steps: []engine.Step{
		cloneSync,
		secrets.Open(true),
		secrets.ExistingBranch("host '{{.host}}' is not enrolled; use host-enroll first", true),
		secrets.Unlock(),
		secrets.ListedUser(),
		{
			Title: "Hash the password",
			Why:   "Only the yescrypt hash is stored; the password itself goes nowhere.",
			When: func(x *engine.Ctx) (bool, string) {
				if x.Value("hash") != "" {
					return false, "a hash was given with --hash-stdin; it is stored as it is"
				}
				return true, ""
			},
			Do: engine.Cmd("mkpasswd", "-m", "yescrypt", "--stdin").ReadOnly().
				StdinFrom("password").StdinNote("the password").CaptureSecret("hash").OK("hashed"),
		},
		secrets.OpenWork(),
		createUserFile(),
		{
			Title: "Store the hash in " + userFile(),
			Why:   "As the key password, which hosts read when accounts.<user>.secrets.password is on.",
			Do: engine.Func(func(x *engine.Ctx) error {
				x.Values["hash_json"] = secrets.JSON(x.Value("hash"))
				_, err := secrets.Set(userFile(), "password", "hash_json", "the password hash").Run(x)
				return err
			}),
		},
		secrets.Commit("user-password: {{.user}}@{{.host}}", userFile()),
		secrets.CloseWork(),
	},
}

// SecretsUserKey generates a user's SSH key on a host.
var SecretsUserKey = &engine.Flow{
	Path:    []string{"secrets", "user-key"},
	Title:   "Generate a user's SSH key on a host",
	Short:   "Generate the user's SSH key on that host",
	Long:    "Generates an ed25519 key in a memory-only directory, stores both halves in\nusers/<user>/<host>.yaml on the host's branch, host/<host>, shreds the plaintext, commits, and shows\nthe public key. For a user the host's file lists (fleetmgr secrets user-enroll) it works on the user's branch,\nuser/<user>, instead. Push the branch after.",
	Example: "  fleetmgr secrets user-key alice laptop1",
	Args:    []string{"user", "host"},
	Inputs:  []engine.Input{secrets.RepoInput, secrets.RecoveryInput, secrets.UserName(), knownHost()},
	Needs:   []string{"git", "sops", "age", "ssh-keygen"},
	Steps: []engine.Step{
		cloneSync,
		secrets.Open(true),
		secrets.ExistingBranch("host '{{.host}}' is not enrolled; use host-enroll first", true),
		secrets.Unlock(),
		secrets.ListedUser(),
		{
			Title: "Check " + userFile() + " exists",
			Why:   "The key goes next to the user's password, which user-password creates.",
			Do: engine.Func(func(x *engine.Ctx) error {
				p, _ := x.Expand(userFile())
				if _, err := engine.Silently(x, nil, "git", "-C", x.Value("repo"), "cat-file", "-e", x.Value("ref")+":"+p); err != nil {
					return fmt.Errorf("%s does not exist on %s; run user-password first", p, x.Value("branch"))
				}
				x.UI.OK(p + " exists")
				return nil
			}),
		},
		secrets.OpenWork(),
		{
			Title: "Generate the key and store it",
			Why:   "The private key exists in plain text only in a memory-only directory, overwritten and removed however this step ends.",
			Do:    engine.Func(generateUserKey),
		},
		secrets.Commit("user-key: {{.user}}@{{.host}}", userFile()),
		secrets.CloseWork(),
		{
			Title: "Register the public key",
			Why:   "Wherever {{.user}} needs it on {{.host}}'s behalf, such as their forge account.",
			Do:    engine.Show("Public key of {{.user}} on {{.host}}; register it on the forge:\n{{.public_key}}"),
		},
	},
}

func generateUserKey(x *engine.Ctx) error {
	base := fmt.Sprintf("/run/user/%d", os.Getuid())
	if st, err := os.Stat(base); err != nil || !st.IsDir() || writable(base) != nil {
		base = "/dev/shm"
	}
	dir, err := os.MkdirTemp(base, "fleetmgr-key-")
	if err != nil {
		return err
	}
	defer shred(dir)
	x.Values["keydir"] = dir
	if _, err := engine.Cmd("ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-C", "{{.user}}@{{.host}}", "-f", "{{.keydir}}/key").
		ReadOnly().OK("generated in " + dir).Run(x); err != nil {
		return err
	}
	if x.Options.DryRun {
		x.Values["public_key"] = "<public key>"
		return nil
	}
	priv, err := os.ReadFile(filepath.Join(dir, "key"))
	if err != nil {
		return err
	}
	pub, err := os.ReadFile(filepath.Join(dir, "key.pub"))
	if err != nil {
		return err
	}
	// The public key line ends in a newline of its own; it is not part of it.
	pubLine := strings.ReplaceAll(string(pub), "\n", "")
	x.Values["key_json"] = secrets.JSON(string(priv))
	x.Values["pub_json"] = secrets.JSON(pubLine)
	x.Values["public_key"] = pubLine
	if _, err := secrets.Set(userFile(), "ssh_key", "key_json", "the private key").Run(x); err != nil {
		return err
	}
	_, err = secrets.Set(userFile(), "ssh_key_pub", "pub_json", "the public key").Run(x)
	return err
}

func writable(dir string) error {
	f, err := os.CreateTemp(dir, ".fleetmgr-probe-")
	if err != nil {
		return err
	}
	f.Close()
	return os.Remove(f.Name())
}

// shred overwrites the files in dir with zeros and removes it.
func shred(dir string) {
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		p := filepath.Join(dir, e.Name())
		if st, err := os.Stat(p); err == nil {
			_ = os.WriteFile(p, make([]byte, st.Size()), 0o600)
		}
		_ = os.Remove(p)
	}
	_ = os.Remove(dir)
}

// createUserFile creates users/<user>/<host>.yaml in the worktree unless the
// branch has it, empty and encrypted to the host and the recovery recipient.
func createUserFile() engine.Step {
	return engine.Step{
		Title: "Create " + userFile(),
		Why:   "It does not exist yet; it is created empty and encrypted to {{.host}}, the user too when the user is listed, and your recovery recipient.",
		When: func(x *engine.Ctx) (bool, string) {
			p, _ := x.Expand(userFile())
			if _, err := os.Stat(filepath.Join(x.Value("work"), p)); err == nil {
				return false, "it exists already"
			}
			return true, ""
		},
		Do: secrets.CreateEmpty("", userFile(), "file_recipients").Do,
	}
}
