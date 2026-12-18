<!-- Written by `fleetmgr docs` from tools/fleetmgr/flows; edit the flows, not this. -->

# fleetmgr secrets host-enroll

Only the secrets repository's half of fleetmgr host enroll: admit a host from an enrollment file you already have.

Creates the host's branch, host/\<host>, with its empty encrypted file, encrypted to the host and
your recovery recipient, and the enrollment file as a record; commits, and shows the deploy key to
register. First it checks the file against the SHA-256 the installer showed (--enroll-sha256), and
changes nothing when they differ. A host that has its branch with this identity already is left as
it is, except that its record is updated, in a commit of its own, when the file names a bundle key
and the record names none or another one (the deploy keys must be the record's), or when the file
names no deploy keys and the record names some, as for a host whose keys were removed once it took
deliveries, or the other way round, as for a host that moves back to the forge. Push the branch after.
A new host's age recipient must be post-quantum (age1pq1…), as fleetmgr-secrets-sync init makes.
To enroll a running host, use fleetmgr host enroll, which does this and the steps on the host.

```
fleetmgr secrets host-enroll [HOST] [flags]

fleetmgr secrets host-enroll laptop1 --from laptop1.enroll --enroll-sha256 'sha256: 1a2b 3c4d 5e6f 7081 92a3 b4c5 d6e7 f801'
ssh support@laptop1 sudo cat /var/lib/fleet/laptop1.enroll | fleetmgr secrets host-enroll laptop1 --from - --enroll-sha256 1a2b3c4d5e6f708192a3b4c5d6e7f801
```

## Flags

| Flag | |
|---|---|
| `--repo` | Your clone of the secrets repository, left on main, or the name of a repository (fleetmgr repo list), which means the tool's own clone of it; defaults to FLEETMGR_SECRETS_REPO, then this directory |
| `--recovery` | Your passphrase-encrypted age identity (age -p). Empty: sops uses SOPS_AGE_KEY_FILE or SOPS_AGE_KEY |
| `--host` | The host's name: lowercase letters, digits and '-' |
| `--from` | The host's enrollment file, as written by fleetmgr-secrets-sync init, or - for standard input |
| `--enroll-sha256` | The enrollment file's SHA-256, as the installer shows it or sudo fleetmgr-identity --sum prints it on the host; the sha256: in front, spaces and capitals are ignored (quote it when it has spaces), and at least its first 32 hex digits are needed |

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

3. **Read the enrollment file.** It holds the host's public keys: the age recipient its secrets are encrypted to, the bundle recipient its deliveries are encrypted to, and, for a host that fetches from the forge, the deploy keys it fetches with.

4. **Check the enrollment file against the installer's hash.** The file may come on a USB stick or as a copy over SSH. The SHA-256 the installer shows on its own screen proves it is the file the host made; if they differ, nothing is changed.

5. **Look up host/HOST.** A host's branch is host/\<name>; a host that has one is enrolled. A branch of another identity is re-keyed, not enrolled over. A branch of this identity whose record names no bundle key, or another one, or deploy keys the host no longer has, or none for a host that has them again, has only its record updated.

6. **Unlock your recovery identity.** Decrypted into this run's memory only, for the sops commands below. age asks for its passphrase.

   ```
   $ age -d RECOVERY
   ```

7. **Open a worktree of BRANCH.** The change is made in a temporary worktree of the branch, so that your checkout stays on main and the commit holds this change and nothing else. It goes away at the end, or when the run stops.

8. **Create hosts/HOST.yaml.** sops encrypts an empty document to the host and to your recovery recipient.

9. **Write the enrollment record.** enroll holds the host's public identity as the host wrote it. Hosts do not read it; fleetmgr host deliver encrypts the host's bundles to the bundle key it names, and it records what the branch was made for.

10. **Commit the new branch.** The record and the empty file, in one commit signed with your key, if this checkout signs; hosts accept only signed commits. Push the branch afterwards.

11. **Commit the updated record.** Only for a host enrolled with this identity whose record names no bundle key, or another, or deploy keys its file no longer names, or none where its file names some: the record alone, as host-enroll: HOST, its bundle key, host-enroll: HOST, its deploy keys removed, or host-enroll: HOST, its deploy keys added. Push the branch afterwards.

12. **Remove the worktree.** It was only for this change; the commit is on BRANCH in your clone.

   ```
   $ cd REPO && git worktree remove --force WORK
   ```

13. **Register HOST's deploy key.** The host fetches this repository with it; it must be read-only.

   > Secrets deploy key of HOST:
   > DEPLOY_KEY
   > 
   > Register it read-only on the secrets repository (the web page, Settings -> Deploy keys,
   > is the safer route), or with:
   > gh repo deploy-key add \<file holding the key above> --title HOST

It needs `git`, `sops`, `age` on the PATH; `fleetmgr doctor` says where to get them.
