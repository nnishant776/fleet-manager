<!-- Written by `fleetmgr docs` from tools/fleetmgr/flows; edit the flows, not this. -->

# fleetmgr host new

Write a new host's folder, publish it, print the install line, and set up its secrets from the enrollment file the installer makes.

fleetmgr host new sets up a machine that is to be installed from a private inventory, in one guided run.

Part 1, before the machine is installed: it asks what the host is (its platform, role and machine type,
how it boots, its disk and whether to encrypt it, its network, timezone and locale, and its accounts), each
answer also a flag. It writes the host's folder in the inventory: conf.nix, with those answers as the fleet's
options (conf.*) and the disk layout on, which the installer lays out, and an empty default.nix for the host's
own settings. Then it offers to set any other conf.* option (--set option=value, once per setting), each
checked by evaluating the host. It checks the host evaluates, commits, pushes and publishes its branch, then
checks the commits the install takes and prints the line to run on the machine booted from the NixOS
installer, as fleetmgr install prep does.

Part 2, when the installer shows the SHA-256 of the host's enrollment file: on a terminal it waits for you to copy
the file to the path it names, and asks for the SHA-256, which the file must match; a later run takes both with
--from and --enroll-sha256. It enrolls the host in the secrets repository,
stores support's keys (--support-keys), each account's password (asked twice and hashed here; --no-password
for an account that logs in by key only) and login keys (--keys name=file), pushes the host's branch, and
for a host that fetches from the forge, registers its deploy key on the secrets repository and its configuration
key on the inventory, both read-only. Then you press Enter on the installer, which installs.

The host takes its configuration and secrets from a registry instead of the forge: the one --delivery \<registry url>
names, or else the fleet's, deliveryUrl in the inventory's lib.mkFleet. conf.nix also sets conf.fleet.delivery, with
a new random id, and the registry only when it is not the fleet's; the install line also names the registry, the id
and the SHA-256 of the signers file you trust, and part 2 ends by running fleetmgr host deliver for the host, so that
its file is at the registry. Such a host has no deploy keys: the installer makes none, and none is registered. With
neither registry the run stops before it writes anything. --forge, the last resort, puts the host on the forge
instead: the installer makes its deploy keys, and part 2 registers them.

```
fleetmgr host new [HOST] [flags]

fleetmgr host new desk1 --flake inventory --repo secrets
fleetmgr host new desk1 --flake inventory --repo secrets --platform x86_64-linux --role developer \
    --machine-type desktop --boot uefi --disk /dev/nvme0n1 --network networkmanager \
    --account 'alice:Alice Liddell:admin' --support-keys ~/support.pub --from ~/desk1.enroll \
    --enroll-sha256 'sha256: 1a2b 3c4d 5e6f 7081 92a3 b4c5 d6e7 f801'
```

## Flags

