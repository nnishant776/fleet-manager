<!-- Written by `fleetmgr docs` from tools/fleetmgr/flows; edit the flows, not this. -->

# fleetmgr host adopt-owner

Take in the owner a personal machine of the inventory made at its first boot.

A personal machine (conf.fleet.personal) lets its owner make their own account at the first boot, and
keeps that account out of the configuration. This starts bringing it in. fleetmgr logs in to the host as
support and reads who the owner is (/var/lib/fleet/owner), their full name and home, their password hash
(never shown, and passed on standard input only) and the login keys in their ~/.ssh/authorized_keys.
It stores the hash and the keys in the secrets repository (fleetmgr secrets user-password --hash-stdin and
user-keys), after fleetmgr secrets user-enroll when you give the owner's enrollment file with --from, which
is for an owner who will change their own password and keys later (fleetmgr user init makes the file).
Then it declares the owner's account in the host's folder of the inventory (conf.users.accounts, in its
conf.nix unless the folder declares accounts elsewhere) and sets conf.fleet.personal.enable to false where
the folder sets it, checks the host still evaluates and keeps its way in, shows the change, commits and
pushes it, and prints the commands that finish: publish with a sync, and check the host. The owner keeps
their uid, files and password: NixOS keeps an existing account's ids when it becomes declared.

```
fleetmgr host adopt-owner [HOST] [flags]

fleetmgr host adopt-owner laptop1 --flake inventory --repo secrets
fleetmgr host adopt-owner laptop1 --from ann.enroll --flake inventory --repo secrets
```

## Flags

| Flag | |
|---|---|
| `--flake` | A checkout or a flake reference, or the name of a repository (fleetmgr repo list), which means the tool's own clone of it; defaults to this directory's flake, then /etc/nixos |
| `--host` | A personal machine of the inventory, whose owner is adopted |
| `--address` | A name or IP address for SSH; defaults to the host's name |
| `--user` | The account fleetmgr logs in to a fleet host as; support by default, which has sudo without a password, so nothing needs forwarding |
| `--repo` | Your clone of the secrets repository, left on main, or the name of a repository (fleetmgr repo list), which means the tool's own clone of it; defaults to FLEETMGR_SECRETS_REPO, then this directory |
| `--recovery` | Your passphrase-encrypted age identity (age -p). Empty: sops uses SOPS_AGE_KEY_FILE or SOPS_AGE_KEY |
| `--from` | The owner's enrollment file (fleetmgr user init), when they will manage their own password and keys later; none: they ask you |

Every command also takes `--dry-run` (show every step and command; look, but
change nothing), `-y`/`--yes` (run changes without asking) and `--verbose`.
A value that is neither given nor has a default is asked for on a terminal.

## Steps

1. **Bring the tool's clone up to date.** You named a repository, so the command works in the tool's own clone of it. It is fetched, and main's newest commit is taken only if it is signed by a key you trust and follows the commit you trusted last; the clone then stands there.

2. **Compare the checkout's keys with the ones you trust.** Commits are checked against your own copy of each repository's keys, not against the checkout's fleet/allowed_signers. A difference means the keys changed since you trusted them: expected if you changed them, worth a look if not.

3. **Read how HOST is configured.** Only a personal machine has an owner to adopt. Whether the owner is an administrator is read from its configuration, and carried over. Nothing is written.

4. **Check the inventory.** The owner is declared in a commit on top of the inventory's main, so the checkout must be clean, level with origin's main, and that commit signed by a key you trust. Nothing is stored before this holds.

5. **Reach HOST.** As USER, with no agent forwarded, and only to a host whose key this machine already knows.

   ```
   $ ssh -o ForwardAgent=no -o BatchMode=yes -o ConnectTimeout=10 USER@ADDRESS 'id -un; hostname'
   ```

6. **Read the owner from HOST.** As support, with sudo: who made the account (/var/lib/fleet/owner), what getent says of it, the password hash from the shadow file and the login keys in the owner's home. The hash is kept in memory only, never shown, and passed on standard input.

7. **Open the secrets repository.** The change builds on the host's branch and encrypts for the recipients that branch names, so git must check its signatures against keys a pushed commit cannot change. New files are encrypted to the host and to your recovery recipient, which fleetmgr setup caches.

   ```
   $ cd REPO && git rev-parse --git-dir
   $ cd REPO && sh -c 'for f in flake.nix config tools modules; do [ -e "$f" ] && echo "$f"; done; true'
   $ cd REPO && sh -c 'f="$(git config --get gpg.ssh.allowedSignersFile)" || exit 0
case "$f" in \~/*) f="$HOME/${f#\~/}" ;; esac
case "$f" in /*) ;; *) f="$(git rev-parse --show-toplevel)/$f" ;; esac
if [ "$(git -C "$(dirname "$f")" rev-parse --is-inside-work-tree 2>/dev/null)" = true ]; then echo "inside $f"; fi'
   $ cd REPO && git config --local --default '' --get core.hooksPath
   ```

8. **Unlock your recovery identity.** Decrypted into this run's memory only, for the sops commands below. age asks for its passphrase.

   ```
   $ age -d RECOVERY
   ```

9. **Enroll the owner in the secrets repository.** With their enrollment file the owner gets a branch of their own, user/\<owner>, and keeps their password and keys there with fleetmgr user. This is fleetmgr secrets user-enroll, run for the owner and this host.

10. **Store the owner's password hash.** As it is on the host: the owner keeps the password they have. This is fleetmgr secrets user-password --hash-stdin.

11. **Store the owner's login keys.** The keys of their ~/.ssh/authorized_keys, which the configuration will read from the secrets instead. This is fleetmgr secrets user-keys --authorized-keys.

12. **Push the secrets.** HOST fetches them from the forge on its next sync, and accepts the commits only if a key it trusts signed them. What the commands above left unpushed goes now.

13. **Declare the owner in the inventory, and end personal mode.** The owner's account goes into the host's folder, with its password and keys from the secrets, and conf.fleet.personal.enable becomes false where the folder sets it. The host is evaluated to check both, and that it keeps its way in; the change is shown, and committed only once you agree.

14. **Push the inventory.** Puts the commit on origin's main, once it checks that a key you trust signed it, as hosts check. A push that is not a fast-forward is refused: then someone else pushed first.

15. **Next.** The commands that finish: publish with a sync, and check the host.

It needs `git`, `nix`, `tar`, `ssh`, `ssh-agent`, `ssh-add`, `ssh-keyscan`, `sops`, `age`, `ssh-keygen` on the PATH; `fleetmgr doctor` says where to get them.
