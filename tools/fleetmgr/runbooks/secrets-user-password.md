<!-- Written by `fleetmgr docs` from tools/fleetmgr/flows; edit the flows, not this. -->

# fleetmgr secrets user-password

Set the user's password on that host.

Hashes the password (yescrypt) and stores the hash in users/\<user>/\<host>.yaml on the host's
branch, host/\<host>, encrypted to that host and your recovery recipient. Hosts apply it at every
activation. For a user the host's file lists (fleetmgr secrets user-enroll) it works on the user's branch,
user/\<user>, instead, and a new file is encrypted to the user too. Push the branch after.
--hash-stdin reads a hash that exists already (as /etc/shadow has it: $y$…, $6$…) from standard input and
stores it as it is, instead of hashing a password; the person keeps the password they have.

```
fleetmgr secrets user-password [USER] [HOST] [flags]

fleetmgr secrets user-password alice laptop1
printf %s "$pw" | fleetmgr secrets user-password alice laptop1 --password-stdin --yes
printf %s "$hash" | fleetmgr secrets user-password alice laptop1 --hash-stdin --yes
```

## Flags

| Flag | |
|---|---|
| `--repo` | Your clone of the secrets repository, left on main, or the name of a repository (fleetmgr repo list), which means the tool's own clone of it; defaults to FLEETMGR_SECRETS_REPO, then this directory |
| `--recovery` | Your passphrase-encrypted age identity (age -p). Empty: sops uses SOPS_AGE_KEY_FILE or SOPS_AGE_KEY |
| `--user` | The user's name: lowercase letters, digits and '-' |
| `--host` | The host's name: lowercase letters, digits and '-' |
| `--hash-stdin` | read the hash from standard input, instead of being asked. A password hash as /etc/shadow has it, such as $y$… or $6$… |
| `--password-stdin` | read the password from standard input, instead of being asked. Hidden as you type |

Every command also takes `--dry-run` (show every step and command; look, but
change nothing), `-y`/`--yes` (run changes without asking) and `--verbose`.
A value that is neither given nor has a default is asked for on a terminal.

## Steps

1. **Bring the tool's clone up to date.** You named a repository, so the command works in the tool's own clone of it. It is fetched, and main's newest commit is taken only if it is signed by a key you trust and follows the commit you trusted last; the clone then stands there.

2. **Open the secrets repository.** The change builds on the host's branch and encrypts for the recipients that branch names, so git must check its signatures against keys a pushed commit cannot change. New files are encrypted to the host and to your recovery recipient, which fleetmgr setup caches.

   ```
   $ cd REPO && git rev-parse --git-dir
   $ cd REPO && sh -c 'for f in flake.nix config tools modules; do [ -e "$f" ] && echo "$f"; done; true'
   $ cd REPO && sh -c 'f="$(git config --get gpg.ssh.allowedSignersFile)" || exit 0
case "$f" in \~/*) f="$HOME/${f#\~/}" ;; esac
case "$f" in /*) ;; *) f="$(git rev-parse --show-toplevel)/$f" ;; esac
if [ "$(git -C "$(dirname "$f")" rev-parse --is-inside-work-tree 2>/dev/null)" = true ]; then echo "inside $f"; fi'
   $ cd REPO && git config --local --default '' --get core.hooksPath
   ```

3. **Look up host/HOST.** A host's branch is host/\<name>; a host that has none is not enrolled.

4. **Unlock your recovery identity.** Decrypted into this run's memory only, for the sops commands below. age asks for its passphrase.

   ```
   $ age -d RECOVERY
   ```

5. **Look up where USER's files on HOST are kept.** A user that hosts/HOST.yaml lists keeps their files on a branch of their own, user/USER, and a new file is encrypted to the user as well; any other user's files are on the host's branch. The list is encrypted, so this needs your recovery identity.

6. **Hash the password.** Only the yescrypt hash is stored; the password itself goes nowhere.

   ```
   $ mkpasswd -m yescrypt --stdin   # the password on stdin
   ```

7. **Open a worktree of BRANCH.** The change is made in a temporary worktree of the branch, so that your checkout stays on main and the commit holds this change and nothing else. It goes away at the end, or when the run stops.

8. **Create users/USER/HOST.yaml.** It does not exist yet; it is created empty and encrypted to HOST, the user too when the user is listed, and your recovery recipient.

9. **Store the hash in users/USER/HOST.yaml.** As the key password, which hosts read when accounts.\<user>.secrets.password is on.

10. **Commit.** Signed with your key, if this checkout signs; hosts accept only signed commits. Push the branch afterwards.

11. **Remove the worktree.** It was only for this change; the commit is on BRANCH in your clone.

   ```
   $ cd REPO && git worktree remove --force WORK
   ```

It needs `git`, `sops`, `age`, `mkpasswd` on the PATH; `fleetmgr doctor` says where to get them.
