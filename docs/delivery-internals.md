# 11. How delivery works inside

<!-- book:top — written by `fleetmgr docs` from SUMMARY.md and the headings; do not edit -->
[← 10. Delivery: hosts that fetch from a store](delivery.md) · [Contents](README.md) · [12. The fleetmgr tool →](fleetmgr.md)
<!-- /book:top -->

This chapter is the reference for delivery. It is for whoever has to maintain
it, audit it, or find out why a host does not update. [Delivery: hosts that
fetch from a store](delivery.md) says what delivery is and why it is safe. The
[Delivery runbook](delivery-runbook.md) says how to set it up and run it. This
chapter gives the exact names, paths, formats and rules the code uses, and
where each one is kept.

It follows a delivery along its way: the parts, the formats of what they pass
to each other, the store's protocol, the host's side, installing, then what
each party can and cannot do, how it fails, and how it grows. Where a rule
lives in code, the place is named. `tools/fleetmgr/internal/store` is the
store. `tools/fleetmgr/internal/delivery` and `tools/fleetmgr/flows/deliver*.go`
are the maintainer's side. `lib/delivery.nix` and
`modules/linux/fleet/delivery*.nix` are the host's. The examples use the host
`desk1`, the user `alice`, the store `store.example.org`, and the repositories
`example-org/inventory` and `example-org/secrets`.

<!-- book:sections -->
In this chapter:

