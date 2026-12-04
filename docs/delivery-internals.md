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
<!-- /book:sections -->

## The parts

### Who does what

| Part | Where it runs | What it is |
|---|---|---|
| The maintainer's `fleetmgr` | The maintainer's machine | Signs manifests, builds bundles, encrypts them to hosts and uploads them. `fleetmgr deliver` does it. `inventory publish`, `host new`, `host enroll`, `host adopt` and the `secrets` commands that push a host's branch end by running it. `secrets host-retire` and `store revive` call the store's retire and revive |
| The inventory's CI job | A GitHub-hosted runner, for the inventory repository | `.github/workflows/deliver.yml` on `main`. Every 15 minutes it runs `fleetmgr deliver --all --ci`, which delivers what users pushed. It signs nothing |
| The store, `fleetmgr-store` | The store machine | One Go program, run as one systemd service that its socket starts. It keeps each host's versions, serves the newest to anyone, and takes uploads from the maintainer and from CI |
| `cloudflared` and Cloudflare | The store machine, and Cloudflare's network | The tunnel sends the store's one hostname to the service's socket. TLS ends at Cloudflare |
| The host's sync | Each delivery host | `config-auto-update.service`, daily at 04:00 by default. On a delivery host its first step is the delivery step |
| Stage one | The host | `fleetmgr-delivery-fetch.service`. Downloads the host's file and decrypts it, as a user that exists only while it runs |
| Stage two | The host | `fleetmgr-delivery-step`, as root. Checks the bundle and its manifest, and fills the two mirrors |
| The installer | The machine booted from the NixOS installer | `os-install`, given `--delivery`. Takes the host's first file from the store and checks it against the install line |
| The first-boot clone | The host, at its first boot | `fleetmgr-bootstrap.service`. Takes the host's delivery as a sync does, and clones `/etc/nixos` from the mirror |

### What each part holds

| Part | Keys | Tokens | State |
|---|---|---|---|
| The maintainer's machine | The signing key, in the agent, so a hardware key works. It signs commits and tags in the namespace `git`, and store requests in the namespace `fleet-store`. The hosts' age recipients, which are public, read from each host's `enroll` file. No host's identity | None | The tools' own clones of the inventory and the secrets repository. In the inventory clone, `refs/fleet/delivery/<host>` holds the manifest each host has on origin. The trusted copy of `fleet/allowed_signers` |
| The CI job | The secrets repository's read-only deploy key, the secret `SECRETS_DEPLOY_KEY` of the Actions environment `delivery`, which only `main` may use | The inventory's read-only `GITHUB_TOKEN`, and a new OIDC token for each request to the store | The runner, which is gone after the run |
| The store | `store_signers`: the maintainer's keys, and CI's keys if any, in the namespace `fleet-store`, made when the machine is built. No private key | No secret. GitHub's public token keys, kept in `<dataDir>/.oidc/jwks.json` | The versions under `<dataDir>`. In memory only: the nonces and token ids seen, the rate counters, and the time the service started |
| A delivery host | Its age identity, `<conf.secrets.statePath>/age.key`, which is `/var/lib/fleet/age.key` by default. Its deploy keys, which it does not use to sync | None | `/var/lib/fleet-sync/delivery/`, and the records of the syncs |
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
              |                        |  every 15 minutes              |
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
goes through the same checks, in one order, which the store's protocol lists.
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
    |   build the bundle, encrypt it to desk1                          |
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
   `conf.fleet.delivery` (`url`, `id`, `windowDays`) and
   `conf.secrets.repo.url`. A host without `url` is not touched, unless it is
   moving back to the forge, which a later section describes.
3. It fetches, with every object checked (`fetch.fsckObjects=true`,
   `gpg.format=ssh`): the inventory's `main`, `host/*` and the tags
   `delivery/*`, which it keeps in `refs/fleet/delivery/*`; the secrets
   repository's `host/*` and `user/*`. It checks that the host's two tips are
   signed by a key in the trusted copy of the signers file, and follow the
   commit the tools last trusted on that branch.
4. From the secrets repository's `host/<name>` it reads the host's `enroll`
   file, for its age recipient, and `hosts/<name>.yaml`, for the recipients
   it is encrypted to and the users it lists.
5. It checks the host's manifest, or signs a new one and pushes the tag.
6. It works out the content id of what it would upload, and asks the store, in
   one `POST /v1/check` for all the hosts of that store, which of them hold
   something else.
7. For each that does, it builds the bundle, encrypts it, and uploads it with
   `PUT /v1/upload/<id>`, signed with the maintainer's key.
8. The store checks the request and writes a new version.
9. At its next sync the host does the steps of the host's side, below,
   and ends with a switch.

### A user's push, through CI

```
alice          secrets repo    CI job (runner)                store          desk1
  |                 |                |                           |              |
  | git push user/alice              |                           |              |
  |---------------->|                |                           |              |
  |                 |   within 15 minutes, on its schedule:      |              |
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
| `not-after` is after now | The window has ended | `stale`, or `delivery-refused`, as the table of status kinds says |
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
5. `age -r <recipient> -o <file>.age <file>`.

### The content id

The content id names what a bundle holds, whatever its ciphertext. It is the
lowercase hexadecimal SHA-256 of these bytes:

```
<ref> SP <object id> LF       one line for each ref of the bundle, the lines
                              sorted as bytes
recipient SP <age1...> LF     last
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
new recipient, which is how a re-keyed host is not deduplicated away. The
store keeps each version's content id in its `.meta`, and compares only with
the newest version's.

The *body hash* is another name: the SHA-256 of the encrypted file. The store
names the version file with it, and serves it as the ETag.

### The encrypted file

The file is the bundle encrypted with age to one X25519 recipient, as a binary
file. It is not armoured, so it starts with the 22 bytes `age-encryption.org/v1`
and a newline. The store refuses a file that does not.

The recipient is the host's `age_recipient` in its `enroll` file on its branch
of the secrets. `deliver` also requires it to be one of the recipients that
`hosts/<name>.yaml` is encrypted to, so a stale `enroll` file cannot send a
bundle to the wrong key. The maintainer's recovery recipient is not added to
the file, because the repositories can rebuild any bundle. The host decrypts
with `age --decrypt -i <its identity>`. A file larger than `maxBytes` is
refused, 32 MiB by default.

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
the description of stage one.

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

<!-- book:bottom -->
---

[← 10. Delivery: hosts that fetch from a store](delivery.md) · [Contents](README.md) · [12. The fleetmgr tool →](fleetmgr.md)
<!-- /book:bottom -->
