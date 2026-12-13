<!-- Written by `fleetmgr docs` from tools/fleetmgr/flows; edit the flows, not this. -->

# fleetmgr signing-key use

Sign with a key once both lists and every host trust it: your clones and checkouts are switched to it.

A host checks each commit it fetches against the list of the configuration it runs, so
a key it does not have yet would have it refuse your commits until it caught up. This
checks first: that the key signs (a touch, for a key on a security key, which must be in
your agent), that your copies of the inventory's and fleet-manager's keys have it and
the inventory's main lists it, and that every host runs a configuration whose list has
it, by reading the commit each runs over SSH and its fleet/allowed_signers. A host that
does not is named, and nothing changes. Then it sets the key as user.signingKey in the
tools' own clones, the inventory checkout, fleet-manager's checkout and the checkouts
you give, each only if it signs its commits already and the keys it checks signatures
against have the new key. setup and repo add take the key the clones sign with from
then on. The old key stays trusted until fleetmgr signing-key remove.

```
fleetmgr signing-key use [flags]

fleetmgr signing-key use --key ~/.ssh/fleet_signing_yubikey --flake inventory --fleet-manager ~/src/fleet-manager
fleetmgr signing-key use --key ~/.ssh/fleet_signing_pq --flake inventory --checkout ~/src/secrets --skip-host laptop3
```

## Flags

| Flag | |
|---|---|
| `--flake` | A checkout or a flake reference, or the name of a repository (fleetmgr repo list), which means the tool's own clone of it; defaults to this directory's flake, then /etc/nixos |
| `--key` | Its private key file, or the .pub of a key your agent holds |
| `--fleet-manager` | A checkout of fleet-manager, whose fleet/allowed_signers changes too, through a branch and a pull request you merge; by default this directory or /etc/nixos, if either is one; none leaves fleet-manager's list as it is |
| `--checkout` | Another checkout whose commits you sign, such as your secrets checkout; give --checkout once for each. The inventory checkout, fleet-manager's and the tools' own clones are counted already; may be given more than once |
| `--skip-host` | A host not to check, such as one that does not sync; give it once for each. From then on it refuses every new commit, each signed with the key, and cannot fetch the list that has it by itself: it takes a switch at its console, or a new enrollment; may be given more than once |

Every command also takes `--dry-run` (show every step and command; look, but
change nothing), `-y`/`--yes` (run changes without asking) and `--verbose`.
A value that is neither given nor has a default is asked for on a terminal.

## Steps

1. **Bring the tool's clone up to date.** You named a repository, so the command works in the tool's own clone of it. It is fetched, and main's newest commit is taken only if it is signed by a key you trust and follows the commit you trusted last; the clone then stands there.

2. **Compare the checkout's keys with the ones you trust.** Commits are checked against your own copy of each repository's keys, not against the checkout's fleet/allowed_signers. A difference means the keys changed since you trusted them: expected if you changed them, worth a look if not.

3. **Check the key signs.** A test signature, checked with the key: a key on a security key asks for a touch, and must be in your agent once its handle file is gone.

4. **Check your copies of the lists have it.** fleetmgr checks commits against your own copies of the keys: the inventory's, which must be on its main too, and fleet-manager's, if you keep one.

5. **Check every host runs a list that has it.** A host checks a new commit against the list of the configuration it runs, not the one it fetches: each host's running commit is read over SSH, and its fleet/allowed_signers must have the key.

6. **Sign with it.** user.signingKey in each clone and checkout that signs its commits, once the keys it checks signatures against have the new one. Nothing else changes: the old key stays trusted.

7. **Next.** The old key is trusted until you remove it.

   > Your commits are signed with KEY_PUB from now on. Once you no longer need the old key, take it out of both lists:
   > fleetmgr signing-key remove --key \<old key>.pub --flake FLAKE

It needs `git`, `nix`, `ssh`, `ssh-keygen`, `ssh-add` on the PATH; `fleetmgr doctor` says where to get them.