- [The parts](#the-parts)
- [Data formats](#data-formats)
- [The store's protocol](#the-stores-protocol)
- [The host's side](#the-hosts-side)
- [Install and first boot](#install-and-first-boot)
- [Trust and threats](#trust-and-threats)
- [Failure modes and debugging](#failure-modes-and-debugging)
- [Scaling and evolution](#scaling-and-evolution)
<!-- /book:sections -->

## The parts

### Who does what

| Part | Where it runs | What it is |
|---|---|---|
| The maintainer's `fleetmgr` | The maintainer's machine | Signs manifests, builds bundles, encrypts them to hosts and uploads them. `fleetmgr deliver` does it. `inventory publish`, `host new`, `host enroll`, `host adopt` and the `secrets` commands that push a host's branch run it. `secrets host-retire` and `store revive` call the store's retire and revive |
| The inventory's CI job | A GitHub-hosted runner, for the inventory repository | `.github/workflows/deliver.yml` on `main`. Every 3 hours it runs `fleetmgr deliver --all --ci`, which delivers what users pushed. It signs nothing |
| The store, `fleetmgr-store` | The store machine, a standalone host in a DMZ ([the runbook](delivery-runbook.md#the-store-machine-in-a-dmz)) | One Go program, run as one systemd service that its socket starts. It keeps each host's versions, serves the newest to anyone, and takes uploads from the maintainer and from CI |
| `cloudflared` and Cloudflare | The store machine, and Cloudflare's network | The tunnel sends the store's one hostname to the service's socket. TLS ends at Cloudflare. The tunnel's credential is the one secret on the store machine |
| The host's sync | Each delivery host | `config-auto-update.service`, daily at 04:00 by default. On a delivery host its first step is the delivery step |
| Stage one | The host | `fleetmgr-delivery-fetch.service`. Downloads the host's file and decrypts it, as a user that exists only while it runs |
| Stage two | The host | `fleetmgr-delivery-step`, as root. Checks the bundle and its manifest, and fills the two mirrors |
| The installer | The machine booted from the NixOS installer | `os-install`, given `--delivery`. Takes the host's first file from the store and checks it against the install line |
| The first-boot clone | The host, at its first boot | `fleetmgr-bootstrap.service`. Takes the host's delivery as a sync does, and clones `/etc/nixos` from the mirror |

### What each part holds

| Part | Keys | Tokens | State |
|---|---|---|---|
| The maintainer's machine | The signing key, in the agent, so a hardware key works. It signs commits and tags in the namespace `git`, and store requests in the namespace `fleet-store`. The hosts' age and bundle recipients, which are public, read from each host's `enroll` file. No host's identity | None | The tools' own clones of the inventory and the secrets repository. In the inventory clone, `refs/fleet/delivery/<host>` holds the manifest each host has on origin. The trusted copy of `fleet/allowed_signers` |
| The CI job | The secrets repository's read-only deploy key, the secret `SECRETS_DEPLOY_KEY`: a repository secret on GitHub's free plan, where a private repository has no environments, or a secret of the Actions environment `delivery`, which only `main` may use, where environments are available | The inventory's read-only `GITHUB_TOKEN`, and a new OIDC token for each request to the store | The runner, which is gone after the run |
| The store | `store_signers`: the maintainer's keys, and CI's keys if any, in the namespace `fleet-store`, made when the machine is built. No private key | No secret. GitHub's public token keys, kept in `<dataDir>/.oidc/jwks.json`. The machine holds `cloudflared`'s tunnel credential, root-only, and nothing else secret: no deploy key, age identity or signing key | The versions under `<dataDir>`. In memory only: the nonces and token ids seen, the rate counters, and the time the service started |
| A delivery host | Its age identity, `<conf.secrets.statePath>/age.key`, which is `/var/lib/fleet/age.key` by default, and its bundle key, `bundle.key` beside it. Its deploy keys, which it does not use to sync | None | `/var/lib/fleet-sync/delivery/`, and the records of the syncs |
| The installer | The host's new identity, in memory under `/run` until it is written to the new disk | None | The downloaded file, in memory under `/run` |

### The components

```
 THE MAINTAINER'S MACHINE              GITHUB
 +-------------------------+           +--------------------------------+
 | fleetmgr                |  git push | inventory                      |
 |  signing key, in agent  +---------->|  main, host/<name>             |
 |  tools' own clones      |  tags and |  delivery/<host>  (manifests)  |
 +------------+------------+  branches |  .github/workflows/deliver.yml |
              |                        +---------------+----------------+
              |                        | secrets repository             |
              |                        |  host/<name>, user/<name>      |
              |                        +---------------+----------------+
              |                        | the CI job, on a GitHub runner |
              |                        |  every 3 hours                 |
              |                        +---------------+----------------+
              | PUT /v1/upload/<id>                    | PUT /v1/upload/<id>
              | a signed request                       | with an OIDC token
              v                                        v
        +--------------------------------------------------------+
        | CLOUDFLARE   one hostname, TLS ends here, a tunnel     |
        +---------------------------+----------------------------+
                                    | cloudflared, over a Unix socket
                                    v
        +--------------------------------------------------------+
        | THE STORE MACHINE         fleetmgr-store               |
        |   <dataDir>/<id>/<seq>-<sha256>.age                    |
        +---------------------------+----------------------------+
                                    ^
                                    | GET /v1/bundles/<id>, anyone
                    +---------------+---------------+
                    |               |               |
              +-----+-----+   +-----+-----+   +-----+------+
              | desk1     |   | laptop3   |   | an         |
              | sync      |   | sync      |   | installer  |
              +-----------+   +-----------+   +------------+
```

The store has two kinds of caller. The maintainer and CI write, and every write
goes through the same checks, in the order of
[The order of checks on an upload](#the-order-of-checks-on-an-upload).
Anyone reads. A host reads the same URL the world can.

### From a commit to a switched host

This is the path of a change the maintainer makes, for a host with a store.

```
maintainer                          store                            desk1
    |                                 |                                |
    | fleetmgr deliver desk1:         |                                |
    |   fetch the tips; check or sign the manifest; push the tag      |
    |-- POST /v1/check -------------->|                                |
    |<-- {"changed":["<id>"],...} ----|                                |
    |   build the bundle, encrypt it to desk1's bundle key             |
    |-- PUT /v1/upload/<id> --------->|                                |
    |<-- 201 {"seq":3} ---------------|                                |
    |                                 |                                |
    |                                 |          the sync starts (04:00 by default)
    |                                 |          clock gate, freshness record
    |                                 |<-- GET /v1/bundles/<id> -------|
    |                                 |    If-None-Match: "<etag>"     |
    |                                 |--- 200, the file, its ETag --->|
    |                                 |          stage one: decrypt, first filter
    |                                 |          stage two: checks, mirrors
    |                                 |          the syncs: signatures, records,
    |                                 |          build, switch
```

1. The maintainer commits to the inventory, signed, and pushes `main`.
   `fleetmgr inventory publish` publishes each host's branch, `host/<name>`.
   For each host that has a store, it then does what `fleetmgr deliver` does.
2. `deliver` reads which hosts have a store with `nix eval`: each host's
   `conf.fleet.delivery` (`url`, `id`, `windowDays`, `maxBytes`) and
   `conf.secrets.repo.url`. A host without `url` is not touched, unless it is
   [moving back to the forge](#the-move-back-to-the-forge).
3. It fetches, with every object checked (`fetch.fsckObjects=true`,
   `gpg.format=ssh`): the inventory's `main`, `host/*` and the tags
   `delivery/*`, which it keeps in `refs/fleet/delivery/*`; the secrets
   repository's `host/*` and `user/*`. It checks that the host's two tips are
   signed by a key in the trusted copy of the signers file, and follow the
   commit the tools last trusted on that branch.
4. From the secrets repository's `host/<name>` it reads the host's `enroll`
   file, for its age and bundle recipients, and `hosts/<name>.yaml`, for the recipients
   it is encrypted to and the users it lists.
5. It checks the host's manifest, or signs a new one and pushes the tag.
6. It works out the content id of what it would upload, and asks the store, in
   one `POST /v1/check` for all the hosts of that store, which of them hold
   something else.
7. For each that does, it builds the bundle, encrypts it, and uploads it with
   `PUT /v1/upload/<id>`, signed with the maintainer's key.
8. The store checks the request and writes a new version.
9. At its next sync the host does the steps of
   [The host's side](#the-hosts-side), and ends with a switch.

### A user's push, through CI

```
alice          secrets repo    CI job (runner)                store          desk1
  |                 |                |                           |              |
  | git push user/alice              |                           |              |
  |---------------->|                |                           |              |
  |                 |   within 3 hours, on its schedule:         |              |
  |                 |<-- clone; fetch host/*, user/* -|          |              |
  |                 |     for each host with a store:            |              |
  |                 |       does its manifest name the tips?     |              |
  |                 |       do the users' tips descend from their floors?       |
  |                 |                |-- POST /v1/check ------->|  (OIDC token)|
  |                 |                |-- PUT /v1/upload/<id> -->|  (OIDC token)|
  |                 |                |                           |              |
  |                 |                |                           |<-- GET ------| at its
  |                 |                |                           |              | next sync
```

The job runs the maintainer's tool with `--ci`. It never signs. A host whose
manifest does not name the tips it just fetched is skipped, and the job says
so and exits 2, which the workflow treats as routine: the maintainer's next
`fleetmgr deliver` signs a new manifest. A host whose manifest does name them
gets a bundle with alice's new commit in it. The host accepts it because her
tip descends from her floor in the manifest.

## Data formats

### The manifest

A manifest is the message of a signed annotated tag, `delivery/<host>`, in the
inventory. The tag points at the host's configuration commit. It is signed
with the key every commit already uses, in the SSH format and the `git`
namespace, so `fleet/allowed_signers` stays as it is. Its tagger date is the
time of signing.

The message is exactly these lines, in this order, each ending in a newline,
with nothing before, between or after them:

```
manifest = "format: 1" LF
           "host: "   name   LF
           "id: "     id     LF
           "store: "  url    LF
           "config: " commit LF
           "secrets: " commit LF
           *( "user: " name " " commit LF )
           "not-after: " time LF

name   = a lowercase letter or digit, then up to 62 of those or "-"
id     = 32 lowercase hexadecimal digits
url    = "https://" and no white space
commit = 40 lowercase hexadecimal digits
time   = YYYY-MM-DDTHH:MM:SSZ, in UTC, to the second
```

A parser refuses any other key, order, repeated user, or form. There are two
parsers, one in Go for the maintainer (`internal/delivery/manifest.go`) and one
in shell for the host (`lib/delivery.nix`). They are the same grammar written
twice, so a change to one is a change to the other.

An example, as `git cat-file tag delivery/desk1` shows it:

```
object a1b2c3d4e5f6a7b8c9d0e1f2a3b4c5d6e7f8a9b0
type commit
tag delivery/desk1
tagger Maintainer <maintainer@example.org> 1796288400 +0000

format: 1
host: desk1
id: 0123456789abcdef0123456789abcdef
store: https://store.example.org
config: a1b2c3d4e5f6a7b8c9d0e1f2a3b4c5d6e7f8a9b0
secrets: b1c2d3e4f5a6b7c8d9e0f1a2b3c4d5e6f7a8b9c0
user: alice c1d2e3f4a5b6c7d8e9f0a1b2c3d4e5f6a7b8c9d0
user: bob d1e2f3a4b5c6d7e8f9a0b1c2d3e4f5a6b7c8d9e0
not-after: 2026-12-17T09:00:00Z
-----BEGIN SSH SIGNATURE-----
U1NIU0lHAAAAAQAAADMAAAALc3NoLWVkMjU1MTkAAAAg...
-----END SSH SIGNATURE-----
```

What each part binds:

| Part | What it binds |
|---|---|
| The tag's name, `delivery/<host>` | The host. The host refuses a tag of another name |
| The tag's target | The configuration commit. It must equal `config` |
| The tagger date | When it was signed. A host refuses one in its future |
| `format` | The manifest format. A host refuses one it does not read. It is 1 |
| `host` | The host's name. It must be the host's own `conf.host.name` |
| `id` | The host's delivery id. It must be the host's own `conf.fleet.delivery.id` |
| `store` | The store's base URL. It must equal the host's own `conf.fleet.delivery.url`, character for character, so a trailing slash counts |
| `config` | The inventory's `host/<name>` tip. It must be exactly what the bundle holds in `refs/config/host` |
| `secrets` | The secrets repository's `host/<name>` tip. It must be exactly what the bundle holds in `refs/secrets/host` |
| `user` | A user the host's secrets file lists, and that user's `user/<name>` tip as the maintainer saw it, the user's **floor**. The host takes the user's branch at the floor or at a commit that descends from it, and exactly the users the manifest lists |
| `not-after` | The end of the manifest's window |

**The window and the three time rules.** The maintainer sets `not-after` to
the signing time plus `windowDays`, which is 14 days unless the host's
configuration says otherwise. A host checks, against its own clock:

| Rule | If it fails | The host says |
|---|---|---|
| The tagger date is not after now | The manifest is signed in the host's future: the clock is behind | `time` |
| `not-after` is after now | The window has ended | `stale`, or `delivery-refused`, as [The status kinds](#the-status-kinds) say |
| `not-after` is at most twice `windowDays` after the tagger date | The window is too long: a slip of the date, or a stolen key used once, cannot make a host fresh for years | `delivery-refused` |

**When the maintainer signs a new one.** `fleetmgr deliver` reads the current
manifest and signs a new one for a host when any of these is so, and says
which in its output:

- the host has no manifest yet;
- `conf.fleet.delivery.id` or `conf.fleet.delivery.url` is not what the
  manifest says;
- the host's branch of the inventory, or of the secrets, moved;
- the users' tips are not the manifest's floors, as a list, in order. Any
  maintainer run that signs raises every floor to the tip it sees;
- `--renew` was given, which signs every manifest anew and reads every tip
  again;
- less than half a window is left, counted by the host's own `windowDays`;
- the manifest's window is longer than twice the host's `windowDays`, which
  happens when `windowDays` was lowered.

The new text is never the old one with a new date: it is written from the tips
read in that run. The tag is made with `git tag -s -f --cleanup=verbatim -F -`
with `GIT_COMMITTER_DATE=@<seconds> +0000`, so the message is stored as
written. It is checked as the hosts will check it, and pushed with
`git push --force-with-lease=refs/tags/delivery/<host>:<the tag object it read>`
of that one tag. That is the only forced push of delivery. If origin's tag
changed since the run read it, the push is refused and the run says to run it
again.

A user's branch that does not descend from its floor in the manifest was
rewritten. `deliver` then does not raise the floor to it, says so, and leaves
that host's manifest as it was. CI skips such a host too, since hosts would
refuse the bundle.

**What CI checks instead of signing.** CI never signs. It skips a host, with
exit status 2, when: the host has no manifest; the manifest's `id` or `store`
is not the host's configuration; `config` or `secrets` is not the tip it
fetched; `not-after` has passed; the manifest lists other users than
`hosts/<name>.yaml` does; or a user's tip does not descend from its floor.

### The bundle

A host's file holds one git bundle of version 2 or 3, with SHA-1 object names.
Its refs are exactly these, and no others:

| Ref | What it is |
|---|---|
| `refs/config/host` | The inventory's `host/<name>` |
| `refs/secrets/host` | The secrets repository's `host/<name>` |
| `refs/users/<name>` | A listed user's `user/<name>`, one for each `user:` line, at the tip delivered (the floor or later) |
| `refs/tags/delivery/<host>` | The manifest's tag object |

Each ref has its full history. A host needs the history back to its recorded
commits for its rollback check. A host that is new needs all of it. The
branches hold only published commits, so the bundle stays small. Git names an
object by its content, so one bundle carries commits of both repositories.
Because it is complete, the bundle's header names no prerequisite. Both stages
on the host refuse one that does.

`fleetmgr deliver` builds it in a fresh bare repository:

1. `git init --bare`, then two fetches into it, with `fetch.fsckObjects=true`,
   `gpg.format=ssh` and `--no-tags`: from the inventory checkout, `host/<name>`
   as `refs/config/host` and the manifest as `refs/tags/delivery/<host>`; from
   the secrets checkout, `host/<name>` as `refs/secrets/host` and each user's
   branch as `refs/users/<name>`. A shallow checkout is refused.
2. `git bundle create` of those refs, sorted by name.
3. `git bundle verify`, and `git bundle list-heads`, which must give exactly
   the refs and commits expected, no others.
4. A check that the header lists no line starting with `-`, the mark of a
   prerequisite.
5. The plaintext: the line `fleetmgr-delivery-v1 <length>`, the bundle and the
   zeros, as [The encrypted file](#the-encrypted-file) says, in `<file>.plain`.
6. `age -r <bundle recipient> -o <file>.age <file>.plain`.

### The content id

The content id names what a bundle holds, whatever its ciphertext. It is the
lowercase hexadecimal SHA-256 of these bytes:

```
<ref> SP <object id> LF       one line for each ref of the bundle, the lines
                              sorted as bytes
recipient SP <age1...> LF     last: the bundle recipient
```

The object of `refs/tags/delivery/<host>` is the tag object's id, not the
commit's. The object of a user's ref is the commit delivered. For `desk1`
above, the lines are, in order:

```
refs/config/host a1b2c3d4e5f6a7b8c9d0e1f2a3b4c5d6e7f8a9b0
refs/secrets/host b1c2d3e4f5a6b7c8d9e0f1a2b3c4d5e6f7a8b9c0
refs/tags/delivery/desk1 <the tag object>
refs/users/alice c1d2e3f4a5b6c7d8e9f0a1b2c3d4e5f6a7b8c9d0
refs/users/bob d1e2f3a4b5c6d7e8f9a0b1c2d3e4f5a6b7c8d9e0
recipient age1...
```

The same commits encrypted again have the same content id, though age makes
new bytes each time. A new content id comes from a moved tip, a new manifest
(even a renewal, since it is a new tag object), a user added or removed, or a
new bundle recipient, which is how a host with a new bundle key is not
deduplicated away. The store keeps each version's content id in its `.meta`,
and compares only with the newest version's.

The *body hash* is another name: the SHA-256 of the encrypted file. The store
names the version file with it, and serves it as the ETag.

### The encrypted file

The file is the bundle encrypted with age to one post-quantum recipient, the
host's bundle key (ML-KEM-768 with X25519), as a binary file. It is not
armoured, so it starts with the 22 bytes `age-encryption.org/v1` and a
newline. The store refuses a file that does not.

The recipient is the host's `bundle_recipient` in its `enroll` file on its
branch of the secrets. `deliver` also requires the host's `age_recipient` to
be one of the recipients that `hosts/<name>.yaml` is encrypted to, so a stale
`enroll` file cannot send a bundle to a key the host no longer has. A host
whose file has no `bundle_recipient` is skipped, with `its enrollment record
names no bundle key: run fleetmgr host enroll <host> to add one`. The
maintainer's recovery recipient is not added to the file, because the
repositories can rebuild any bundle. The host decrypts with
`age --decrypt -i <its bundle key>`. A file larger than `maxBytes` is refused,
32 MiB by default.

**Why stage one has a key of its own.** Stage one handles what comes from the
network. If a flaw in it were used, the attacker would hold whatever key it
holds. With `age.key` that would be the key to all of the host's secrets. So
stage one gets only `bundle.key`, which opens bundles and nothing else, and no
secrets file is encrypted to it. Root keeps `age.key`: the secrets sync checks
each snapshot with it, and sops-nix decrypts with it. Each key changes without
the other: a new bundle key changes the content id and nothing in the secrets.
`fleetmgr-secrets-sync init` makes `bundle.key` whenever it is missing, and
`fleetmgr-identity --export` carries it as `bundle_key`. No command replaces a
bundle key alone.

A host enrolled before the bundle key existed has no `bundle_recipient`, and
`deliver` skips it. Once the host runs a fleet-manager that has bundle keys,
`fleetmgr host enroll <host>` makes the missing key on the host and updates
the record, in a commit of `enroll` alone, `host-enroll: <host>, its bundle
key`; on an older one it stops with `<host>'s own fleetmgr-secrets-sync makes
no bundle key: sync <host> to a fleet-manager that has bundle keys, then run
this again`, and enrolls nothing. Then `fleetmgr deliver <host>` delivers, or
`host enroll --delivery` does it. A delivery host on an older fleet-manager
decrypts with `age.key`, so it can take the newer one only from a bundle
encrypted to that key: see
[Hosts from before the bundle key](delivery-runbook.md#hosts-from-before-the-bundle-key).

**The padding is inside the encryption.** age refuses bytes after its last
chunk, so the padding cannot be added to the file. What age encrypts is:

1. the line `fleetmgr-delivery-v1 <bundle length>`, and a newline;
2. the bundle;
3. zero bytes, up to the padded size.

The padded size is the Padmé rounding of the line and the bundle together: at
most 12% over, and a size that says little more than its order of magnitude. It
has a floor of 64 KiB, so a small bundle looks like any other small one, and
every file is at least 64 KiB. That is why the sizes `deliver` and `host check`
show are never small. When the padded file would be larger than the host's
`maxBytes`, `deliver` says so, with the note `<host>: padded, its file is <n>
bytes, more than conf.fleet.delivery.maxBytes, <m>: it goes without the
padding.`, and seals it without the zeros. Its size is then exact, so it tells
this host apart. If even that is too large, `deliver` fails the host with `its
file is <n> bytes even without padding, more than
conf.fleet.delivery.maxBytes, <m>, which the host takes: raise maxBytes, or
make the bundle smaller`. Stage one reads the line, takes exactly
that many bytes as the bundle, and refuses the file unless everything after
them is zero (`reason=padding`). The content id is over the refs and the
recipient, so padding does not change it. This is the form of every file, for a
store as well as for a registry. Sizes no longer tell hosts apart, which
matters most in a public package, where anyone can list the files.

A host built before padding existed reads the decrypted text as a bundle, and
refuses it (`reason=refs` or `bundle`). It never gets the configuration that
would teach it the padding. Move such a host back to the forge with the
fleetmgr you have now, before you upgrade, or reach it over SSH.

### The store's disk

```
/var/lib/fleetmgr-store/                  dataDir, mode 0750, owned by fleetmgr-store
|-- .oidc/jwks.json                       GitHub's token keys, kept for their lifetime
`-- 0123456789abcdef0123456789abcdef/     one directory for each id, mode 0750
    |-- 00000001-<sha256 of the file>.age   version 1, mode 0640
    |-- 00000001.meta                       its facts, mode 0640
    |-- 00000002-<sha256 of the file>.age
    |-- 00000002.meta
    |-- retired                             there while the id is retired
    |-- .lock                               locked with flock for every change
    `-- .tmp-*                              a write in progress, or left by a crash
```

A `.meta` file is one line of JSON:

```
{"seq":2,"sha256":"<64 hex>","content_id":"<64 hex>","manifest_time":"2026-12-03T09:00:00Z","size":48213,"identity":"maintainer SHA256:...","uploaded":"2026-12-03T09:00:41Z"}
```

`identity` says who uploaded: `<principal> <key fingerprint>` for a signed
request, or `github-actions repository_id=<n> run_id=<n> run_attempt=<n>` for
CI.

The rules:

- **The sequence number** is eight digits. The service gives it under the id's
  lock, as one more than the highest number of any version or `.meta` file
  there. So it is never given twice, not even after a prune, and two uploads at
  once get two numbers. The most it can reach is 99,999,999.
- **Newest** means the highest sequence number among the regular files named
  `<8 digits>-<64 hex>.age`: the version uploaded last, nothing more. Hosts do
  not rely on it. The manifest and their records decide what they take.
- **A write** goes to a temporary file in the id's directory, `.tmp-*`, which
  is synced. Then the `.meta` is linked to its name, then the `.age`. A link
  fails when the name exists, so nothing is ever overwritten. Then the
  directory is synced and the temporary file removed. A version never lacks
  its `.meta`. A crash leaves a `.tmp-*` file, which the prune removes after an
  hour, or a `.meta` with no version, which the reader ignores.
- **An id exists** once its directory does. The maintainer's first upload makes
  it, or a `retire` does.
- **Ownership.** The service writes as the user `fleetmgr-store`, with umask
  0027.

### The host's files

Everything the delivery step keeps is in `/var/lib/fleet-sync/delivery/`, made
`0700 root root` by a tmpfiles rule. Stage one's hand-off directory is beside
it, in the unit's state directory.

| Path | Written by | What it is |
|---|---|---|
| `last` | The sync, from `last.new` | The freshness record of the last delivery whose commits the syncs took |
| `last.new` | The step | The record of a delivery that passed every check of the step, until the syncs take its commits |
| `request` | The step | One line, `etag="<64 hex>"`, or `etag=` when there is none. Stage one reads it as a credential |
| `reason` | The step | Why a file was refused, in one line. It is removed at the start of each run |
| `behind` | The step | The number of runs in a row that said `delivery-behind` |
| `lock` | The step | A lock, so that the sync and the first-boot clone never run the step together |
| `work/` | The step | Root's copy of the bundle and the repository it checks it in. Replaced at each run, and removed at the end of a good one |
| `config.git`, `secrets.git` | The step | The two mirrors |
| `/var/lib/private/fleetmgr-delivery/` | Stage one | The hand-off: `result`, and `bundle` for a new file. Only root can enter `/var/lib/private` |

**`last`**, the freshness record, is lines of `key=value`:

```
etag="<64 hex>"
seq=3
not_after=2026-12-17T09:00:00Z
tagger_date=2026-12-03T09:00:00Z
format=1
```

`etag` is the SHA-256 of the file the record came from, in quotes, as the store
sends it. `seq` is the store's sequence number for it. `not_after` and
`tagger_date` are the manifest's. `format` is the manifest format. `fleetmgr
host check` reads this file.

**`result`**, in the hand-off directory, is what stage one tells root. Its
first line is `result=<word>`. A new file adds `etag="<64 hex>"` and
`seq=<n>`; a refused one adds `reason=<word>`. The words are in
[Stage one](#stage-one).

**The mirrors** are bare repositories, root's alone, that the existing syncs
fetch from:

| Mirror | Refs it holds | `HEAD` |
|---|---|---|
| `config.git` | `refs/heads/<conf.fleet.repo.ref>`, the delivered configuration commit | That branch |
| `secrets.git` | `refs/heads/host/<name>`, and `refs/heads/user/<u>` for each user the manifest lists | `host/<name>` |

A mirror keeps no other ref. Each has `uploadpack.allowFilter` set, as the
secrets sync fetches with a filter.

**The status file and the records.** These are the syncs' own, and delivery
adds to the first:

| Path | What it is |
|---|---|
| `/var/lib/fleet-sync/status` | The notice every account sees: lines `kind=`, `commit=`, `since=`, `message=`, and on a delivery host `delivery_format=1`. A run that ends well removes it |
| `/var/lib/fleet-sync/accepted`, and `accepted.url` | The configuration's rollback record: the last commit the host took, and the `conf.fleet.repo.url` it came from. A delivery host's `accepted.url` is still `conf.fleet.repo.url`, never the store |
| `<conf.secrets.statePath>/accepted/host` | The rollback record of the host's own branch of the secrets |
| `<conf.secrets.statePath>/accepted/user-<u>` | The rollback record of each user's branch |


## The store's protocol

This section describes the `https://` store, which still works in this release
and is removed in the next one. The protocol of an `oci://` registry is the
standard one, and what a host and `deliver` do with it is in
[Stage one for an oci:// address](#stage-one-for-an-oci-address) and
[The upload to a registry](#the-upload-to-a-registry).

### The routes

The store serves exactly these routes. It answers 405 to another method on one
of them, with an `Allow` header, and 404 to everything else. It has no delete,
no overwrite and no listing, and never uses Go's file server.

| Request | Who | Answers |
|---|---|---|
| `GET` or `HEAD /v1/bundles/<id>` | Anyone | 200 with the newest version, or 304, or 404. The same 404 for an id that is unknown, retired or empty |
| `PUT /v1/upload/<id>` | The maintainer. CI, for an id that exists | 201 with `{"seq":<n>}`, or 204 when the newest version has this content id |
| `POST /v1/check` | The maintainer, CI | 200 with `{"changed":[<ids>],"unknown":[<ids>]}` |
| `POST /v1/retire/<id>` | The maintainer | 204, and again 204 if it was retired already |
| `POST /v1/revive/<id>` | The maintainer | 204, and again 204 if it was not retired |

An id is 32 lowercase hexadecimal digits. The request's target must be exactly
the clean path: no query string, no escapes (so no encoded slash), no `..`, no
`//`, and no absolute or `*` form. The router compares the request line's
target with the cleaned path, and anything that differs is 404 before a
route is chosen. `OPTIONS` is 405.

Every answer that is not a file is JSON, `{"error":"<reason>"}`, with
`Cache-Control: no-store` and `X-Content-Type-Options: nosniff`. A refusal
says only this much to the client, by status:

| Status | The client is told | When |
|---|---|---|
| 400 | `malformed request` | A header is repeated or ill-formed, a field is not of its form, the body cannot be read, or a check's JSON is wrong |
| 401 | `no valid identity` | No identity, two identities, or one that does not pass |
| 403 | `not allowed` | The identity may not do this: CI creating, retiring or reviving; any upload to a retired id |
| 404 | `not found` | A path or an id that is not served. For a read, an id that is unknown, retired or empty |
| 405 | `method not allowed` | A route, with a method it does not take |
| 409 | `a newer manifest is stored` | The upload's manifest is older than the newest version's |
| 413 | `body too large` | Over the limit |
| 422 | `body is not age, or not the declared hash` | |
| 429 | `too many requests` | A rate limit |
| 507 | `no room` | The disk, or CI's quota for the id |
| 500, 503 | `internal error` | The store failed, or the request was gone while it waited for a check |

The reason in the journal is longer, and says which rule.

The server sets `ReadHeaderTimeout` 10 s, `ReadTimeout` 5 min, `WriteTimeout`
5 min, `IdleTimeout` 1 min, and headers of at most 64 KiB.

### The read path

`GET` and `HEAD /v1/bundles/<id>`, for anyone:

1. The id must match `^[0-9a-f]{32}$` before the filesystem is touched.
2. The store opens `<dataDir>/<id>` as a root, so that nothing under it can
   point out of it, and answers 404 if there is no such directory or it holds
   a `retired` file.
3. It lists the directory and takes the regular files named like versions,
   highest sequence number first. A version pruned since the listing is
   skipped for the next one. With none, 404.
4. It answers for the first it can open.

| Header | Value |
|---|---|
| `ETag` | `"<sha256 of the file>"`, in quotes |
| `X-Fleet-Seq` | The version's sequence number |
| `Content-Type` | `application/octet-stream` |
| `Content-Length` | The file's size, on `HEAD` too |
| `Cache-Control` | `no-store` |
| `X-Content-Type-Options` | `nosniff` |
| `Accept-Ranges` | `none`. A `Range` header is ignored |

`If-None-Match` is read as a list of entity tags, weak or strong, or `*`. When
it matches the newest version's ETag the answer is 304, with `ETag`,
`Cache-Control` and `X-Content-Type-Options` and no `X-Fleet-Seq`.

The journal keeps the id and the result of each read, and nothing else: not
the client's address, not a header.

### The signed request

The maintainer proves who they are by signing each request with the key that
signs commits, in an SSH signature of its own namespace, `fleet-store`. A
request can then never pass for a commit signature, or the other way round.

**What is sent.** For each request, headers:

| Header | Value | Sent on |
|---|---|---|
| `X-Fleet-Principal` | The key's label in the signers file, such as `maintainer` | Every signed request |
| `X-Fleet-Time` | The time of signing, as `2026-12-03T09:00:41Z`: UTC, to the second, with `Z` | Every signed request |
| `X-Fleet-Nonce` | 32 random lowercase hexadecimal digits, new for each request | Every signed request |
| `X-Fleet-Signature` | The signature, in the encoding below | Every signed request |
| `X-Fleet-Content-SHA256` | The SHA-256 of the body, in 64 hexadecimal digits | Upload and check |
| `X-Fleet-Content-ID` | The content id | Upload |
| `X-Fleet-Manifest-Time` | The manifest's tagger date, in the form of `X-Fleet-Time` | Upload |

**What is signed.** One field to a line, each line ending in a newline, every
field checked against its form first, none able to hold a newline:

```
fleet-store-v1
PUT
store.example.org
/v1/upload/0123456789abcdef0123456789abcdef
2c26b46b68ffc68ff99b453c1d30413413422d706483bfa0f98a5e886266e7ae
9f86d081884c7d659a2feaa0c55ad015a3bf4f1b2b0b822cd15d6c15b0f00a08
2026-12-03T09:00:00Z
2026-12-03T09:00:41Z
5d41402abc4b2a76b9719d911017c592
```

In order: the fixed first line; the method; the store's hostname; the path;
the SHA-256 of the body; the content id; the manifest time; the time of
signing; the nonce. The hostname is the one in the store's configuration,
never the `Host` header, and the client takes it from the store's URL, in
lowercase and without a port. A field that does not apply is `-`:

| Route | Method | Body hash | Content id | Manifest time |
|---|---|---|---|---|
| `/v1/upload/<id>` | `PUT` | The body's | The content id | The manifest's tagger date |
| `/v1/check` | `POST` | The JSON body's | `-` | `-` |
| `/v1/retire/<id>`, `/v1/revive/<id>` | `POST` | `-` | `-` | `-` |

The store rebuilds this text itself, from the request and its own hostname,
and checks the signature before it reads any of the body. So the signature
covers the hash the client declares, and the store then holds the body to it.

**The signature's encoding.** The client signs with `ssh-keygen -Y sign -n
fleet-store -f <the signing key's public file>`, which asks the agent for the
private half, and gets an armoured signature. It sends the base64 between the
`-----BEGIN SSH SIGNATURE-----` and `-----END SSH SIGNATURE-----` lines,
joined into one line, with neither of those lines, as `X-Fleet-Signature`. The
store takes it only if it is one line of padded, canonical base64 of at most
8 KiB that decodes to something starting `SSHSIG`. It puts the armour back, in
lines of 70 characters as `ssh-keygen` writes them, into a file of a private
temporary directory, and runs

```
ssh-keygen -Y verify -n fleet-store -f <store_signers> -I <principal> -s <file>
```

with the signed text on its standard input and an empty environment, for at
most 10 seconds, and at most four at a time. It accepts only the answer
`Good "fleet-store" signature for <principal> with <key type> key SHA256:<fingerprint>`,
and keeps the fingerprint as the identity.

**Time, nonces, and the start time.** The store refuses a request, with 401, in
this order:

1. whose time is before the time the service started. A restart forgets the
   nonces seen, so this keeps a replay from outliving one. The service is
   started at boot, not by the first request, so its start time is when the
   machine came up, or when the service was last restarted;
2. whose time is more than 300 seconds before or after the store's own clock;
3. whose signature does not verify;
4. whose nonce, with the key's fingerprint, it has seen. It keeps each pair
   until the request's time plus 300 seconds, in memory only, and checks this
   last, so a request that does not verify cannot fill the set.

**What a replay buys.** The same upload again is a no-op by its content id. A
version a few minutes old is refused by the hosts' own records. A retire or a
revive again changes nothing.

**The store's signers file.** `ssh-keygen -Y verify -n fleet-store` refuses a
key whose line says `namespaces="git"`, which is how `fleet/allowed_signers`
binds its keys. So the store's module makes its own file, `store_signers`,
when the machine is built, from the inventory's `fleet/allowed_signers`:

- every line that is `<principals> [namespaces="..."] <key>` becomes
  `<principals> namespaces="fleet-store" <key>`;
- blank lines and comments are dropped;
- a line with any other option, such as `valid-before` or `cert-authority`,
  stops the build, so nothing is silently lost or widened;
- the keys of `ciKeys` follow, as `<principal> namespaces="fleet-store" <key>`.

The hosts' copies keep `namespaces="git"`. Because the file is made at build
time, a key removed from the inventory is still taken by the store until the
store machine is rebuilt.

**Who may do what.** A principal named in `ciKeys` is CI's: it may upload to an
id that exists and ask `/v1/check`, as the token may. Any other principal in the
file is the maintainer's, and may also create an id, retire one and revive one.

### CI's token

CI has no key of its own on GitHub. The job asks GitHub for a token for each
request, with `ACTIONS_ID_TOKEN_REQUEST_URL` and
`ACTIONS_ID_TOKEN_REQUEST_TOKEN`, which a job with `id-token: write` has, and
sends it as `Authorization: Bearer <token>`. The audience it asks for is
`fleet-store:<hostname>`, where `<hostname>` is the store's.

The store checks, in this order, and refuses with 401 at the first that fails:

1. **The shape.** At most 8 KiB, three base64url parts, a header that says
   `alg: RS256` and names a `kid`, and none of `crit`, `jku`, `jwk`, `x5u` or
   `x5c`. This is before any key is looked up. A token with `alg: none` or
   `HS256` ends here.
2. **The signature,** by the issuer's key that the `kid` names, RS256 only, with
   go-oidc.
3. **`iss`** equal to the configured issuer, which is
   `https://token.actions.githubusercontent.com` for GitHub. It is never read
   from the token to find the keys.
4. **`aud`**: one audience only, and exactly the configured one,
   `fleet-store:<hostname>`.
5. **Time.** `exp` not passed, with no allowance. `iat` present and not more than
   60 seconds in the future. `nbf`, if present, not more than 60 seconds in the
   future. `exp` not more than one hour away, so that a token id need not be
   kept for long.
6. **The pins,** which every token must meet, all exact. The store's
   configuration gives the ids, the workflow, the branch and, if one is set, the environment.
   `ref_type`, `runner_environment` and `event_name` are fixed in the code:

| Claim | Must be | Why |
|---|---|---|
| `repository_id` | The inventory's numeric id | A number survives a rename of the repository, and cannot be registered again by someone else |
| `repository_owner_id` | The owner's numeric id | The same |
| `job_workflow_ref` | `example-org/inventory/.github/workflows/deliver.yml@refs/heads/main` | The job is the inventory's own delivery workflow, on `main` |
| `workflow_ref` | The same | A reusable workflow from another branch or repository could be the job; this closes it |
| `ref` | `refs/heads/main` | Only `main` runs it. GitHub runs a push's workflow from the pushed branch, so a workflow added on a user's branch would fail here |
| `ref_type` | `branch` | |
| `runner_environment` | `github-hosted` | Not a runner someone registered |
| `environment` | The store's pin, `delivery`; no claim at all when it pins none | With a pin, the job ran in the environment that holds the deploy key, which only `main` may use. With none, the repository has no environments (a private one on GitHub's free plan), and a token that has an environment claim is refused |
| `event_name` | `schedule` or `workflow_dispatch` | Not a push, a pull request, a comment or another workflow |

   `sub` is not pinned. Its form changes with the event, and it adds nothing the
   claims above do not.
7. **`jti`** present and at most 256 characters, and **not seen before**. The
   store keeps each accepted token's `jti` until the token's `exp`, in memory.
   A token binds nothing about the request, and Cloudflare sees it, so
   without this anyone who saw one could upload anything to any existing id
   for the token's lifetime.

**GitHub's keys.** The store fetches `<issuer>/.well-known/openid-configuration`,
requires the `issuer` in it to be the configured one and its `jwks_uri` to be
`https://`, and then fetches the keys. It keeps the RSA signing keys of at
least 2048 bits that have a key id, and skips any other. The answer is kept
for the `max-age` of its `Cache-Control`, between one minute and one day, or
one hour when it has none, in memory and in `<dataDir>/.oidc/jwks.json`, so a
restart with GitHub unreachable still has them. The store fetches again at most
once a minute, when a token names a key it does not have. With no key and no
fetch, every token is refused. The fetch has a 10 second timeout, takes at
most 1 MiB, and follows at most three redirects, only to `https://`.

**What CI may do.** CI is `identity.ci`: it may `PUT` to an id that exists, and
`POST /v1/check`. It may not create an id, retire one or revive one. It has
quotas the maintainer has not, below.

### The order of checks on an upload

Every write goes through this order, and a refusal at any step is logged.
Steps 3 to 6 happen before the body is read.

1. **The path.** An id that is not 32 hexadecimal digits is 404.
2. **The rate of failures.** If this client address has already failed to
   prove an identity ten times this minute, 429, before anything is checked.
   The address is `CF-Connecting-IP` when it is an IP address, otherwise the
   connection's.
3. **The upload headers.** `X-Fleet-Content-SHA256` and `X-Fleet-Content-ID`
   are 64 hexadecimal digits and `X-Fleet-Manifest-Time` is a valid time, each
   sent once. Otherwise 400.
4. **The identity.** A repeated `Authorization` or `X-Fleet-Signature` is 400.
   Both together, or neither, is 401. Then the token, or the signed request,
   as above. Each 401 counts against the address of step 2. Then the rate of
   the identity, which is 60 a minute, counted by the key's fingerprint or by
   the repository id: 429.
5. **The id.** If it is retired, 403. If it has no version and the identity is
   CI, 403: only the maintainer makes an id.
6. **Room.** If the filesystem would have less than `minFreeBytes` free after
   the body, 507. For CI, if the id holds `ciMaxVersions` versions already, or
   its versions and this body would pass `ciMaxBytes`, 507. A `Content-Length`
   over `maxBodyBytes` is 413. The maintainer's first upload makes the id's
   directory here.
7. **The body.** It is streamed to a temporary file in the id's directory,
   hashed, and cut off at `maxBodyBytes`: 413. The hash must be
   `X-Fleet-Content-SHA256`, and the first bytes must be `age-encryption.org/v1`
   and a newline. Otherwise 422, and the temporary file is removed.
8. **Under the id's lock:** if the id was retired meanwhile, 403. Then the next
   two checks, then the write.
9. **Dedupe.** If the newest version's content id is the one declared, 204 and
   nothing is written.
10. **The order of manifests.** If the manifest time declared is before the
    newest version's, 409.
11. **The write.** The next sequence number, the `.meta`, the version, 201.

**Dedupe** compares with the newest version only. A bundle that goes back to
an older content, after another, is a new version. A CI run costs nothing when
nothing changed, because it asks `/v1/check` first and uploads only what
differs, and the store answers 204 to the rest.

**The order of manifests** is what stops a slow CI run from putting an older
bundle over a newer one. A run that fetched just before the maintainer
published carries the older manifest's time and is refused with 409. Two
bundles with the same manifest time are not in conflict: CI's upload of a
user's push has the maintainer's manifest time and a new content id, and is
accepted.

### The batch check

`POST /v1/check` takes a JSON body, `{"items":[{"id":"<id>","content_id":"<64
hex>"}]}`, of at most 1000 items and 256 KiB. More than 1000 items, unknown
fields, more than one JSON value, or a malformed item are 400, and a body over
256 KiB is 413. It is signed like an upload, with
`X-Fleet-Content-SHA256` the hash of that body, which the store checks before
it uses the body, or comes with a token. The answer is 200 and

```
{"changed":["<id>",...],"unknown":["<id>",...]}
```

`unknown` is the ids that have no version to compare: not there, empty, or
retired. `changed` is the ids whose newest version has another content id. A
repeated id is answered once. The maintainer's client sends more than 1000 in
several requests. `fleetmgr deliver` uploads for `changed` and `unknown`, and
a CI run skips `unknown`, since only the maintainer makes the first upload.

### Retire and revive

`POST /v1/retire/<id>` and `POST /v1/revive/<id>`, from the maintainer only,
signed, with no body, and with no `X-Fleet-Content-SHA256`,
`X-Fleet-Content-ID` or `X-Fleet-Manifest-Time` header, or with each as `-`.
CI is 403.

- **Retire** makes the file `retired` in the id's directory, and makes the
  directory if there is none, so an id that was never used can be retired and
  stays so. Then reads answer 404, uploads are 403, and `/v1/check` calls the
  id unknown. The versions stay on disk, in the store's history.
- **Revive** removes the file. If there is no directory it does nothing.
- Both are idempotent, both take the id's lock, and both answer 204.

A host whose id is retired has no source: the store is its only one. That is
the point, for a host that is retired, and why a revive exists for one that was
retired by mistake.

### Limits

| Limit | Default | Module option | Effect |
|---|---|---|---|
| Largest upload | 32 MiB | `limits.maxBodyBytes` | 413 |
| Free room to leave | 2 GiB | `limits.minFreeBytes` | 507 |
| Versions CI may add to | 50 | `limits.ciMaxVersions` | 507, until a prune |
| Bytes CI may add to | 1 GiB | `limits.ciMaxBytes` | 507, until a prune |
| Requests an identity may make | 60 a minute | `limits.perMinute` | 429 |
| Failed identities from an address | 10 a minute | `limits.unverifiedPerMinute` | 429, before any check |
| Versions kept by the prune | 20 | `pruneKeep` | The older ones are removed |

A minute is the wall clock's, and the counts start again at its end. The sets
of nonces, token ids and counters hold at most 100,000 entries each. When one is
full the store refuses rather than forget early. These are fixed in the code:
a signed request's 300 seconds, a check's 1000 items and 256 KiB, four signature
or token checks at a time, a token's 8 KiB and one hour, the signature header's
8 KiB, and a fetch of GitHub's keys once a minute.

### What is logged

The store writes to its standard error, which is the journal of
`fleetmgr-store.service`, in `slog`'s text form, one line to a request. A write
has:

```
time=2026-12-03T09:00:41.000Z level=INFO msg=write route=upload method=PUT id=0123456789abcdef0123456789abcdef status=201 result=stored principal=maintainer key=SHA256:... bytes=48213 content_id=9f86d0... seq=3
```

| Field | Is |
|---|---|
| `route` | `upload`, `check`, `retire` or `revive` |
| `method`, `id`, `status` | The method, the id (`-` when it is not valid), and the status sent |
| `result` | The reason, cut to 200 characters: `stored`, `unchanged`, `retired`, `revived`, or why it was refused |
| `principal`, `key` | For a signed request, the principal and the key's fingerprint |
| `repository_id`, `ref`, `job_workflow_ref`, `run_id`, `run_attempt`, `jti` | For a token |
| `bytes`, `content_id`, `seq` | The body's size, the content id declared, and the sequence number given |

A refusal is at level `WARN`. One made before an identity is known has no
identity fields. A read has `msg=read id=<id> result=<status>`. A method or path that
is not served has `msg=refused method=<method> status=<404 or 405>`, with no
path. The service's start has `msg=serving`, with the hostname, the data
directory and whether tokens are taken.

**Never logged:** the `Authorization` header, any token, `X-Fleet-Signature`,
any byte of a body, or the client's address.

### The store's unit

| Part | What it is |
|---|---|
| `fleetmgr-store.socket` | Listens on `/run/fleetmgr-store/store.sock`. Owned by root, group `cloudflared` (`socketGroup`), mode 0660, so only that group can connect. No port is open on the machine |
| `fleetmgr-store.service` | The service, started by the socket and at boot. User `fleetmgr-store`, `UMask=0027`, `Restart=on-failure`, `MemoryMax=512M`, `TasksMax=128` |
| `fleetmgr-store-prune.service` and its timer | The same program with `-prune`, as the same user and sandbox with no network. It keeps each id's newest `pruneKeep` versions, removes the `.meta` files of versions that are gone and `.tmp-*` files older than an hour, under each id's lock. The timer is `hourly` by default, with up to 5 minutes' delay |
| `fleetmgr-store-backup.service` and its timer | Optional. As root: the `backup.snapshotCommand`, and `rsync -rlt --ignore-existing --no-devices --no-specials` of the store into `backup.copyTo`, a directory of root's alone. Copied files are never overwritten and none is deleted |

The service's sandbox is `ProtectSystem=strict` with only `dataDir` writable,
`ProtectHome`, `PrivateTmp`, `PrivateDevices`, `NoNewPrivileges`, no
capabilities, `SystemCallFilter=@system-service`, `SystemCallArchitectures=native`,
`MemoryDenyWriteExecute`, `LockPersonality`, `ProtectProc=invisible` and
`RestrictAddressFamilies=AF_UNIX AF_INET AF_INET6`. It needs the network to
fetch GitHub's keys, and that is the one request the code makes. The sandbox
does not filter where it may connect. The only program it runs is `ssh-keygen`.

The configuration is a JSON file the module writes, `fleetmgr-store.json` in the
Nix store, and the program refuses a key it does not know, so a misspelt limit
is never silently the default. Without a socket from systemd it listens on the
`listen` address of the file, which is for tests.


## The host's side

A delivery host runs the delivery step at the start of each sync. The sync is
`config-auto-update.service`, which a timer starts daily at 04:00 with up to 30
minutes of delay (`conf.fleet.autoUpdate.dates` and `randomizedDelaySec`), and
which `fleetmgr host sync` starts at once. The step is `fleetmgr-delivery-step`,
a shell program of `modules/linux/fleet/delivery-step.nix`. It ends with an
exit status that tells the sync what to record.

```
config-auto-update.service, as root
  |
  |-- fleetmgr-delivery-step
  |     1. the clock gate ................................ exit 23, time
  |     2. the freshness record: stale?
  |     3. write the request: the ETag of the last good file
  |     4. start fleetmgr-delivery-fetch ---> STAGE ONE, a sandbox
  |                                             curl, age, a first filter
  |                                             leaves result and bundle
  |     5. take the hand-off, with root's checks on the files
  |     6. fleetmgr-delivery check ........... STAGE TWO: the manifest, floors
  |     7. is it older than what the host took? ......... exit 24 or 25
  |     8. fleetmgr-delivery mirror ........... config.git and secrets.git
  |     9. write last.new ................................ exit 0
  |
  |-- the secrets sync, from secrets.git
  |-- the configuration sync, from config.git: signature, rollback record
  |-- last.new becomes last
  `-- build and switch
```

The same step runs at first boot, in `fleetmgr-bootstrap.service`, and a lock
(`delivery/lock`) keeps the two from running it together.

### The clock gate

The sync is ordered after `time-sync.target` and `systemd-time-wait-sync.service`,
and wants it. NixOS ships that unit but does not include it, so the module adds
it, with a start timeout of five minutes. The step then checks that it is
active. If it is not, the clock has not been synchronized, the step exits 23,
and the host says `time` and accepts nothing. Every window check of the run
uses the one reading of the clock the step takes after this.

### The freshness record, and why it is looked at first

The step reads `delivery/last`. If the clock reads earlier than the record's
`tagger_date`, the clock is wrong: exit 23, `time`. If the clock is at or past
the record's `not_after`, the run is **stale**.

A stale run does not stop. It asks the store, since a newer file clears it. But
whatever it learns, it ends as `stale` (exit 26), except for a clock problem
and except for a new file that passes every check.

This is checked before the store is asked, and a 304 does not clear it, because
a 304 only says nothing newer exists. A store that stopped updating, or an
attacker who holds updates back, would answer 304 for ever. The host would run
what it has, and nobody would hear of it. So the manifest's
`not-after` is a deadline. The maintainer has to renew before it, and a host
that has not had a new manifest by then says so.

Without both mirrors, the step sends no ETag, so a host that lost its mirrors
downloads its file again.

### Stage one

The unit `fleetmgr-delivery-fetch.service` runs
`fleetmgr-delivery fetch --url <url> --id <id> --host <name> --max-bytes <maxBytes>`,
and for an `oci://` address also `--blob-hosts "<hosts>"`. For an `https://`
store the tool asks `<url>/v1/bundles/<id>`. It is `Type=oneshot` and is started
by the step alone, run by run.

| Setting | Value |
|---|---|
| User | `DynamicUser=true`: a user that exists only while it runs |
| State | `StateDirectory=fleetmgr-delivery`, mode 0700, which is `/var/lib/private/fleetmgr-delivery`. The only place it writes |
| Credentials | `bundle-identity`, from `<statePath>/bundle.key`, and `request`, from `delivery/request` |
| Files | `PrivateTmp`, `UMask=0077`, `ProtectSystem=strict`, `ProtectHome`, `PrivateDevices`, `PrivateIPC`, `RemoveIPC` |
| Limits | `MemoryMax=512M`, `TasksMax=64`, `TimeoutStartSec=15min`, `LimitFSIZE=<maxBytes + 1 MiB>`, `LimitCORE=0` |
| Privileges | `NoNewPrivileges`, `CapabilityBoundingSet=` empty, `SystemCallFilter=@system-service ~@privileged`, `MemoryDenyWriteExecute`, `LockPersonality`, `RestrictNamespaces`, `RestrictRealtime`, `RestrictSUIDSGID`, `ProtectKernelTunables`, `ProtectKernelModules`, `ProtectKernelLogs`, `ProtectControlGroups`, `ProtectClock`, `ProtectHostname`, `ProtectProc=invisible`, `ProcSubset=pid` |
| Network | `RestrictAddressFamilies=AF_UNIX AF_INET AF_INET6` |

What it does, in order:

1. It removes anything in its state directory, so that only what this run
   makes is handed over.
2. It reads the ETag from the `request` credential, a line `etag="<64 hex>"`,
   and uses it only if it has exactly that form. It is the ETag of the last file
   that **passed every check**, not of the last one downloaded, so a file that
   failed for a reason that passes is tried again.
3. It runs

   ```
   curl --disable --proto =https --tlsv1.2 --silent --show-error --globoff \
        --connect-timeout 30 --max-time 240 --max-filesize <maxBytes> \
        -H "Accept: application/octet-stream" [-H "If-None-Match: <etag>"] \
        -D <headers> -o <file> -w '%{http_code}' <url>
   ```

   `--disable` ignores any curl configuration. A curl failure is tried again,
   three runs in all, with 10 and then 20 seconds between them, and then the
   result is `unreachable`. A file over the size limit, which curl or the
   unit's `LimitFSIZE` ends, is refused at once.
4. It reads the status: 200 goes on; 304 is `unchanged`, but only if an ETag was
   sent; 404 is `missing`; anything else is `unreachable`.
5. It checks the file's size, and that it starts with `age-encryption.org/v1`
   and a newline. The SHA-256 of the file, in quotes, is the new ETag, and the
   `X-Fleet-Seq` header, if it is digits, is the version.
6. It decrypts the file with `age --decrypt -i <bundle key>`.
7. It makes **a first filter**, so that root never takes a bundle git has not
   read once, here. git reads only what the command gives it
   (`GIT_CONFIG_NOSYSTEM=1`, `GIT_CONFIG_GLOBAL=/dev/null`). The bundle's header
   must be `# v2 git bundle` or `# v3 git bundle`, with at most the capability
   `@object-format=sha1`, and list exactly `refs/config/host`,
   `refs/secrets/host`, `refs/tags/delivery/<host>` and a `refs/users/<name>` for
   each user, each once, as 40 hexadecimal digits and a lowercase ref name,
   and no prerequisite. Then, in a scratch bare repository,
   `git bundle verify`, a `git bundle list-heads` that gives the same refs, and
   `git fetch` of the bundle with `fetch.fsckObjects` and
   `transfer.fsckObjects`, so that every object passes git's checks.
8. It copies the bundle to `bundle`, and writes `result`.

The `result` file says one of:

| `result=` | With | Means |
|---|---|---|
| `new` | `etag="<64 hex>"`, `seq=<n>` | A new file, decrypted and filtered. `bundle` is there |
| `unchanged` | | The store answered 304 |
| `missing` | | The store answered 404: no file for the id, or it is retired |
| `unreachable` | | The store could not be reached, or answered something else |
| `refused` | `reason=<word>` | The file failed a filter. The words are `too-large`, `not-age`, `decrypt`, `padding`, `refs`, `bundle` and `fsck`, and, for an `oci://` address, `manifest`, `token`, `redirect` and `blob` |

### Stage one for an oci:// address

With `conf.fleet.delivery.url = "oci://<registry>/<repository>"`, the same
program, `fleetmgr-delivery fetch`, does not call `curl` once for a file. It
reads the registry's API with `curl` and `jq`, with the same limits and
retries as above (`--proto =https --tlsv1.2`, 30 seconds to connect, 240 for
each transfer, three tries), and the same results. The steps:

1. **The manifest.** `GET /v2/<repository>/manifests/<id>` with
   `Accept: application/vnd.oci.image.manifest.v1+json`, at most 64 KiB, and
   no redirect followed. A `401` with a `Bearer` challenge gets an anonymous
   token from the challenge's `realm`, which must be `https://` on the
   registry's own host and port (443 when none is named). The host asks for
   `repository:<repository>:pull` and nothing more, with the challenge's
   `service`, which must be 1 to 255 of `A-Za-z0-9._:-`. A challenge with no
   scope is fine. A challenge that names a wider scope, a realm elsewhere, a
   challenge or a token it cannot read (a token is at most 16384 characters of
   `A-Za-z0-9._~+/=-`), or a token answer over 64 KiB is `refused` with
   `reason=token`. Then the request is made again with the token. A 404 is
   `missing`, and anything else but a 200 is `unreachable`. A manifest that is
   empty or over 64 KiB is `refused` with `reason=manifest`.

   Some answers are `unreachable`, not refused, and record no notice. Only the
   journal of `fleetmgr-delivery-fetch` says so. A `401` whose challenge is not
   `Bearer`, which is a registry that wants a password, says `the registry asks
   for a credential, not an anonymous token: <scheme>`. A token service that
   answers anything but 200 says `the registry's token service answered
   <code>`. A `401` or `403` after the token, or with none asked for, says `the
   registry lets no one read <repository> without a credential; is it public?`.
   `fleetmgr host check` shows them too, since it reads the registry
   anonymously, as a host does.
2. **The manifest's shape.** It must parse as an OCI image manifest with the
   artifact type `application/vnd.fleetmgr.delivery.v1`, and exactly one
   layer, of the type `application/vnd.fleetmgr.delivery.v1.age`, with a
   digest of `sha256:` and 64 hexadecimal digits, and a size from 1 to
   `maxBytes`. A size over `maxBytes` is `refused` with `reason=too-large`, and
   anything else with `reason=manifest`.
3. **Unchanged.** The layer's digest is the ETag, the same value as the
   SHA-256 of the age file. The manifest's own digest is another value. If the
   layer's equals the ETag the request carries, the result is `unchanged` and
   the file is not fetched.
4. **The file.** `GET /v2/<repository>/blobs/<digest>` with the token and no
   redirect followed by `curl`. A 200 is the file. A 307, 302 or 303 is
   followed once, by hand: its `Location` must be `https://` on a host in
   `conf.fleet.delivery.blobHosts`, and is fetched without an
   `Authorization` header. A second redirect, a `http://` address and a host
   not on the list are `refused` with `reason=redirect`. A file larger than
   the manifest says is `refused` with `reason=blob`.
5. **Size and digest.** The file's size must equal the layer's, and its
   SHA-256 the digest, or it is `refused` with `reason=blob`. Then everything
   goes on as for any file: the age header, the decryption, the padding, and
   the first filter.

The version number, `seq`, is the manifest's annotation `dev.fleetmgr.seq`
where the store gave `X-Fleet-Seq`, and is empty unless it is 1 to 18 digits.

**The artifact.** A delivery is an image manifest with the empty config
(`application/vnd.oci.empty.v1+json`, which is `{}`) and the one layer. It
carries three annotations and no other: `dev.fleetmgr.content-id`,
`dev.fleetmgr.manifest-time`, which is the tag's tagger time, and
`dev.fleetmgr.seq`, which is the previous version's plus one. It has no
`org.opencontainers.image.source` and no label that could link the package to
the private inventory.

**The address.** The registry is a lower-case host name with an optional port,
and the repository has path components as OCI defines them. The address is
accepted wherever an `https://` store is: the manifest's `store:` line, the
`delivery.nix` assertion, `--delivery` and the installer's `--delivery`. The
address is at most 255 characters after `oci://`. A host cannot move straight
from one address to another, whatever the kinds. It fetches only from the
address it has, and refuses a manifest that names another store (`its manifest
names another store`). Move it back to the forge first, as in
[The move back to the forge](#the-move-back-to-the-forge), then give it the new
address with `fleetmgr host enroll <host> --delivery <oci address>`.

### The upload to a registry

`fleetmgr deliver` uploads with the client in
`tools/fleetmgr/internal/delivery/oci.go`, which uses Go's `net/http` and no
other library. In CI it runs as `deliver --ci` in the inventory's workflow.

- **Credentials** come from the environment alone, never from Docker's files
  or a credential helper. In CI, for `ghcr.io`, they are `GITHUB_ACTOR` and
  `GITHUB_TOKEN`, which the workflow passes. Otherwise they are
  `FLEETMGR_REGISTRY_USERNAME` and `FLEETMGR_REGISTRY_PASSWORD`, and a run
  that has only one of the two stops with `only one of
  FLEETMGR_REGISTRY_USERNAME and FLEETMGR_REGISTRY_PASSWORD is set: set both,
  or neither`. These two go to every registry outside CI's `ghcr.io` case, so a
  run with hosts at two registries sends them to both, `ghcr.io` included. The
  run says `<registry>: pushing with the credentials in <the variables>`, and
  never shows them. The client answers the registry's challenge: `Bearer`, with
  a token from the realm (and the credentials, when there are some), or
  `Basic`.
- **For each host** it reads the current manifest by tag. The same content id
  means nothing to do. A tag that holds something that is not a fleetmgr
  delivery fails the host with `the tag <id> at <address> holds something that
  is not a fleetmgr delivery: …`. A manifest time older than the current one
  skips the host as behind, with `its registry holds version <n>, under a
  manifest signed at <time>, newer than this one's <time>; hosts would refuse
  this one`, and `--ci` exits 2, as with a store. Otherwise it
  uploads the empty config and the layer, each after a `HEAD` for the blob,
  else with a `POST` to `/v2/<repository>/blobs/uploads/` and a `PUT` to the
  `Location` it gave, with `?digest=`, which must be `https://` on the
  registry's own host and port. Last it `PUT`s the manifest by the tag, which
  is the host's id.
- **The client follows no redirect.** A redirect (`307`, `302` or `303`) in
  answer to a blob's `HEAD` means the registry has the blob.
- **Without credentials,** the maintainer's `deliver` signs the manifests,
  pushes the tags to the inventory's origin, and starts the workflow, and says
  so. It never needs a registry token. With `FLEETMGR_REGISTRY_*` set it
  uploads itself. That is for a registry of your own, and for the tests.
  Starting the workflow runs `gh workflow run deliver.yml --repo
  <owner>/<name> --ref main`, with your `gh` login, on the inventory's origin,
  which must be on `github.com`. The workflow checks out `main` on origin, so
  it works from what is pushed there. A host whose push is left to the
  workflow ends with a line that says so and names the repository, counts as
  done for the exit status (0), and the run says to follow it with `gh run
  list --workflow deliver.yml --repo <owner>/<name>`. Without `gh`, or when it
  fails, each such host is skipped with `its bundle is the inventory's
  workflow's to push, and it was not started: <why>; run gh workflow run
  deliver.yml --repo <owner>/<name> --ref main`, and the run exits 2. In CI,
  with no credentials for a registry, the host fails with `no credentials to
  push to <registry>: the inventory's workflow passes GITHUB_TOKEN, with
  packages: write, for ghcr.io; for another registry, set
  FLEETMGR_REGISTRY_USERNAME and FLEETMGR_REGISTRY_PASSWORD`, with the cause
  in brackets after it, and the job exits 1.
- **A job's token cannot delete.** The workflow has the Write role on the
  package, so it can create and retag a version, never remove one. A retag
  to an older version is caught by the host's records
  (`delivery-behind`, then `rollback`).
- **`host check`** reads the current manifest anonymously and shows its
  digest, size, version and manifest time, with the warning over 8 MiB, as it
  does with the store's `HEAD`.

### The hand-off

Stage one has exited when the step goes on, and its control group is gone, so
nothing writes in its directory any more. Root still takes only what it
expects:

- `/var/lib/private` is `0 700`, and the unit's directory is owned by a user
  that is not root;
- `result` is a regular file of that user's, with one link, of at most 4096
  bytes; and for a new file `bundle` is the same, of at most `maxBytes`;
- root reads from `result` only the first line that starts `result=`, `etag=`,
  `seq=` or `reason=`, and the new ETag must have its form;
- root never runs git in that directory. It copies the bundle to `delivery/work`
  and removes the original.

Anything else is `delivery-refused`, with a reason such as `the download left no
result`.

### Stage two

Root runs `fleetmgr-delivery check` on its own copy:

```
fleetmgr-delivery check --bundle work/bundle --repo work/repo --host <name> \
    --id <id> --store <url> --window-days <windowDays> \
    --signers <the signers file of the running system> --reason delivery/reason \
    --now <seconds>
```

It makes a new bare repository, `work/repo`, and checks in this order. Every
failure is exit 30 and a reason in words, unless said:

1. The bundle's refs, again as in stage one, then `git bundle verify`,
   `list-heads`, and `git fetch` of the bundle into `work/repo` with
   `fetch.fsckObjects`, `transfer.fsckObjects` and `gpg.format=ssh`. The refs
   in the repository must be exactly the bundle's.
2. The manifest ref is a tag object, and the others are commits.
3. `git verify-tag` of the manifest, with `gpg.ssh.allowedSignersFile` set to
   the signers file of the system the host runs, a path in the Nix store, so
   nothing delivered can change who may sign.
4. The manifest, read strictly from `git cat-file tag`: no NUL or carriage
   return, a newline last, the tag's own header lines as expected (`type
   commit`, `tag delivery/<host>`, a `tagger` with a date), then the lines of
   [The manifest](#the-manifest) in order, then a signature block of base64
   lines. `format` must be 1. `host`, `id` and `store` must be the host's own.
5. The times: the tagger date is not after `--now` (31); `not-after` is after
   it (32); `not-after` is at most twice `--window-days` after the tagger date.
6. What: `config` is `refs/config/host` and the tag's target; `secrets` is
   `refs/secrets/host`; the users in the bundle are exactly the users the
   manifest lists; and each user's tip is its floor or has the floor as an
   ancestor.

On success it prints what the manifest said, which the step keeps:

```
format=1
config=<40 hex>
secrets=<40 hex>
not_after=2026-12-17T09:00:00Z
tagger_date=2026-12-03T09:00:00Z
user=alice <40 hex>
```

The step maps the exit status. 31 is exit 23, `time`. 32 is exit 26, `stale`,
when the host has no record (its first file is already past its window), and
otherwise a refusal, since an old file was served again. Any other is a refusal
with the reason from `delivery/reason`.

### A store that is behind

After the check and before anything is recorded, the step compares what the
file holds with what the host took last. A store may serve an older file than
the one the host has, though it is signed and inside its window, for instance
because it was restored from a copy. The step fetches the mirrors' branches
into `work/repo`, so that it has the commits the records name even though an
older file does not. For the configuration, with its record
`/var/lib/fleet-sync/accepted`; for the host's secrets, with
`<statePath>/accepted/host`; and for each listed user, with
`<statePath>/accepted/user-<name>`: if the record names a commit that is there,
and the delivered tip is a proper ancestor of it, the file is older.

- A file older in any of them is `delivery-behind` (exit 24), saying which. The
  step counts the runs in a row in `delivery/behind`.
- Past the third run in a row it is `rollback` (exit 25), the same notice as for
  a configuration that goes back.
- A run that is not behind, and a run that finds nothing changed, removes the
  count.

A file that is neither older nor newer than the record, a diverging history,
passes the step. The syncs refuse it through their own records.

### The mirrors, and when anything is recorded

Only after all of this has passed does the step touch the mirrors.
`fleetmgr-delivery mirror --repo work/repo --dir delivery --host <name> --ref
<conf.fleet.repo.ref> --user <u> ...` makes each bare repository if there is
none, sets `uploadpack.allowFilter`, and fetches into it, with every object
checked and SSH signatures, these refs:

```
+refs/config/host   ->  config.git:  refs/heads/<conf.fleet.repo.ref>
+refs/secrets/host  ->  secrets.git: refs/heads/host/<name>
+refs/users/<u>     ->  secrets.git: refs/heads/user/<u>
```

It sets each mirror's `HEAD` to its first branch and deletes every other ref.

The step then writes `last.new`, by writing a temporary file and moving it,
removes `work`, says `took the delivery signed <time>, version <n>:
configuration <commit>, secrets <commit>`, and exits 0.

What is recorded, and when:

| Record | Written | By |
|---|---|---|
| The mirrors | After stage two and the check for an older file | The step |
| `delivery/last.new` | At the same point | The step |
| `<statePath>/accepted/host`, and `accepted/user-<u>` | After the secrets sync has checked signatures and rollback | The secrets sync |
| `/var/lib/fleet-sync/accepted`, and `accepted.url` | After the configuration sync has checked the signature of the tip and the rollback record | The sync |
| `delivery/last` | Right after `accepted`, from `last.new` | The sync |

So the mirrors are filled before the syncs check the commits' signatures. A
commit that a sync then refuses stays in a mirror, and nothing uses it: the sync
stops, and no record moves. The file is then fetched again at the next run,
since the ETag sent is still that of the last file that passed.

### How the existing syncs read the mirrors

Besides the step, a delivery host's sync is today's code with three
differences:

- **Where it fetches from.** `git remote set-url origin
  file:///var/lib/fleet-sync/delivery/config.git`, on every run, and the secrets
  sync gets `--repo file:///var/lib/fleet-sync/delivery/secrets.git` and
  `--ref host/<name>`, whatever `conf.secrets.repo.ref` says. No SSH key is
  set up for either.
- **Every git command checks.** After the step, the run exports
  `GIT_CONFIG_COUNT=2` with `fetch.fsckObjects=true` and `gpg.format=ssh`, until
  the configuration's `accepted` record is written.
- **The freshness record.** `last.new` becomes `last` when `accepted` is written.

The rest is as it always was: the signature of every tip against the signers
file the host runs, the configuration's rollback record, the host's secrets
and each user's, the users' own signatures, the snapshot, the build and the
switch. The `accepted.url` record keeps `conf.fleet.repo.url`, which is why
turning delivery on is not a move of repository.

### The status kinds

The step's exit status, and what the sync records. A notice is the file
`/var/lib/fleet-sync/status` that every account sees, and that `fleetmgr host
check` reads. Each notice on a delivery host also has `delivery_format=1`, the
newest manifest format the host reads.

| Exit | Notice | Means | What to do |
|---|---|---|---|
| 0 | none | A new delivery passed. The mirrors hold it | |
| 20 | none | The store has nothing newer. The mirrors hold what was taken last | |
| 10 | none | The store could not be reached. The sync ends, as failed, without a notice, and tries again at its next run | If it lasts, `curl -I` the read path, below |
| 21 | `delivery-missing` | The store has no file for the host's id, or the id is retired | `fleetmgr deliver <host>`, or `fleetmgr store revive <host>` if it was retired |
| 22 | `delivery-refused` | The file failed a check, and the notice names it | Read the reason, below. Usually `fleetmgr deliver <host>` makes a new file |
| 23 | `time` | The clock is not synchronized, or is earlier than the last delivery was signed, or the manifest in the file was signed in the host's future | `timedatectl` on the host |
| 24 | `delivery-behind` | The file is older than what the host took, for the first three runs in a row | `fleetmgr deliver <host>`: the store serves an old file |
| 25 | `rollback` | The same, from the fourth run in a row | As for `delivery-behind`, and look at who runs the store |
| 26 | `stale` | What the host has is past `not-after`, and nothing newer passed. Or its first file was already past it | `fleetmgr deliver --renew` |

Any other exit is logged as `the delivery step failed with code <n>` and ends
the sync without a notice.

The reason in a `delivery-refused` notice, one line, from `delivery/reason`:

| Reason | From | Likely cause |
|---|---|---|
| `the download did not finish in its sandbox` | The step | The unit failed or timed out: `journalctl -u fleetmgr-delivery-fetch`. A unit that cannot load its credential `bundle-identity` means `<statePath>/bundle.key` is missing: `fleetmgr host enroll <host>` makes it |
| `the download left its file where root cannot trust it`, `the download left no result`, `the download left a result this machine does not know`, `the download left no file root can take` | The step | The hand-off failed a root check. This is not what a good run does |
| `the file is larger than this machine takes` | Stage one | The file is over `maxBytes` |
| `the file is not encrypted with age` | Stage one | The store served something else |
| `the file does not decrypt with this machine's bundle key, or it is damaged` | Stage one | The file is for another key: the host's record names another bundle key than the host has, the file was made before the host had one, or its id is another host's. `fleetmgr host enroll <host>` updates the record; then `fleetmgr deliver <host>` |
| `the file does not hold exactly the branches of a delivery`, `the bundle in the file is damaged or not complete`, `git's checks of the objects in the file failed` | Stage one | The bundle was not made by `fleetmgr deliver`, or was damaged |
| `its bundle does not hold exactly the refs of a delivery`, `its bundle is damaged or not complete`, `git's checks of the objects in its bundle failed` | Stage two | The same, found again as root |
| `its manifest is not an annotated tag`, `its branches are not commits` | Stage two | The bundle's refs are of the wrong kind |
| `its manifest is not signed by a trusted key` | Stage two | The signer is not in the host's signers file. A new signing key must first be added in a commit that an old key signed, and taken by the host, as for commits |
| `its manifest is not in the form of format 1`, `its manifest is not of format 1, the only one this machine reads` | Stage two | A manifest of another form or format |
| `its manifest is the tag of another host`, `... for another host`, `... for another id`, `its manifest names another store` | Stage two | The file is another host's, or the host's `conf.fleet.delivery` is not what was signed. Deliver again |
| `its manifest's window ended at <time>` | Stage two | An old file was served again |
| `its manifest's window is longer than twice the fleet's` | Stage two | `windowDays` was lowered, or the manifest's date is wrong. `fleetmgr deliver` signs a new one |
| `its manifest names another configuration commit than its bundle holds`, `... another secrets commit ...`, `its users are not the ones its manifest lists` | Stage two | The bundle and its manifest disagree |
| `the branch of <user> is older than the commit its manifest sets as its floor, or was rewritten` | Stage two | A user's branch went back, or the floor is not in its history |
| `the registry's manifest for this machine is not that of a delivery` | Stage one | The tag holds something `deliver` did not push |
| `the registry asks for a token elsewhere than from itself, or for more than reading` | Stage one | The registry's token service is on another host or port, or asks for more than reading |
| `the registry sent the file on to an address this machine does not take it from` | Stage one | The blob host is not in `blobHosts` |
| `the file the registry sent is not the one its manifest names` | Stage one | The registry served another file, or a damaged one |
| `the file does not hold a bundle padded as a delivery's is` | Stage one | The file was not made by this release's `deliver` |


## Install and first boot

A delivery host is installed from its file at the store, and takes its first
delivery at its first boot as a sync does. Neither has a rollback record to
compare with yet, so what they rely on is pinned in the install line and in
the manifest.

### How a host gets its store

`fleetmgr host new`, `host enroll` and `host adopt` (of a NixOS machine) take
`--delivery <store url>`, and `--delivery-id <id>` if you want to choose the id.
The address is `https://`, a lowercase hostname, perhaps a port and a path.
Without `--delivery-id` the id is 16 random bytes in hexadecimal, made once.
Without `--delivery` the delivery steps are not even listed, and the commands
do what they always did.

| Command | What it writes |
|---|---|
| `host new`, `host adopt` | `conf.fleet.delivery = { url = …; id = …; };` in the `conf.nix` it writes for the host |
| `host enroll` | The host is in the inventory already, so a file of its own, `delivery.nix`, beside its definition (every `.nix` file there is a module of the host). It is shown first, committed once it evaluates, pushed to `main`, and published to the host's branch. A host that has the store already keeps it; another `--delivery` is an error |

Each then enrolls the host's secrets and registers its deploy keys as it always
does, and then runs `fleetmgr deliver <host>`, so that the host's file is at
the store before the host looks there. A run that is begun again takes the
store and the id from the folder it wrote, and refuses a `--delivery` that
differs.

### The install line

`fleetmgr install prep <host>` prints the line to run on the installer. For a
host with a store it has three more words after the host's name:

```
curl -sSfL <raw url>/<fleet-manager commit>/bootstrap -o /tmp/bootstrap \
  && echo '<sha256>  /tmp/bootstrap' | sha256sum -c \
  && REV=<fleet-manager commit> FLAKE='<flake>?rev=<inventory commit>' \
     sh /tmp/bootstrap desk1 \
       --delivery https://store.example.org \
       --delivery-id 0123456789abcdef0123456789abcdef \
       --signers-sha256 <64 hex>
```

`--signers-sha256` is the SHA-256 of `fleet/allowed_signers` as the
maintainer's trusted copy has it. It is not one key's fingerprint, which
verifies nothing by itself and cannot hold two keys during a rotation. The
`bootstrap` script hands the words after the host's name on to `fleetmgr
install`, which passes these three to `os-install`. A fleet-manager that
understands them says so with the line `# delivery-installs: 1` in its
`bootstrap`, and prep refuses one without it, since its installer would
install the host from the forge, unchecked against its store.

Before it prints the line, prep checks, and stops with what to run if any of
this is wrong:

1. The host's `conf.fleet.delivery` is read with `nix eval`. A host with no
   `url` gets the line it always had. If the read fails, prep says so and
   prints that line.
2. `fleet/allowed_signers` in the commit the line pins is your trusted copy,
   byte for byte. If the keys changed on purpose, take the change with `fleetmgr
   trust signers` first.
3. The manifest `delivery/<host>` on origin is signed by a key you trust, is the
   host's, has the host's id and store, names the commit the line pins as its
   `config`, has not run out, and is not good for more than twice the window.

For `host new` the host is not enrolled yet, so there is no manifest to check:
`host new` signs it at its end, and the installer waits for it.

### What the installer checks, and seeds

`os-install` takes `--delivery`, `--delivery-id` and `--signers-sha256`. It
refuses them unless the id is 32 hexadecimal digits, the SHA-256 is 64, `--flake`
pins a commit with `?rev=<40 hex>`, and `--no-enroll` is not given, since the
file is made once the host is enrolled.

```
installer                      maintainer                                store
   |  make the identity, in memory; show the enrollment file's SHA-256
   |---- enrollment file ------>|                                          |
   |-- its SHA-256, by eye ---->|                                          |
   |                            | host new --from <file>                   |
   |                            |   --enroll-sha256 <hash>, or             |
   |                            | secrets host-enroll, push host/<name>,   |
   |                            | deliver <host> ------------------------->|
   |<----------- GET /v1/bundles/<id>, tried until there is a file --------|
   |  stage one, then the checks below, before any disk is erased          |
   |  nixos-install from the file's own configuration                      |
   |  seed the records into /mnt                                           |
   |  reboot: the first boot takes the delivery as a sync does             |
```

It makes the host's identity first, as for a private flake, and then takes the
file in a loop. Each try is stage one, `fleetmgr-delivery fetch` with no ETag,
in a transient unit, `os-install-delivery`, with a smaller sandbox of the same
kind: a dynamic user, its own state directory and `/tmp`,
`ProtectSystem=strict`, `NoNewPrivileges`, `MemoryMax=512M` and a limit on file
size. It is given the new bundle key alone, as its credential
`bundle-identity`. A try that cannot go on says why and waits. On a terminal it
waits for Enter. Otherwise it tries every 30 seconds, 60 times, and then stops
with nothing changed. The checks, in order:

1. Every object of the file passes git's checks, in a scratch repository.
2. `refs/config/host` is the pinned commit. If the file holds an older one,
   the installer waits, and says to run `fleetmgr deliver`. If it holds a
   newer one, it stops and says to run `fleetmgr install prep` again. The pin is
   the installer's rollback protection.
3. `fleet/allowed_signers` in that commit has the SHA-256 the line names. If
   not, it stops. A key in it must have signed the commit.
4. The host's own `conf.fleet.delivery`, read by `nix eval` from a checkout of
   that commit, has the line's store and id. Its `windowDays` is the window.
5. `fleetmgr-delivery check`, as on the host, with that signers file: the
   manifest is signed, the host's, inside its window, and names exactly the
   commits the file holds. A clock behind the manifest stops the install and
   says to set the clock. An ended window waits, and says to run `fleetmgr
   deliver <host> --renew`.

Then it installs from `git+file://` of the file's own configuration, at the
pinned commit. After the install it seeds `/mnt`:

- the mirrors, in `/var/lib/fleet-sync/delivery`, with `fleetmgr-delivery mirror`;
- the secrets, with `fleetmgr-secrets-sync sync` from the secrets mirror, which
  writes the secrets' records, `accepted/host` and `accepted/user-<name>`;
- `/var/lib/fleet-sync/accepted`, the pinned commit, and `accepted.url`, which
  is `conf.fleet.repo.url` as on the forge path;
- `delivery/last`, with the file's ETag, version and times, mode 0600.

If the secrets sync does not succeed, for instance because the host is not
enrolled yet, it writes none of these, and removes what it made. The first
boot then does the same steps, with the manifest as the whole check.

### First boot

`fleetmgr-bootstrap.service` runs until `/etc/nixos/.git` exists, after the
network, `time-sync.target` and `systemd-time-wait-sync.service`, and retries
every 60 seconds when it fails. On a delivery host it does not touch the
forge:

1. `fleetmgr-secrets-sync init`: the identity.
2. `fleetmgr-delivery-step`, which must end 0 or 20. Anything else is a retry.
   With the records the installer seeded, the answer is 20: nothing newer.
3. The secrets sync, from the secrets mirror, `--ref host/<name>`.
4. `git clone --single-branch --branch <conf.fleet.repo.ref>` of the
   configuration mirror, into a temporary directory beside `/etc/nixos`.
5. A checkout of the revision the running system was built from, which must be
   the tip of the mirror's branch or one of its ancestors. Anything else is not
   taken, and the unit retries. A system built from uncommitted changes has no
   revision, so the clone stays at the tip, which the manifest names.
6. `/etc/nixos` is replaced by the clone, `accepted` and `accepted.url` are
   written with that revision, and `last.new` becomes `last`.

A first boot from the forge takes the tip it finds when the system has no
revision. This one never takes anything the manifest does not name.

### The move back to the forge

A delivery host fetches only from the store. So the commit that removes its
`conf.fleet.delivery.url` can reach it only in a delivery. When a host has no
`url` in its definition but the inventory has a manifest `delivery/<host>` for
it, `fleetmgr deliver` (with `--all`, or naming the host) and `inventory
publish` make it **one last delivery**. It uses the store and the id of the
manifest, which the host still has until it switches, a window worked out from
the manifest, and the tips of now. The report line ends `its last: it moves
back to the forge`. At `ghcr.io` your run signs the last manifest and starts
the inventory's workflow, which pushes the last delivery under it, as for any
host, and the host's line says so. The host takes it at its next sync, switches to a
configuration without `url`, and from then on fetches from the forge with its
deploy keys. Its records stay as they were, since `accepted.url` was always
`conf.fleet.repo.url`.

The manifest is kept while the last delivery is inside its window, so a host
that is off for a while still finds it, and a change made meanwhile is
delivered too. It is signed anew only when a tip moved, never for time alone,
so not for `--renew` or for half a window. Once a run finds it past its end
with nothing new, `deliver` asks, deletes `delivery/<host>` on origin with a
lease on the tag as it read it, and says `moved back to the forge, and its
manifest delivery/<host> is removed`. Later runs skip the host as one without a
store. A host that was off for longer than the window does not take its last
delivery: it runs what it has and shows as `stale`. CI never does any of this,
since it signs nothing. A host that has a manifest but no `host/<name>` in
the inventory is skipped, with the command to delete the tag if it was
retired.

### Retiring a host, and reviving it

`fleetmgr secrets host-retire <host>`, with the inventory known (`--inventory`,
or the tools' own clone of it), does for a host that took deliveries, in this
order:

1. Deletes `delivery/<host>` on origin, after asking, so that nothing more is
   delivered to it. CI uploads only under a manifest.
2. Deletes the host's branch of the secrets in your clone, as for any host.
3. Retires its id at the store, with a request signed with your key. The store
   then answers 404 to the host and refuses uploads for it. The files stay in
   the store's history. Your copy of the manifest is forgotten.
4. Lists what to rotate, with one more: the host's last file stays on its disk,
   its bundle key opens it for good, and it holds the configuration and the
   users' branches as they were. Remove the host's folder from the inventory,
   and publish, so that no `deliver` asks for it again.

A host with no manifest took no deliveries, and none of this is done.

For a host on an `oci://` address, nothing of the fleet can delete the host's
tag: your run holds no registry credential, and the workflow has Write on the
package, not Admin, by design. The step only says so. The host's last encrypted
version stays in the package until you delete it by hand in the package's
settings, and nothing new is delivered to it.
`fleetmgr store revive` works only for an `https://` store, until the next
release removes it.
`fleetmgr store revive <host>` undoes the retire for a host retired by mistake,
since the store is its only source and until then it learns nothing new. The
store and id are the host's `conf.fleet.delivery` in the inventory, or
`--delivery` and `--delivery-id` when its folder is gone. The manifest went with
the retire, so then run `fleetmgr deliver <host>`, which signs a new one.

## Trust and threats

### What each party can do

| Party | Can | Cannot |
|---|---|---|
| Anyone on the Internet | Download the newest file of an id they know, which is ciphertext for one host. Ask for ids at random: each is 128 bits and the same 404 comes for every id the store does not serve | Learn which ids exist, list them, read a file, or write |
| A store writer: the service taken over, or root on the store machine | Serve junk, which hosts refuse. Hold updates back, which hosts notice after `not-after` as `stale`. Serve an older file, which the records refuse, and inside the window the floors and `delivery-behind` cover. Delete or damage versions, which the root-owned copy or snapshot restores. Fill the disk. See the sizes and times of every id, and the address of each request as it arrives, which its log does not keep | Make a host run anything the maintainer did not sign for it, recently. Decrypt a file, since it holds no host's identity. Sign a manifest |
| CI: the job, or someone who can run code in it | Upload a bundle for an id that exists, and ask `/v1/check`. Read the inventory with `GITHUB_TOKEN`, and the whole secrets repository with its deploy key, which holds ciphertext, with key names, recipients and listed users in clear | Create, retire or revive an id. Make a bundle hosts accept that the maintainer's manifest does not name: the manifest, the signed commits and the floors decide. Sign a manifest |
| Whoever steals one OIDC token | Use it once, for what CI may do, before it ends (GitHub's last minutes) and if it has not been used. It is for the audience of this store only | Use it twice, or for another store, or from another workflow, branch or environment |
| Cloudflare | See every request in the clear: tokens, signed requests, the sizes and times of files, and the hosts' addresses. Serve its own bytes on the read path, or drop or delay requests, which costs availability | Forge a manifest or decrypt a file. Replay a signed request: its nonce is kept, its time is good for 300 seconds, and a restart refuses what was signed before it. Use a token twice |
| A user with a branch of their own | Reach the hosts that list them, through CI, with each push, by the floor rule | Change a manifest, another user's branch, a host's branch, or the store. A workflow they add to their branch of the secrets repository gets a token for that repository's id, which the store refuses |
| Root on a delivery host | Everything that root on a host could always do. Read the host's own file, and fetch the whole inventory and secrets repository with the host's deploy keys | Decrypt another host's file, which is encrypted to that host's bundle key |
| Whoever takes over stage one, through a flaw in curl, age or git | Read what the host's bundles hold: its configuration, and its secrets as ciphertext. Keep its bundle key | Decrypt the host's secrets: no secrets file is encrypted to the bundle key. Make root take a file that fails stage two's checks |
| Whoever holds the maintainer's signing key | Everything the maintainer can: sign commits, manifests and requests | This is the root of trust, as it was before delivery |

### What the store is trusted with

The store is trusted with **history and availability**, and with nothing else. It
is not trusted with integrity: a host checks the signed manifest, the signed
commits and its own records, whatever arrives. It is not trusted with
freshness: that is the manifest's `not-after`. It is not trusted with
confidentiality: a file is encrypted to its host, and the maintainer's
recovery recipient is not added. What anyone who can see the store learns is how
many ids there are, their sizes, and when they change.

Everything in the store's protocol guards its history and its availability. It
never decides what a host runs.

### The stated limits

These are what the design does not stop. They are bounded, and each is said
here so that nobody reads more into the checks than they give.

- **Withholding within the window.** A store, or anyone who sits on the read
  path, can keep serving the last good file. A host cannot tell until
  `not-after`, which is 14 days after signing by default, and then says `stale`.
  `windowDays` is that bound. The maintainer's weekly `deliver --renew` keeps
  the files of a healthy store well inside it.
- **The floor.** A host takes a user's branch at its floor or later, so a store
  can serve a user's branch at the floor, and hold their newer commits back,
  until the maintainer's next `deliver` raises it. The window bounds this too.
  What the floor stops is going back below what the maintainer last saw.
- **A host's first delivery.** A host with no records compares with nothing.
  Its manifest is its whole check. For an install, the pinned commit and the
  signers file's hash in the install line are the anchor. A first boot that has
  no seeded record has only the manifest.
- **The residual in root's parse.** Root runs `git fetch` of the bundle
  on bytes that passed stage one's own checks. What remains is `index-pack` on
  bytes the sandbox's fsck accepted.
- **Old files stay readable.** A file a host once took stays on its disk, and
  its bundle key opens it. A host that is retired, or moved to a new age key,
  is not made to forget it.
- **The clock.** A host decides a window by its own clock. Root on the host can
  set it, and root on a host can do anything anyway. The store's own clock
  matters only to the maintainer's requests, which it refuses past 300
  seconds.
- **Timing and sizes** are visible to the store and to Cloudflare.

### What the deploy keys still allow

Every host keeps its deploy keys. `init` makes them, the enrollment file lists
them, and `host new`, `host enroll` and `host adopt` register them, with
delivery or without. A delivery host does not use them to sync. But delivery
changes where the sync reads from, not what the keys can read. So root on a
delivery host can still fetch the whole inventory, with every host's
definition, and every other host's branch of the secrets repository, as it
could on any host. Ending the keys on delivery hosts is not built. It would
make `init` skip them, the registrations stop, and `host check` report any
that are left.

### Why one service unit is enough

A second unit that can write nothing would make it a fact the kernel enforces
that the public read path cannot write the store. In one process it is a
property of the code instead. Three rules keep it, and
`TestReadPathRules` checks them on the source of `read.go`:

1. **It uses the standard library only.** The test refuses any import with a
   dot in its first path element, and `syscall`, `unsafe`, `os/exec` and
   `golang.org/…`.
2. **It shares no mutable state with the write handlers.** Its handler's one
   field is the store's directory, and the file declares no variable but its
   two patterns. It reads files, and shares only the process's logger.
3. **It holds no write code.** The test refuses any call or constant that
   creates, changes or removes a file, and any mention of the write side's
   names.

A flaw in the read path would therefore act as a store writer, whose powers are
in the table above: junk, which hosts refuse; a freeze, which they notice; an
old file, which the records refuse. It cannot make a host run what was not
signed for it. The riskiest code anyone can reach without credentials is the
write path's parsing of tokens and signatures, which runs before the store
knows who is asking. That is the same in either design. It is guarded by the
checks of the order above and by the limits, and the program is built without
cgo, with the standard library, go-oidc and go-jose as its only libraries.

## Failure modes and debugging

### Where to look

| Where | What | How |
|---|---|---|
| The store's journal | One line a request: who, what, the result and the reason for a refusal. Never a token or a signature | `journalctl -u fleetmgr-store`, on the store machine. `-o cat` drops the prefixes. `grep 'status=4'` finds refusals |
| `cloudflared`'s journal | The tunnel's own events. At `info` or above it logs no header | `journalctl -u cloudflared-tunnel-<id>` |
| The host's sync | The step's lines start `fleetmgr-delivery:`, and say what it decided | `journalctl -u config-auto-update` |
| The host's stage one | curl's and git's messages, and why it refused a file | `journalctl -u fleetmgr-delivery-fetch` |
| The host's notice | `kind`, `since` and the message in words | `cat /var/lib/fleet-sync/status`, or `fleetmgr-sync-status` |
| The host's delivery state | The freshness record, the last reason and the behind count | `sudo cat /var/lib/fleet-sync/delivery/last`, `reason`, `behind` |
| The maintainer's run | Each step, each request, and one line for each host | `fleetmgr deliver`, and with `--dry-run` nothing is signed or sent |

### The commands that show state

**`fleetmgr host check <host> --flake <inventory>`** has a step called
Delivery for a host whose manifest your checkout has, and shows, in this order:

- the manifest and its end: `its manifest, signed <time>, good until <time>`,
  or a failure, `its manifest ran out at <time>: run fleetmgr deliver --renew`;
- the store's newest version for the host's id, found with `HEAD`: `the store's
  newest version is <n>, <bytes> bytes`, a note over 8 MiB, or a failure when
  the store has none, with `fleetmgr deliver <host>` to run;
- what the host last accepted, from `delivery/last` on the host: that it has
  the newest, or which version it took and that its next sync takes the
  newest, or that it has accepted none yet.

It needs your trusted copy of the keys (`fleetmgr trust signers`). The health
step beside it shows the freshness record, `delivery format 1, version 3,
signed <time>, good until <time>`, and fails once that time has passed, and
shows the notice with its hint.

**`fleetmgr deliver`** prints one line for each host, and sets its exit status:

| Line | Means |
|---|---|
| `desk1: delivered 3 48213` | Version 3 was uploaded, 48,213 bytes. A host that moves back to the forge adds `, its last: it moves back to the forge` |
| `desk1: unchanged` | The store has this content already. A leaving host adds `, its last delivery: it moves back to the forge` |
| A line that says the host was left to the inventory's workflow, and names the repository | The registry asked for credentials this run does not have, and the workflow was started to push the bundle. The push is not done yet: `gh run list --workflow deliver.yml` shows whether it was. A host moving back to the forge says so on the same line |
| `desk1: skipped: <reason>` | Not delivered, for a reason `deliver` decided on, or one that went wrong |
| `desk1: moved back to the forge, and its manifest delivery/desk1 is removed` | The last delivery ran its window |
| `desk1: dry run: …` | `--dry-run`: nothing was signed or sent |

| Exit | Means |
|---|---|
| 0 | Every host was delivered, unchanged or left to the inventory's workflow |
| 2 | A host was skipped. Routine in CI when a manifest is behind: the maintainer's next `deliver` signs a new one. Not routine when a host's enrollment record names no bundle key |
| 1 | An error, or a host that failed. Its line still says `skipped:`, with the cause |

The reason after `skipped:` says which of these it is:

| Reason | Means |
|---|---|
| `it does not deliver through a store` | A host that was named has no `conf.fleet.delivery.url` |
| `user/<u> at <commit> does not descend from <floor>, its floor in the manifest: the branch was rewritten` | The host's manifest stays as it is. Look at it with the user. CI adds `hosts would refuse it` |
| `it has no manifest yet`, `its manifest names config <c>, but host/<h> of the inventory is at <c>` (or `secrets`, or `another id or store`, or `other users`), `its manifest ran out at <time>` | CI only. Each ends with what the maintainer's `deliver`, or `deliver --renew`, does |
| `its store has no version of its id yet` | CI only. The maintainer's `deliver` uploads the first |
| `origin has no host/<h> of the inventory: publish it first` | `fleetmgr inventory publish <h>` |
| `origin has no host/<h> of the secrets: enroll it first` | The host is not enrolled |
| `no clone of its secrets repository … add one with fleetmgr repo add, or give --repo` | |
| `the recipient of enroll on host/<h>, <age1…>, is not one hosts/<h>.yaml is encrypted to: re-key or re-enroll the host first` | The record's `age_recipient` is not the host's key in its secrets file. The record is stale, and its `bundle_recipient` may name a key the host no longer has |
| `its enrollment record names no bundle key: run fleetmgr host enroll <h> to add one` | Enrolled before hosts had a bundle key. See [Hosts from before the bundle key](delivery-runbook.md#hosts-from-before-the-bundle-key) |
| `enroll on host/<h> of the secrets: the enrollment file names a classic bundle key, <age1…>; a bundle key is post-quantum, age1pq1…`, `… malformed bundle_recipient in the enrollment file`, `… bundle_recipient in the enrollment file is the same as age_recipient; the bundle key is a key of its own` | The record's `bundle_recipient` is not one `init` makes. The host fails, and `deliver` exits 1 |
| `<dir> is a shallow clone, and a bundle needs the full history` | `git fetch --unshallow` there |
| `delivery/<h> on origin is not a manifest you can build on: …` | The tag is not signed by a trusted key, or not this host's. The message says how to delete it and start afresh |
| `origin's delivery/<h> changed since this run fetched it: run this again` | Someone signed a manifest meanwhile |
| `asking <store>: …`, `uploading to <store>: the store answered <status> …` | The store's answer, as in the next table |
| `its registry holds version <n>, under a manifest signed at <time>, newer than this one's <time>; hosts would refuse this one` | A registry holds a version under a newer manifest than this one. The next `deliver` signs a new one |
| `its bundle is the inventory's workflow's to push, and it was not started: <why>; run gh workflow run deliver.yml --repo <owner>/<name> --ref main` | `gh` is missing or failed, or the inventory's origin is not on `github.com`. Run the command |
| `asking <registry>: the tag <id> at <address> holds something that is not a fleetmgr delivery: …` | The tag holds something `deliver` did not push |
| `no credentials to push to <registry>: …` | CI only. The registry is not `ghcr.io`, and no `FLEETMGR_REGISTRY_USERNAME` and `FLEETMGR_REGISTRY_PASSWORD` were given. A failure, not a skip |
| `pushing to <registry>: …` | The registry refused the push |

**The read path, with `curl -I`.** Anyone can look at what a host would get,
without its identity:

```
$ curl -sI https://store.example.org/v1/bundles/0123456789abcdef0123456789abcdef
HTTP/2 200
content-type: application/octet-stream
content-length: 48213
etag: "9f86d081884c7d659a2feaa0c55ad015a3bf4f1b2b0b822cd15d6c15b0f00a08"
x-fleet-seq: 3
cache-control: no-store
accept-ranges: none
```

`404` is an unknown, retired or empty id. With `-H 'If-None-Match: "<etag>"'` a
current ETag gives `304`. The ETag is the SHA-256 of the file, so `sha256sum`
of a downloaded file must equal it. On the store machine, `ls -l
/var/lib/fleetmgr-store/<id>/` and `cat <seq>.meta` show the versions, who
uploaded each and when.

**The manifest itself.** In your inventory checkout, `git cat-file tag
refs/fleet/delivery/<host>` prints it, and `git -c
gpg.ssh.allowedSignersFile=<your copy of the keys> verify-tag
refs/fleet/delivery/<host>` verifies it.

### What a refusal at the store means

Each line below is the `result` in the journal, with the status the client got.

| Status | `result` | Cause and what to do |
|---|---|---|
| 401 | `signed time too far from now` | The clocks of the maintainer's machine and the store differ by over 300 seconds |
| 401 | `signed before the service started` | The service restarted after the request was signed. Run it again |
| 401 | `signature: ssh-keygen: …` | The key is not in `store_signers`, or is under another principal, or the store machine was not rebuilt after a key was added |
| 401 | `nonce used before` | The request was seen already. Each request of `fleetmgr deliver` has a new nonce, so this is a replay |
| 401 | `token <claim> is not the pinned one` | The named claim is not what the store's `oidc` options say. Compare the repository and owner ids, the workflow's name, the branch, the environment. A job in an environment against a store that pins none is refused, and so is a job in none against a store that pins `delivery` |
| 401 | `token used before`, `token audience is not exactly the store's`, `tokens are not taken by this store` | A token used twice, the wrong audience, or `oidc.enable` is false |
| 403 | `no such id: only the maintainer makes one` | CI ran before the maintainer's first `deliver` for the host |
| 403 | `the id is retired` | `fleetmgr store revive <host>` if it was by mistake |
| 403 | `only the maintainer may retire` (or `revive`) | CI sent it |
| 409 | `a newer manifest is stored` | A CI run fetched before the maintainer delivered. The next run is right |
| 413, 422 | `body over the limit`, `body does not match its declared hash`, `body is not an age file` | The file is over `maxBodyBytes`, or damaged on the way, or not made by `age` |
| 429 | `this identity's rate`, `too many requests without a valid identity from this address` | A limit above. The second also means an address has been failing |
| 507 | `the store's filesystem is short of room`, `the id holds as much as CI may add, until it is pruned` | Free space, or CI's quota for the id. The prune clears the second |

### What a host's notice means

The table of [The status kinds](#the-status-kinds) says what each notice means
and what to do. In short, in the order a person meets them:

- **No notice, but the last sync failed:** the store could not be reached
  (exit 10), or the step failed with a code it does not know. The sync log says
  which.
- **`delivery-missing`:** nothing at the store for the id. Deliver it, or revive.
- **`delivery-refused`:** read `reason`. Stage one's reasons are about the file's
  form. Stage two's are about the manifest.
- **`time`, `stale`:** the clock, or the maintainer's weekly renewal.
- **`delivery-behind`, then `rollback`:** the store serves an older file than the
  host took.

## Scaling and evolution

### Sizes

A host's file is one host's slice and nothing of the others. In a measurement on
real repositories it came to about 50 KB after a few weeks of commits, and grew
by about 1.5 KB for each commit more, since sops encrypts each value on its own
and git packs the rest. The three axes:

- **More hosts** make no file bigger. The store and CI do more work in proportion.
- **More time** makes a file bigger slowly: about half a megabyte after five
  years for a host that changes weekly.
- **More users on one host** is what grows it, since every listed user's history
  is in that host's file and any of their pushes sends it again. A host with 50
  users changing monthly is about 1 MB after a year. One with 500 users
  changing weekly would pass 32 MiB within a year.

The limits show early:

| Where | Limit | What happens |
|---|---|---|
| The padding | 64 KiB | Every file is at least this size |
| The registry's manifest | 64 KiB | The host and `deliver` refuse a larger one |
| `fleetmgr deliver`, at `maxBytes` | the host's `maxBytes` | The file goes without padding, with a note |
| The address | 255 characters after `oci://` | A longer one is refused |
| `fleetmgr deliver` | 8 MiB | A note on the line of any bundle over it |
| `fleetmgr host check` | 8 MiB | A note on the store's newest version over it |
| The host | `conf.fleet.delivery.maxBytes`, 32 MiB | The file is refused as too large |
| The store | `limits.maxBodyBytes`, 32 MiB | An upload is refused with 413 |
| The store's disk | `pruneKeep` versions, 20, of each id | The older ones are removed hourly. A rough size is the hosts, times 20, times the file |

### The format line

Every manifest says `format: 1`, and a host refuses any other. Each notice a
delivery host records says `delivery_format=1`, the newest format it reads, and
`host check` shows it. There is only format 1, and `deliver` does not read
that field. It is there for a later change: `deliver` would make a newer format
for a host only once the host reports that it reads it. That is not built.

### Later, if a limit is reached

None of these is built. They come in this order, and each keeps every check a
host makes.

1. **Per-user parts.** A file for each host's own branches, and one for each
   user, shared by every host that lists the user and encrypted to all of them.
   The manifest names each part beside the floor. A user's push then sends one
   small file, and CI uploads once for a push and not once for each host.
2. **Epochs.** `publish` starts a host's branches again from one signed commit,
   and the manifest says so. A host accepts a break in history only from a
   validly signed manifest with a higher epoch, and resets its records to the
   new root. A user's branch cannot be restarted by the maintainer, so floors
   cover those.
3. **Incremental bundles.** A periodic full bundle and small increments after
   it. A host that has version N asks for what follows it, and falls back to the
   full bundle when the chain is broken or long. The uploader builds the
   increments, since the store cannot decrypt, and root keeps a persistent
   checked repository instead of a fresh one each run.
4. **A signed fleet manifest.** One signature over a tree of all the hosts'
   entries, for thousands of hosts or a signing key that needs a touch each
   time. Each bundle carries its entry and the proof, and the leaves are hashes,
   so no host learns about another.
5. **Reads from object storage or a CDN.** The upload service stays, and each
   version is copied to B2, S3 or R2. Hosts only `GET`, so it is a change of
   `url`. With `Cache-Control: no-cache` and the ETag, the CDN answers most
   "has it changed" requests.

<!-- book:bottom -->
---

[← 10. Delivery: hosts that fetch from a store](delivery.md) · [Contents](README.md) · [12. The fleetmgr tool →](fleetmgr.md)
<!-- /book:bottom -->
