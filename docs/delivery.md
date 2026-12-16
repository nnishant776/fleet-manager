# 10. Delivery: hosts that fetch from a store

<!-- book:top — written by `fleetmgr docs` from SUMMARY.md and the headings; do not edit -->
[← 9. A private fleet](private-fleet.md) · [Contents](README.md) · [11. How delivery works inside →](delivery-internals.md)
<!-- /book:top -->

A host can take its configuration and secrets from a store instead of the
forge. The store is an OCI registry, such as GitHub's `ghcr.io`, or, until the
next release, a small service of the maintainer's on a machine of their own.
It keeps one file for each host: the host's branches and a statement the
maintainer signed for it, encrypted so that only that host can read it. The
host downloads it over HTTPS, decrypts it, checks all of it, and syncs from
what it holds. It needs no credential for any forge to do that. A new host is
installed from its file at the store too.

Delivery is optional, host by host. A host that does not turn it on syncs
exactly as before, with its deploy keys. This chapter says what delivery is,
what the maintainer signs, how the store keeps and serves files, who may
upload, what the store is trusted with, what a host does, and how a host is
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
- [The store](#the-store)
- [Who may upload](#who-may-upload)
- [At Cloudflare](#at-cloudflare)
- [What the store is trusted with](#what-the-store-is-trusted-with)
- [On the host](#on-the-host)
- [Install, first boot and moving back](#install-first-boot-and-moving-back)
- [Scaling](#scaling)
- [Not built yet](#not-built-yet)
<!-- /book:sections -->

## Why delivery

A host that syncs from the forge today has two deploy keys: one for the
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
| `url` | `null` | The store's base URL, `https://` only. `null` is today's path: the forge, with the host's deploy keys |
| `id` | `null` | The host's delivery id, 32 hexadecimal digits; needed when `url` is set |
| `windowDays` | 14 | How long a manifest is good for; hosts refuse one good for more than twice this |
| `maxBytes` | 32 MiB | The largest file the host downloads |

```nix
conf.fleet.delivery = {
  url = "https://store.example.org";
  id = "0123456789abcdef0123456789abcdef";
};
```

You do not write this by hand, or make the id. `fleetmgr host new`,
`host enroll` and `host adopt` take `--delivery <store url>`, write the store
and a new random id into the host's definition, and see to the rest, as
[Install, first boot and moving back](#install-first-boot-and-moving-back)
says.

A host with `url` set also needs `conf.secrets.repo.url`, since its file is
encrypted to its bundle key, which only a host with secrets has, and
`conf.fleet.repo.url`, which still says where the configuration lives and
which its records name. Its configuration does not build without them, or if
the `id` or the `url` is not of the right form.

**The deploy keys stay.** Every host keeps them: `init` makes them, the
enrollment file lists them, and `host enroll`, `host new` and `host adopt`
register them, with or without delivery. A delivery host does not use them to
sync. It has one source and no fallback from one to the other at run time.
That leaves one thing as it was: root on a delivery host can still fetch the
whole inventory and the whole secrets repository with those keys.

**A host without `url` is untouched.** Its syncs, records, assertions and
notices are what they were.

The *delivery id* is a name for the host's file at the store, made once, at
random, by the command that gives the host its store. It is not the host's
name, so the store holds no host names. Anyone who knows an id can download its
file, which only that host can read. The manifest names the id, and the host
checks that it is its own.

## The whole path

```mermaid
sequenceDiagram
    actor M as Maintainer
    participant CI as Inventory CI
    participant S as Store
    participant H as desk1
    M->>M: fleetmgr deliver: sign desk1's manifest, build its bundle, encrypt it to desk1's bundle key
    M->>S: PUT the file, the request signed with the maintainer's key
    Note over CI: a user pushed to their branch of the secrets
    CI->>CI: build the bundle with the manifest as it is, sign nothing
    CI->>S: PUT the file, with a GitHub OIDC token
    Note over H: at its next sync
    H->>S: GET the newest file, with the ETag of the last good one
    S-->>H: the file, or 304
    H->>H: decrypt in a sandbox, check as root, then sync from its mirrors
```

1. **The maintainer** changes the inventory or the secrets and runs
   `fleetmgr inventory publish`, or `fleetmgr deliver`. For each host that
   changed, it signs a *manifest*, builds the host's *bundle*, encrypts it to
   the host's bundle key, and uploads it to the store, signing each request
   with their SSH key. A command that pushes a host's branch of the secrets
   ends by doing the same for that host.
2. **A user** pushes to their own branch of the secrets repository. A
   scheduled job in the inventory's CI, within 3 hours, finds the
   new tip, builds the bundles of the hosts that list that user, and uploads
   them with a short-lived GitHub OIDC token. It signs nothing.
3. **Each host** asks the store for its newest file at its sync, decrypts it
   in a sandbox, and root checks it before using any of it: the manifest's
   signature, host, id and window, then the commits' signatures and the
   rollback records. Then the sync goes on as it always has.

The store is trusted with history and availability only. Whatever it serves,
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
store: https://store.example.org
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

**Only the maintainer makes one.** `fleetmgr deliver`, which `inventory
publish` and the secrets commands that push a host's branch also run, fetches
both repositories and compares their tips with the manifest. It signs the tag
again when a tip moved, when the host's id or store changed, when `--renew`
asks, or when less than half the window is left. A renewal reads every tip
again, so it raises the floors too. It is never the old text with a new date.
A user's branch that does not descend from its floor was rewritten. `deliver`
then does not raise the floor to it, says so, and leaves that host's manifest
as it was. The tag is pushed with a force, with a lease on the tag as it was fetched, and
only that one tag: the one forced push of the design.

**CI cannot make one.** When the maintainer changes a host's branch of the
secrets, the manifest is behind the tip until the maintainer's next
`deliver`, and CI skips the host. Every command that pushes a host's branch
ends by running it, so in practice a manifest is not left behind. The window is why the
maintainer runs `fleetmgr deliver --renew` weekly.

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

`fleetmgr deliver` makes it in a fresh bare repository, fetching with every
object checked, then runs `git bundle verify` and compares the bundle's refs
with the ones it expects. It refuses a bundle that needs a commit it does not
carry. Then it encrypts the bundle with `age` to the host's bundle recipient
alone, as a binary file. The recipient is the host's `bundle_recipient` in its
`enroll` record on its branch of the secrets. `deliver` also requires the
host's `age_recipient` to be one of the recipients its secrets file is
encrypted to, so a stale record cannot send a file to a key the host no
longer has. A host whose record has no `bundle_recipient` is skipped, with
`its enrollment record names no bundle key: run fleetmgr host enroll <host>
to add one`. The maintainer's recovery recipient is not added: the
repositories can rebuild any bundle.

Every bundle has a *content id*: the SHA-256 of its refs and their objects, as
sorted lines `<ref> <object>`, then the line `recipient <age1…>`, which names
the bundle recipient. It does not change when the same commits are encrypted
again, which gives age new bytes each time. It does change when the host's
bundle key changes. The store keeps it, and `deliver` asks the store once
which hosts' newest versions have another content id, so a run where nothing
changed costs one request and uploads nothing.

## Delivery through an OCI registry

The way to deliver is an OCI registry, with `ghcr.io` as the usual one. The
address is one line in the host's definition:

```nix
conf.fleet.delivery.url = "oci://ghcr.io/example-org/fleet-delivery";
```

That names one package for every host, and a host's delivery id is the tag of
its version in it. Nothing runs on a machine of yours: there is no store to
build, no tunnel and no DMZ. The package is public, so a host needs no
credential to read it. It asks the registry for an anonymous token, reads the
manifest of its tag, and downloads the one file the manifest names. The
manifest and the bundle inside are the same as with a store, and so is every
check and record on the host.

**What changed for every delivery.** The file is padded, inside the
encryption, so that its size does not tell one host from another. The
encrypted text is a header line, the bundle, then zeros up to a size rounded
by the Padmé rule: at most 12% over, and never under 64 KiB. So every file is
at least 64 KiB. The host checks the line, takes exactly the bundle's length,
and refuses the file unless every byte after it is zero. This goes for a store
as well as a registry. The details are in
[The encrypted file](delivery-internals.md#the-encrypted-file).

A host that took deliveries before this release cannot read a padded file, and
refuses it. It never gets the configuration that would teach it the padding.
Before you upgrade, move such a host back to the forge with the fleetmgr you
have now, as in [Install, first boot and moving back](#install-first-boot-and-moving-back),
or reach it over SSH.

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
[Stage one for an oci:// address](delivery-internals.md#stage-one-for-an-oci-address).

**Who pushes.** The inventory's workflow does, with the job's own
`GITHUB_TOKEN` and the permission `packages: write`, which dies with the job.
No registry credential is stored anywhere, and none is on a host.
`fleetmgr deliver` signs the manifests and pushes their tags to the inventory.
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
`FLEETMGR_REGISTRY_USERNAME` and `FLEETMGR_REGISTRY_PASSWORD`, `deliver`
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

**The store goes.** The `https://` store described next still works in this
release. It is removed in the next one, and then a host must use an `oci://`
address. The sections about the store, Cloudflare and who may upload describe
that store, and go with it.

## The store

The *delivery store* is `fleetmgr-store`, a Go program of its own beside
`fleetmgr`. It is built from Go's standard library and go-oidc, which checks
GitHub's tokens, and from none of the other libraries `fleetmgr` uses. It runs
as one systemd service, started by its socket, behind one hostname. It speaks
plain HTTP on the socket, and Cloudflare's tunnel ends the TLS. Its router
serves exactly these, and answers 404 or 405 to anything else:

| Request | Who | What it does |
|---|---|---|
| `GET`, `HEAD /v1/bundles/<id>` | anyone | The id's newest version, with its ETag; 304 when the ETag matches. 404 for an id that is unknown, retired or empty, the same answer for all |
| `PUT /v1/upload/<id>` | the maintainer; CI, for an id that exists | A new version: 201 with its sequence number, or 204 when the newest version has this content id |
| `POST /v1/check` | the maintainer, CI | Which of up to 1000 ids' newest versions have another content id, and which have none |
| `POST /v1/retire/<id>`, `POST /v1/revive/<id>` | the maintainer | Take an id out of service, and back; 204, and again the same |

It has no delete, no overwrite and no listing. It is the only thing that
writes the store. Every route, header and status is in
[The store's protocol](delivery-internals.md#the-stores-protocol).

**The read path.** An id must be 32 hexadecimal digits before any file is
touched, and the path must be exactly the clean one: no query, no escaped
slash, no `..`. The file server of Go's library, which lists directories, is
never used. The answer is the newest version with `ETag`, `Cache-Control:
no-store` and no ranges, and the log keeps the id and the result alone.

**One service, not two.** A second service, one that can write nothing, would
make it a fact the kernel enforces that the public read path cannot write the
store. In one process it is a property of the code, and three rules keep it:
the read path uses the standard library only, shares no mutable state with the
write handlers, and holds no write code. A test checks the three on its source
file. A flaw in it could act as a store writer, which can serve junk and hold
updates back, and nothing more (see
[What the store is trusted with](#what-the-store-is-trusted-with)).

**On disk.** The store keeps `<id>/<seq>-<sha256>.age` for each version, with
a `<seq>.meta` beside it: the content id, the size, who uploaded it and when.
The sequence number is the service's own, given under a lock for the id, so
two uploads at once get two. A version is written to a temporary file,
synced, and linked to its name, so a crash leaves nothing half-written and
nothing is ever overwritten. "Newest" means the highest sequence number, the
version uploaded last. Hosts do not rely on that: the manifest and their
records decide. An id exists once the maintainer has uploaded to it, or retired
it. The names, the `.meta` file and the locks are in
[The store's disk](delivery-internals.md#the-stores-disk).

**The running service never removes a version.** A timer starts a short job of
the same program, which has no network. It prunes each id to its 20 newest
versions, and removes stale temporary files. An hourly snapshot of the
filesystem, or a copy by root that never overwrites or deletes, keeps what a
taken-over service could unlink. They are for the maintainer, for forensics
and a restore. Hosts never read them.

**The sandbox.** The service runs as its own user, writes only to the store,
has no capabilities, sees no other process, and reaches the network for one
thing: GitHub's token keys, which is the one request its code makes. Only the
group of `cloudflared` may open its socket, and no port is open on the machine.
The machine is the maintainer's alone, and never a delivery host of its own
store.

**The machine.** It is open to the internet, so it is a standalone host in a
DMZ: no sync, no deploy keys, no age identity and no support account, and it is
deployed by push from the maintainer's own network. The one secret on it is
`cloudflared`'s tunnel credential. What it has, what the network lets through,
how its history is pulled off it and what to do if it is taken are in
[The store machine in a DMZ](delivery-runbook.md#the-store-machine-in-a-dmz).

## Who may upload

Everything that writes goes through one order, and each refusal is logged: the
rate; the method and path; the identity, checked before the body is read; the
room; the body; whether the newest version already has this content id (204);
whether the manifest inside is older than the newest version's (409); and
then the store, which answers 201 with the sequence number. A refusal's body
is a short reason and no more, and the journal has the detail, never a token
or a signature.

**The maintainer: a signed request.** `fleetmgr deliver` signs each request
with the same SSH key that signs commits, through the agent, so a hardware key
works as it does for commits. The signature has a namespace of its own,
`fleet-store`, so a request can never pass for a commit signature or the other
way round. What is signed is a fixed list of fields, one to a line: a version
line, the method, the store's hostname from its configuration, the path, the
body's hash, the content id, the manifest's signing time, the time, and a
random nonce. The store makes the same text itself and checks the signature
before it reads the body. It refuses a time that is more than 300 seconds from
its own, a time before the service started, and a nonce it has seen. Its own
signers file is made when the store machine is built, from the inventory's
`fleet/allowed_signers`, with each line moved to the namespace `fleet-store`.
The exact text and headers are in
[The signed request](delivery-internals.md#the-signed-request).

Only the maintainer may create an id, retire one or revive one.
`fleetmgr secrets host-retire` retires the id of a host that is retired, and
`fleetmgr store revive` brings one back. A retired id answers 404 to reads and
is refused uploads, and its files stay in the store's history.

**CI: a GitHub Actions token, with no secret stored.** The job is in the
inventory, which only the maintainer writes to, as
`.github/workflows/deliver.yml` on `main`. It starts on a schedule, every 3
hours, and by hand, and on nothing else: no pull request, no comment, no
other workflow. It is never in the secrets repository. GitHub runs a push's
workflow from the pushed branch, so a user who added one there would run their
own code with that repository's token and secrets.

The job holds the inventory's token, which reads the inventory (and, with a
registry, can push to the package), and the secrets repository's read-only
deploy key. On GitHub's free plan, with a private inventory, which
has no environments, the key is a repository secret. Where environments are
available it is kept in one, `delivery`, which only `main` may use. Users have
no access to the inventory, so they never see either. It asks GitHub for a
token with the audience `fleet-store:<hostname>`
and sends it. The store accepts a token only when all of this is true. Each
claim, and why it is pinned, is in
[CI's token](delivery-internals.md#cis-token):

- it is signed with RS256 by one of GitHub's keys, which the store fetches
  from the issuer's published document, keeps on disk for their lifetime, and
  fetches again at most once a minute for an unknown key;
- the issuer, the audience and the times are right;
- `repository_id` and `repository_owner_id` are the inventory's, as numbers,
  which survive a rename and cannot be registered again;
- `job_workflow_ref` and `workflow_ref` are both the inventory's
  `deliver.yml` on `refs/heads/main`, the ref is that branch, and the job ran
  on a GitHub-hosted runner, in the environment the store pins, `delivery`, or
  in none when the store pins none;
- the event is `schedule` or `workflow_dispatch`;
- it has not been used before: a token is a bearer, and Cloudflare sees it.

CI may only `PUT` to an id that exists, and ask `/v1/check`. It cannot create,
retire or revive an id. On a forge whose Actions issue no such token, CI has
an SSH key of its own, listed in the store's `ciKeys`, with the same limits.
That key is a stored secret, which the GitHub token is not.

**Every upload, whoever sends it.** Each identity has 60 requests a minute,
and an address that fails to prove who it is ten times in a minute is refused
for the rest of it. An upload is refused when the filesystem would have less
than 2 GiB free, and CI's when the id holds 50 versions or 1 GiB. A body is
at most 32 MiB. It is streamed to a temporary file and hashed, and the hash
must be the one declared. The file must start with the age header. Each of
those is an option of the store's module.

## At Cloudflare

The store is behind a Cloudflare Tunnel with one hostname. The tunnel sends
the whole hostname to the socket, and the service decides by method and path,
so nothing depends on how Cloudflare normalizes a path. A Cache Rule bypasses
the cache for `/v1/`. A WAF rule allows only the methods each path takes, and a
rate-limiting rule limits writes for each address. All of it is in Cloudflare's
free plan, whose cap on a request's size is above the store's own 32 MiB.

**None of that is the boundary.** `cloudflared` is the one thing that can open
the socket, and a mistake there reaches the service with any method. Every
rule above holds in the service with Cloudflare out of the way. Cloudflare
ends the TLS, so it sees tokens and signed requests, which is why a token
is used once and a nonce is kept. It also sits on the hosts' read path, which is
why hosts trust the manifest and not the bytes. Taking the hostname away, or
serving bytes of its own, costs availability. So does a takeover of the DNS
zone. There is no Cloudflare Access token, which would be one more stored
secret in CI in front of an endpoint that checks every request.

## What the store is trusted with

Not integrity. A host checks the signed manifest, the signed commits and its
rollback records whatever arrives. A taken-over uploader, or the store itself,
can:

- serve junk, which hosts refuse;
- hold updates back, which hosts notice: after `not-after` they say `stale`;
- serve an older version, which the records refuse, and which inside the
  window the floors and the `delivery-behind` notice cover;
- fill the disk, which the quotas bound.

So everything above guards the store's history and its availability. It never
decides what a host runs. What the store shows anyone is how many ids there
are, their sizes, and when they change. What each party can and cannot do, and
what limits the design states, are in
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
time, the version, and the ETag of the file. Each run compares the clock with
that `not-after` before anything is fetched. Past it, the run says `stale`
unless the store has a newer file that passes every check, and it still asks. A
clock earlier than the recorded signing time is wrong, and gives `time`.

**Stage one, unprivileged.** A unit of its own, as a user that exists only
while it runs, in a sandbox with limits on memory, processes, time and file
size. It downloads the file with `curl`, over HTTPS only, with a size limit and
the ETag of the last file that **passed every check**, not the last one
downloaded, so a file that failed for a passing reason is tried again. A 304
while the recorded `not-after` is still ahead means unchanged, and the run
ends there. A 404 is `delivery-missing`. With an `oci://` address the same
holds, with the digest of the file, which the registry's manifest names, in the
ETag's place, and the file's padding is checked after it is decrypted. It
decrypts the file with the host's bundle key, which it is given as a
credential; it never gets `age.key`. git reads the bundle once: the refs must
be exactly a delivery's, and every object must pass git's checks. Then it
hands root one file and exits.

**Stage two, as root.** Root takes the file only if it is a regular file, not
a link, owned by stage one's user and under the size limit, and copies it into
a directory of its own. It makes a new bare repository there, and fetches the
bundle into it with every object checked and signatures read as SSH ones. It
verifies the manifest's tag against the signers file of the system the host
runs, a store path, so nothing delivered can change who may sign. Then it
reads the manifest strictly: this host and its id, signed before now and good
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
inside its window, is a store a little behind, which happens. That is a
`delivery-behind` notice for three runs, then `rollback`. A file past its
window is refused. The notices a delivery host records, besides `rollback`:

| Notice | It means |
|---|---|
| `stale` | What the host has is past its window, and nothing newer passed; or the first file it got was already past its window |
| `time` | The clock is not synchronized, reads earlier than the last delivery was signed, or is behind a manifest's signing time |
| `delivery-behind` | The store serves older commits than the host took |
| `delivery-missing` | The store has no file for the host's id, such as a retired one |
| `delivery-refused` | The file failed a check, and the notice says which |

Each also says `delivery_format=1`, the newest manifest format the host
reads, which `fleetmgr host check` shows. A store that cannot be reached
records nothing: the next run tries again. A package that is not public, or a
registry that asks for a password, is the same: it is `unreachable` to a host,
with no notice. Only the journal of `fleetmgr-delivery-fetch` says so, with the
words "is it public?", and `fleetmgr host check` shows it as a failure, since it
reads the registry anonymously, as a host does. `fleetmgr host check` shows the
manifest, the store's newest version beside what the host last accepted, and
what each notice asks for. See
[What host check shows](delivery-runbook.md#what-host-check-shows).

## Install, first boot and moving back

**A host is given its store by the command that sets it up.** `fleetmgr host
new`, `host enroll` and `host adopt` take `--delivery <store url>`, and
`--delivery-id` if you want to choose the id. They write
`conf.fleet.delivery` into the host's definition with a new random id, enroll
the host and register its deploy keys as they always do, and then run
`fleetmgr deliver` for it, so that its file is at the store before the host
looks there. Nobody makes an id by hand. Without `--delivery` they do what
they always did.

**Install.** The line that `fleetmgr install prep` prints for such a host has
three more words: the store, the host's id there, and the SHA-256 of
`fleet/allowed_signers` as the maintainer's trusted copy has it. Before it
prints the line, prep checks that the file in the commit the line pins is that
copy, and that the host's manifest names that commit and is inside its window.
The installer then takes the host's file from the store, never the
configuration from the forge. It waits until there is a file the host's bundle
key opens, and checks it against the line before it erases anything: the
commit is the pinned one, the signers file has the hash, and the manifest is
the host's and is current. It installs from that commit, and writes every record
the host's first sync compares with, so that the host starts with a rollback
record, as one installed from the forge does.

**First boot.** The first-boot clone takes the host's delivery as each sync
does: the clock, the store, every check, the two mirrors. It clones `/etc/nixos`
from the mirror, at the commit the system was built from, and takes nothing the
manifest does not name. With the records the installer wrote, the store's
answer is that nothing is newer.

**A host already running** is moved with `fleetmgr host enroll <host> --delivery
<store url>`. Its sync takes the change from the forge, switches, and from then
on fetches only from the store. Its records hold across the move, since the
commits are the same and the records look at ancestry, not at where a commit
came from. They name `conf.fleet.repo.url` and not the store, so turning
delivery on is not a move.

The order matters for a host that runs a release from before bundle keys. Pin
a fleet-manager that has them and the OCI path, and sync the host so that it
runs it. Then `fleetmgr host enroll <host> --delivery` makes the host's bundle
key, records it, and gives the host its address. Before the sync, `host
enroll` stops, and says to sync the host first. The steps are under
[Moving a host to delivery](delivery-runbook.md#moving-a-host-to-delivery).

A host cannot move straight from one address to another. It fetches only from
the address it has, and refuses a manifest that names another. Move it back to
the forge first, as below, then give it the new address with
`fleetmgr host enroll <host> --delivery <oci address>`.

**Moving back to the forge** is unsetting `conf.fleet.delivery.url`. A delivery
host fetches only from the store, so the commit that unsets it reaches the host
only in a delivery. `fleetmgr deliver` and `inventory publish` make a host that
has a manifest and no `url` one last delivery, which carries that commit. At
`ghcr.io` your run signs the last manifest and starts the inventory's workflow,
which pushes the last delivery under it, as for any host. CI never signs or
deletes a manifest. The host takes it at its next sync, switches, and fetches
from the forge with its deploy keys from then on. The manifest is kept until
that delivery has run its window, and then removed. Once the window has passed,
your run removes the manifest only if the registry holds that last delivery. If
it never got there, your run signs a new manifest instead, with a fresh window.
There is no more switching by hand.

**Retiring a host** with `fleetmgr secrets host-retire` also deletes its
manifest, so that nothing more is delivered to it, and retires its id at the
store, which then answers 404 to it. Its last file stays on its disk, and its
bundle key opens it for good, so the list of what to rotate says so.
`fleetmgr store revive` undoes the retire for a host retired by mistake.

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
  The store and CI do more work in proportion.
- **More time** makes a file bigger slowly. A host that changes weekly is
  about half a megabyte after five years.
- **More users on one host** is what grows it. Every listed user's history is
  in that host's file, and any of their pushes sends it again. A host with 50
  users changing monthly is about 1 MB after a year. One with 500 users changing
  weekly would pass the 32 MiB cap within a year.

What is built so that the limits show early and the format can grow:

- **`format: 1`** in every manifest. A host refuses a format it does not know,
  and says which it reads (`delivery_format`).
- **Sizes.** `fleetmgr deliver` reports each bundle's size, `host check` warns
  when the store's newest version for a host is over 8 MiB, and the store logs
  the sizes. Hosts and the store refuse a file over 32 MiB by default
  (`maxBytes`, `limits.maxBodyBytes`).
- **The batch check.** `deliver` asks the store once which hosts' content ids
  differ, and builds and uploads only those.

If a limit is reached, these come next, in the order they would be needed.
None is built, and each keeps every check a host makes:

1. Per-user parts: a file for each host's own branches, and one for each user,
   shared by every host that lists the user.
2. Epochs: start a host's branches again from one signed commit, and say so in
   the manifest, when a host's own history grows too long.
3. Incremental bundles: a periodic full bundle and small increments after it.
4. A signed fleet manifest: one signature over all the hosts' entries.
5. Reads from object storage or a CDN: only the URL changes, since hosts just
   `GET`.

Where each limit shows, and what each later option would change, is in
[Scaling and evolution](delivery-internals.md#scaling-and-evolution).

## Not built yet

- **Ending the deploy keys** on delivery hosts. Every host keeps them, by
  choice, and ending them is a later decision.
- **The later options for growth**, in the order given under Scaling.

<!-- book:bottom -->
---

[← 9. A private fleet](private-fleet.md) · [Contents](README.md) · [11. How delivery works inside →](delivery-internals.md)
<!-- /book:bottom -->