| Flag | |
|---|---|
| `--flake` | A checkout or a flake reference, or the name of a repository (fleetmgr repo list), which means the tool's own clone of it; defaults to this directory's flake, then /etc/nixos |
| `--host` | Its name in the inventory and its hostname: lowercase letters, digits and - |
| `--platform` | The platform, conf.host.platform: x86_64-linux or aarch64-linux |
| `--role` | The role, conf.role: developer, embedded, gaming, minimal, server, workstation |
| `--machine-type` | The machine type, conf.machineType: laptop, desktop, headless, vm |
| `--boot` | How it boots: uefi, with systemd-boot, or bios, with GRUB on its disk |
| `--disk` | The disk the installer lays out, such as /dev/nvme0n1; os-install -d can name another at install time, except on a BIOS host, whose GRUB installs to this one |
| `--encrypt` | Whether LUKS2 encrypts its disk, with a passphrase asked at install time (default true; --encrypt=false for a VM) |
| `--network` | The network backend: networkmanager or networkd |
| `--timezone` | Such as Europe/Berlin; by default the one the inventory's hosts share |
| `--locale` | Such as en_US.UTF-8; by default the one the inventory's hosts share |
| `--account` | An account, as name:Full Name, or name:Full Name:admin for an administrator; given once per account; may be given more than once |
| `--state-version` | The NixOS release it is installed with; by default the release the inventory's hosts build with |
| `--secrets-address` | The secrets repository's address, conf.secrets.repo.url, for the host; by default the one the inventory's hosts share |
| `--delivery` | The oci://\<registry>/\<repository> of a registry: the host takes its configuration and secrets from it, as one file encrypted to it, instead of from the forge (conf.fleet.delivery.url), and needs no deploy keys: it makes none, and host enroll and host adopt remove any it has at the end, once it has taken a delivery. By default the fleet's registry, deliveryUrl in the inventory's lib.mkFleet, which the host's files leave to the fleet: they set only its id. Without either, the run stops before it changes anything; --forge puts the host on the forge instead |
| `--delivery-id` | The host's id at its registry, 32 hexadecimal digits; by default a new random one |
| `--forge` | The last resort: the host fetches its configuration and secrets from the forge, with deploy keys made and registered for it, instead of from a registry. With host enroll, a host that takes deliveries moves back: its conf.fleet.delivery is taken out of the inventory, and one last delivery moves it |
| `--set` | Another setting of the fleet's options, as option=value, such as conf.desktop.enable=true; given once per setting; may be given more than once |
| `--override` | Where a setting is also set outside the host's files, or in a way fleetmgr does not change in place, write a lib.mkForce that takes its place; --yes alone does not |
| `--repo` | Your clone of the secrets repository, left on main, or the name of a repository (fleetmgr repo list), which means the tool's own clone of it; defaults to FLEETMGR_SECRETS_REPO, then this directory |
| `--recovery` | Your passphrase-encrypted age identity (age -p). Empty: sops uses SOPS_AGE_KEY_FILE or SOPS_AGE_KEY |
| `--from` | The enrollment file the installer makes, copied here; without it, a run on a terminal waits for it |
| `--enroll-sha256` | The enrollment file's SHA-256, as the installer shows it or sudo fleetmgr-identity --sum prints it on the host; the sha256: in front, spaces and capitals are ignored (quote it when it has spaces), and at least its first 32 hex digits are needed; asked for on a terminal when not given; needed with --yes, and without a terminal |
| `--user` | The account the maintainer logs in to the host as; support by default |
| `--support-keys` | The SSH public keys, one per line, that log in to the support account; needed unless host/\<host> of the secrets repository holds them already |
| `--no-password` | An account that logs in by key only, and gets no password; given once per account; may be given more than once |
| `--keys` | An account's login keys, as name=file: the SSH public keys, one per line; given once per account; may be given more than once |
| `--register-with` | Run with each public key on stdin, instead of the forge's API or the web page; for scripts |

Every command also takes `--dry-run` (show every step and command; look, but
change nothing), `-y`/`--yes` (run changes without asking) and `--verbose`.
A value that is neither given nor has a default is asked for on a terminal.

## Steps

1. **Bring the tool's clone up to date.** You named a repository, so the command works in the tool's own clone of it. It is fetched, and main's newest commit is taken only if it is signed by a key you trust and follows the commit you trusted last; the clone then stands there.

2. **Compare the checkout's keys with the ones you trust.** Commits are checked against your own copy of each repository's keys, not against the checkout's fleet/allowed_signers. A difference means the keys changed since you trusted them: expected if you changed them, worth a look if not.

3. **Check the inventory.** The host is committed on top of the inventory's main, so the checkout must be clean, level with origin's main, and that commit signed by a key you trust. Its layout says where hosts go. A host it has already is refused, unless an earlier run of this command added it.

4. **Write HOST's folder into the inventory.** conf.nix, from your answers, with the disk layout on: the installer lays the disk out from it; and an empty default.nix, for the host's own settings. Both are laid out with nixfmt and read back, shown first, and written only once you agree.

5. **Set anything else on HOST.** Any other setting of the fleet's options (conf.*), from --set or picked from a list: each is written where it belongs, conf.nix for a new one, and the host is evaluated to check it has the value asked for and keeps its way in. Without a terminal, only --set.

6. **Check it evaluates in the inventory.** The host is evaluated as the hosts will see it, and every host still evaluates. An evaluation that fails says why, and leaves the folder for you to change.

7. **Commit it.** One commit that adds the host's folder. The repository's own git settings sign it.

8. **Push it.** Puts the commit on origin's main, once it checks that a key you trust signed it, as hosts check. A push that is not a fast-forward is refused: then someone else pushed first.

9. **Publish its branch.** The host fetches its own branch, host/HOST, not main. Only that branch is cut, checked to build from its own files alone, signed and pushed.

