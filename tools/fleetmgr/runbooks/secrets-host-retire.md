<!-- Written by `fleetmgr docs` from tools/fleetmgr/flows; edit the flows, not this. -->

# fleetmgr secrets host-retire

Remove a host and its files.

Deletes the host's branch, host/\<host>, in your clone after showing what it held, and lists what
is still to do: deleting it on the forge, and the host's deploy key. Makes no commit.

For a host that took its configuration from a store, with the inventory known (--inventory, or the tool's clone
of it): first its manifest, the tag delivery/\<host>, is deleted on origin, so that nothing more is delivered to
it; after the branch, its id is retired at the store, with a request signed with your key, so that the store
answers 404 to it; and the list of what to rotate includes its last file from the store, which stays on its
disk. fleetmgr store revive undoes the retire at the store.

```
fleetmgr secrets host-retire [HOST] [flags]

fleetmgr secrets host-retire laptop1
```

## Flags

| Flag | |
|---|---|
| `--repo` | Your clone of the secrets repository, left on main, or the name of a repository (fleetmgr repo list), which means the tool's own clone of it; defaults to FLEETMGR_SECRETS_REPO, then this directory |
| `--host` | The host's name: lowercase letters, digits and '-' |
| `--inventory` | Your inventory, a checkout or the name of the tool's clone, to tell whether a host whose branch is pushed fetches from a store, and to deliver it if so; by default FLEETMGR_FLAKE, then the tool's clone of the inventory whose keys sign the secrets repository |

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

3. **Look up host/HOST.** A host's branch is host/\<name>; a host that has none is not enrolled.

4. **Show what host/HOST holds.** The files that go with the branch.

   ```
   $ cd REPO && git ls-tree -r --name-only REF
   ```

5. **Remove HOST's manifest, delivery/HOST.** A host that took its configuration from a store has a manifest in the inventory, which names what it may take. It goes from origin first, so that nothing more is delivered to the host: CI uploads only under a manifest. A host the inventory has no manifest of took no deliveries, and nothing is done.

6. **Delete the local branch host/HOST.** With it go the host's files and its users' files on it.

   ```
   $ cd REPO && git branch -D -q host/HOST
   ```

7. **Forget the commit you trusted on host/HOST.** The branch is going away, so the record of its last trusted commit (a file in your fleet state folder) goes too; if the host is enrolled again, its branch is trusted afresh.

8. **Retire HOST's id at its store, or leave its tag at the registry.** At an https:// store: a request signed with your key, as deliver's are. The store then answers 404 to the host and refuses uploads for it; its files stay in the store's history, and fleetmgr store revive undoes it, for a host retired by mistake. At an oci:// registry: nothing is sent. Its tag cannot be deleted with the workflow's Write role, by design, so its old, encrypted version stays until you delete it in the package's settings; nothing new is delivered to it, its manifest being gone.

9. **Still to do.** The branch is gone from your clone only; the host's access ends when its deploy key goes.

   > HOST is retired. Still to do:
   > 1. Delete the branch on the forge, which takes it away from the host:
   > git -C REPO push origin --delete host/HOST
   > 2. Delete the host's deploy key on the forge; that takes effect at once.
   > 3. Rotate what the host could decrypt, which is only its own files:
   > its users' passwords and SSH keys on HOST (revoke their public keys
   > on the forge now) and whatever was in hosts/HOST.yaml.

10. **Also to rotate, as it took deliveries.** What the host could decrypt includes the files the store gave it.

   > 4. Its last file from RETIRE_STORE stays on its disk, and its bundle key opens it for good: it holds host/HOST of the
   > inventory and of the secrets, and the branches of the users it lists, as they were then. Rotate what
   > their files held for HOST, as in 3, and keep in mind that its configuration as of then is known.
   > 5. Remove HOST's folder from the inventory, and publish, so that no deliver asks for it again.

It needs `git` on the PATH; `fleetmgr doctor` says where to get them.
