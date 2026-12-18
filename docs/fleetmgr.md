# 12. The fleetmgr tool

<!-- book:top — written by `fleetmgr docs` from SUMMARY.md and the headings; do not edit -->
[← 11. How delivery works inside](delivery-internals.md) · [Contents](README.md) · [13. Secrets runbooks →](secrets-runbooks.md)
<!-- /book:top -->

`fleetmgr` walks through the fleet's procedures one step at a time: installing a
machine, enrolling a host, secrets, the support key, and checks. Each step says
what it does and why, shows the exact command, asks before it changes
anything, and checks the result. `fleetmgr` alone shows a menu, and
`fleetmgr <command> --help` explains a command.

This chapter covers installing it, a first run from the menu, the menu in
full, running it without prompts, what
a run that stops leaves behind, using a key on a security key, and how the
installer gets it. Each command has a page of its own in the
[runbooks](../tools/fleetmgr/runbooks/README.md).

<!-- book:sections -->
In this chapter:

- [Installing it](#installing-it)
- [A first run from the menu](#a-first-run-from-the-menu)
- [The menu](#the-menu)
- [Without prompts](#without-prompts)
- [How fleetmgr writes a host's files](#how-fleetmgr-writes-a-hosts-files)
- [A run that stops](#a-run-that-stops)
- [A key on a security key](#a-key-on-a-security-key)
- [Runbooks](#runbooks)
- [On the installer](#on-the-installer)
- [fleetmgr secrets](#fleetmgr-secrets)
- [The old name](#the-old-name)
<!-- /book:sections -->

## Installing it

It is not installed anywhere by default.
Install it yourself where you want it:

```bash
nix profile install /etc/nixos#fleetmgr     # on a NixOS machine of the fleet
nix profile install .#fleetmgr              # or from a checkout you have checked
nix run .#fleetmgr -- host check pi1   # once, without installing
nix profile upgrade fleetmgr                # later, for a newer version
```

Install it from a checkout, not with `github:` straight from main. It runs
with your agent and, for secrets, your recovery key, so it should be code
whose signature has been checked. `/etc/nixos` on a NixOS machine of the fleet
is such a checkout: its sync checks every commit before checking it out. In a
checkout of your own, run `git verify-commit HEAD` first. For the same reason,
fleetmgr reads hosts only from `--flake`, this directory's flake or `/etc/nixos`,
and asks for `--flake` when there is none.

## A first run from the menu

This section follows one task through the menu: syncing a host, with
`fleetmgr host sync`. `fleetmgr docs` draws the pictures from the menu
itself, with example hosts, so they show it as it is. They follow your theme,
dark or light.

Run `fleetmgr` alone. The menu opens with its tasks on the left, under
headings such as Hosts and Secrets, and a guide to the highlighted row on the
right. A group's guide lists its commands, each with what it does and the
command under it.

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="screens/menu-dark.svg">
  <img src="screens/menu-light.svg" alt="The fleetmgr menu. On the left, its tasks under the headings Hosts, This machine, Secrets, Your own account and More, with Work on a host highlighted. On the right, the commands Work on a host holds, such as Check a host and Sync a host now, each with its command, such as fleetmgr host sync.">
</picture>

↑ and ↓ move, and Enter opens a group. You can also search: `/` and a few
letters keep only the rows that match, here `sync`. For a command, the guide
shows how to type it, examples, what it does and its steps.

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="screens/menu-search-dark.svg">
  <img src="screens/menu-search-light.svg" alt="The menu searched for sync. Sync a host now is highlighted, and the guide on the right shows how to type it, fleetmgr host sync [HOST], its examples, what it does and the first of its steps.">
</picture>

Enter opens the command's options, one row for each flag. A star marks the
rows the command needs. The configuration comes first, here `/etc/nixos`. The
host has no value yet: Enter on its row lists the hosts the configuration
defines.

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="screens/host-sync-hosts-dark.svg">
  <img src="screens/host-sync-hosts-light.svg" alt="The options of fleetmgr host sync, with the list of hosts open: desk1, laptop3 and pi1. On the right, what the host option is. At the bottom, the command so far: fleetmgr host sync --flake /etc/nixos.">
</picture>

Choosing desk1 fills in the rest: the address is the host's name and the
account is support, both by default. The line at the bottom is the command
the options make, the one you would type for the same run.

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="screens/host-sync-dark.svg">
  <img src="screens/host-sync-light.svg" alt="The options of fleetmgr host sync filled in: the configuration /etc/nixos, the host desk1, and by default the address desk1 and the account support; under them the switches every command takes, all off. At the bottom, the command they make: fleetmgr host sync desk1 --flake /etc/nixos.">
</picture>

`r` runs it, but first shows the command again, with the steps the run will
take. Run starts it, and Back goes back to the options. The run then shows
each step's command as it goes, and asks before it changes anything.

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="screens/host-sync-run-dark.svg">
  <img src="screens/host-sync-run-light.svg" alt="Before the run: the command, fleetmgr host sync desk1 --flake /etc/nixos, and its eight steps, from comparing the checkout's keys with the ones you trust, through reaching and syncing desk1, to its secrets and health. At the bottom, the buttons Run and Back.">
</picture>

The next section describes every part of the menu.

## The menu

`fleetmgr` alone shows its commands as a tree, the same tree as the command
line's. Each row says what it is for, such as "Work on a host" or "Check a
host", so you can find a task without knowing its command. The top holds the
groups, such as `host` and `secrets`, and the commands that stand alone, such
as `doctor`. Enter or → opens a group or a command, and Esc, ← or Backspace
goes back up. The line at the top shows the command you are building, such as
`fleetmgr › host`. The panel on the right explains the row you are on: a group
lists what each of its commands does, with the command under it, and a command
shows how to type it, what it does and its steps. `/` searches every command
by its words or its whole name, such as `host sync`, and `?` lists the keys. Commands that are not on the everyday
list, such as `fleetmgr docs`, come last, under More.

A command opens its options: one row for each of its flags, in the order the
command takes them. A row with a default starts with it, marked "(default)",
and a row the command needs is marked until it has a value. A switch is a box
that Space ticks. A choice from a short fixed list, such as `uefi` or `bios`,
is a row of buttons, of which one is on. A choice from a longer list, such as
the hosts, opens the list on Enter. A flag that may be given more than once
takes one value per line. `x` puts a row back to its default. The last rows are
the switches every command takes: `--dry-run`, `--yes` and `--verbose`. A row
that the values above it make useless, such as a question for another case, is
left out. Secrets are not among the options: the command asks for them when it
runs, so they never show in a command line.

Under the options is the command line they make: the arguments, then each flag
whose value is not its default. It is the command you would type for the same
run. A value that will not do is marked, and the command does not run until
every row will do. Run, or `r`, first shows the command line again with the
steps it will take, leaving out those the values skip, and what it will ask for
as it runs. Run there starts it, and Back goes back to the options. The command
then runs exactly as that line would, typed: it asks only what the typed
command would ask. When it is done, Enter goes back to the menu, at the same
place.

A command that reads a configuration has the configuration as its first
option. It starts with this directory's flake or `/etc/nixos`, and it is always
in the command line, so you see which one the command will use. Enter on it
offers the repositories the tools keep clones of that hold a flake (`fleetmgr
repo list`), such as your inventory, and a last row for typing a checkout or a
flake reference. So a host that only the inventory defines can be checked or
synced from the menu too. When `FLEETMGR_FLAKE` names a configuration, the
option starts with that one and stays out of the command line unless you change
it.

## Without prompts

Every question has a flag, so a command also runs without prompts. `--dry-run`
shows every step and command for a real host, and runs only the ones that
look; `--yes` makes the changes without asking.

## How fleetmgr writes a host's files

Every `.nix` file in a host's folder is a module of the host. fleetmgr writes
these files itself, laid out with nixfmt:

- `conf.nix`: the host's settings of the fleet's options (`conf.*`) that
  fleetmgr writes.
- `default.nix`: the host's own. `fleetmgr host new` writes it empty, for your
  settings.
- `hardware.nix`: hardware settings (`boot.loader.*`, `hardware.*`,
  `fileSystems`, `swapDevices`). fleetmgr writes it for GRUB on an adopted
  machine (`boot.loader.grub.device`).
- `secrets.nix`: `sops.secrets."<name>" = { };` declarations.
- `custom.nix`: anything else fleetmgr adds that fits none of the above.

fleetmgr reads every `.nix` file of the folder, and the files they import from
inside the folder. It changes a setting where it is defined, in any of these
files, including ones you wrote by hand. A setting defined nowhere yet goes to
the file for its kind (`conf.*` to `conf.nix`). Nothing moves between files.

A setting also set elsewhere at the same priority, for example in a module, is
a conflict. fleetmgr asks whether to override it with `lib.mkForce`;
`--override` says yes on the command line, and `--yes` alone does not. The
override goes in the file for its kind, or in `custom.nix` when that file
defines the setting already. A setting already forced with `lib.mkForce`
elsewhere is refused.

Every change is checked before it is committed. Nix reads each file, and
nixfmt lays it out without changing its meaning. The evaluated host has the
value asked for, from the file changed, and still evaluates. Its way in stays:
SSH, the support account and its keys, and the addresses it updates from. Then
the diff is shown, and it is committed once you agree. A file that nixfmt lays
out differently first gets a commit of its own that only lays it out.

`fleetmgr host set <host> <option> [value]` uses this for one `conf.*` option
of a plain type (bool, number, string, enum, or an item of a list of those).
`--action set|unset|add|remove` says what to do, and `--override` answers a
conflict. It also pushes, publishes the host's branch, and delivers the host if
it fetches from a registry. Its runbook is
[host set](../tools/fleetmgr/runbooks/host-set.md). `fleetmgr host new` has a
step "Set anything else" that sets other `conf.*` options from
`--set option=value` (repeatable) or, on a terminal, picked one at a time from
a list; each is checked by evaluating the host.

## A run that stops

A run that does not finish, because of Ctrl+C, a failed step or a "no", puts
back what it changed on this machine, such as half-made changes in the secrets
repository, and says what stays: commits already pushed, keys it made, a host's
identity, or a sync still running on the host. Steps that are done are skipped,
so the same command, run again, goes on from there.

When a run fails, is interrupted or is stopped, it prints the command that goes
on, with every answer as a flag. It also keeps those answers in
`~/.local/state/fleet/runs`: never secrets or anything read from standard
input, and never what it had done, since the steps look again. Running the
same command again for the same subject, with no other flags, offers them; a
run with flags of its own only says they are there, since what it leaves out
is left out on purpose. `--resume` takes them without asking, flags given then
winning, and `--forget` drops them before the run goes ahead.

`fleetmgr unfinished` lists the kept runs, newest first: each one's name, such
as `host-sync-pi1`, where it stopped, and the command that goes on from it.
`fleetmgr unfinished forget NAME` drops one run's answers without running
anything else, and `--all` drops every run's. The menu lists unfinished runs
first: opening one fills in its options with the answers it kept, and `x` on
one drops them, after asking. Kept answers expire after 14 days.

## A key on a security key

A key kept on a security key, such as a YubiKey (type `sk-ssh-ed25519`),
works with fleetmgr through your agent. Load its keys before a run:
`ssh-add -K` asks for the security key's PIN and loads the keys it holds. Add
`-t` and a time, such as `-t 8h`, for the agent to forget them after that.
fleetmgr never loads a key itself and never picks how long the agent keeps it.
Its logins never prompt, so a key meant for them should ask for a touch only,
with its PIN asked when it is loaded: one that asks for the PIN on every use
(`verify-required`) may not log in. `fleetmgr support-key add --kind hardware`
makes such a key, kept on the security key, so `ssh-add -K` loads it.
`fleetmgr signing-key add --kind hardware` makes one that signs your commits
(see [Rotating or removing a key](signing-and-trust.md#rotating-or-removing-a-key)).
Both first check, with `fido2-token`, that each security key plugged in has a
FIDO2 PIN, and refuse one without: with no PIN, loading the key asks for
nothing.

- A login asks for a touch once per host per run. fleetmgr opens one
  connection to each host it logs in to, and the run's logins share it. Logins
  that test something, such as a new key, or whether a host lets support in
  after a change, open a connection of their own, and ask for a touch of
  their own.
- Each signed commit or tag asks for a touch.
- Before each of these fleetmgr says "Touch your security key when it blinks".
  When one fails, it says to try again, and how to load the key. A signing key
  that is on a security key but not in your agent is pointed out before it
  fails.
- Nothing fleetmgr loads or opens outlives the run: the shared connections,
  and the one-key agent of the admin steps, end with it, also when fleetmgr is
  killed outright or crashes. On Linux the kernel stops them with fleetmgr;
  elsewhere they end within the hour.

`fleetmgr doctor` says whether ssh can use such keys, whether one is plugged
in, whether its PIN is set (with `fido2-token`, from libfido2, which fleetmgr
installed with Nix has), and whether your agent holds keys on one. Those
lines only inform: a machine without a security key is fine.

## Runbooks

Each command has a page in [`tools/fleetmgr/runbooks`](../tools/fleetmgr/runbooks/README.md)
with its flags and its steps. `fleetmgr docs` writes the pages from the commands
themselves, and the tests fail when they are out of date.

## On the installer

On the NixOS installer, `bootstrap` runs `fleetmgr install` (see [First run](../README.md#first-run) in the README). For that, every push to `main` that changes the tool
publishes static binaries for Linux and macOS as the latest release, with
`SHA256SUMS` and an attestation for each; `gh attestation verify <file> --repo
nnishant776/fleet-manager` checks where a binary came from. `.#fleetmgr-static` builds
it with Nix instead. With `REV`, as the line from `fleetmgr install prep` gives
it, `bootstrap` builds `fleetmgr` from that commit rather than taking the latest
release, which is whatever `main` had when CI last ran.

## fleetmgr secrets

`fleetmgr secrets …` is the one tool for the secrets repository: `host-enroll`,
`host-rekey`, `host-retire`, `user-password`, `user-key`, `user-keys` (a user's
login and sudo keys, pushed with the branch), `user-enroll`, `user-retire` and
`user-remove` (a user's file on a host's branch, once the host no longer needs
it). They work in the folder `--repo` names, else the one `FLEETMGR_SECRETS_REPO`
names, else the folder you run them from, and refuse a folder that holds a
`flake.nix`, such as an inventory, since that is not the secrets repository.
`secrets host-enroll` and `host-rekey` are only the secrets half of
`fleetmgr host enroll` and `host rekey`. See
[Secrets](secrets.md). `nix run .#fleetmgr-secrets` is kept as
another name for it, for what ran it before. The commands that a user with a branch
of their own runs for themselves are `fleetmgr user init`, `password`, `keys` and
`secret set|unset`. On a host whose
configuration sets `fleet.support.keysFromSecrets`, `fleetmgr support-key add`,
`remove` and `rotate` change support's keys there instead of in the configuration; and
`fleetmgr host enroll` checks, before it switches the host, that its branch holds every
secret the configuration declares, reading the sops files without decrypting them.
Run on a host that is already enrolled, `fleetmgr host enroll` completes its
identity: it makes a missing bundle key and updates the host's record, and a
host that takes deliveries is then delivered again, to that key. A host that
still fetches from the forge moves to the fleet's registry in the same run,
unless you give `--forge`. The host's own `fleetmgr-secrets-sync` makes the
key, so the host must run a fleet-manager that has bundle keys. If it runs an
older one, `host enroll` stops with "desk1's own fleetmgr-secrets-sync makes no bundle
key: sync desk1 to a fleet-manager that has bundle keys, then run this
again", and enrolls nothing. A host in that state needs the order in
[Hosts from before the bundle key](delivery-runbook.md#hosts-from-before-the-bundle-key).
`fleetmgr host rekey` moves an enrolled host to a new, post-quantum age key,
and keeps its bundle key, or makes one for a host that has none.
`fleetmgr host check` notes the host's files that still name a classic key,
and a bundle key that is classic.

`secrets host-enroll`, `secrets host-rekey` and `fleetmgr host new` take the
enrollment file with `--from` and the SHA-256 the installer showed for it with
`--enroll-sha256`, and refuse a file that does not match. Without the flag,
each asks for the hash on a terminal. `host enroll` and `host adopt` copy the
file from the host over SSH and compare the SHA-256 on both ends themselves.

## The old name

Until November 2026 the tool was called `fleet`, and its shell twin
`fleet-secrets`. The programs on hosts were `fleet-sync-now`,
`fleet-secrets-sync` and the rest. It was renamed because nixpkgs already has
`fleet` and `fleetctl`, the server and admin tool of FleetDM, a
device-management product that a fleet like this one might also run.

Every command is the same with the new name: `fleet host check` is now
`fleetmgr host check`. To move over, remove the old install and install the new
one:

```bash
nix profile remove fleet
nix profile install /etc/nixos#fleetmgr
```

Also rename any `FLEET_*` variable you set, such as `FLEET_THEME` or
`FLEET_SECRETS_REPO`, to `FLEETMGR_*`.

Some things did not change. The tool's state stays in `~/.local/state/fleet` and
`~/.local/share/fleet`, so your trusted keys, trusted commits and the tools' own
clones carry over. So does the `gpg.ssh.allowedSignersFile` setting in your
checkouts, which points there. On hosts, `/var/lib/fleet` and
`/var/lib/fleet-sync` stay too. The configuration still says `conf.fleet`, since
it is about the fleet, not the tool.

A host gets the new program names when its branch of the inventory pins a
fleet-manager commit that has them; until then it still has the old ones. Move
the pin and publish the branches with `fleetmgr inventory pin --publish` before
you enroll a new host with `fleetmgr host enroll`.

<!-- book:bottom -->
---

[← 11. How delivery works inside](delivery-internals.md) · [Contents](README.md) · [13. Secrets runbooks →](secrets-runbooks.md)
<!-- /book:bottom -->
