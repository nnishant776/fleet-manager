<!-- Written by `fleetmgr docs` from tools/fleetmgr/flows; edit the flows, not this. -->

# fleetmgr inventory publish

Cut each host's own files from main into its branch, host/\<name>, signed, and push them.

For an inventory whose lib.mkFleet sets hostBranches = true. Each host fetches only
its branch, host/\<name>, which holds flake.nix, flake.lock, fleet/, the host's
folder, its users' folders and the paths listed as shared, and nothing of the
other hosts. fleetmgr checks that main's newest commit is signed by a key you trust
and pushed, cuts each branch from it without touching the checkout, evaluates it,
and adds a signed commit to every branch whose files changed. Then it pushes them,
once you approve. A branch whose newest commit no key you trust signed is not
published on. With --sync, each host whose branch was pushed then syncs at once,
and fleetmgr checks that it runs the commit just pushed.

A host whose conf.fleet.delivery.url is set fetches from a registry instead, and takes only
what a manifest you signed for it names, the tag delivery/\<host>. For each such host it
publishes, fleetmgr signs and pushes a new manifest when its branch, its branch of the
secrets or its users' branches moved. Hosts without a registry are not touched. A host with a manifest
whose definition no longer sets the url gets a last delivery, as fleetmgr host deliver says.

```
fleetmgr inventory publish [HOST] [flags]

fleetmgr inventory publish --flake ~/Projects/inventory
fleetmgr inventory publish nas1 --flake ~/Projects/inventory
fleetmgr inventory publish --flake ~/Projects/inventory --sync
```

## Flags

| Flag | |
|---|---|
| `--flake` | A checkout or a flake reference, or the name of a repository (fleetmgr repo list), which means the tool's own clone of it; defaults to this directory's flake, then /etc/nixos |
| `--host` | A host to publish; give --host more than once for several; all of them by default; may be given more than once |
| `--no-check` | Do not evaluate each branch before publishing it, as on a machine without Nix |
| `--sync` | Sync each host whose branch changed, once it is pushed |
| `--repo` | For hosts that deliver through a registry: your clone of the secrets repository, or its name (fleetmgr repo list); by default the tool's own clone of the hosts' conf.secrets.repo.url, then FLEETMGR_SECRETS_REPO |

Every command also takes `--dry-run` (show every step and command; look, but
change nothing), `-y`/`--yes` (run changes without asking) and `--verbose`.
A value that is neither given nor has a default is asked for on a terminal.

## Steps

1. **Bring the tool's clone up to date.** You named a repository, so the command works in the tool's own clone of it. It is fetched, and main's newest commit is taken only if it is signed by a key you trust and follows the commit you trusted last; the clone then stands there.

2. **Compare the checkout's keys with the ones you trust.** Commits are checked against your own copy of each repository's keys, not against the checkout's fleet/allowed_signers. A difference means the keys changed since you trusted them: expected if you changed them, worth a look if not.

3. **Check main's newest commit.** Every branch is cut from it, so it must be signed by a key you trust and pushed, and the checkout clean.

4. **Cut each host's branch.** With the host's own files only. A branch whose files did not change gets no commit.

5. **Push the branches.** Hosts fetch their branch on their next sync. A push that is not a fast-forward is refused: then someone else changed the branch.

6. **Deliver the hosts that fetch from a registry.** A host whose conf.fleet.delivery.url is set takes only what a manifest you signed for it names, the tag delivery/\<host>: its branch, its branch of the secrets, and its users' branches as they are now or later. As fleetmgr host deliver does: a manifest that no longer names the tips, or runs out within half its window, is signed anew and pushed, and each host whose registry holds something else gets its bundle, encrypted to its bundle key alone. A user's branch that was rewritten keeps the manifest as it is, and says so.

7. **Sync the hosts whose branch changed.** Each host is told to sync now, instead of at its next timer, and its revision is checked against the commit just pushed. A host that fails does not stop the others.

It needs `git`, `nix`, `tar` on the PATH; `fleetmgr doctor` says where to get them.