10. **Check the configuration commit.** It is what gets installed: the checkout's newest commit, which must be signed by a key in its fleet/allowed_signers, and pushed, since the installer fetches it.

11. **Check the fleet-manager commit the installer comes from.** bootstrap, fleetmgr and os-install come from fleet-manager. It is the commit the configuration's flake.lock pins, fetched with git and checked against the same signers file.

12. **Check whether HOST takes its configuration from a registry.** A host whose conf.fleet.delivery.url is set is installed from its file at the registry, not from the forge. The line then also names the registry, the host's id there, and the SHA-256 of fleet/allowed_signers as your copy has it, which the installer checks the file against; the file in the commit it pins must be that one, and its manifest, delivery/HOST, must name that commit and be inside its window.

13. **Run this on the installer.** On the machine booted from the NixOS installer. Typing it is error-prone: set a password there with passwd, then ssh nixos@\<its address> from here and paste it. Before you answer ssh's question about the host key, compare the fingerprint it shows with the one the installer's own screen shows (ssh-keygen -lf /etc/ssh/ssh_host_ed25519_key.pub there): something else on the network could pose as it, and would get the disk passphrase you type.

14. **Take HOST's enrollment file.** The installer makes the host's identity first, and shows where its enrollment file is and the file's SHA-256: the file holds the public halves only, its age recipient, its bundle recipient and its two deploy keys. It is checked against that SHA-256, and to be HOST's, before anything is done with it.

15. **Open the secrets repository.** The change builds on the host's branch and encrypts for the recipients that branch names, so git must check its signatures against keys a pushed commit cannot change. New files are encrypted to the host and to your recovery recipient, which fleetmgr setup caches.

   ```
   $ cd REPO && git rev-parse --git-dir
   $ cd REPO && sh -c 'for f in flake.nix config tools modules; do [ -e "$f" ] && echo "$f"; done; true'
   $ cd REPO && sh -c 'f="$(git config --get gpg.ssh.allowedSignersFile)" || exit 0
case "$f" in \~/*) f="$HOME/${f#\~/}" ;; esac
case "$f" in /*) ;; *) f="$(git rev-parse --show-toplevel)/$f" ;; esac
if [ "$(git -C "$(dirname "$f")" rev-parse --is-inside-work-tree 2>/dev/null)" = true ]; then echo "inside $f"; fi'
   $ cd REPO && git config --local --default '' --get core.hooksPath
   ```

16. **Unlock your recovery identity.** Decrypted into this run's memory only, for the sops commands below. age asks for its passphrase.

   ```
   $ age -d RECOVERY
   ```

17. **Enroll HOST in the secrets repository.** fleetmgr secrets host-enroll creates its branch, host/HOST, with its empty file encrypted to it and to your recovery recipient, each step shown.

18. **Store support's keys.** The support account logs in with them once the host runs, which is how you reach it.

19. **Store the accounts' passwords.** Each account's password is asked for twice, hashed here, and only the hash is stored, encrypted to the host. An account given --no-password gets none.

20. **Store the accounts' login keys.** The keys --keys gives, one file per account, stored as each account's authorized keys.

21. **Push host/HOST.** The installer fetches the host's secrets from it, and the host accepts the commits only if a key it trusts signed them.

   ```
   $ cd REPO && git push origin host/HOST
   ```

22. **Register HOST's deploy key, read-only.** It is how HOST fetches the private secrets repository. Read-only: a host never writes to it.

23. **Register HOST's configuration key, read-only.** Its configuration comes over SSH, from a private repository, and this key is how HOST fetches it. Read-only, like the deploy key.

24. **Deliver HOST through its registry.** fleetmgr host deliver signs HOST's manifest, the tag delivery/HOST, which names its branch of the inventory and its branch of the secrets, and pushes its file, encrypted to its bundle key alone, to its registry: from now on that is where it takes them from. When your run has no credentials for the registry, the inventory's workflow pushes the first file a few minutes later. A host moving to another registry gets this delivery at its old one, which it still fetches from. Any deploy keys it has stay registered, unused by its sync, until the end of the run.

25. **Next.** What is left to do on the installer, and after the first boot.

It needs `git`, `nix`, `sops`, `age`, `ssh-keygen`, `mkpasswd` on the PATH; `fleetmgr doctor` says where to get them.
