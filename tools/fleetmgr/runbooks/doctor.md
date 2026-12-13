<!-- Written by `fleetmgr docs` from tools/fleetmgr/flows; edit the flows, not this. -->

# fleetmgr doctor

Check this machine has the tools fleetmgr uses.

Lists every program fleetmgr runs and whether it is on PATH, with the nixpkgs
package that provides each missing one. Installed through Nix, fleetmgr brings
all of them but nix itself; the bare static binary relies on the machine's own.
Then, for keys kept on a security key, it says whether ssh can use them, whether
one is plugged in, whether its PIN is set, and whether your agent holds its keys.
Those lines only inform: a machine with no security key is fine.

```
fleetmgr doctor [flags]
```

Every command also takes `--dry-run` (show every step and command; look, but
change nothing), `-y`/`--yes` (run changes without asking) and `--verbose`.

## Steps

Every step runs, whatever an earlier one found; the command fails at the end
if any found a problem.

1. **Tools on PATH.** fleetmgr shows and runs the same commands you could type, so it needs these programs.

2. **Security keys.** Only if you keep a key on a security key (a FIDO2 key): fleetmgr logs in and signs with it through your agent, and you touch the key when it blinks. Nothing here fails: a machine without one is fine.

