<!-- Written by `fleetmgr docs` from tools/fleetmgr/flows; edit the flows, not this. -->

# fleetmgr secrets recovery rotate

Make a new post-quantum recovery identity, and add it to every file beside the old one.

Makes a new post-quantum recovery identity (age-keygen -pq) in memory, writes it passphrase-protected
beside the old one (recovery-new.age), and opens it again to check it. With --backup it writes a second
copy there, checked the same way. Then it adds the new key's recipient to every file on every host's
branch and on the branch of each user a host lists, keeping every recipient a file has, checks that every
file opens with the new identity alone, and pushes the branches after asking. Only then does the new
identity take the old one's place; the old one is kept beside it (recovery-classic.age) until fleetmgr
secrets recovery finish removes the old key from every file. Until then every file opens with either.
Hosts take no part: they open their files with their own keys. The branch of a user no host lists is
left as it is, since no host reads it. A run that stops carries on, with the new identity it made, when
run again. Your passphrases: the old one once, the new one twice and once more to check it.

```
fleetmgr secrets recovery rotate [flags]

fleetmgr secrets recovery rotate
fleetmgr secrets recovery rotate --backup /media/stick/recovery.age
```

## Flags

| Flag | |
|---|---|
| `--repo` | Your clone of the secrets repository, left on main, or the name of a repository (fleetmgr repo list), which means the tool's own clone of it; defaults to FLEETMGR_SECRETS_REPO, then this directory |
| `--recovery` | Your passphrase-encrypted age identity (age -p); ~/.fleet/recovery.age by default |
| `--backup` | A file for a second passphrase-protected copy of the new identity, written and checked, such as one on a USB stick; none by default |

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

3. **See where the move stands.** A move already in progress is finished with fleetmgr secrets recovery finish, not started again. A new identity an earlier run of this made, recovery-new.age, is carried on with, so that no file gains a key nobody keeps. Origin is fetched, so that no branch is left out.

4. **Unlock your recovery identity.** The one that opens every file today, which must be the one recovery.pub names: sops adds the new key to each file with it. Decrypted into this run's memory only; age asks for its passphrase.

5. **Make the new recovery identity.** A post-quantum key (age-keygen -pq), made in memory and written straight into NEW_PATH, behind a passphrase age asks for twice; it never touches the disk in clear. The file is opened again, with that passphrase, and must hold the same key.

6. **Open the new recovery identity an earlier run made.** NEW_PATH holds it; age asks for the passphrase you gave it.

7. **Write the backup copy.** A second copy of the new identity, in the file --backup names, behind a passphrase, opened again and checked like the first. One there already must hold the same key.

8. **Add the new recovery key to every file.** On every host's branch and the branch of each user a host lists, each file encrypted with sops gains the new key's recipient, and keeps every one it has, the old recovery key's too. A file that names the new key already is left alone. One commit per branch, signed, in a temporary worktree.

9. **Check every file opens with the new identity alone.** Before anything is pushed: each file is decrypted, to nowhere, with the new identity and no other key sops could find.

10. **Push the branches.** All at once (--atomic): a host takes its branch and its users' branches as one. Hosts open the files with their own keys, as before.

11. **Put the new identity in place.** RECOVERY becomes the new identity, and the old one moves beside it, to PREVIOUS_PATH. The new recipient is cached for the next commands, and the old one too, until finish: new files are encrypted to both.

12. **Next.** The old key comes out of the files only once you have kept a copy of the new identity.

   > Every file now opens with your new recovery identity, RECOVERY, and with the old one, now
   > PREVIOUS_PATH. Keep a copy of the new one, with its passphrase, where you keep such things. Then run
   > fleetmgr secrets recovery finish
   > which removes the old key from every file.

It needs `git`, `sops`, `age`, `age-keygen`, `env` on the PATH; `fleetmgr doctor` says where to get them.
