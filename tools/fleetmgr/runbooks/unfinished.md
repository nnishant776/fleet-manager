<!-- Written by `fleetmgr docs` from tools/fleetmgr/flows; edit the flows, not this. -->

# fleetmgr unfinished

List the unfinished runs whose answers are kept, and the line that goes on with each.

A run that fails, is interrupted or is stopped before its end keeps the answers it
was given, in ~/.local/state/fleet/runs, so that running the same command for the same
subject again offers them. This lists them, newest first: each one's name, where it
stopped, and the line that goes on from it. fleetmgr unfinished forget drops them;
they are forgotten by themselves 14 days after the run.

```
fleetmgr unfinished [flags]

fleetmgr unfinished
```

Every command also takes `--dry-run` (show every step and command; look, but
change nothing), `-y`/`--yes` (run changes without asking) and `--verbose`.

## Steps

1. **List them.** What is kept in ~/.local/state/fleet/runs: only answers, never what a run did.

