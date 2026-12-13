<!-- Written by `fleetmgr docs` from tools/fleetmgr/flows; edit the flows, not this. -->

# fleetmgr secrets recovery finish

Remove the previous recovery key from every file, once the new one opens them all.

For a move that fleetmgr secrets recovery rotate started. It opens your new recovery identity and checks that it
opens every file alone, on every host's branch and the branch of each user a host lists; then it removes the previous recovery key from every
file, checks that none names it and that each still opens with the new identity, and pushes the branches
after asking. The previous identity then opens no file, and the move ends. The file holding the previous
identity is left for you to delete.

```
fleetmgr secrets recovery finish [flags]

fleetmgr secrets recovery finish
```

## Flags

| Flag | |
|---|---|
| `--repo` | Your clone of the secrets repository, left on main, or the name of a repository (fleetmgr repo list), which means the tool's own clone of it; defaults to FLEETMGR_SECRETS_REPO, then this directory |
| `--recovery` | Your passphrase-encrypted age identity (age -p); ~/.fleet/recovery.age by default |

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

3. **Check a move is in progress.** fleetmgr secrets recovery rotate starts one, and records the previous key until this ends it. Origin is fetched, so that no branch is left out.

4. **Unlock your new recovery identity.** RECOVERY, which must be the identity rotate put in place. Decrypted into this run's memory only; age asks for its passphrase.

5. **Check every file opens with the new identity alone.** Before the previous key goes: a file the new identity cannot open would be left to the host alone.

6. **Remove the previous recovery key from every file.** On every host's branch and the branch of each user a host lists, each file that names it. One commit per branch, signed, in a temporary worktree.

7. **Check no file names the previous key.** And that each still opens with the new identity alone.

8. **Push the branches.** All at once (--atomic): a host takes its branch and its users' branches as one.

9. **End the move.** The previous key is no longer cached: new files are encrypted to the new recovery key alone.

It needs `git`, `sops`, `age`, `age-keygen`, `env` on the PATH; `fleetmgr doctor` says where to get them.
