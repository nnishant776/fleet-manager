<!-- Written by `fleetmgr docs` from tools/fleetmgr/flows; edit the flows, not this. -->

# fleetmgr store revive

Undo the retire of a host's id at its store, for a host retired by mistake.

fleetmgr secrets host-retire retires the id of a host that took its configuration from a store: the store
answers 404 to it from then on and refuses uploads for it, and keeps its files. A host retired by mistake
can then learn nothing new, since the store is its only source. This undoes it, with a request signed with
your key, as deliver's are. The store and the id are the host's conf.fleet.delivery in the inventory, or
--delivery and --delivery-id when its folder is gone. Then deliver the host again: its manifest went with
the retire. It is for https:// stores only: a retire deletes nothing at an oci:// registry.

```
fleetmgr store revive [HOST] [flags]

fleetmgr store revive desk1 --flake inventory
fleetmgr store revive desk1 --flake inventory --delivery https://store.example.org --delivery-id 0123456789abcdef0123456789abcdef
```

## Flags

| Flag | |
|---|---|
| `--flake` | A checkout or a flake reference, or the name of a repository (fleetmgr repo list), which means the tool's own clone of it; defaults to this directory's flake, then /etc/nixos |
| `--host` | The host whose id to revive |
| `--delivery` | The https:// address of a store (fleetmgr-store), or the oci://\<registry>/\<repository> of a registry: the host takes its configuration and secrets from it, as one file encrypted to it, instead of from the forge (conf.fleet.delivery.url). Without it, the host fetches from the forge as before; its deploy keys are made and registered either way |
| `--delivery-id` | With --delivery: the host's id at the store, 32 hexadecimal digits; by default a new random one |

Every command also takes `--dry-run` (show every step and command; look, but
change nothing), `-y`/`--yes` (run changes without asking) and `--verbose`.
A value that is neither given nor has a default is asked for on a terminal.

## Steps

1. **Bring the tool's clone up to date.** You named a repository, so the command works in the tool's own clone of it. It is fetched, and main's newest commit is taken only if it is signed by a key you trust and follows the commit you trusted last; the clone then stands there.

2. **Compare the checkout's keys with the ones you trust.** Commits are checked against your own copy of each repository's keys, not against the checkout's fleet/allowed_signers. A difference means the keys changed since you trusted them: expected if you changed them, worth a look if not.

3. **Find HOST's store and id.** --delivery and --delivery-id when given, otherwise the host's conf.fleet.delivery in the inventory.

4. **Revive its id at the store.** A request signed with your key, which the store takes from the maintainer only. It is idempotent.

5. **Next.** Its manifest went with the retire, so the store's newest file for it is one it may refuse.

   > Deliver it again, which signs a new manifest:
   > fleetmgr deliver HOST --flake FLAKE

It needs `git`, `nix`, `ssh-keygen` on the PATH; `fleetmgr doctor` says where to get them.
