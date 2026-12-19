# 9. A private fleet

<!-- book:top — written by `fleetmgr docs` from SUMMARY.md and the headings; do not edit -->
[← 8. Secrets](secrets.md) · [Contents](README.md) · [10. Delivery: hosts that fetch from a registry →](delivery.md)
<!-- /book:top -->

How a fleet keeps its hosts and users in a private repository, the inventory,
and works with it from day to day: setting one up, the key a host reads it
with, host branches, moving to a newer fleet-manager, installing hosts,
bringing running machines in, and hosts that take their configuration from a
registry. It builds on
[Signing commits and trusting them](signing-and-trust.md) and
[Secrets](secrets.md).

<!-- book:sections -->
In this chapter:

- [Setting one up](#setting-one-up)
- [The configuration key](#the-configuration-key)
- [Each host gets only its own files](#each-host-gets-only-its-own-files)
- [What a host fetches](#what-a-host-fetches)
- [Its own CI](#its-own-ci)
- [Moving to a newer fleet-manager](#moving-to-a-newer-fleet-manager)
- [Installing a host from it](#installing-a-host-from-it)
- [Bringing in a running NixOS machine](#bringing-in-a-running-nixos-machine)
- [Moving a host fleet-manager defines](#moving-a-host-fleet-manager-defines)
- [Moving a running host to it](#moving-a-running-host-to-it)
- [Hosts that take their configuration from a registry](#hosts-that-take-their-configuration-from-a-registry)
<!-- /book:sections -->

## Setting one up

The hosts in fleet-manager's `hosts/` are examples and test hosts. A real
fleet can keep its hosts and users in a private repository instead. That
repository pins fleet-manager and builds its hosts with `lib.mkFleet`:

```nix
{
  inputs.fleet-manager.url = "git+https://github.com/nnishant776/fleet-manager";
  outputs = { self, fleet-manager }: fleet-manager.lib.mkFleet {
    inherit self;
    hosts = ./config/hosts;             # one folder per host, as hosts/ in fleet-manager
    users = ./config/users;             # optional, as users/ in fleet-manager
    extraSystems = [ "x86_64-linux" ];  # the apps where you and CI run them
    hostBranches = true;                # each host fetches only its own files (below)
    deliveryUrl = "oci://ghcr.io/example-org/fleet";  # the fleet's registry (optional)
  };
}
```

`deliveryUrl` is the fleet's OCI registry. It is optional and `null` by
default. Every host that sets `conf.fleet.delivery.id` and no
`conf.fleet.delivery.url` of its own takes it as its registry, so the address is
written once, here. A host that sets its own url keeps it. A host with an id
and no registry at all, neither its own nor this one, does not evaluate. See
[Hosts that take their configuration from a
registry](#hosts-that-take-their-configuration-from-a-registry) below, and the
[delivery runbook](delivery-runbook.md) for setting a registry up.

`forge` names the forge the inventory and the secrets repository are on. It
is optional, and GitHub by default. A Gitea or a Forgejo is declared with its
address and, best, its SSH host keys, as a known_hosts file has them:

```nix
forge = {
  kind = "gitea";                       # a Gitea or a Forgejo
  url = "https://forge.example.org";    # its web address, https:// only
  sshHostKeys = ''
    forge.example.org ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAA…
  '';
};
```

- **The host keys.** Every host checks each fetch over SSH, of its
  configuration and of its secrets, against `sshHostKeys`, which it gets as
  `conf.fleet.forge.sshHostKeys`, and offers ssh only the key types listed.
  Each line is a host (`[forge.example.org]:2222` for another port), a key
  type and a key; lines that start with `#` are left out. `ssh-keyscan
  forge.example.org` prints them, but check them against what the forge's
  administrator publishes: a machine in the middle would answer it too. With
  no `sshHostKeys`, a host takes the key the forge shows the first time and
  holds to it after that. A forge of `kind` `github` has GitHub's published
  keys, which fleet-manager carries, and takes no `sshHostKeys`.
- **What fleetmgr asks it.** fleetmgr registers and deletes deploy keys, and
  opens the pull request of a change to fleet-manager's signers file, on the
  forge; for an inventory whose origin is on `github.com` it also starts the
  inventory's deliver workflow. It asks the forge's HTTP API: GitHub's, at `https://api.github.com`, for a
  repository on `github.com`, and the declared Gitea's or Forgejo's, under
  `<url>/api/v1`, for a repository on its host. Both take the token in
  `FLEETMGR_FORGE_TOKEN`, which you set; fleetmgr reads it from nowhere else.
  The token must be one that can register and delete deploy keys, start
  workflows and open pull requests on the repositories. On GitHub, for
  example, `export FLEETMGR_FORGE_TOKEN=$(gh auth token)` gives it the login
  of `gh`.

  The token is sent to the API's `https://` address only, never to an
  address the forge redirects to, and never shown. A call that changes
  something goes through the run's confirmation as a command does, and is not
  made in a dry run. With no token, fleetmgr says so, and shows what to do by
  hand instead, as it does for any forge it cannot ask.
- **What it refuses.** A `kind` other than `github` or `gitea`, a gitea with
  no `url` or with one that is not `https://host[/path]`, a github `url`
  other than `https://github.com`, `sshHostKeys` on a github, any other
  attribute, and a key line that is not host, type and key (or has a marker
  such as `@revoked`). The inventory then fails to evaluate, with the reason.
- **The limits.** The install, and `fleetmgr host enroll` on a machine that
  runs no fleet configuration, check GitHub's keys only: another forge's key
  is taken the first time they connect, if it is of a type GitHub's keys
  have. fleetmgr starts the delivery workflow that pushes the hosts' files
  from CI only for an inventory whose origin is on `github.com`.

The inventory then looks like this:

```
flake.nix               pins fleet-manager, and builds config/ with lib.mkFleet
flake.lock              the exact fleet-manager, and so nixpkgs, the hosts build with
config/hosts/<host>/    one folder per machine
config/users/<user>/    optional per-user configuration (configuration only)
fleet/allowed_signers   the keys whose signed commits the hosts accept
```

Its machines deploy from the private repository: each records that
repository's commit as its revision, verifies it against the signers file its
configuration names, and builds with the fleet-manager its `flake.lock` pins.
Moving to a newer fleet-manager is a signed commit there that updates the
lock. A host's folder works the same there; only the path to a signers file
changes with the depth, as in `../../../fleet/allowed_signers`.

Passwords and keys are not kept in the inventory; they are in the
secrets repository (see [Secrets](secrets.md)). On a host with secrets, SSH login and sudo
keys come from there only, so the only key material in the inventory is
`fleet/allowed_signers`.

Your signature on that commit vouches for the fleet-manager it pins, so pin a
commit whose signature you have checked, by its hash. Check it in a
fleet-manager checkout of your own, set up by `fleetmgr setup` to check
signatures:

```bash
git -C <fleet-manager checkout> fetch origin
git -C <fleet-manager checkout> verify-commit origin/main
nix flake lock --override-input fleet-manager \
  "git+https://github.com/nnishant776/fleet-manager?rev=$(git -C <fleet-manager checkout> rev-parse origin/main)"
```

The input is `git+https://`, not a tarball input such as `github:`. With git,
the files Nix gets are the ones the commit's hash names. A tarball input is
one the forge makes, and nothing checks it against the commit.

Give the tools a clone of the inventory of their own, with `fleetmgr repo add`
([The tools' own clones](signing-and-trust.md#the-tools-own-clones) in *Signing commits and trusting them*). The
commands below then take its name for `--flake`, such as `--flake inventory`;
a path to a checkout works as well.

## The configuration key

A private repository needs a key to read. Each host's secrets deploy key is
registered on the secrets repository, so a host has a second key for its
configuration: `config_deploy_key`, next
to `secrets_deploy_key` for the secrets. The host
makes it with the rest of its identity when it is set up to fetch from the
forge (`fleetmgr-secrets-sync init --deploy-keys`), and its enrollment file
lists it as `config_deploy_pubkey`. A host that takes deliveries has no such
key, since its configuration comes in its file. A host fetches with it
whenever its configuration names an SSH address; an `https://` one is fetched with no key:

```nix
conf.fleet.repo.url = "git@github.com:example-org/inventory.git";
```

The key has to be a read-only deploy key of the private repository.
`fleetmgr host enroll <host> --flake <checkout>` registers it on the forge,
through the forge's API (see `forge` above), or has you add it on the forge's
web page.

## Each host gets only its own files

Add `hostBranches = true;` to the
`lib.mkFleet` call above, and each host tracks a branch of its own,
`host/<name>`, instead of `main`. The branch holds:

- `flake.nix`, `flake.lock` and `fleet/`;
- the host's folder and the folders of its users;
- the paths listed in `shared`, such as modules the hosts share.

Nothing of the other hosts is on it. Hosts, the installer and enroll fetch
that one branch, so the other hosts' definitions never reach a host's
checkout or its Nix store. `main` stays the full inventory: you edit there,
and CI checks it. After pushing a change to `main`, run this on your machine:

```bash
fleetmgr inventory publish --flake <checkout>
```

It checks that main's newest commit is signed by a key you trust, follows the
commit you trusted last on main, and is pushed.
It cuts each host's branch from that commit without touching the checkout, and
checks that each host builds from its branch alone. Then it adds a signed
commit to every branch whose files changed, and pushes them once you approve.
A host that needs a file outside its folder fails that check; list the file in
`shared`. Each branch has a history of its own, so a host still refuses older
commits. One limit remains: root on a host can still use
its configuration key to fetch the other branches, since a deploy key gives
read access to the whole repository, not to one branch.

To sync a host right away, instead of at its next sync, run
`fleetmgr host sync <host>`: it starts the host's sync, waits, and shows what the
host runs, its secrets and its health.
`fleetmgr inventory publish --flake <checkout> --sync` publishes and then syncs
every host whose branch changed, one after another, and checks that each runs
the commit just pushed.

## What a host fetches

Its own branch of the inventory, `host/<host>`, and its own branch `host/<host>`
in the secrets repository, plus the branches `user/<u>` there of the users its
secrets file lists. It verifies the newest commit of each against
`fleet/allowed_signers` of the configuration it runs, and a user's branch also
against that user's own key. It builds with the fleet-manager that
`flake.lock` pins, by its hash.

## Its own CI

fleet-manager's CI never sees an inventory's hosts: it tests the `fleetmgr` tool,
and its weekly flake update evaluates only fleet-manager's own example and test
hosts. So the inventory needs a check of its own:
`nix run .#check-purity` evaluates every host, and CI should run it on every
push and pull request.

## Moving to a newer fleet-manager

The inventory pins one
commit of fleet-manager in its `flake.lock`. To move it, run
`fleetmgr inventory pin --publish --flake inventory` (the name of the clone, or
a checkout). It takes fleet-manager's newest main, or the commit
you give with `--to`, only if a key you trust signed it. It shows the commits
the pin moves over, and pins only if each is signed by a key you trust. It
evaluates every host before and after, and names the hosts whose system
changes. Then it commits `flake.lock`, signed, and pushes it once you
approve. Hosts take the new fleet-manager when their branches are published,
not with the commit on main, and `--publish` does that in the same run. It goes
on with the steps of `fleetmgr inventory publish`, which make every check
described above and ask before they push the branches. Add `--sync` to sync
each host whose branch changed afterwards.

Without `--publish` the pin stops at main and tells you to publish, and the hosts
get nothing until you do. If a pin was made that way and never published,
`pin --publish` finds nothing to pin and publishes. If the publish fails after
the pin was pushed, the pin stays on main: run the same command again, or
`fleetmgr inventory publish`. `publish`, `install prep` and `host enroll` check
the pin the same way, so an unsigned or older commit is never pinned by mistake.

## Installing a host from it

`fleetmgr host new <host> --flake <checkout of it> --repo <secrets checkout>`
does everything on your side of a new host's install in one run. Part one asks
what the host is (its platform, role, machine type, boot, disk, network and
accounts; each answer is also a flag), writes its folder
`config/hosts/<host>/` (`conf.nix` with the answers, and an empty
`default.nix` for your own settings; see [How fleetmgr writes a host's
files](fleetmgr.md#how-fleetmgr-writes-a-hosts-files)), commits, pushes and
publishes its branch, and prints the line to run on the installer. It then
waits for the installer's enrollment file: copy it to the path it names, and
type the SHA-256 the installer shows when it asks; or run the command again
later with `--from <file> --enroll-sha256 '<the hash shown>'`. A file that does
not match the hash is refused before anything is enrolled. Part two sets up
the host's secrets, pushes its branch and registers its keys, if it has any, and
the installer goes on.
Each step looks first and skips what is done, so you can run it again at any
time. The steps below are what it does for you.

Run `fleetmgr install prep <host> --flake <checkout of it>` on your machine, and
the line it prints on the installer
(see [First run](../README.md#first-run) in the README). It sets
`FLAKE=git+ssh://git@github.com/example-org/inventory?ref=host/<host>&rev=<commit>`,
and `os-install` installs exactly that commit of the host's branch. With
host branches, prep also checks that the branch was published from main's
newest commit. `os-install --flake git+ssh://…?ref=…&rev=<commit> -H <host>`
does the same by hand. An install of a private host without the pins is
refused. The diagram under
[Enrolling during the install](installing.md#enrolling-during-the-install) in *Installing a machine* shows what
moves where.

The host can't read the repository before it is enrolled, so the install of a
host on the forge (`host new --forge`) does things in this order. A host that
takes deliveries, which `host new` sets up by default, is installed from its
file at the registry instead, and has no deploy keys to register: see
[From a registry](installing.md#from-a-registry) in *Installing a machine*.

1. It makes the host's identity, in memory, and shows the enrollment file's
   SHA-256.
2. On your machine, in the secrets repository, set up what the host needs
   before it boots:
   - `fleetmgr secrets host-enroll <host> --from <the file> --enroll-sha256
     '<the hash shown>'` (does not push);
   - support's keys, `fleetmgr secrets user-keys support <host>
     --authorized-keys support.keys` (pushes). Without them the host has no
     way in until they are added and it syncs;
   - each user's password, `fleetmgr secrets user-password <user> <host>` (does
     not push);
   - then push the host's branch: `git push origin host/<host>`.

   Register the host's deploy key read-only on the secrets repository, and its
   configuration key read-only on the inventory.
3. Back at the machine, press Enter. It clones the inventory with the new
   key and installs. The identity goes onto the new disk.

The whole flow, step by step, is under
[Onboarding a machine](secrets-runbooks.md#onboarding-a-machine) in *Secrets runbooks*.

The Raspberry Pi card (`rpi-image`) does not set a private host up by itself.
Bring a Pi in once it runs, as in the next section.

## Bringing in a running NixOS machine

**With `fleetmgr host adopt`.** For a machine that runs NixOS but no fleet
configuration, one command does all of it:

```bash
fleetmgr host adopt laptop1 --address 192.0.2.20 --admin alice --skeleton \
  --support-keys support.pub --flake inventory --repo secrets
```

It needs an account with sudo on the machine (`--admin`) that the key in
`--key` logs in to; its sudo may ask for a password, which fleetmgr asks for
once, or reads from `--admin-password-stdin`. `--key` is a private key file,
or the `.pub` of a key your agent holds, such as one on a security key, which
forwards nothing: [The admin login](how-it-works.md#reaching-a-host). It compares the machine's host
key with the fingerprint its console shows. Then it reads the machine and
writes the host's folder:

- **`--skeleton`**: a `conf.nix` with the machine's platform
  (`conf.host.platform`), boot loader, network, timezone, locale, release
  (`conf.host.stateVersion`) and accounts, an empty `default.nix`, and, for
  GRUB, a `hardware.nix` with `boot.loader.grub.device`, beside its
  `hardware-configuration.nix`. A role and a machine type are guessed and
  asked for (`--role`, `--machine-type`). On a BIOS machine with GRUB,
  `--grub-device` names the disk if fleetmgr cannot tell.
- **`--copy-config`**: the machine's own configuration, unchanged in
  `previous/`. A `conf.nix` adds what the fleet needs, and a `default.nix`
  imports `./previous/configuration.nix`. It puts aside what a host with
  secrets refuses: login keys and passwords in the configuration. A
  configuration that reads `<nixpkgs>` or files outside `/etc/nixos`, or that
  sets what the fleet's modules set too, does not evaluate as it is. fleetmgr
  says why, with a hint, and leaves the folder for you to change in the
  inventory checkout; run it again to go on. A flake in `/etc/nixos` cannot be
  copied, since its inputs are not the inventory's: use the skeleton.

Either way what of the machine's `/etc/nixos` is the host's own is kept in
`previous/`: all of a plain `configuration.nix` or of a flake that defines the
host, but of a fleet-manager checkout only the host's folder and its local
changes. A flake without the machine's host gives nothing: the folder is
written from what fleetmgr read on the machine. `previous.md` beside it says
what the rest was, the checkout's origin and commit, or the fleet-manager
commit the machine ran when its `/etc/nixos` was empty. Files that look like
secrets are left out. `hardware-configuration.nix` is laid out with nixfmt
when that changes no meaning; `previous/` stays as the machine had it. For a
skeleton, the release is read from the configuration the machine was built
from, and otherwise must be given with `--state-version`, since fleetmgr does
not guess it. The files are shown before they are written. Look at what comes
from the machine for anything that does not belong in the inventory, such as a
password in clear text. Then fleetmgr commits, pushes and publishes the host's
branch, stores the accounts' password hashes and login keys in the secrets as
the machine has them, with support's from `--support-keys`, lists the services
that would stop, and goes on as `host enroll` does, below.

**With `fleetmgr host enroll`.** Add its folder to the inventory, push, publish
its branch, then run `fleetmgr host enroll <host> --flake <checkout of it>`. For a
machine that does not run a fleet configuration yet, enroll does this in
order:

1. Checks the commit to install, as `fleetmgr install prep` does.
2. Makes the host's identity with `fleetmgr-secrets-sync` from the checked
   fleet-manager commit.
3. Enrolls the host and registers its deploy keys, which a host set up for
   deliveries does not have (a host takes deliveries unless you give
   `--forge`).
4. Checks the configuration fits the machine as it is.
5. Checks that the host's secrets branch holds every secret the
   configuration declares, reading the sops files without decrypting them,
   and stops before the switch, with the command that adds what is missing.
6. Shows what `/etc/nixos` holds, warns that all of it is deleted after the
   switch, and asks. If you say no, nothing changes.
7. Has the host fetch its secrets, then builds the new system on the host,
   fetching the private configuration with the host's own key.
8. Switches for a trial: a timer is armed that brings back the system the
   host ran before after `--trial-minutes` (5 by default), and the new system
   is activated. Only once `support` logs in to it is the timer stopped and
   the new system made the boot default. A system that cuts the host off goes
   back by itself.
9. Replaces `/etc/nixos` with the fleet's checkout, made by the first-boot
   clone at the commit the host now runs. This runs as a unit on the host,
   so a dropped connection cannot leave the host without a checkout.
10. Syncs the host and runs `fleetmgr host check` (`--sync=false` leaves this out).

The configuration has to describe the machine as it is, since nothing is
reinstalled:

- `conf.hardware.disk.enable = false` and the machine's own
  `hardware-configuration.nix`, from the machine. Copy it into the host's
  folder before you enroll, since `/etc/nixos` is deleted after the switch;
  `nixos-generate-config --show-hardware-config` prints it again. enroll
  refuses when what the configuration mounts at `/` or `/boot` is not what
  the machine has.
- The boot loader the machine uses. enroll refuses a UEFI boot loader on a
  machine without UEFI.
- Every account to keep, declared, with its password set in the secrets
  repository before the switch. Accounts become fixed by the configuration,
  and an undeclared one is removed. Keep one admin account with SSH-key
  login, so a mistake cannot lock you out.

## Moving a host fleet-manager defines

A host that fleet-manager defines already moves into an inventory with
`fleetmgr inventory import <host> --flake <inventory>`. It copies the host's
folder and its users' folders from a commit of fleet-manager, changes only
the path to `fleet/allowed_signers` and the address the host fetches from,
checks the host in the inventory, commits, pushes and publishes its branch.
It refuses a host without secrets, and says what to set in fleet-manager
first. It ends by listing the commands that finish the move:
`fleetmgr host enroll`, `fleetmgr host check`, and removing the host from
fleet-manager.

## Moving a running host to it

1. Copy the host's folder to the inventory, with `repo.url` set to the
   inventory's SSH address, and push. With host branches, publish its
   branch too: `fleetmgr inventory publish <host> --flake <checkout of it>`.
2. Run `fleetmgr host enroll <host> --flake <checkout of it>`. It sees that
   the host runs a configuration from another repository, and:
   1. adds the configuration key on the host and registers it;
   2. checks the configuration fits the machine, and that the host's secrets
      branch holds every secret it declares;
   3. warns that `/etc/nixos` is replaced, and asks;
   4. switches the host to its configuration there, on its branch, fetched
      with that key, for a trial that goes back by itself unless `support`
      logs in;
   5. replaces `/etc/nixos` with a checkout of the new repository;
   6. syncs the host and runs `fleetmgr host check`, unless `--sync=false`.

   The first-boot clone records the commit it checks out as the first the
   host accepted from there, so the sync goes on from it. Nothing in
   fleet-manager names the private repository; the host learns it from the
   configuration it switches to.
3. Delete the host's folder from the repository it came from.

## Hosts that take their configuration from a registry

A host can take its configuration and secrets from an OCI registry instead
of the forge: one file, encrypted to the host alone, which holds its branch of the
inventory, its branch of the secrets, its users' branches, and a manifest you
signed for it. It checks all of it before it takes any (see
[A host that takes deliveries](how-it-works.md#a-host-that-takes-deliveries)
in *How it works*). A host takes deliveries when it sets
`conf.fleet.delivery.id`; its registry is its own `conf.fleet.delivery.url`, or,
if it sets none, the fleet's `deliveryUrl` in `lib.mkFleet`. A host with no id
fetches from the forge. `fleetmgr host new`, `host adopt` and `host enroll` set
a host up for deliveries by default, and the forge is the last resort, with
`--forge`. A host that takes deliveries needs no deploy keys and is set up with
none. A running host that has them from the forge loses them when it is moved
to delivery, once `fleetmgr host enroll` has shown that it takes its
deliveries.

**The registry.** It is an OCI registry that anyone may read, so the hosts
need no credential, with an address such as
`oci://registry.example.org/example-org/fleet-delivery`. Nothing runs on a
machine of yours. The inventory's workflow pushes to it with the credential
its forge gives the job. On GitHub, for example, the registry is a public
package at `ghcr.io`, with the address
`oci://ghcr.io/example-org/fleet-delivery`, and the credential is the
workflow's `GITHUB_TOKEN`.
[The registry package](delivery-runbook.md#the-registry-package) says how to
set it up.

**A new host, or one you bring in.** `fleetmgr host new`, `host adopt` (for a
machine the inventory does not have) and `host enroll` set the host up for
deliveries unless you give `--forge`. With neither flag the host takes the
fleet's registry, `deliveryUrl`, and its files set only its id: a new random id
(`--delivery-id` gives one). `--delivery <oci address>` names another registry
instead, and then the url is written too, unless the address is `deliveryUrl`,
when only the id is. `host new` and `host adopt` write
`conf.fleet.delivery` into the `conf.nix` they write; `host enroll`, whose host
the inventory has already, adds `delivery.nix` beside its definition, commits,
pushes and publishes it. Each then enrolls the host as without, registers the
keys it has (a host set up for deliveries has none), and
runs `fleetmgr host deliver` for it once its secrets are pushed. When your run has
no credentials for the registry, as at `ghcr.io`, that starts the workflow,
which pushes the host's first file a few minutes later.
For `host new` the install line names the registry the host evaluates to, and
the installer takes the host's file from it; see [From a
registry](installing.md#from-a-registry) in *Installing a machine*.

If the inventory's `lib.mkFleet` sets no `deliveryUrl` and you gave no
`--delivery`, the run stops before it changes anything and says so: set
`deliveryUrl`, name a registry with `--delivery`, or, as the last resort, put
the host on the forge with `--forge`. `--forge` makes the host fetch from the
forge with deploy keys made and registered; it cannot be given with
`--delivery` or `--delivery-id`. A second run that goes on from a folder an
earlier run wrote asks for what the folder says: a folder with no registry needs
`--forge` again, a folder with a registry refuses `--forge`, and a folder with
an explicit url other than the fleet's needs `--delivery <that url>` again.

`host enroll` on a host whose definition already gives it a registry, its own
url or the fleet's through its id, writes nothing: it only reads the inventory,
which need not be clean. `--delivery` naming another registry than the host has
is refused, with `change conf.fleet.delivery in <folder> by hand`.

**A host needs a bundle key.** `fleetmgr host deliver` skips a host whose enrollment
record names no bundle key, with `its enrollment record names no bundle key:
run fleetmgr host enroll <host> to add one`, and so do the commands that
deliver at their end, which then stop with an error. The steps are under
[A host without a bundle key](delivery-runbook.md#a-host-without-a-bundle-key).

**Keeping it current.** `fleetmgr inventory publish` and every
`fleetmgr secrets` command that pushes a delivery host's branch end by running
`fleetmgr host deliver` for it, which signs a new manifest when a branch moved and
uploads its file. A manifest is good for `conf.fleet.delivery.windowDays`, 14
days by default: run `fleetmgr host deliver --all --renew` weekly.

**A running host moves to the registry** with `fleetmgr host enroll <host>`,
which takes the fleet's `deliveryUrl`. A running forge host that you want to
keep on the forge needs `--forge`. Its sync takes the change from the forge,
switches, and from then on fetches only from the registry. Its records stay those of
`conf.fleet.repo.url`, so this is not a move of repository. A host without a
bundle key gets one from the run. The steps are under
[Moving a host to delivery](delivery-runbook.md#moving-a-host-to-delivery).

**A host moves to another registry** with
`fleetmgr host enroll <host> --delivery <oci address>`, and keeps its id. A
change of `deliveryUrl` moves every host that takes it, and
`fleetmgr host enroll <host>`, with no flag, finishes each one's move. The
steps are under
[Moving a host to another registry](delivery-runbook.md#moving-a-host-to-another-registry).

**Moving back to the forge.** Run `fleetmgr host enroll <host> --forge`. It
makes and registers the host's deploy keys if it has none, takes
`conf.fleet.delivery` out of the host's folder in the inventory, and sends the
host its last delivery; then it syncs the host until it fetches from the forge.
The steps are under
[Moving a host back](delivery-runbook.md#moving-a-host-back). A host that still
has its keys can also move back by removing `conf.fleet.delivery` from its
definition (for `host enroll`'s, its `delivery.nix`) and publishing. The host
fetches only from its registry, so publish makes it one last delivery, with the
address and id of its manifest and the commit that moves it back; it takes it
at its next sync and fetches from the forge from then on. When your run has no
credentials for the registry, as at `ghcr.io`, it signs the last manifest and
starts the inventory's workflow, which pushes the last delivery under it, as
for any host. CI never signs or deletes a
manifest. The manifest stays while that last delivery is inside its window,
and a later `host deliver` or `publish` then removes `delivery/<host>`, but only if
the registry holds that last delivery; if it never got there, your run signs a
new manifest instead, with a fresh window. A host that was off for longer than
that window does not take it: it shows as stale in `fleetmgr host check`.

**Retiring a delivery host.** `fleetmgr secrets host-retire <host>`, with the
inventory known (`--inventory`, or the tool's clone of it), first deletes the
host's manifest, `delivery/<host>`, on origin, so that nothing more is
delivered to it; then deletes its branch, as for any host; then says that its
tag stays in the registry, where `fleetmgr registry prune` deletes it once it
is older than twice the longest manifest window. Its last file stays on
its disk, and its bundle key opens it for good: the list of what to rotate
says so.

<!-- book:bottom -->
---

[← 8. Secrets](secrets.md) · [Contents](README.md) · [10. Delivery: hosts that fetch from a registry →](delivery.md)
<!-- /book:bottom -->
