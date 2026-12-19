<!-- Written by `fleetmgr docs` from tools/fleetmgr/flows; edit the flows, not this. -->

# fleetmgr signing-key remove

Take a key out of the inventory's and fleet-manager's lists, once nothing you sign with uses it.

The last step of changing your signing key, after fleetmgr signing-key use, and the way
to take out a key that is lost or stolen. It refuses a key that one of your clones or
checkouts still signs with, the last key of a list, and a change that would leave out the
key the change itself is signed with. Then it takes the key out of the inventory's
fleet/allowed_signers, checks every host reads that file, commits, signed with the key
you use now, pushes, updates your copy of the inventory's keys and publishes every host's
branch. Hosts refuse the key's commits once they run the new list. With --fleet-manager
it proposes the same for fleet-manager's list, in a branch and a pull request you merge.

```
fleetmgr signing-key remove [flags]

fleetmgr signing-key remove --key ~/.ssh/fleet_manager_config_signing_key.pub --flake inventory --fleet-manager ~/src/fleet-manager
```

## Flags

| Flag | |
|---|---|
| `--flake` | A checkout or a flake reference, or the name of a repository (fleetmgr repo list), which means the tool's own clone of it; defaults to this directory's flake, then /etc/nixos |
| `--key` | Its .pub, or the private key file beside it |
| `--fleet-manager` | A checkout of fleet-manager, whose fleet/allowed_signers changes too, through a branch and a pull request you merge; by default this directory or /etc/nixos, if either is one; none leaves fleet-manager's list as it is |
| `--checkout` | Another checkout whose commits you sign, such as your secrets checkout; give --checkout once for each. The inventory checkout, fleet-manager's and the tools' own clones are counted already; may be given more than once |
| `--sync` | Sync each host whose branch changed, once it is pushed |
| `--repo` | For hosts that deliver through a registry: your clone of the secrets repository, or its name (fleetmgr repo list); by default the tool's own clone of the hosts' conf.secrets.repo.url, then FLEETMGR_SECRETS_REPO |

Every command also takes `--dry-run` (show every step and command; look, but
change nothing), `-y`/`--yes` (run changes without asking) and `--verbose`.
A value that is neither given nor has a default is asked for on a terminal.

## Steps

1. **Bring the tool's clone up to date.** You named a repository, so the command works in the tool's own clone of it. It is fetched, and main's newest commit is taken only if it is signed by a key you trust and follows the commit you trusted last; the clone then stands there.

2. **Compare the checkout's keys with the ones you trust.** Commits are checked against your own copy of each repository's keys, not against the checkout's fleet/allowed_signers. A difference means the keys changed since you trusted them: expected if you changed them, worth a look if not.

3. **Check the inventory.** The change to its fleet/allowed_signers is a commit on top of its main, so the checkout must be clean, level with origin's main, and that commit signed by a key you trust.

4. **Check your checkout of fleet-manager.** Its list changes in a commit cut from origin's main, which must be signed by a key you trust and on the line of the main you trusted: you sign the commit on top of it.

5. **Check nothing signs with it.** A checkout that signs with the key would make commits nobody takes once it is gone, and a list is never left empty, nor without the key that signs the change.

6. **Take the key out of the inventory's list.** Every line of it in fleet/allowed_signers. Every host's configuration must read that file, which is checked by evaluating them. The commit is signed with the key you use now.

7. **Push the inventory, without the key.** Puts the commit on origin's main, once it checks that a key you trust signed it, as hosts check. A push that is not a fast-forward is refused: then someone else pushed first. What you push is the commit you trust on main from then on.

8. **Update your copy of the inventory's keys.** fleetmgr checks the inventory's commits against your own copy of its keys, which takes the change as fleetmgr trust signers does: the commit that made it must be signed by a key the copy has already.

9. **Publish every host's branch.** Each host fetches its own branch, host/\<name>, which holds fleet/. Branches whose files did not change get no commit.

10. **Deliver the hosts that fetch from a registry.** A host whose conf.fleet.delivery.url is set takes only what a manifest you signed for it names, the tag delivery/\<host>: its branch, its branch of the secrets, and its users' branches as they are now or later. As fleetmgr host deliver does: a manifest that no longer names the tips, or runs out within half its window, is signed anew and pushed, and each host whose registry holds something else gets its bundle, encrypted to its bundle key alone. A user's branch that was rewritten keeps the manifest as it is, and says so.

11. **Sync the hosts whose branch changed.** Each host is told to sync now, instead of at its next timer, and its revision is checked against the commit just pushed. A host that fails does not stop the others.

12. **Propose fleet-manager stops trusting it.** fleet-manager's own list changes through a pull request you merge, as signing-key add's change did.

13. **Next.** Each host refuses the key's commits once it runs the new list.

   > Every host takes the new list at its next sync (fleetmgr host sync \<host>, or --sync here). Once fleet-manager's
   > pull request is merged, take it into your copy of its keys with fleetmgr repo sync. The key's files can go where
   > you keep old keys, or be deleted.

It needs `git`, `nix` on the PATH; `fleetmgr doctor` says where to get them.
