<!-- Written by `fleetmgr docs` from tools/fleetmgr/flows; edit the flows, not this. -->

# fleetmgr secrets user-remove

Delete users/\<user>/\<host>.yaml once the host no longer needs it.

Deletes users/\<user>/\<host>.yaml from the host's branch, host/\<host>, commits, and pushes the branch
after asking. A host whose secrets come from a file it no longer finds decrypts none of them, so the file
is removed only once nothing needs it. It refuses support's file on a host whose support keys come from
its secrets, a file the host's definition still declares secrets from, and a file the system the host
runs, or boots into next, still decrypts secrets from, which it reads over SSH as support. Each refusal
says what to change first. A user that the host lists keeps their file on their own branch: retire
them with fleetmgr secrets user-retire instead.

```
fleetmgr secrets user-remove [USER] [HOST] [flags]

fleetmgr secrets user-remove olduser pi1
fleetmgr secrets user-remove olduser pi1 --address 192.0.2.10
```

## Flags

| Flag | |
|---|---|
| `--repo` | Your clone of the secrets repository, left on main, or the name of a repository (fleetmgr repo list), which means the tool's own clone of it; defaults to FLEETMGR_SECRETS_REPO, then this directory |
| `--user` | The user's name: lowercase letters, digits and '-' |
| `--host` | The host's name: lowercase letters, digits and '-' |
| `--flake` | A checkout or a flake reference, or the name of a repository (fleetmgr repo list), which means the tool's own clone of it; defaults to this directory's flake, then /etc/nixos |
| `--address` | A name or IP address for SSH; defaults to the host's name |
| `--login` | The account to read the host's systems as; support by default, which has sudo without a password |
| `--inventory` | Your inventory, a checkout or the name of the tool's clone, to tell whether a host whose branch is pushed fetches from a registry, and to deliver it if so; by default FLEETMGR_FLAKE, then the tool's clone of the inventory whose keys sign the secrets repository |

Every command also takes `--dry-run` (show every step and command; look, but
change nothing), `-y`/`--yes` (run changes without asking) and `--verbose`.
A value that is neither given nor has a default is asked for on a terminal.

## Steps

1. **Bring the tool's clone up to date.** You named a repository, so the command works in the tool's own clone of it. It is fetched, and main's newest commit is taken only if it is signed by a key you trust and follows the commit you trusted last; the clone then stands there.

2. **Compare the checkout's keys with the ones you trust.** Commits are checked against your own copy of each repository's keys, not against the checkout's fleet/allowed_signers. A difference means the keys changed since you trusted them: expected if you changed them, worth a look if not.

3. **Open the secrets repository.** The change builds on the host's branch and encrypts for the recipients that branch names, so git must check its signatures against keys a pushed commit cannot change. New files are encrypted to the host and to your recovery recipient, which fleetmgr setup caches.

   ```
   $ cd REPO && git rev-parse --git-dir
   $ cd REPO && sh -c 'for f in flake.nix config tools modules; do [ -e "$f" ] && echo "$f"; done; true'
   $ cd REPO && sh -c 'f="$(git config --get gpg.ssh.allowedSignersFile)" || exit 0
case "$f" in \~/*) f="$HOME/${f#\~/}" ;; esac
case "$f" in /*) ;; *) f="$(git rev-parse --show-toplevel)/$f" ;; esac
if [ "$(git -C "$(dirname "$f")" rev-parse --is-inside-work-tree 2>/dev/null)" = true ]; then echo "inside $f"; fi'
   $ cd REPO && git config --local --default '' --get core.hooksPath
   ```

4. **Look up host/HOST.** A host's branch is host/\<name>; a host that has none is not enrolled.

5. **Look up users/USER/HOST.yaml.** The file must be on host/HOST. A user that hosts/HOST.yaml lists keeps their file on their own branch, user/\<user>, which this command does not touch.

6. **Check it is not support's login.** On a host whose support keys come from its secrets (conf.fleet.support.keysFromSecrets), support's file holds the keys support logs in with. Without it, no one can reach the host to put it back.

7. **Check HOST's definition.** A secret the definition declares from the file would be missing on the next switch, and sops-nix then installs none of the host's secrets.

8. **Check what HOST runs.** The system HOST runs, and the one it boots into next, decrypt the secrets they were built with on every activation and boot. While one of them still decrypts a secret from the file, removing it would cost the host all its secrets on the next boot. Read over SSH as LOGIN, with nothing forwarded.

9. **Open a worktree of BRANCH.** The change is made in a temporary worktree of the branch, so that your checkout stays on main and the commit holds this change and nothing else. It goes away at the end, or when the run stops.

10. **Remove users/USER/HOST.yaml.** In the worktree of host/HOST; the commit records the removal.

   ```
   $ cd WORK && rm -- users/USER/HOST.yaml
   ```

11. **Commit.** Signed with your key, if this checkout signs; hosts accept only signed commits. Push the branch afterwards.

12. **Remove the worktree.** It was only for this change; the commit is on BRANCH in your clone.

   ```
   $ cd REPO && git worktree remove --force WORK
   ```

13. **Push host/HOST.** HOST drops the file on its next sync, which checks the commit is signed by an allowed key.

   ```
   $ cd REPO && git push origin host/HOST
   ```

14. **Deliver the hosts that fetch from a registry.** A host whose conf.fleet.delivery.url is set takes only the secrets commit its manifest names, so fleetmgr host deliver signs the manifest anew and uploads the host's bundle. A host without a registry fetches the branch itself, and is left as it is.

It needs `git`, `nix`, `ssh` on the PATH; `fleetmgr doctor` says where to get them.
