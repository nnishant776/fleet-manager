<!-- Written by `fleetmgr docs` from tools/fleetmgr/flows; edit the flows, not this. -->

# fleetmgr secrets user-retire

Take a user off the hosts that list them and delete their branch.

Removes users.\<user> from the file of every host that lists the user (a commit on the host's branch,
user-retire: \<user> on \<host>, pushed), deletes user/\<user> in your clone after saying what it held,
and shows what is still to do: deleting it on the forge. Take the user's accounts out of the
inventory first.

```
fleetmgr secrets user-retire [USER] [flags]

fleetmgr secrets user-retire alice
```

## Flags

| Flag | |
|---|---|
| `--repo` | Your clone of the secrets repository, left on main, or the name of a repository (fleetmgr repo list), which means the tool's own clone of it; defaults to FLEETMGR_SECRETS_REPO, then this directory |
| `--recovery` | Your passphrase-encrypted age identity (age -p). Empty: sops uses SOPS_AGE_KEY_FILE or SOPS_AGE_KEY |
| `--user` | The user's name: lowercase letters, digits and '-' |
| `--inventory` | Your inventory, a checkout or the name of the tool's clone, to tell whether a host whose branch is pushed fetches from a registry, and to deliver it if so; by default FLEETMGR_FLAKE, then the tool's clone of the inventory whose keys sign the secrets repository |

Every command also takes `--dry-run` (show every step and command; look, but
change nothing), `-y`/`--yes` (run changes without asking) and `--verbose`.
A value that is neither given nor has a default is asked for on a terminal.

## Steps

1. **Bring the tool's clone up to date.** You named a repository, so the command works in the tool's own clone of it. It is fetched, and main's newest commit is taken only if it is signed by a key you trust and follows the commit you trusted last; the clone then stands there.

2. **Open the secrets repository.** The change builds on the host's branch and encrypts for the recipients that branch names, so git must check its signatures against keys a pushed commit cannot change.

   ```
   $ cd REPO && git rev-parse --git-dir
   $ cd REPO && sh -c 'for f in flake.nix config tools modules; do [ -e "$f" ] && echo "$f"; done; true'
   $ cd REPO && sh -c 'f="$(git config --get gpg.ssh.allowedSignersFile)" || exit 0
case "$f" in \~/*) f="$HOME/${f#\~/}" ;; esac
case "$f" in /*) ;; *) f="$(git rev-parse --show-toplevel)/$f" ;; esac
if [ "$(git -C "$(dirname "$f")" rev-parse --is-inside-work-tree 2>/dev/null)" = true ]; then echo "inside $f"; fi'
   $ cd REPO && git config --local --default '' --get core.hooksPath
   ```

3. **Unlock your recovery identity.** Decrypted into this run's memory only, for the sops commands below. age asks for its passphrase.

   ```
   $ age -d RECOVERY
   ```

4. **Find the hosts that list USER.** The hosts whose file has users.\<user>. The keys of an encrypted file are in clear, so the list is read as it is in git.

5. **Remove USER from their files.** In a temporary worktree of each host's branch: users.\<user> removed from hosts/\<host>.yaml, which sops does with your recovery identity. One commit per host. From the next sync on the host takes the user's files from its own branch again, if it has any.

6. **Push the hosts' branches.** A host stops reading the user's branch on its next sync, which checks the commit is signed by an allowed key.

7. **Deliver the hosts that fetch from a registry.** A host whose conf.fleet.delivery.url is set takes only the secrets commit its manifest names, so fleetmgr host deliver signs the manifest anew and uploads the host's bundle. A host without a registry fetches the branch itself, and is left as it is.

8. **Show what user/USER held.** The files that go with the branch.

   ```
   $ cd REPO && git ls-tree -r --name-only USER_REF
   ```

9. **Delete the local branch user/USER.** With it go the user's files on it.

   ```
   $ cd REPO && git branch -D -q user/USER
   ```

10. **Forget the commit you trusted on user/USER.** The branch is going away, so the record of its last trusted commit (a file in your fleet state folder) goes too; if the user is enrolled again, their branch is trusted afresh.

11. **Still to do.** The branch is gone from your clone only.

   > USER is retired. Still to do:
   > 1. Delete the branch on the forge, which takes the user's files away from the hosts:
   > git -C REPO push origin --delete user/USER
   > 2. Rotate what the user could decrypt: their password and SSH keys on the hosts they were listed on,
   > and revoke their public keys on the forge now.

It needs `git`, `sops`, `age` on the PATH; `fleetmgr doctor` says where to get them.
