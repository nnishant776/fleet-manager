# Appendix C. Glossary

<!-- book:top — written by `fleetmgr docs` from SUMMARY.md and the headings; do not edit -->
[← Appendix B. Things to know](things-to-know.md) · [Contents](README.md) · [Appendix D. Further reading →](further-reading.md)
<!-- /book:top -->

The fleet's own terms, each defined in a sentence or two. The link after each
definition goes to where it is explained. The [Index](index.md) lists every
place a term is mentioned.

<!-- book:sections -->
In this chapter: [A](#a) · [B](#b) · [C](#c) · [D](#d) · [E](#e) · [F](#f) · [G](#g) · [H](#h) · [I](#i) · [L](#l) · [M](#m) · [O](#o) · [P](#p) · [R](#r) · [S](#s) · [T](#t) · [U](#u) · [W](#w)
<!-- /book:sections -->

## A

- **accepted commit**: The last commit a host took from a branch, recorded
  on the host. A new commit is taken only if it is that one or follows it.
  See [What a NixOS host does at each sync](how-it-works.md#what-a-nixos-host-does-at-each-sync).
- **activation**: Switching a machine to a built system. sops-nix decrypts the
  secrets into `/run/secrets` at activation. See
  [On the host](secrets.md#on-the-host).
- **adoption**: Bringing what a machine holds into the fleet. For a personal
  machine, `fleetmgr host adopt-owner` takes in its owner: their password and
  keys go into the secrets, and their account into the host's configuration.
  See [Personal machines](accounts.md#personal-machines). For a NixOS machine
  the inventory does not have, `fleetmgr host adopt` takes in the whole
  machine: its folder, its accounts' secrets, then a trial switch. See
  [Bringing in a running NixOS machine](private-fleet.md#bringing-in-a-running-nixos-machine).
- **age**: The encryption tool behind the secrets. Each host, each user with a
  branch of their own, and the maintainer have an age key. See
  [Trust model](secrets.md#trust-model).
- **`allowed_signers`**: The file of SSH keys whose signed commits a fleet
  accepts, `fleet/allowed_signers` in the configuration. See
  [The signers file](signing-and-trust.md#the-signers-file).

## B

- **`bootstrap`**: The script a first run fetches. It installs Nix where it is
  missing, then hands over to `fleetmgr install`, `system-switch` or nix-darwin.
  See [First run](../README.md#first-run).
- **bundle**: One git bundle that holds a delivery host's whole slice: its
  branches of the inventory and the secrets, its users' branches, and the tag
  of its manifest. Encrypted to the host's bundle key, it is the host's file in
  the registry. See [The bundle](delivery.md#the-bundle).
- **bundle key**: A host's second age key, `bundle.key`, beside `age.key`. Its
  recipient is `bundle_recipient` in the enrollment file. Bundles are encrypted
  to it, and stage one decrypts with it, so stage one never holds the key to
  the host's secrets. No secrets file is encrypted to it. See
  [On the host](secrets.md#on-the-host).

## C

- **`check-purity`**: The app that checks every system evaluates without
  `--impure`. See [The flake](things-to-know.md#the-flake).
- **`conf.*`**: The fleet's vocabulary of options, which every host sets and
  the modules implement. See
  [From `conf.*` to a system](how-it-works.md#from-conf-to-a-system).
- **`conf.nix`**: The file in a host's folder where fleetmgr writes the host's
  `conf.*` settings. See [How fleetmgr writes a host's
  files](fleetmgr.md#how-fleetmgr-writes-a-hosts-files).
- **configuration**: The flake a host builds, either fleet-manager itself or a
  private inventory. See [The pieces](how-it-works.md#the-pieces).
- **configuration deploy key**: A host's read-only key for a private
  configuration, `config_deploy_key`. Only a host that
  fetches from the forge over SSH has one. See
  [The configuration key](private-fleet.md#the-configuration-key).
- **`config-auto-update`**: The systemd service that runs the sync, on a
  timer. See
  [What a NixOS host does at each sync](how-it-works.md#what-a-nixos-host-does-at-each-sync).
- **content id**: The SHA-256 of what a bundle holds, its refs and their
  commits, and of the host's bundle recipient. The same commits encrypted
  again have the same content id, so `fleetmgr host deliver` uploads only what
  changed. See [The bundle](delivery.md#the-bundle).

## D

- **delivery id**: The 32 random hexadecimal digits that name a host's file in
  the registry, its tag, `conf.fleet.delivery.id`. See
  [Opting in](delivery.md#opting-in).
- **delivery registry**: The OCI registry that a delivery host downloads its
  file from, one package for every host. Anyone may read from it. The
  maintainer's run adds to it when the registry is open or the run has its
  credentials; otherwise the inventory's CI does, with the job's own credential.
  `fleetmgr registry prune` deletes the versions no host takes. See
  [Delivery through an OCI registry](delivery.md#delivery-through-an-oci-registry).
- **deploy key**: An SSH key registered on one repository, read-only here. Each
  host that fetches from the forge has one for the secrets and, for a private
  configuration, one for it. A host that takes deliveries needs none. See
  [Trust model](secrets.md#trust-model).
- **`disk-extend`**: The command that adds a disk to a running machine's
  volume group. See
  [Adding a disk to a running machine](installing.md#adding-a-disk-to-a-running-machine).

## E

- **enrollment**: Admitting a host or a user to the secrets, from their
  enrollment file. See [Onboarding a machine](secrets-runbooks.md#onboarding-a-machine).
- **enrollment file**: The public half of a host's or a user's identity: its
  age recipient, its bundle recipient (for a host) and its public keys. Its
  integrity matters, not its secrecy: the installer shows the SHA-256 of a
  host's file, and `--enroll-sha256` checks the file against it. See
  [Trust model](secrets.md#trust-model).

## F

- **first-boot clone**: `fleetmgr-bootstrap`, which clones the configuration into
  `/etc/nixos` at the first boot, at the commit the system was built from. See
  [What the install does](installing.md#what-the-install-does).
- **`fleetmgr`**: The guided tool that walks through the fleet's procedures, on
  the maintainer's machine. See [The fleetmgr tool](fleetmgr.md).
- **`fleetmgr-delivery`**: The host's tool for deliveries, a shell program with
  three commands: `fetch`, which is stage one, `check`, which is stage two, and
  `mirror`. See [The host's side](delivery-internals.md#the-hosts-side).
- **`fleetmgr-identity`**: The host's command that prints its enrollment file,
  the file's SHA-256 (`--sum`), or its identity for a reinstall (`--export`).
  See [The tools](secrets.md#the-tools).
- **`fleetmgr-secrets-sync`**: The host's program that fetches, verifies and
  snapshots its secrets. See [On the host](secrets.md#on-the-host).
- **`fleetmgr-sync-now`**: Starts the sync at once, for a privileged account at the
  machine. See [Things to know about the sync](how-it-works.md#things-to-know-about-the-sync).
- **`fleetmgr-sync-status`**: Prints why the last sync stopped, if it did. See
  [Things to know about the sync](how-it-works.md#things-to-know-about-the-sync).
- **`fleetmgr-user-secret`**: Prints one of the secrets a user keeps in their own
  file. See [Onboarding a user](secrets-runbooks.md#onboarding-a-user).
- **fleet host**: A machine with `conf.fleet.repo.url`, which syncs from its
  configuration. See
  [What a NixOS host does at each sync](how-it-works.md#what-a-nixos-host-does-at-each-sync).
- **floor**: In a manifest, the commit of a user's branch that the maintainer saw
  when signing. A host takes that user's branch at the floor or after it. See
  [The manifest](delivery.md#the-manifest).
- **flow**: A `fleetmgr` command as the code declares it: its inputs and its
  steps, which the engine runs. See
  [What a flow is made of](fleetmgr-flows.md#what-a-flow-is-made-of).
- **forge**: The service the repositories live on: GitHub, or a Gitea or a
  Forgejo the inventory declares in `lib.mkFleet`. fleetmgr asks it through
  its HTTP API, with the token in `FLEETMGR_FORGE_TOKEN`. See
  [The pieces](how-it-works.md#the-pieces) and [Setting one
  up](private-fleet.md#setting-one-up).
- **freshness record**: What a delivery host keeps of the last delivery whose
  commits it took: the end and the time of signing of its manifest, and the ETag
  and version of its file. It is the file `last`. See
  [The host's files](delivery-internals.md#the-hosts-files).
- **frontend**: What a `fleetmgr` run speaks and asks through,
  `report.Frontend`; the terminal UI is one. See
  [A run speaks through a frontend](fleetmgr-architecture.md#a-run-speaks-through-a-frontend).

## G

- **gate**: The rule every command of a `fleetmgr` run passes: a change is shown
  and not run in a dry run, and asked about first in a live run, unless
  `--yes`; a command that only reads runs at once. See
  [Every command passes the run's gate](fleetmgr-architecture.md#every-command-passes-the-runs-gate).

## H

- **hand-off**: The one file stage one leaves for root, with a `result` file that
  says what happened. Root takes only a regular file of stage one's user. See
  [The hand-off](delivery-internals.md#the-hand-off).
- **`home-switch`**: Activates the home of a user with a self-managed home. See
  [Switching a home configuration](../README.md#switching-a-home-configuration).
- **host branch**: `host/<name>`, the branch a host fetches, in the secrets
  repository and in an inventory with host branches. See
  [Each host gets only its own files](private-fleet.md#each-host-gets-only-its-own-files).
- **host identity**: A host's keys, made on the host and never sent
  anywhere: its age key and its bundle key, and two deploy keys for a host that
  fetches from the forge. See
  [On the host](secrets.md#on-the-host).
- **host secret**: A secret in `hosts/<host>.yaml` that a module of the host
  declares. See [Host secrets](secrets.md#host-secrets).
- **hotspot**: A Wi-Fi network a machine offers to share its connection. See
  [Hotspots](networking.md#hotspots).

## I

- **install line**: The line `fleetmgr install prep` prints, to run on the installer. It
  pins the commits to install, and for a delivery host names its registry address, its id
  there, and the SHA-256 of the signers file. See
  [The install line](delivery-internals.md#the-install-line).
- **inventory**: A private repository that holds a fleet's hosts and users,
  pins fleet-manager and builds them with `lib.mkFleet`. See
  [A private fleet](private-fleet.md).

## L

- **last delivery**: The one delivery a host gets after its definition stops setting
  `conf.fleet.delivery.url`, which carries the change that moves it back to the
  forge. See [The move back to the forge](delivery-internals.md#the-move-back-to-the-forge).
- **layer**: One of the levels `fleetmgr`'s packages are in: a package imports
  only from the layers below its own. See
  [The layers](fleetmgr-architecture.md#the-layers).
- **`lib.mkFleet`**: The function that builds a fleet's systems, homes and apps
  from its host folders. See [Setting one up](private-fleet.md#setting-one-up).

## M

- **machine type**: What a machine physically is, `conf.machineType`: laptop,
  desktop, headless or vm. See [Machine types](roles.md#machine-types).
- **maintainer**: Whoever holds the fleet's signing key and recovery identity.
  See [The pieces](how-it-works.md#the-pieces).
- **manifest**: The tag `delivery/<host>` that the maintainer signs for a delivery
  host: which commits are the host's, each user's floor, and the date until which
  it holds. See [The manifest](delivery.md#the-manifest).
- **mirror**: One of the two repositories a delivery host's syncs fetch from,
  `config.git` and `secrets.git`, filled only after the delivery has passed every
  check. See [The host's files](delivery-internals.md#the-hosts-files).

## O

- **`os-install`**: The installer: it partitions, installs and makes the host's
  identity. See [With os-install](installing.md#with-os-install).

## P

- **personal machine**: A host handed out to one person, who makes their own
  account at the first boot. See
  [Personal machines](accounts.md#personal-machines).
- **pin**: The commit of fleet-manager an inventory's `flake.lock` names. See
  [Moving to a newer fleet-manager](private-fleet.md#moving-to-a-newer-fleet-manager).
- **post-quantum key**: An age key made with `age-keygen -pq`, whose recipient
  starts with `age1pq1`. Every key the tools make is one, and a new enrollment
  must name one. See [Trust model](secrets.md#trust-model).

## R

- **recovery identity**: The maintainer's age key, kept encrypted with a
  passphrase, that can decrypt and re-encrypt every file. See
  [Trust model](secrets.md#trust-model).
- **recovery recipient**: The public half of the recovery identity. Every file
  is encrypted to it. See [Trust model](secrets.md#trust-model).
- **release**: A build of the `fleetmgr` tool that CI publishes on the forge: static
  binaries, with their `SHA256SUMS` and attestations. See
  [A newer fleet-manager, CI and releases](how-it-works.md#a-newer-fleet-manager-ci-and-releases).
- **role**: What a machine is for, `conf.role`, which sets its defaults. See
  [Roles](roles.md#roles).
- **rollback on failure**: Going back to the previous generation when a new
  system fails to activate. See
  [What a NixOS host does at each sync](how-it-works.md#what-a-nixos-host-does-at-each-sync).
- **runbook**: A page of one `fleetmgr` command, written from the command itself.
  See [Runbooks](fleetmgr.md#runbooks).

## S

- **secrets repository**: The private repository of sops ciphertext, one
  branch per host and one per user who keeps their own. See [The secrets repository](secrets.md#the-secrets-repository).
- **secrets snapshot**: The host's copy of its own files from the secrets
  repository, which activation decrypts. See [On the host](secrets.md#on-the-host).
- **self-managed home**: A home its user activates, with `selfManagedHome`,
  instead of the system. See [Things to know](accounts.md#things-to-know).
- **sequence number**: The number in a version's manifest, `dev.fleetmgr.seq`: the
  previous version's plus one. The newest version has the highest. See
  [Stage one](delivery-internals.md#stage-one).
- **signing key**: The SSH key that signs commits. See
  [Signing your commits](signing-and-trust.md#signing-your-commits).
- **sops**: The tool that encrypts the values of a YAML file. See
  [The secrets repository](secrets.md#the-secrets-repository).
- **sops-nix**: The NixOS module that decrypts sops files at activation. See
  [On the host](secrets.md#on-the-host).
- **stage one**: The unprivileged part of a delivery on the host: a unit that exists
  only while it runs downloads the host's file, decrypts it, and filters it. See
  [Stage one](delivery-internals.md#stage-one).
- **stage two**: The part of a delivery that root does: it checks the bundle and its
  manifest, and only then fills the mirrors. See
  [Stage two](delivery-internals.md#stage-two).
- **step**: One numbered part of a flow: its title, why it runs, and what it
  does. See [What a flow is made of](fleetmgr-flows.md#what-a-flow-is-made-of).
- **support account**: `support`, the maintainer's account on a fleet host,
  logged in to with keys only. See
  [Reaching a host](how-it-works.md#reaching-a-host).
- **sync**: A host's periodic fetch, check, build and activation of its
  configuration and secrets. See
  [What a NixOS host does at each sync](how-it-works.md#what-a-nixos-host-does-at-each-sync).
- **`system-switch`**: Builds and switches a host from a flake. See
  [Building and switching a system](../README.md#building-and-switching-a-system).

## T

- **tools' own clones**: The clones `fleetmgr repo add` keeps for the tools
  alone, fetched and checked before each use. See
  [The tools' own clones](signing-and-trust.md#the-tools-own-clones).
- **trial switch**: How `fleetmgr host enroll` and `fleetmgr host adopt` switch a
  host for the first time: a timer brings back the system before, unless
  `support` logs in to the new one, which only then becomes the boot
  default. See [Bringing in a running machine](how-it-works.md#bringing-in-a-running-machine).
- **trusted commit**: On the maintainer's machine, the last commit the tools
  accepted on a branch. It is what the accepted commit is on a host. See
  [Your own copy of the trusted commits](signing-and-trust.md#your-own-copy-of-the-trusted-commits).

## U

- **unfinished run**: A `fleetmgr` run that did not reach its end. Its answers
  are kept for 14 days, to go on from. See
  [A run that stops](fleetmgr.md#a-run-that-stops).
- **user branch**: `user/<name>`, a user's own branch in the secrets
  repository, which the hosts that list them read. See
  [Users with a branch of their own](secrets.md#users-with-a-branch-of-their-own).
- **user identity**: A user's own age key and SSH signing key, made by
  `fleetmgr user init`. See [Trust model](secrets.md#trust-model).

## W

- **weekly flake update**: CI's pull request, every Monday, that updates
  fleet-manager's `flake.lock`. Its commit is not signed, so it is taken as a
  signed commit of your own. See
  [A newer fleet-manager, CI and releases](how-it-works.md#a-newer-fleet-manager-ci-and-releases).
- **window**: How long a manifest is good for, `conf.fleet.delivery.windowDays`,
  14 days by default. A host refuses one good for more than twice that. See
  [The manifest](delivery-internals.md#the-manifest).

<!-- book:bottom -->
---

[← Appendix B. Things to know](things-to-know.md) · [Contents](README.md) · [Appendix D. Further reading →](further-reading.md)
<!-- /book:bottom -->
