<!-- Written by `fleetmgr docs` from tools/fleetmgr/flows; edit the flows, not this. -->

# fleetmgr host set

Set, unset, or add to or remove from a list, one conf.* option of a host: written where its folder defines it, checked, committed, pushed and published.

fleetmgr host set changes one of a host's settings of the fleet's options (conf.*) in its folder of the
inventory. It reads every .nix file of the folder and changes the setting where the folder defines it; one
the folder does not define yet goes into conf.nix. A setting defined elsewhere at the same priority, such as
in a module, is a conflict: it asks whether to override it with lib.mkForce (--override says yes without
asking; --yes alone does not). Only a value of a plain type is written: true or false, a number, a string, one
of a fixed set, or an item of a list of those (--action add or remove).

Every change is checked before it is committed: Nix reads each file, nixfmt lays it out without changing
its meaning, the evaluated host has the value asked for and from the file changed, the host still
evaluates, and its way in stays: SSH, the support account and its keys, and the addresses it updates from.
Then it shows the change, commits it once you agree, pushes it, and publishes the host's branch.

```
fleetmgr host set [HOST] [OPTION] [VALUE] [flags]

fleetmgr host set laptop3 conf.desktop.enable true
fleetmgr host set laptop3 conf.host.timezone --action unset
fleetmgr host set laptop3 conf.users.accounts.alice.groups docker --action add
fleetmgr host set laptop3 conf.networking.backend networkd --override
```

## Flags

| Flag | |
|---|---|
| `--flake` | A checkout or a flake reference, or the name of a repository (fleetmgr repo list), which means the tool's own clone of it; defaults to this directory's flake, then /etc/nixos |
| `--host` | A host of the inventory |
| `--action` | set a value; unset, to leave it to the fleet's default; add or remove one item of a list |
| `--option` | A conf.* option of the host, as Nix writes its name, such as conf.desktop.enable |
| `--value` | The value, as the option's type reads it: true or false, a number, a string, one of a fixed set; for add and remove, the item; null, for an option that may be null; nothing for unset |
| `--override` | Where a setting is also set outside the host's files, or in a way fleetmgr does not change in place, write a lib.mkForce that takes its place; --yes alone does not |

Every command also takes `--dry-run` (show every step and command; look, but
change nothing), `-y`/`--yes` (run changes without asking) and `--verbose`.
A value that is neither given nor has a default is asked for on a terminal.

## Steps

1. **Bring the tool's clone up to date.** You named a repository, so the command works in the tool's own clone of it. It is fetched, and main's newest commit is taken only if it is signed by a key you trust and follows the commit you trusted last; the clone then stands there.

2. **Compare the checkout's keys with the ones you trust.** Commits are checked against your own copy of each repository's keys, not against the checkout's fleet/allowed_signers. A difference means the keys changed since you trusted them: expected if you changed them, worth a look if not.

3. **Check the inventory.** The change is committed on top of the inventory's main, so the checkout must be clean, level with origin's main, and that commit signed by a key you trust. Its layout says where HOST's folder is.

4. **Change OPTION on HOST.** It is changed where the folder defines it, or added to conf.nix, then checked by evaluating the host; the change is shown, and committed only once you agree. A file nixfmt lays out differently gets a commit of its own first, which changes no meaning.

5. **Push the inventory.** Puts the commit on origin's main, once it checks that a key you trust signed it, as hosts check. A push that is not a fast-forward is refused: then someone else pushed first.

6. **Publish HOST's branch of the inventory.** The host fetches its own branch, host/HOST, not main. Only that branch is cut, checked to build from its own files alone, signed and pushed.

7. **Deliver the hosts that fetch from a registry.** A host whose conf.fleet.delivery.url is set takes only the secrets commit its manifest names, so fleetmgr host deliver signs the manifest anew and uploads the host's bundle. A host without a registry fetches the branch itself, and is left as it is.

8. **Next.** When the host takes the change.

It needs `git`, `nix`, `nixfmt` on the PATH; `fleetmgr doctor` says where to get them.
