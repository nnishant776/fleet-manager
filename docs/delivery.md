# 10. Delivery: hosts that fetch from a registry

<!-- book:top — written by `fleetmgr docs` from SUMMARY.md and the headings; do not edit -->
[← 9. A private fleet](private-fleet.md) · [Contents](README.md) · [11. How delivery works inside →](delivery-internals.md)
<!-- /book:top -->

A host can take its configuration and secrets from an OCI registry, such as
GitHub's `ghcr.io`, instead of the forge. The registry keeps one file for each
host: the host's branches and a statement the maintainer signed for it,
encrypted so that only that host can read it. The host downloads it over HTTPS,
decrypts it, checks all of it, and syncs from what it holds. It needs no
credential for any forge to do that. A new host is installed from its file in
the registry too.

Delivery is optional, host by host. A host that does not turn it on syncs
exactly as before, with its deploy keys. This chapter says what delivery is,
what the maintainer signs, how a registry carries it, who may push, what
the registry is trusted with, what a host does, and how a host is
installed, moved back to the forge and retired. How to set it up is in the
[Delivery runbook](delivery-runbook.md). The exact formats, routes and rules,
for whoever has to maintain, audit or debug it, are in
[How delivery works inside](delivery-internals.md). It builds on
[Signing commits and trusting them](signing-and-trust.md),
[Secrets](secrets.md) and [A private fleet](private-fleet.md).

<!-- book:sections -->
In this chapter:

- [Why delivery](#why-delivery)
- [Opting in](#opting-in)
- [The whole path](#the-whole-path)
- [The manifest](#the-manifest)
- [The bundle](#the-bundle)
- [Delivery through an OCI registry](#delivery-through-an-oci-registry)
- [Who may push](#who-may-push)
- [What the registry is trusted with](#what-the-registry-is-trusted-with)
- [On the host](#on-the-host)
- [When the registry fails](#when-the-registry-fails)
- [Install, first boot and moving back](#install-first-boot-and-moving-back)
- [Scaling](#scaling)
- [Not built yet](#not-built-yet)
<!-- /book:sections -->

## Why delivery

A host that syncs from the forge has two deploy keys: one for the
configuration, one for the secrets. GitHub accepts a key on one repository
only, which is why there are two. A fleet of N hosts has 2N keys to keep right.

Each key reads a whole repository. A deploy key, a token or an app grants a
repository, never a branch. So `host/<name>` limits what a host gets by
default, not what root on it can fetch: the inventory's `main` with every
host's definition, and every other host's branch of the secrets repository.
And a host must reach the forge over SSH.

With delivery:

- A host needs no credential of its own on any forge to sync. It downloads
  one file over HTTPS.
- A host can decrypt its own file and no other. Each file is encrypted to one
  host's bundle key, which is not the key to its secrets.
- What a host takes is something the maintainer signed for that host,
  recently. Not only signed commits, but a signed statement of which commits
  are this host's now.
- The checks hosts make today stay, branch by branch.
- More hosts cost no more per host. A file holds one host's slice and nothing
  of the others.

It does not hide how many hosts there are, or when their files change. It
does not change how people work with the repositories. A Mac has no sync, so
delivery is for NixOS hosts.

## Opting in

A host chooses its source with `conf.fleet.delivery`:

| Option | Default | What it is |
|---|---|---|
| `url` | `null` | The registry address, `oci://<registry>/<repository>`. `null` is today's path: the forge, with the host's deploy keys |
| `id` | `null` | The host's delivery id, 32 hexadecimal digits; needed when `url` is set. A host that sets it and no `url` takes the fleet's `deliveryUrl` |
| `windowDays` | 14 | How long a manifest is good for; hosts refuse one good for more than twice this |
| `maxBytes` | 32 MiB | The largest file the host downloads |

```nix
conf.fleet.delivery = {
  url = "oci://ghcr.io/example-org/fleet-delivery";
  id = "0123456789abcdef0123456789abcdef";
};
```

You do not write this by hand, or make the id. The inventory names the fleet's
registry once, as `deliveryUrl` in `lib.mkFleet`, and a host that sets an `id`
and no `url` of its own takes that address as its `url`. `fleetmgr host new`,
`host enroll` and `host adopt` write a new random id into the host's
definition by default, and see to the rest, as
[Install, first boot and moving back](#install-first-boot-and-moving-back)
says. A host with an `id` and no registry at all, no `url` and no
`deliveryUrl`, does not evaluate. The runbook has the details, under [Moving a
host to delivery](delivery-runbook.md#moving-a-host-to-delivery).

A host with `url` set also needs `conf.secrets.repo.url`, since its file is
encrypted to its bundle key, which only a host with secrets has, and
`conf.fleet.repo.url`, which still says where the configuration lives and
which its records name. Its configuration does not build without them, or if
the `id` or the `url` is not of the right form.

**A delivery host needs no deploy keys.** Only a host that fetches from the
forge over SSH needs them. `fleetmgr-secrets-sync init` makes them only when
it is given `--deploy-keys`, the enrollment file names only the keys the host
has, and `host new`, `host enroll` and `host adopt` register only those. A host
set up for deliveries gets none: `host new`, `host enroll` and `host adopt`
without `--forge`, `os-install --delivery` and its first boot make none. It
has one source and no fallback from one to the other at run time, so it does
not use them to sync even when it has them. A host that already runs and has
the keys loses them when it is moved to delivery: the last steps of `host
enroll` and `host adopt` remove them, on the forge and on the host, once the
host is shown to take its deliveries. Until then root on such a host can still
fetch the whole inventory and the whole secrets repository with those keys; on
a host that has none, it cannot.

**A host without `url` is untouched.** Its syncs, records, assertions and
notices are what they were.

The *delivery id* is a name for the host's file in the registry, its tag, made
once, at random, by the command that gives the host its address. It is not the
host's name, so the registry holds no host names. Anyone
who knows an id can download its file, which only that host can read. The
manifest names the id, and the host checks that it is its own.

## The whole path

```mermaid
sequenceDiagram
    actor M as Maintainer
    participant CI as Inventory CI
    participant S as Registry
    participant H as desk1
    M->>M: fleetmgr host deliver: sign desk1's manifest, build its bundle, encrypt it to desk1's bundle key
    M->>CI: gh workflow run deliver.yml, or your own run pushes, to a registry of your own
    CI->>S: push the file, tagged with desk1's id
    Note over CI: a user pushed to their branch of the secrets
    CI->>CI: build the bundle with the manifest as it is, sign nothing
    CI->>S: push the file, with the job's GITHUB_TOKEN
    Note over H: at its next sync
    H->>S: read the manifest of desk1's tag, anonymously
    S-->>H: the file, or nothing new
    H->>H: decrypt in a sandbox, check as root, then sync from its mirrors
```

1. **The maintainer** changes the inventory or the secrets and runs
   `fleetmgr inventory publish`, or `fleetmgr host deliver`. For each host that
   changed, it signs a *manifest*, builds the host's *bundle*, encrypts it to
   the host's bundle key, and pushes it to the registry, or has CI do so. A
   command that pushes a host's branch of the secrets ends by doing the same for
   that host.
2. **A user** pushes to their own branch of the secrets repository. A
   scheduled job in the inventory's CI, within 3 hours, finds the
   new tip, builds the bundles of the hosts that list that user, and pushes
   them with the job's own short-lived `GITHUB_TOKEN`. It signs nothing.
3. **Each host** asks the registry for its newest file at its sync, decrypts it
   in a sandbox, and root checks it before using any of it: the manifest's
   signature, host, id and window, then the commits' signatures and the
   rollback records. Then the sync goes on as it always has.

The registry is trusted with history and availability only. Whatever it serves,
a host runs only what the maintainer signed for it, recently.

## The manifest

Signed commits say who wrote a commit. They do not say which host it is for,
and not that it is still current, and the names of the branches in a bundle are
free labels. So every delivery carries a *manifest*, the maintainer's signed
statement of which commits are this host's, and until when.

It is a signed annotated tag in the inventory, `delivery/<host>`, pointing at
the host's configuration commit. It is signed with the key every commit
already uses, in the SSH format and the `git` namespace, so
`fleet/allowed_signers` stays as it is. Its tagger date is the time it was
signed. Its message is these lines, in this order, and nothing else:

```
format: 1
host: desk1
id: 0123456789abcdef0123456789abcdef
store: oci://ghcr.io/example-org/fleet-delivery
config: <the inventory's host/desk1 commit>
secrets: <the secrets repository's host/desk1 commit>
user: alice <alice's user/alice commit>
not-after: 2026-12-17T09:00:00Z
```

- `config` and `secrets` are the tips of the host's two branches. The host
  requires exactly these in its bundle.
- Each `user` line is a *floor*, one for each user the host's secrets file
  lists, in the order it lists them: the user's branch as the maintainer saw
  it when signing. The host takes that user's branch at the floor or at a
  commit that descends from it. A user who pushes after the manifest was
  signed is still delivered, by CI, with no new signature. A commit older than
  the maintainer's last look is refused on every host, a fresh one included.
- `not-after` is the signing time plus `windowDays`, in UTC. The host refuses
  a manifest signed in its future, one that is past `not-after`, and one whose
  `not-after` is more than twice the window after it was signed, so a slip of
  the date, or a stolen key used once, cannot make a host fresh for years.
- `format` is 1. A host refuses a format it does not know. A parser refuses
  any other key, order, duplicate or form.

**Only the maintainer makes one.** `fleetmgr host deliver`, which `inventory
publish` and the secrets commands that push a host's branch also run, fetches
both repositories and compares their tips with the manifest. It signs the tag
again when a tip moved, when the host's id or address changed, when `--renew`
asks, or when less than half the window is left. A renewal reads every tip
again, so it raises the floors too. It is never the old text with a new date.
A user's branch that does not descend from its floor was rewritten. `host deliver`
then does not raise the floor to it, says so, and leaves that host's manifest
as it was. The tag is pushed with a force, with a lease on the tag as it was
fetched, and only that one tag: the one forced push of the design.

**CI cannot make one.** When the maintainer changes a host's branch of the
secrets, the manifest is behind the tip until the maintainer's next
`host deliver`, and CI skips the host. Every command that pushes a host's branch
ends by running it, so in practice a manifest is not left behind. The window is
why the maintainer runs `fleetmgr host deliver --renew` weekly.

## The bundle

A host's file is one git bundle, encrypted with age. Its refs are exactly
these, and no others:

| Ref | What it is |
|---|---|
| `refs/config/host` | The inventory's `host/<name>` |
| `refs/secrets/host` | The secrets repository's `host/<name>` |
| `refs/users/<name>` | A listed user's `user/<name>`, one for each `user:` line |
| `refs/tags/delivery/<host>` | The manifest's tag |

Each ref has its full history. A host needs history back to its recorded
commits for its rollback check, and a fresh host needs all of it. Git objects
are named by their content, so one bundle carries both repositories.

`fleetmgr host deliver` makes it in a fresh bare repository, fetching with every
object checked, then runs `git bundle verify` and compares the bundle's refs
with the ones it expects. It refuses a bundle that needs a commit it does not
carry. Then it encrypts the bundle with `age` to the host's bundle recipient
alone, as a binary file. The recipient is the host's `bundle_recipient` in its
`enroll` record on its branch of the secrets. `host deliver` also requires the
host's `age_recipient` to be one of the recipients its secrets file is
encrypted to, so a stale record cannot send a file to a key the host no
longer has. A host whose record has no `bundle_recipient` is skipped, with
`its enrollment record names no bundle key: run fleetmgr host enroll <host>
to add one`. The maintainer's recovery recipient is not added: the
repositories can rebuild any bundle.

Every bundle has a *content id*: the SHA-256 of its refs and their objects, as
sorted lines `<ref> <object>`, then the line `recipient <age1…>`, the bundle
recipient. It does not change when the same commits are encrypted again, which
gives age new bytes each time. It does change when the host's bundle key
changes. The registry keeps it in the version's annotations. `host deliver` reads
each host's tag, whose manifest names the content id, so a run where nothing
changed uploads nothing.

## Delivery through an OCI registry

The way to deliver is an OCI registry, with `ghcr.io` as the usual one. The
address is one line in the host's definition:

```nix
conf.fleet.delivery.url = "oci://ghcr.io/example-org/fleet-delivery";
```

That names one package for every host, and a host's delivery id is the tag of
its version in it. Nothing of the fleet runs as a service of yours. The package
is public, so a host needs no credential to read it. It asks the registry for
an anonymous token, reads the manifest of its tag, and downloads the one file
the manifest names. The manifest and the bundle inside are the same for any
source, and so is every check and record on the host.

**The padding.** The file is padded, inside the
encryption, so that its size does not tell one host from another. The
encrypted text is a header line, the bundle, then zeros up to a size rounded
by the Padmé rule: at most 12% over, and never under 64 KiB. So every file is
at least 64 KiB. The host checks the line, takes exactly the bundle's length,
and refuses the file unless every byte after it is zero. The details are in
[The encrypted file](delivery-internals.md#the-encrypted-file).

A host that took deliveries before this release cannot read a padded file, and
refuses it. It never gets the configuration that would teach it the padding.
Before you upgrade, move such a host back to the forge with the fleetmgr you
have now, as in
[Install, first boot and moving back](#install-first-boot-and-moving-back), or
reach it over SSH. The runbook has the steps for a fleet that ran a store:
[If you ran a store](delivery-runbook.md#if-you-ran-a-store).

**The fetch.** A host reads the manifest by tag and then the file by its
digest. The manifest is read with no redirect and a small size limit. The
file's address may answer with one redirect, and the host follows it only to
an `https://` host listed in `conf.fleet.delivery.blobHosts`, and sends no
token there. For `ghcr.io` the list is `pkg-containers.githubusercontent.com`,
which is where ghcr.io sends downloads today, and why the option exists; for
any other registry it is empty, so a registry that redirects needs its hosts
listed. The installer has no host configuration yet, so it takes the
default list for the registry, not `blobHosts`. A registry of your own that
redirects downloads cannot install a host until its blob host is in
`lib/delivery-oci.nix`. The file's size and digest must match the manifest, or
the host refuses it. A digest that has not changed means nothing new, and the
file is not downloaded. The steps are in
[Stage one](delivery-internals.md#stage-one).

**Who pushes.** The inventory's workflow does, with the job's own
`GITHUB_TOKEN` and the permission `packages: write`, which dies with the job.
No registry credential is stored anywhere, and none is on a host.
`fleetmgr host deliver` signs the manifests and pushes their tags to the inventory.
When the registry asks for credentials that the run does not have, as
`ghcr.io` does, it then starts the workflow (`gh workflow run deliver.yml`),
which uploads.

Starting the workflow needs `gh`, logged in with the right to run the
inventory's workflows, and an origin of the inventory on `github.com`. Without
it, the host is skipped, and the run says the command to run by hand. The
workflow works from `main` on origin, so push first. The run then ends with a
line that says the host was left to the workflow, and with exit status 0: the
push is not done yet. `gh run list --workflow deliver.yml` shows whether it
was.

To an open registry, or with a user name and password in
`FLEETMGR_REGISTRY_USERNAME` and `FLEETMGR_REGISTRY_PASSWORD`, `host deliver`
uploads itself. The credentials come from the environment alone, never from
Docker's files. The two variables are sent to every registry the run pushes
to. Set them only for a run whose hosts are all at that registry. With them
set, your run pushes to `ghcr.io` too.

**What it cannot do.** The workflow has the Write role on the package, never
Admin, so it can create and update a version but cannot delete one. Nothing
else of the fleet deletes one either: the step that retires a host sends the
registry nothing. Retiring a host stops anything new going to it, and its last
encrypted version stays in the package until you delete it by hand in the
package's settings. Every version stays in the package in the same way: one
more for each host at each change and each weekly renewal. An old version is
still encrypted to its host's key of the time. Delete old versions by hand in
the package's settings if you want fewer.

**What is public.** Anyone can download every encrypted file, and you should
assume anyone can list a public package's tags, which are the hosts'
delivery ids. So the ids are no secret, and the bundle's confidentiality rests
on age, with its post-quantum keys. The package page should be assumed to show
the owner, the times of publishing and the download counts too, so the package
has a neutral name and no link to the private inventory.
[The GHCR package](delivery-runbook.md#the-ghcr-package) says how to set it up.

## Who may push

**The maintainer.** `fleetmgr host deliver` signs the manifests and pushes their
tags to the inventory. It uploads to the registry itself only when the
registry is open or the run has `FLEETMGR_REGISTRY_USERNAME` and
`FLEETMGR_REGISTRY_PASSWORD`. Otherwise it starts the workflow, as above.

**CI.** The job is in the inventory, which only the maintainer writes to, as
`.github/workflows/deliver.yml` on `main`. It starts on a schedule, every 3
hours, and by hand, and on nothing else: no pull request, no comment, no
other workflow. It is never in the secrets repository. GitHub runs a push's
workflow from the pushed branch, so a user who added one there would run their
own code with that repository's token and secrets.

The job holds the job's own `GITHUB_TOKEN`, with `contents: read` and
`packages: write`, and the secrets repository's read-only deploy key. On
GitHub's free plan, with a private inventory, which has no environments, the
key is a repository secret. Where environments are available it is kept in
one, `delivery`, which only `main` may use. Users have no access to the
inventory, so they never see any of it. CI signs nothing and cannot make a
manifest. With the Write role it can add a version to the package, and it
cannot delete one.

## What the registry is trusted with

Not integrity. A host checks the signed manifest, the signed commits and its
rollback records whatever arrives. A taken-over uploader, or the registry
itself, can:

- serve junk, which hosts refuse;
- hold updates back, which hosts notice: after `not-after` they say `stale`;
- serve an older version, which the records refuse, and which inside the
  window the floors and the `delivery-behind` notice cover.

So the rules on who may push guard the registry's history and its
availability. They never decide what a host runs. What the registry shows
anyone is how many ids there are, their sizes, and when they change. What each
party can and cannot do, and what limits the design states, are in
[Trust and threats](delivery-internals.md#trust-and-threats).

## On the host

A delivery host works in two stages, so that root never parses what arrives. The
detail, step by step, is in
[A host that takes deliveries](how-it-works.md#a-host-that-takes-deliveries),
and every check, file and exit status is in
[The host's side](delivery-internals.md#the-hosts-side).
It runs at each sync, which is daily at 04:00 by default
(`conf.fleet.autoUpdate`), and when you run `fleetmgr host sync`.

**The clock and the freshness record come first.** The sync waits, five
minutes at most, until the clock has been synchronized. A host whose clock
cannot be trusted decides nothing about windows: it records a `time` notice,
accepts nothing, and keeps running what it has. The host also keeps a record
of the last delivery that passed every check, in
`/var/lib/fleet-sync/delivery/last`: the manifest's `not-after` and signing
time, the version, and the SHA-256 of its file, which the registry's manifest
names as the file's digest. Each run compares the clock with that `not-after`
before anything is fetched. Past it, the run says `stale` unless the registry
has a newer file that passes every check, and it still asks. A clock earlier
than the recorded signing time is wrong, and gives `time`.

**Stage one, unprivileged.** A unit of its own, as a user that exists only
while it runs, in a sandbox with limits on memory, processes, time and file
size. It reads the registry's manifest for the host's tag with `curl`, over
HTTPS only, and downloads the file with a size limit. It compares the digest
the manifest names for the file with that of the last file that **passed every
check**, not the last one downloaded, so a file that failed for a passing
reason is tried again. The same digest while the recorded `not-after` is still
ahead means unchanged, and the run ends there. A tag that is not there is
`delivery-missing`. It decrypts the file with the host's bundle key, which it
is given as a credential (it never gets `age.key`), checks the padding, and has
git read the bundle once: the refs must be exactly a delivery's, and every
object must pass git's checks. Then it hands root one file and exits.

**Stage two, as root.** Root takes the file only if it is a regular file, not
a link, owned by stage one's user and under the size limit, and copies it into
a directory of its own. It makes a new bare repository there, and fetches the
bundle into it with every object checked and signatures read as SSH ones. It
verifies the manifest's tag against the signers file of the system the host
runs, a path in the Nix store, so nothing delivered can change who may sign.
Then it reads the manifest strictly: this host and its id, signed before now and good
until after now, and for no longer than twice `windowDays`; `config` and
`secrets` exactly the bundle's two refs; every user's branch at its floor or
after it, and exactly the users the manifest lists.

**The mirrors.** Only when every check has passed is anything recorded. Root
then fills two repositories, root's alone, that today's syncs fetch from:
`/var/lib/fleet-sync/delivery/config.git`, whose branch
`conf.fleet.repo.ref` is the delivered configuration, and `secrets.git`, with
`host/<name>` and `user/<u>`. On a delivery host the configuration sync's
origin and the secrets sync's repository are these two, with no key. What
follows is the sync as it always was: the signature of every tip against the
signers file the host runs, the rollback records of the configuration, the
host's secrets and each user, the users' own signatures, the snapshot, the
build and the switch. The freshness record becomes the host's once the syncs
have taken the commits. The delivery path sets `fetch.fsckObjects` and
`gpg.format=ssh` on every git command.

**What a host says.** A file older than what the host took, though signed and
inside its window, is a registry a little behind, which happens. That is a
`delivery-behind` notice for three runs, then `rollback`. The host's
freshness record never moves back. A file signed before the delivery the host
has is taken only for a commit that follows the host's records, such as a
user's push that CI delivered under an older manifest, and the host keeps the
later window. Without one it is nothing newer, as is a file past its window
while the host's own window is still open: no notice, and nothing changes. The
notices a delivery host records, besides `rollback`:

| Notice | It means |
|---|---|
| `stale` | What the host has is past its window, and nothing newer passed; or the first file it got was already past its window |
| `time` | The clock is not synchronized, reads earlier than the last delivery was signed, or is behind a manifest's signing time |
| `delivery-behind` | The registry serves older commits than the host took |
| `delivery-missing` | The registry has no file for the host's id, such as one that was deleted |
| `delivery-refused` | The file failed a check, and the notice says which |

Each also says `delivery_format=1`, the newest manifest format the host
reads, which `fleetmgr host check` shows. A registry that cannot be reached
records nothing: the next run tries again. A package that is not public, or a
registry that asks for a password, is the same: it is `unreachable` to a host,
with no notice. Only the journal of `fleetmgr-delivery-fetch` says so, with the
words "is it public?", and `fleetmgr host check` shows it as a failure, since it
reads the registry anonymously, as a host does. `fleetmgr host check` shows the
manifest, the registry's newest version beside what the host last accepted, and
what each notice asks for. See
[What host check shows](delivery-runbook.md#what-host-check-shows).

## When the registry fails

A hosted registry can go down, hold updates back, or lose the account it
lives in. Delivery has a way around it that keeps every rule:
`fleetmgr host deliver --protocol ssh`. It signs the manifests as usual and
builds each host's file exactly as for the registry, encrypted to the host's
bundle key. Then, instead of pushing it, it logs in to the host as support,
puts the file in the host's inbox, `/var/lib/fleet-sync/delivery/inbox`, and
starts the host's sync. The host reads the file with no network at all, in
the same kind of sandbox as a download, and runs every check it runs on a
download: the decryption, the padding, the bundle, the signed manifest, the
time rules, the floors and the rollback records. The run then checks that the
host took that very file. Only root can write the inbox; fleetmgr fills it
over SSH, as support. The host removes the file once it has read it, taken or
not. One that fails a check raises no notice, since the person who sent it
sees why.

`--protocol file --out <dir>` writes each host's file, `<id>.age`, to a
directory instead, for the installer's `--delivery-file`: see [From a
file](installing.md#from-a-file).

The escape hatch covers the registry, not the rest of the internet. A file
carries the configuration and the secrets, not the software, so a host still
fetches the flake's inputs and the packages from where they live, as it
always does. When the forge is down too, the run delivers what your clones
have, and keeps a manifest it could not push as pending, for the next
`host deliver` to push first.

A host's freshness record never moves back, so the registry's older file does
not undo a delivery over SSH when the registry returns. If it holds older
commits than the host took, the host says `delivery-behind`, then `rollback`,
until a plain `host deliver` brings the registry up to date. How to do it is
in [When the registry is down](delivery-runbook.md#when-the-registry-is-down),
and the detail in [The inbox](delivery-internals.md#the-inbox) and [Delivery
over SSH, and to a file](delivery-internals.md#delivery-over-ssh-and-to-a-file).

## Install, first boot and moving back

**A host is given its registry by the command that sets it up.** `fleetmgr host
new`, `host enroll` and `host adopt` set every host up for deliveries by
default, with the fleet's registry, `deliveryUrl` in the inventory's
`lib.mkFleet`. They write `conf.fleet.delivery.id` into the host's definition,
a new random id, or the one `--delivery-id` gives. They enroll the host and
register the deploy keys it has (a host set up for deliveries has none, and
each register step says so), and then run `fleetmgr host deliver` for it. At
`ghcr.io` that starts the workflow, which pushes the host's first file a few
minutes later. Nobody makes an id by hand. With `--delivery <oci address>` the
host takes another registry, and its url is written too. If the inventory has
no `deliveryUrl` and no `--delivery` is given, the command stops before it
changes anything, and says to set `deliveryUrl`, name a registry with
`--delivery`, or give `--forge`. `--forge`, the last resort, puts the host on
the forge, with deploy keys made and registered. It cannot be given with
`--delivery`.

**Install.** The line that `fleetmgr install prep` prints for such a host has
three more words: the registry address, the host's id there, and the SHA-256 of
`fleet/allowed_signers` as the maintainer's trusted copy has it. Before it
prints the line, prep checks that the file in the commit the line pins is that
copy, and that the host's manifest names that commit and is inside its window.
The installer then takes the host's file from the registry, never the
configuration from the forge. It waits until there is a file the host's bundle
key opens, and checks it against the line before it erases anything: the
commit is the pinned one, the signers file has the hash, and the manifest is
the host's and is current. It installs from that commit, and writes every record
the host's first sync compares with, so that the host starts with a rollback
record, as one installed from the forge does. With `--delivery-file <path>`
added to the line, the installer takes the file from that path instead, one
that `fleetmgr host deliver --protocol file` wrote, and checks it the same way.

**First boot.** The first-boot clone takes the host's delivery as each sync
does: the clock, the registry, every check, the two mirrors. It clones
`/etc/nixos` from the mirror, at the commit the system was built from, and
takes nothing the manifest does not name. With the records the installer wrote, the registry's
answer is that nothing is newer. If the registry cannot be reached, the first
boot goes on with the delivery the installer took and recorded, as a sync keeps
what it has.

**A host already running** is moved with `fleetmgr host enroll <host>`, to
the fleet's registry, or to the one `--delivery` names. Its sync takes the
change from the forge, switches, and from then on fetches only from the
registry. Its records hold across the move, since the commits are the same and
the records look at ancestry, not at where a commit came from. They name
`conf.fleet.repo.url` and not the registry, so turning delivery on is not a
move.

The order matters for a host that runs a release from before bundle keys. Pin
a fleet-manager that has them and the OCI path, and sync the host so that it
runs it. Then `fleetmgr host enroll <host>` makes the host's bundle
key, records it, and gives the host its id. Before the sync, `host
enroll` stops, and says to sync the host first. The steps are under
[Moving a host to delivery](delivery-runbook.md#moving-a-host-to-delivery).

**A host moving to another registry** keeps its id. It fetches only from the
address it has, and refuses a manifest that names another, so the commit with
its new address reaches it from its old registry. `fleetmgr host deliver`
sends a moving host its deliveries there until `fleetmgr host enroll <host>`
has seen it switch. Then the run signs the host's manifest for the new
registry, and its deliveries go there. `fleetmgr host enroll <host> --delivery
<oci address>` makes the whole move. After a change of `deliveryUrl`,
`fleetmgr host enroll <host>` with no flag finishes each host's move. The steps
are under
[Moving a host to another registry](delivery-runbook.md#moving-a-host-to-another-registry).

**Moving back to the forge** is unsetting `conf.fleet.delivery.url`. A delivery
host fetches only from the registry, so the commit that unsets it reaches the host
only in a delivery. `fleetmgr host deliver` and `inventory publish` make a host that
has a manifest and no `url` one last delivery, which carries that commit. At
`ghcr.io` your run signs the last manifest and starts the inventory's workflow,
which pushes the last delivery under it, as for any host. CI never signs or
deletes a manifest. The host takes it at its next sync, switches, and fetches
from the forge from then on, with its deploy keys. `fleetmgr host enroll
<host> --forge` does the whole move: it makes and registers the keys for a
host that has none, takes the registry out of the inventory, and sends the
last delivery. `host deliver` refuses the last delivery of a host whose
enrollment record names no deploy keys. The steps are under
[Moving a host back](delivery-runbook.md#moving-a-host-back). The manifest is
kept until that delivery has run its window, and then removed. Once the window
has passed, your run removes the manifest only if the registry holds that last delivery. If
it never got there, your run signs a new manifest instead, with a fresh window.
There is no more switching by hand.

A host that takes deliveries and has no deploy keys cannot go back to the
forge: it would have no key to fetch with, and making and registering its keys
is not built yet. A host that still has its keys moves back as described.
**Retiring a host** with `fleetmgr secrets host-retire` also deletes its
manifest, so that nothing more is delivered to it. Its last file stays on its
disk, and its bundle key opens it for good, so the list of what to rotate says
so. The version stays in the registry too: the workflow has the Write role and
cannot delete a tag, so delete it by hand in the package's settings.

How each of these works, step by step, is in
[Install and first boot](delivery-internals.md#install-and-first-boot). How to do
them is in [Moving a host to delivery](delivery-runbook.md#moving-a-host-to-delivery),
[Moving a host back](delivery-runbook.md#moving-a-host-back) and
[Retiring a host](delivery-runbook.md#retiring-a-host).

## Scaling

In a measurement on real repositories, a host's file came to about 50 KB after
a few weeks of commits, and grew by about 1.5 KB for each commit more. sops
encrypts each value on its own, so an edit changes only that value's
ciphertext, and git packs the rest.

- **More hosts** make no file bigger, since each holds its own host's slice.
  The registry and CI do more work in proportion.
- **More time** makes a file bigger slowly. A host that changes weekly is
  about half a megabyte after five years.
- **More users on one host** is what grows it. Every listed user's history is
  in that host's file, and any of their pushes sends it again. A host with 50
  users changing monthly is about 1 MB after a year. One with 500 users changing
  weekly would pass the 32 MiB cap within a year.

What is built so that the limits show early and the format can grow:

- **`format: 1`** in every manifest. A host refuses a format it does not know,
  and says which it reads (`delivery_format`).
- **Sizes.** `fleetmgr host deliver` reports each bundle's size, `host check` warns
  when the registry's newest version for a host is over 8 MiB. Hosts refuse a
  file over 32 MiB by default (`maxBytes`).
- **The content id.** `host deliver` reads each host's tag, and builds and pushes
  only the hosts whose content id differs.

If a limit is reached, these come next, in the order they would be needed.
None is built, and each keeps every check a host makes:

1. Per-user parts: a file for each host's own branches, and one for each user,
   shared by every host that lists the user.
2. Epochs: start a host's branches again from one signed commit, and say so in
   the manifest, when a host's own history grows too long.
3. Incremental bundles: a periodic full bundle and small increments after it.
4. A signed fleet manifest: one signature over all the hosts' entries.
5. Reads from a CDN in front of a registry of your own: a change of
   `blobHosts`, and of `lib/delivery-oci.nix` for the installer.

Where each limit shows, and what each later option would change, is in
[Scaling and evolution](delivery-internals.md#scaling-and-evolution).

## Not built yet

- **The later options for growth**, in the order given under Scaling.

<!-- book:bottom -->
---

[← 9. A private fleet](private-fleet.md) · [Contents](README.md) · [11. How delivery works inside →](delivery-internals.md)
<!-- /book:bottom -->
