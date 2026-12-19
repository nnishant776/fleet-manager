<!-- Written by `fleetmgr docs` from tools/fleetmgr/flows; edit the flows, not this. -->

# fleetmgr inventory pin

Pin fleet-manager's newest trusted commit, or a given one, in the inventory, check every host, commit and push.

An inventory builds its hosts from fleet-manager, at the commit its flake.lock pins.
This moves that pin. fleetmgr brings its clone of fleet-manager up to date, which only
takes a commit signed by a key you trust, and pins main's newest commit, or the one
you give with --to. Every commit the pin moves over must be signed by a key you trust
too, not only the newest. It shows the commits, and asks before it pins an older one.
Then it locks the new commit and evaluates every host, so that a host the new
fleet-manager breaks is found now, not on the host. If all of them evaluate,
it commits flake.lock, signed, and pushes it once you approve. The hosts take the new
fleet-manager when you publish the inventory after that.

With --publish, fleetmgr does that in the same run: once the pin is pushed it goes on
with the last steps below, which are those of fleetmgr inventory publish, for every
host, instead of telling you to publish. With --sync, as there, it then has each host
whose branch changed sync. Every check of both commands stays, and each push is still
asked about. If the inventory pins the commit already, there is nothing to pin, and
--publish still publishes, so it also finishes a pin that was never published. If the
publish fails, the pin stays pushed: run the same command again, which finds nothing
to pin, or fleetmgr inventory publish.

```
fleetmgr inventory pin [flags]

fleetmgr inventory pin --flake inventory
fleetmgr inventory pin --publish --flake inventory
fleetmgr inventory pin --to 3f2a9c1 --flake inventory
```

## Flags

| Flag | |
|---|---|
| `--flake` | A checkout or a flake reference, or the name of a repository (fleetmgr repo list), which means the tool's own clone of it; defaults to this directory's flake, then /etc/nixos |
| `--to` | A fleet-manager commit or branch to pin; its newest main by default |
| `--publish` | Once the pin is pushed, publish each host's branch as fleetmgr inventory publish does, so that the hosts take it |
| `--sync` | With --publish: sync each host whose branch changed, once it is pushed |

Every command also takes `--dry-run` (show every step and command; look, but
change nothing), `-y`/`--yes` (run changes without asking) and `--verbose`.
A value that is neither given nor has a default is asked for on a terminal.

## Steps

1. **Bring the tool's clone up to date.** You named a repository, so the command works in the tool's own clone of it. It is fetched, and main's newest commit is taken only if it is signed by a key you trust and follows the commit you trusted last; the clone then stands there.

2. **Compare the checkout's keys with the ones you trust.** Commits are checked against your own copy of each repository's keys, not against the checkout's fleet/allowed_signers. A difference means the keys changed since you trusted them: expected if you changed them, worth a look if not.

3. **Check the inventory.** The pin is committed on top of its main, so the checkout must be clean, level with origin's main, and that commit signed by a key you trust. The pin it holds now is read from flake.lock.

4. **Bring fleet-manager's clone up to date.** The new pin is taken from the tool's own clone of fleet-manager, fetched here. A commit is pinned only if a key you trust signed it, and each commit it brings over the old pin, and it is on the line of main that you trusted.

5. **See what changes.** The commits between the old pin and the new one, so that you know what the hosts will get. Pinning an older commit is asked about first. The hosts are evaluated as they are now, to compare with after.

6. **Pin it.** Locks fleet-manager at the new commit in flake.lock, and nothing else. If the run stops before the commit, flake.lock is put back.

7. **Check every host still evaluates.** A new fleet-manager may break a host. Each host is evaluated again, and the ones whose system changes are listed.

8. **Commit the pin.** One commit that changes flake.lock only. The repository's own git settings sign it.

9. **Push it.** Puts the commit on origin's main, once it checks that a key you trust signed it, as hosts check. A push that is not a fast-forward is refused: then someone else pushed first. What you push is the commit you trust on main from then on.

10. **Next.** The pin is on main only. Each host fetches its own branch, so it gets the new fleet-manager once you publish.

   > Hosts fetch their own branches, not main: publish them now, and each host takes the new fleet-manager at its next sync:
   > fleetmgr inventory publish --flake FLAKE_GIVEN
   > Publish and sync the hosts at once: fleetmgr inventory publish --flake FLAKE_GIVEN --sync, or one host: fleetmgr host sync \<host> --flake FLAKE_GIVEN

11. **Check main's newest commit.** Every branch is cut from it, so it must be signed by a key you trust and pushed, and the checkout clean.

12. **Cut each host's branch.** With the host's own files only. A branch whose files did not change gets no commit.

13. **Push the branches.** Hosts fetch their branch on their next sync. A push that is not a fast-forward is refused: then someone else changed the branch.

14. **Deliver the hosts that fetch from a registry.** A host whose conf.fleet.delivery.url is set takes only what a manifest you signed for it names, the tag delivery/\<host>: its branch, its branch of the secrets, and its users' branches as they are now or later. As fleetmgr host deliver does: a manifest that no longer names the tips, or runs out within half its window, is signed anew and pushed, and each host whose registry holds something else gets its bundle, encrypted to its bundle key alone. A user's branch that was rewritten keeps the manifest as it is, and says so.

15. **Sync the hosts whose branch changed.** Each host is told to sync now, instead of at its next timer, and its revision is checked against the commit just pushed. A host that fails does not stop the others.

It needs `git`, `nix` on the PATH; `fleetmgr doctor` says where to get them.
