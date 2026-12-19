<!-- Written by `fleetmgr docs` from tools/fleetmgr/flows; edit the flows, not this. -->

# fleetmgr registry prune

Delete the versions at the delivery hosts' registries that no host takes.

Each push of a host's file moves its tag, the host's id, to a new version, and the version
before it is left untagged. A host fetches by its tag alone, so it never takes an untagged
version; and no host takes the version of an id that no host uses, such as a retired host's.
At each registry the hosts take their deliveries from, this deletes:

  - every untagged version a day old or more;
  - every version whose tags are all ids no host uses, once it is older than twice the longest
    window of the hosts' manifests (conf.fleet.delivery.windowDays): a host refuses a manifest
    whose window is longer than twice its own, so no host would take it.

An id is in use when a host's conf.fleet.delivery.id sets it, or when a manifest on origin,
delivery/\<host>, names it. Every version of an id in use is kept, and so is a version with any
other tag. When it finds no id in use at all, it deletes nothing.

It lists each registry's versions through the forge that runs the registry, with the token in
FLEETMGR_FORGE_TOKEN, shows every version it would delete and why, and asks once before it
deletes them. --dry-run only shows them.

```
fleetmgr registry prune [flags]

fleetmgr registry prune --flake inventory --dry-run
fleetmgr registry prune --flake inventory
```

## Flags

| Flag | |
|---|---|
| `--flake` | A checkout or a flake reference, or the name of a repository (fleetmgr repo list), which means the tool's own clone of it; defaults to this directory's flake, then /etc/nixos |

Every command also takes `--dry-run` (show every step and command; look, but
change nothing), `-y`/`--yes` (run changes without asking) and `--verbose`.
A value that is neither given nor has a default is asked for on a terminal.

## Steps

1. **Bring the tool's clone up to date.** You named a repository, so the command works in the tool's own clone of it. It is fetched, and main's newest commit is taken only if it is signed by a key you trust and follows the commit you trusted last; the clone then stands there.

2. **Compare the checkout's keys with the ones you trust.** Commits are checked against your own copy of each repository's keys, not against the checkout's fleet/allowed_signers. A difference means the keys changed since you trusted them: expected if you changed them, worth a look if not.

3. **Read which ids are in use.** Each host's conf.fleet.delivery: its registry, its id and its manifests' window. And the manifests on origin, delivery/\<host>: a host that leaves for the forge, or moves to another registry, still takes its deliveries from the registry its manifest names.

4. **List each registry's versions.** Through the forge that runs the registry. Each version this run would delete is shown, with why.

5. **Delete the versions no host takes.** Asked once, for all of them. A version that is deleted cannot be fetched by any host again.

It needs `git`, `nix` on the PATH; `fleetmgr doctor` says where to get them.
