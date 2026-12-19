<!-- Written by `fleetmgr docs` from tools/fleetmgr/flows; edit the flows, not this. -->

# fleetmgr signing-key add

Make a key that signs commits, and have the inventory and fleet-manager trust it beside your current one.

Hosts build only commits signed by a key in the inventory's fleet/allowed_signers, as
the configuration they run has it, and pins take only fleet-manager commits signed by
a key in fleet-manager's. This makes a new key, unless the file is there: on a hardware
security key (a touch for every commit, and its PIN when you load it into your agent), or
a software key with a passphrase, classic (Ed25519) or post-quantum (ML-DSA-44 with
Ed25519). It adds the key to the inventory's list, beside the keys there, checks that
every host reads that list, and commits, signed with your current key. It pushes the
commit, publishes every host's branch, and updates your own copy of the inventory's keys.
With --fleet-manager it also adds the key to fleet-manager's list, in a commit on top of
its main pushed to a branch of its own, and opens a pull request for you to merge (through
the forge's API, with FLEETMGR_FORGE_TOKEN set); nothing is pushed to fleet-manager's main.
Your current key keeps signing until fleetmgr signing-key use, which waits until every host
runs the new list.
A hardware key is loaded into your agent by you (ssh-add -K), and its handle file is
deleted once your agent holds it: fleetmgr never loads a key into your agent.

```
fleetmgr signing-key add [flags]

fleetmgr signing-key add --key ~/.ssh/fleet_signing_yubikey --kind hardware --flake inventory --fleet-manager ~/src/fleet-manager
fleetmgr signing-key add --key ~/.ssh/fleet_signing_pq --kind pq --flake inventory
```

## Flags

| Flag | |
|---|---|
| `--flake` | A checkout or a flake reference, or the name of a repository (fleetmgr repo list), which means the tool's own clone of it; defaults to this directory's flake, then /etc/nixos |
| `--key` | A private key file; made unless it, or its .pub, is there |
| `--kind` | hardware (a FIDO2 security key: a touch for every commit, its PIN when you load it into your agent), software (Ed25519, with a passphrase) or pq (post-quantum, ML-DSA-44 with Ed25519, with a passphrase); hardware by default |
| `--label` | Free text that git does not compare with anything, in one word, such as your forge's noreply address; the inventory checkout's user.email by default |
| `--fleet-manager` | A checkout of fleet-manager, whose fleet/allowed_signers changes too, through a branch and a pull request you merge; by default this directory or /etc/nixos, if either is one; none leaves fleet-manager's list as it is |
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

5. **Check the security key has a PIN.** Only for a hardware key. A key kept on the security key loads into an agent only after its PIN; with no PIN set, whoever holds the security key loads it. Making the key uses whichever security key you touch, so each one plugged in must have a PIN.

   ```
   $ fido2-token -L
   $ fido2-token -I DEVICE
   ```

6. **Make the new key.** A hardware key keeps its private half on the security key: making it asks for the PIN and a touch, and every signature for a touch. A software key gets a passphrase.

7. **Load the new key into your agent.** Signing then takes a touch, with the PIN asked once, when you load it. The handle file goes: with the security key and a touch it signs without the PIN. fleetmgr never loads a key into your agent, nor picks how long your agent keeps it.

   ```
   $ ssh-add -L
   ```

8. **Add the key to the inventory's list.** Beside the keys there, in fleet/allowed_signers. Every host's configuration must read that file, which is checked by evaluating them. The commit is signed with your current key, which the hosts trust already.

9. **Push the inventory, with the new key.** Puts the commit on origin's main, once it checks that a key you trust signed it, as hosts check. A push that is not a fast-forward is refused: then someone else pushed first. What you push is the commit you trust on main from then on.

10. **Update your copy of the inventory's keys.** fleetmgr checks the inventory's commits against your own copy of its keys, which takes the change as fleetmgr trust signers does: the commit that made it must be signed by a key the copy has already.

11. **Publish every host's branch.** Each host fetches its own branch, host/\<name>, which holds fleet/. Branches whose files did not change get no commit.

12. **Deliver the hosts that fetch from a registry.** A host whose conf.fleet.delivery.url is set takes only what a manifest you signed for it names, the tag delivery/\<host>: its branch, its branch of the secrets, and its users' branches as they are now or later. As fleetmgr host deliver does: a manifest that no longer names the tips, or runs out within half its window, is signed anew and pushed, and each host whose registry holds something else gets its bundle, encrypted to its bundle key alone. A user's branch that was rewritten keeps the manifest as it is, and says so.

13. **Sync the hosts whose branch changed.** Each host is told to sync now, instead of at its next timer, and its revision is checked against the commit just pushed. A host that fails does not stop the others.

14. **Propose the key to fleet-manager.** fleet-manager's own list changes through a pull request you merge, never by a push to its main: a commit on top of its main, in a worktree of its own, signed with your current key and pushed to a branch of its own.

15. **Next.** Your current key signs until you switch, once the new key is trusted everywhere.

   > Every host takes the new list at its next sync (fleetmgr host sync \<host>, or --sync here). Once each host
   > runs it, and fleet-manager's list has the key (merge the pull request, then run fleetmgr repo sync), sign with it:
   > fleetmgr signing-key use --key KEY --flake FLAKE_GIVEN
   > Your current key stays trusted until you remove it, after that: fleetmgr signing-key remove.

It needs `git`, `nix`, `ssh-keygen`, `ssh-add` on the PATH; `fleetmgr doctor` says where to get them.
