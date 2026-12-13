<!-- Written by `fleetmgr docs` from tools/fleetmgr/flows; edit the flows, not this. -->

# fleetmgr unfinished forget

Drop the answers an unfinished run kept, or every one's, without running anything.

Drops the answers an unfinished run kept, so that running its command again starts
afresh and the menu no longer offers to go on with it. Nothing else changes: what the
run did stays as it is, and the steps find it out again when the command runs.
fleetmgr unfinished lists the runs by name; --all forgets them all. In the menu, x on
an unfinished run's row does the same for that run.

```
fleetmgr unfinished forget [RUN] [flags]

fleetmgr unfinished forget host-sync-pi1
fleetmgr unfinished forget --all
```

## Flags

| Flag | |
|---|---|
| `--all` | Every unfinished run's answers, rather than one's |
| `--run` | The name fleetmgr unfinished lists for it, such as host-sync-pi1 |

Every command also takes `--dry-run` (show every step and command; look, but
change nothing), `-y`/`--yes` (run changes without asking) and `--verbose`.
A value that is neither given nor has a default is asked for on a terminal.

## Steps

1. **Forget the answers kept.** They are kept in ~/.local/state/fleet/runs, one file a run; only that file goes.

