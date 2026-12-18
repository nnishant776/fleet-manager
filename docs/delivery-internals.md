# 11. How delivery works inside

<!-- book:top — written by `fleetmgr docs` from SUMMARY.md and the headings; do not edit -->
[← 10. Delivery: hosts that fetch from a registry](delivery.md) · [Contents](README.md) · [12. The fleetmgr tool →](fleetmgr.md)
<!-- /book:top -->

This chapter is the reference for delivery. It is for whoever has to maintain
it, audit it, or find out why a host does not update. [Delivery: hosts that
fetch from a registry](delivery.md) says what delivery is and why it is safe. The
[Delivery runbook](delivery-runbook.md) says how to set it up and run it. This
chapter gives the exact names, paths, formats and rules the code uses, and
where each one is kept.

It follows a delivery along its way: the parts, the formats of what they pass
to each other, the host's side, installing, then what
each party can and cannot do, how it fails, and how it grows. Where a rule
lives in code, the place is named. `tools/fleetmgr/internal/delivery` and
`tools/fleetmgr/flows/deliver*.go` are the maintainer's side. `lib/delivery.nix`
and `modules/linux/fleet/delivery*.nix` are the host's. The examples use the host
`desk1`, the user `alice`, the registry `ghcr.io`, and the repositories
`example-org/inventory` and `example-org/secrets`.

<!-- book:sections -->
In this chapter:

- [The parts](#the-parts)
- [Data formats](#data-formats)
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
| The maintainer's `fleetmgr` | The maintainer's machine | Signs manifests, builds bundles, encrypts them to hosts and uploads them, or has CI do it. `fleetmgr host deliver` does it. `inventory publish`, `host new`, `host enroll`, `host adopt` and the `secrets` commands that push a host's branch run it |
| The inventory's CI job | A GitHub-hosted runner, for the inventory repository | `.github/workflows/deliver.yml` on `main`. Every 3 hours, and when your `host deliver` starts it, it runs `fleetmgr host deliver --all --ci`, which uploads what users pushed and the first and changed files, with the job's `GITHUB_TOKEN`. It signs nothing |
| The registry | An OCI registry, `ghcr.io` for the public fleet | Keeps one package for every host, with each host's id as a tag. It serves anyone. At `ghcr.io` only CI pushes to it; a registry of your own can take pushes from the maintainer's run too. It is trusted with history and availability only |
| The host's sync | Each delivery host | `config-auto-update.service`, daily at 04:00 by default. On a delivery host its first step is the delivery step |
| Stage one | The host | `fleetmgr-delivery-fetch.service`. Downloads the host's file and decrypts it, as a user that exists only while it runs |
| Stage two | The host | `fleetmgr-delivery-step`, as root. Checks the bundle and its manifest, and fills the two mirrors |
| The installer | The machine booted from the NixOS installer | `os-install`, given `--delivery`. Takes the host's first file from the registry, or from a path with `--delivery-file`, and checks it against the install line |
| The first-boot clone | The host, at its first boot | `fleetmgr-bootstrap.service`. Takes the host's delivery as a sync does, and clones `/etc/nixos` from the mirror |

### What each part holds

| Part | Keys | Tokens | State |
|---|---|---|---|
| The maintainer's machine | The signing key, in the agent, so a hardware key works. It signs commits and tags in the namespace `git`. The hosts' age and bundle recipients, which are public, read from each host's `enroll` file. No host's identity | Your `gh` login, which starts the workflow; and `FLEETMGR_REGISTRY_USERNAME` and `FLEETMGR_REGISTRY_PASSWORD`, for a registry of your own | The tools' own clones of the inventory and the secrets repository. In the inventory clone, `refs/fleet/delivery/<host>` holds the manifest each host has on origin. The trusted copy of `fleet/allowed_signers` |
| The CI job | The secrets repository's read-only deploy key, the secret `SECRETS_DEPLOY_KEY`: a repository secret on GitHub's free plan, where a private repository has no environments, or a secret of the Actions environment `delivery`, which only `main` may use, where environments are available | The job's own `GITHUB_TOKEN`, with `contents: read` and `packages: write`, which reads the inventory, pushes to the package, and dies with the job | The runner, which is gone after the run |
| The registry | None | The package is public, so it holds no secret for reads. The workflow's token pushes with the Write role, never Admin | The versions in the package. They are ciphertext |
| A delivery host | Its age identity, `<conf.secrets.statePath>/age.key`, which is `/var/lib/fleet/age.key` by default, and its bundle key, `bundle.key` beside it. Its deploy keys, if it has any, which it does not use to sync | None | `/var/lib/fleet-sync/delivery/`, and the records of the syncs |
| The installer | The host's new identity, in memory under `/run` until it is written to the new disk | None | The host's file, downloaded or given with `--delivery-file`, in memory under `/run` |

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
              | push the package                       | push the package
              | (own registry only)                    | with GITHUB_TOKEN
              v                                        v
        +--------------------------------------------------------+
        | THE REGISTRY    ghcr.io/example-org/fleet-delivery     |
        |   one package, one tag for each host: its id           |
        +---------------------------+----------------------------+
                                    ^
                                    | read the manifest, then the file, anyone
                    +---------------+---------------+
                    |               |               |
              +-----+-----+   +-----+-----+   +-----+------+
              | desk1     |   | laptop3   |   | an         |
              | sync      |   | sync      |   | installer  |
              +-----------+   +-----------+   +------------+
```

The registry has two kinds of caller. CI writes, with the job's token, and the
maintainer's run writes only to a registry of your own, with its credentials.
A registry that takes a write only from them is how it keeps its history.
Anyone reads. A host reads the same address the world can.

### From a commit to a switched host

This is the path of a change the maintainer makes, for a host with a registry
address.

```
maintainer                          registry                         desk1
    |                                 |                                |
    | fleetmgr host deliver desk1:         |                                |
    |   fetch the tips; check or sign the manifest; push the tag      |
    |-- GET manifest of the tag ----->|                                |
    |<-- its content id --------------|                                |
    |   build the bundle, encrypt it to desk1's bundle key             |
    |-- push the blobs, then the manifest, tagged <id> -->|            |
    |                                 |                                |
    |                                 |          the sync starts (04:00 by default)
    |                                 |          clock gate, freshness record
    |                                 |<-- GET manifest of <id> -------|
    |                                 |<-- GET the layer, if its digest is new |
    |                                 |          stage one: decrypt, first filter
    |                                 |          stage two: checks, mirrors
    |                                 |          the syncs: signatures, records,
    |                                 |          build, switch
```

Without registry credentials, the maintainer's run signs and pushes the tags,
and starts the workflow, which does the pushes to the registry.

1. The maintainer commits to the inventory, signed, and pushes `main`.
   `fleetmgr inventory publish` publishes each host's branch, `host/<name>`.
   For each host that has a registry address, it then does what `fleetmgr
   host deliver` does.
2. `host deliver` reads which hosts have an address with `nix eval`: each host's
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
   file, for its age and bundle recipients, and `hosts/<name>.yaml`, for the
   recipients it is encrypted to and the users it lists.
5. It checks the host's manifest, or signs a new one and pushes the tag.
6. It works out the content id of what it would upload, and reads the
   registry's current manifest for each host's tag, to see which hold
   something else.
7. For each that does, it builds the bundle, encrypts it, and pushes it, as
   [The upload to a registry](#the-upload-to-a-registry) says.
8. At its next sync the host does the steps of
   [The host's side](#the-hosts-side), and ends with a switch.

### A user's push, through CI

```
alice          secrets repo    CI job (runner)               registry       desk1
  |                 |                |                           |              |
  | git push user/alice              |                           |              |
  |---------------->|                |                           |              |
  |                 |   within 3 hours, on its schedule:         |              |
  |                 |<-- clone; fetch host/*, user/* -|          |              |
  |                 |     for each host with an address:         |              |
  |                 |       does its manifest name the tips?     |              |
  |                 |       do the users' tips descend from their floors?       |
  |                 |                |-- read the tag's manifest->|             |
  |                 |                |-- push the new version --->|             |
  |                 |                |                           |              |
  |                 |                |                           |<-- read -----| at its
  |                 |                |                           |              | next sync
```

The job runs the maintainer's tool with `--ci`. It never signs. A host whose
manifest does not name the tips it just fetched is skipped, and the job says
so and exits 2, which the workflow treats as routine: the maintainer's next
`fleetmgr host deliver` signs a new manifest. A host whose manifest does name them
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
url    = "oci://" and a registry and repository, with no white space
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
store: oci://ghcr.io/example-org/fleet-delivery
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
| `store` | The registry address. It must equal the host's own `conf.fleet.delivery.url`, character for character. The line keeps its old name, `store`, because it is a signed key: renaming it would change what a manifest says |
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
| `not-after` is after now | The window has ended | `stale` when the host's own window has ended too, or it has none; otherwise nothing, since the file is older than what the host has, as [The freshness record never moves back](#the-freshness-record-never-moves-back) says |
| `not-after` is at most twice `windowDays` after the tagger date | The window is too long: a slip of the date, or a stolen key used once, cannot make a host fresh for years | `delivery-refused` |

**When the maintainer signs a new one.** `fleetmgr host deliver` reads the current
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
rewritten. `host deliver` then does not raise the floor to it, says so, and leaves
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

`fleetmgr host deliver` builds it in a fresh bare repository:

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
deduplicated away. The registry keeps each version's content id in an
annotation of its manifest, and `host deliver` compares only with the newest
version's.

The *body hash* is another name: the SHA-256 of the encrypted file. It is the
layer's digest in the registry's manifest, and the host's ETag.

### The encrypted file

The file is the bundle encrypted with age to one post-quantum recipient, the
host's bundle key (`age1pq1…`, ML-KEM-768 with X25519, made with `age-keygen
-pq`), as a binary file. It is not armoured, so it starts with the 22 bytes
`age-encryption.org/v1` and a newline. Stage one refuses a file that does not.

The recipient is the host's `bundle_recipient` in its `enroll` file on its
branch of the secrets. `host deliver` also requires the host's `age_recipient` to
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
`host deliver` skips it. Once the host runs a fleet-manager that has bundle keys,
`fleetmgr host enroll <host>` makes the missing key on the host and updates
the record, in a commit of `enroll` alone, `host-enroll: <host>, its bundle
key`; on an older one it stops with `<host>'s own fleetmgr-secrets-sync makes
no bundle key: sync <host> to a fleet-manager that has bundle keys, then run
this again`, and enrolls nothing. Then `fleetmgr host deliver <host>` delivers,
or `host enroll` does it, for a host that takes deliveries. A host that took
deliveries from a store before the bundle key moves back to the forge first: see
[Hosts from before the bundle key](delivery-runbook.md#hosts-from-before-the-bundle-key).

**The padding is inside the encryption.** age refuses bytes after its last
chunk, so the padding cannot be added to the file. What age encrypts is:

1. the line `fleetmgr-delivery-v1 <bundle length>`, and a newline;
2. the bundle;
3. zero bytes, up to the padded size.

The padded size is the Padmé rounding of the line and the bundle together: at
most 12% over, and a size that says little more than its order of magnitude. It
has a floor of 64 KiB, so a small bundle looks like any other small one, and
every file is at least 64 KiB. That is why the sizes `host deliver` and `host check`
show are never small. When the padded file would be larger than the host's
`maxBytes`, `host deliver` says so, with the note `<host>: padded, its file is <n>
bytes, more than conf.fleet.delivery.maxBytes, <m>: it goes without the
padding.`, and seals it without the zeros. Its size is then exact, so it tells
this host apart. If even that is too large, `host deliver` fails the host with `its
file is <n> bytes even without padding, more than
conf.fleet.delivery.maxBytes, <m>, which the host takes: raise maxBytes, or
make the bundle smaller`. Stage one reads the line, takes exactly
that many bytes as the bundle, and refuses the file unless everything after
them is zero (`reason=padding`). The content id is over the refs and the
recipient, so padding does not change it. This is the form of every file.
Sizes no longer tell hosts apart, which matters most in a public package,
where anyone can list the files.

A host built before padding existed reads the decrypted text as a bundle, and
refuses it (`reason=refs` or `bundle`). It never gets the configuration that
would teach it the padding. Move such a host back to the forge with the
fleetmgr you have now, before you upgrade, or reach it over SSH.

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
| `inbox/` | fleetmgr, as support over SSH | A file to take before the registry is asked, `<id>.age`, which the step removes when its run ends. Made `0700 root root` by the same tmpfiles rule. See [The inbox](#the-inbox) |
| `/var/lib/private/fleetmgr-delivery/` | Stage one | The hand-off: `result`, and `bundle` for a new file. Only root can enter `/var/lib/private` |

**`last`**, the freshness record, is lines of `key=value`:

```
etag="<64 hex>"
seq=3
not_after=2026-12-17T09:00:00Z
tagger_date=2026-12-03T09:00:00Z
format=1
source=registry
```

`etag` is the SHA-256 of the file the record came from, in quotes, which is
the layer's digest in the registry's manifest. `seq` is the manifest's
`dev.fleetmgr.seq` for it. `not_after` and
`tagger_date` are the manifest's, or the record's own when the file was signed
before it: see [The freshness record never moves
back](#the-freshness-record-never-moves-back). `format` is the manifest
format. `source` is `registry`, or `local` for a file from the inbox, which
has no `seq`. A record from before the inbox has no `source`, which means
`registry`. `fleetmgr host check` reads this file.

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
| `/var/lib/fleet-sync/accepted`, and `accepted.url` | The configuration's rollback record: the last commit the host took, and the `conf.fleet.repo.url` it came from. A delivery host's `accepted.url` is still `conf.fleet.repo.url`, never the registry |
| `<conf.secrets.statePath>/accepted/host` | The rollback record of the host's own branch of the secrets |
| `<conf.secrets.statePath>/accepted/user-<u>` | The rollback record of each user's branch |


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
  |     3. a file in the inbox? it, and not the registry
  |     4. write the request: the ETag of the last good file
  |     5. start fleetmgr-delivery-fetch ---> STAGE ONE, a sandbox
  |        (fleetmgr-delivery-file for          curl, age, a first filter
  |        the inbox, with no network)          leaves result and bundle
  |     6. take the hand-off, with root's checks on the files
  |     7. fleetmgr-delivery check ........... STAGE TWO: the manifest, floors
  |     8. is it older than what the host took? ......... exit 24 or 25
  |     9. signed before the record, nothing newer? ..... exit 20
  |    10. fleetmgr-delivery mirror ........... config.git and secrets.git
  |    11. write last.new ................................ exit 0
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

A stale run does not stop. It asks the registry, since a newer file clears it. But
whatever it learns, it ends as `stale` (exit 26), except for a clock problem
and except for a new file, signed after the record, that passes every check.

This is checked before the registry is asked, and an unchanged digest does not
clear it, because it only says nothing newer exists. A registry that stopped
updating, or an
attacker who holds updates back, would answer unchanged for ever. The host would run
what it has, and nobody would hear of it. So the manifest's
`not-after` is a deadline. The maintainer has to renew before it, and a host
that has not had a new manifest by then says so.

Without both mirrors, the step sends no ETag, so a host that lost its mirrors
downloads its file again.

### The inbox

The inbox is the way in when the registry fails: `fleetmgr host deliver
--protocol ssh` puts the host's file there, as support over SSH, and starts the
sync. It is `/var/lib/fleet-sync/delivery/inbox`, `0700 root root`, so only
root writes there, and whoever can is root already. Nothing else fills it: a
host's admin has no command for it, and a stick goes into the maintainer's
machine, never into a running host.

The step looks there after the freshness record, before it writes the
request. If `inbox/<id>.age` is there, the run takes it instead of asking the
registry:

- The file must be a regular file of root's, not a link, with one link, of at
  most `maxBytes`. Anything else is refused: `it is not a file root put there,
  of at most <maxBytes> bytes`.
- Stage one is `fleetmgr-delivery-file.service` instead of the download. It has
  the download's sandbox, as in [Stage one](#stage-one), with three changes:
  `PrivateNetwork=yes` and `RestrictAddressFamilies=AF_UNIX`, so it has no
  network at all; `StandardInput=file:<inbox>/<id>.age`, so systemd opens the
  file, as root, and the unit never needs to read the inbox; and
  `User=fleetmgr-delivery-fetch`, the download's own dynamic user, so the
  hand-off keeps its owner. It runs `fleetmgr-delivery fetch --file - --id <id>
  --host <name> --max-bytes <maxBytes>`.
- `fetch --file` reads at most `maxBytes` and one byte more, and refuses a
  larger file with `reason=too-large`. The file's SHA-256 is its ETag, as at a
  registry. If it is the ETag the request carries, the result is `unchanged`:
  the host took this very file last. Otherwise the file goes through the end of
  stage one: the age header, as in step 7, then steps 8 to 10, the decryption,
  the padding and the first filter. A file from the inbox has no version number.
- Stage two, the freshness rule and the mirrors are the same as for a
  download. `last.new` says `source=local`, and the step says `took the
  delivery signed <time>, from the inbox: ...`.
- The file is removed when the run ends, whatever became of it, by a trap on
  the step's exit. A run that ends at the clock gate never looks, so the file
  waits for the next run.

A file from the inbox that fails a check ends the run with exit 27 and no
notice. The person who put it there is running `host deliver` and sees why.
The sync logs `the file in the inbox was refused (<reason>); the next run asks
the registry`, and fails, so `host check` shows the last sync failed until the
next good one. Some checks give a file from the inbox an answer of its own:

| The file | From the registry | From the inbox |
|---|---|---|
| Fails a check | `delivery-refused` (22) | Exit 27, no notice |
| Older commits than the host has | `delivery-behind`, then `rollback` | Exit 27: `it holds older commits than this machine has, of <what>`. It does not count toward `rollback` |
| Its window has ended, the host's has not | Nothing newer (20) | Exit 27, with the window's end |
| Signed before the record, nothing newer | Nothing newer (20) | The same |
| The one the host took last | Nothing newer (20) | The same: `the file in the inbox is the one this machine took last` |

A stale host stays stale whatever the inbox holds, unless the file renews its
window, as for a download.

### Stage one

The unit `fleetmgr-delivery-fetch.service` runs
`fleetmgr-delivery fetch --url <oci address> --id <id> --host <name> --max-bytes <maxBytes> --blob-hosts "<hosts>"`.
It is `Type=oneshot` and is started by the step alone, run by run.

| Setting | Value |
|---|---|
| User | `DynamicUser=true`: a user that exists only while it runs |
| State | `StateDirectory=fleetmgr-delivery`, mode 0700, which is `/var/lib/private/fleetmgr-delivery`. The only place it writes |
| Credentials | `bundle-identity`, from `<statePath>/bundle.key`, and `request`, from `delivery/request` |
| Files | `PrivateTmp`, `UMask=0077`, `ProtectSystem=strict`, `ProtectHome`, `PrivateDevices`, `PrivateIPC`, `RemoveIPC` |
| Limits | `MemoryMax=512M`, `TasksMax=64`, `TimeoutStartSec=15min`, `LimitFSIZE=<maxBytes + 1 MiB>`, `LimitCORE=0` |
| Privileges | `NoNewPrivileges`, `CapabilityBoundingSet=` empty, `SystemCallFilter=@system-service ~@privileged`, `MemoryDenyWriteExecute`, `LockPersonality`, `RestrictNamespaces`, `RestrictRealtime`, `RestrictSUIDSGID`, `ProtectKernelTunables`, `ProtectKernelModules`, `ProtectKernelLogs`, `ProtectControlGroups`, `ProtectClock`, `ProtectHostname`, `ProtectProc=invisible`, `ProcSubset=pid` |
| Network | `RestrictAddressFamilies=AF_UNIX AF_INET AF_INET6` |

What it does, in order. It reads the registry's API with `curl` and `jq`. Every
call has `--proto =https --tlsv1.2`, 30 seconds to connect, 240 for each
transfer, and three tries with 10 and then 20 seconds between them, after
which the result is `unreachable`. `--disable` ignores any curl configuration.

1. It removes anything in its state directory, so that only what this run
   makes is handed over.
2. It reads the ETag from the `request` credential, a line `etag="<64 hex>"`,
   and uses it only if it has exactly that form. It is the ETag of the last file
   that **passed every check**, not of the last one downloaded, so a file that
   failed for a reason that passes is tried again.
3. **The manifest.** `GET /v2/<repository>/manifests/<id>` with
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
   `missing`, and anything else but a 200 is `unreachable`: a `401` or `403`
   after the token means the package is not public. A manifest that is empty or
   over 64 KiB is `refused` with `reason=manifest`.

   Some answers are `unreachable`, not refused, and record no notice. Only the
   journal of `fleetmgr-delivery-fetch` says so. A `401` whose challenge is not
   `Bearer`, which is a registry that wants a password, says `the registry asks
   for a credential, not an anonymous token: <scheme>`. A token service that
   answers anything but 200 says `the registry's token service answered
   <code>`. A `401` or `403` after the token, or with none asked for, says `the
   registry lets no one read <repository> without a credential; is it public?`.
   `fleetmgr host check` shows them too, since it reads the registry
   anonymously, as a host does.
4. **The manifest's shape.** It must parse as an OCI image manifest with the
   artifact type `application/vnd.fleetmgr.delivery.v1`, and exactly one
   layer, of the type `application/vnd.fleetmgr.delivery.v1.age`, with a
   digest of `sha256:` and 64 hexadecimal digits, and a size from 1 to
   `maxBytes`. A size over `maxBytes` is `refused` with `reason=too-large`, and
   anything else with `reason=manifest`.
5. **Unchanged.** The layer's digest is the ETag, the same value as the
   SHA-256 of the age file. The manifest's own digest is another value. If the
   layer's equals the ETag the request carries, the result is `unchanged` and
   the file is not fetched.
6. **The file.** `GET /v2/<repository>/blobs/<digest>` with the token and no
   redirect followed by `curl`. A 200 is the file. A 307, 302 or 303 is
   followed once, by hand: its `Location` must be `https://` on a host in
   `conf.fleet.delivery.blobHosts`, and is fetched without an
   `Authorization` header. A second redirect, a `http://` address and a host
   not on the list are `refused` with `reason=redirect`. A file larger than
   the manifest says is `refused` with `reason=blob`. A file over the size
   limit that `curl` or the unit's `LimitFSIZE` ends is refused at once.
7. **Size and digest.** The file's size must equal the layer's, and its
   SHA-256 the digest, or it is `refused` with `reason=blob`. It must start
   with `age-encryption.org/v1` and a newline. The digest, in quotes, is the new
   ETag.
8. It decrypts the file with `age --decrypt -i <bundle key>`, and checks the
   padding: the first line, then exactly the bundle's length, then nothing but
   zeros (`reason=padding`).
9. It makes **a first filter**, so that root never takes a bundle git has not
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
10. It copies the bundle to `bundle`, and writes `result`.

The `result` file says one of:

| `result=` | With | Means |
|---|---|---|
| `new` | `etag="<64 hex>"`, `seq=<n>` | A new file, decrypted and filtered. `bundle` is there |
| `unchanged` | | The manifest's digest is the ETag the request carries |
| `missing` | | The registry has no manifest for the id's tag |
| `unreachable` | | The registry could not be reached, or answered something else |
| `refused` | `reason=<word>` | The file failed a filter. The words are `too-large`, `not-age`, `decrypt`, `padding`, `refs`, `bundle`, `fsck`, `manifest`, `token`, `redirect` and `blob` |

The version number, `seq`, is the manifest's annotation `dev.fleetmgr.seq`, and
is empty unless it is 1 to 18 digits. From the inbox it is empty. The
installer runs the same command, on a download or on a file.

**The artifact.** A delivery is an image manifest with the empty config
(`application/vnd.oci.empty.v1+json`, which is `{}`) and the one layer. It
carries three annotations and no other: `dev.fleetmgr.content-id`,
`dev.fleetmgr.manifest-time`, which is the tag's tagger time, and
`dev.fleetmgr.seq`, which is the previous version's plus one. It has no
`org.opencontainers.image.source` and no label that could link the package to
the private inventory.

**The address.** The registry is a lower-case host name with an optional port,
and the repository has path components as OCI defines them. The address is
used in the manifest's `store:` line, the `delivery.nix` assertion,
`--delivery` and the installer's `--delivery`. The address is at most 255
characters after `oci://`. A host fetches only from the address it has, and
refuses a manifest that names another registry (`its manifest names another
registry`). So a move from one address to another goes through its old
registry: see [The move to another registry](#the-move-to-another-registry).

### The upload to a registry

`fleetmgr host deliver` uploads with the client in
`tools/fleetmgr/internal/delivery/oci.go`, which uses Go's `net/http` and no
other library. In CI it runs as `host deliver --ci` in the inventory's workflow.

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
  this one`, and `--ci` exits 2. Otherwise it
  uploads the empty config and the layer, each after a `HEAD` for the blob,
  else with a `POST` to `/v2/<repository>/blobs/uploads/` and a `PUT` to the
  `Location` it gave, with `?digest=`, which must be `https://` on the
  registry's own host and port. Last it `PUT`s the manifest by the tag, which
  is the host's id.
- **The client follows no redirect.** A redirect (`307`, `302` or `303`) in
  answer to a blob's `HEAD` means the registry has the blob.
- **The client tries again** when a request fails in a way that may pass: a
  network error (a refused or reset connection, a timeout), or an answer of
  `408`, `429`, `500`, `502`, `503` or `504`. It makes at most four tries in
  all, after waits of 1, 2 and 4 seconds, each with up to a fifth more at
  random. When the answer has a `Retry-After`, in seconds or as a date, the
  client waits that long instead; one over 30 seconds ends the tries with the
  error. Each wait is shown as a line, such as `registry.example.org answered
  503; trying again in 2s (2 of 4)`, and ends at once if the run is
  cancelled. When the tries run out, the error says `after 4 tries`. Nothing
  else is tried again: not a `400`, `403` or `404`, and not the `401`, which
  gets its one new token or password as before. Every request is safe to
  repeat. One can still fail on a repeat: the `PUT` that ends an upload, when
  the registry took it but its answer was lost. The registry has closed that
  upload, so the repeat gets a `404` and the run ends with that error; the
  next `host deliver` finds the blob with its `HEAD` and does not upload it again.
  The hosts do not try again this way: a host tries again at its next sync,
  and the installer on Enter or every 30 seconds.
- **Without credentials,** the maintainer's `host deliver` signs the manifests,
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
  digest, size, version and manifest time, with the warning over 8 MiB.

### Delivery over SSH, and to a file

`fleetmgr host deliver --protocol ssh` is the escape hatch when the registry
fails: it is down, it holds updates back, or the account is gone. `--protocol
file --out <dir>` writes the files instead. Neither asks a registry, and
neither starts the workflow. The manifests are signed by the same rules, and
each file is built, padded and encrypted to the host's bundle key exactly as
for a registry, so a host checks it the same way. Every host of the run is
built, since there is no registry's content id to compare. `--all`, `--renew`
and `--dry-run` work as for `oci`, and `--ci` goes only with `oci`.

**`--protocol file`** writes each host's file to `<out>/<id>.age`, mode 0600,
by way of a file beside it that is renamed into place. The name is the host's
random id, so a lost stick names no host.

**`--protocol ssh`**, for each host, in turn:

1. It logs in as `support` at the host's name, with no agent forwarded, as
   `publish --sync` does.
2. It sends the file on standard input to
   `sudo -n sh -c 'test -d <inbox> || exit 3; umask 077; head -c <maxBytes + 1> > <inbox>/.incoming && mv -f <inbox>/.incoming <inbox>/<id>.age'`.
   Root parses nothing on the way in, and the rename means the step never sees
   half a file. Exit 3 is a host whose system has no inbox, a release from
   before delivery over SSH: `<host> has no inbox`. Deliver it through its
   registry, or have it sync once from there, first.
3. It starts the host's sync, `sudo -n systemctl start config-auto-update`,
   and waits for it, as `host sync` does. A sync that fails shows the end of
   its log.
4. It reads `/var/lib/fleet-sync/delivery/last`. The host took the file only if
   its `etag` is this file's SHA-256 and its `source` is `local`; otherwise the
   run shows the sync's log and says `<host> did not take the file`. A file
   signed before the host's record, with nothing newer, is such a case: the
   host has a later delivery already.
5. It checks that the host runs the configuration commit the manifest names.

A host that fails does not stop the others, and ends the run with exit 1.

**When the forge is down too.** With `ssh` and `file`, a fetch that fails is a
note, `could not fetch from the inventory's origin (...): this run delivers
what the checkout has`, and the same for the secrets clone, and the run goes on
with the commits the clones have. Those are still checked: signed by a key you
trust, and following the commits you trusted last. A manifest that origin
cannot take is delivered all the same. The run notes `could not push
delivery/<host> to origin`, keeps the signed tag as
`refs/fleet/pending/<host>` in the checkout, and the host's line ends `; its
manifest is not on origin yet: the next host deliver pushes it`. A push that
fails because origin's tag changed since the fetch still stops the host.

**A pending manifest.** Every later `host deliver`, of any protocol, looks for
`refs/fleet/pending/<host>` once it has read origin's tags. It must be signed
by a key you trust and be the host's manifest, or the host fails with the
commands to look at it and to drop it. If origin's tag is as new or newer, the
pending one is dropped with a note. Otherwise the run pushes it first, with a
lease on origin's tag, and builds on it. If it still cannot be pushed, an `ssh`
or `file` run goes on with it and keeps it pending. An `oci` run fails the
host, since CI would build on the older manifest on origin. While a manifest is
pending, CI keeps building on the older one, which a host takes only for a
newer commit, as [The freshness record never moves
back](#the-freshness-record-never-moves-back) says.

Each run builds a host's bundle from `refs/fleet/build/<host>`, which it sets to
the manifest it delivers with: origin's, the one it just signed, or a pending
one.

**When the registry is back.** A host that took newer commits over SSH than
the registry has says `delivery-behind` when its next sync asks the registry,
then `rollback`, as for any registry that is behind. A plain `host deliver`
brings the registry up to date. A file that only renewed the window, with the
same commits, raises nothing: the registry's older file is nothing newer.

**A host moving back to the forge** gets its last delivery over SSH or in a
file like any other. Removing its manifest once that delivery has run its
window needs the registry, so `ssh` and `file` skip such a host:
`its last delivery ran its window; a host deliver through its registry removes
its manifest`.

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
    --id <id> --registry <url> --window-days <windowDays> \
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
   lines. `format` must be 1. `host`, `id` and `store` (the registry address) must
   be the host's own.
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

The step maps the exit status. 31 is exit 23, `time`. 32 is exit 20, nothing
newer, while the host's own record is inside its window, as [The freshness
record never moves back](#the-freshness-record-never-moves-back) explains. It
is exit 26, `stale`, when the host has no record (its first file is already
past its window) or its record is past its window too. Any other is a refusal
with the reason from `delivery/reason`.

### A registry that is behind

After the check and before anything is recorded, the step compares what the
file holds with what the host took last. A registry may serve an older file than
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
- A run whose file is not behind, and a run that finds nothing changed,
  removes the count. A run whose file's window has ended leaves it as it was,
  since the step does not compare that file's commits.

A file signed after the record that is neither older nor newer than it, a
diverging history, passes the step. The syncs refuse it through their own
records.

### The freshness record never moves back

The record's `tagger_date` and `not_after` say how recently the maintainer
vouched for what the host runs, and until when. No file moves them back. Two
kinds of file were signed before the record. While the host's own window is
open, neither makes it say anything, and only the second can bring it a
commit.

**A file whose window has ended.** Stage two exits 32 for it, after it has
checked the signature and that the manifest is this host's. While the host's
own record is inside its window, the file was signed before the delivery the
host has: a registry that has not caught up with a delivery that reached the
host another way, or an old file served again. The step says `the registry's
file is past its window; the delivery this machine has is good until <time>`,
removes the reason, and exits 20. There is no notice, and nothing changes: the
host's own window still says when it is stale, and an old file cannot make
the host say `delivery-refused` while it is fresh. When the host has no
record, or its record is past its window too, the run is `stale` (exit 26).

**A file signed before the record**, inside its window and not behind. Its
manifest's tagger date is earlier than the record's `tagger_date`. Such a file
passes every check of stage two, and without this rule its earlier `not_after`
and `tagger_date` would become the record's. The host would then be stale
sooner than the maintainer signed for, and the clock gate would compare with
an earlier time. This happens when CI delivers a user's push under the
manifest the registry has, while the host already took a manifest signed
later, from a delivery that reached it another way or that CI's push replaced.
The step looks, in the repository it has the mirrors' branches in, for a
commit that follows a record: for the configuration, the host's secrets and
each listed user, the delivered tip is not the record's commit, and the
record's commit is its ancestor.

- With none, the file holds nothing newer. The step says `the registry's file
  was signed <time>, before the delivery this machine has (<time>), and holds
  nothing newer`, and exits 20 with nothing recorded. The ETag it sends next is
  still the record's, so the host downloads this file again at each run until
  the registry serves another.
- With one, the step takes the file as it takes any file that passes: the
  mirrors get its commits and the syncs check them. `last.new` gets the file's
  `etag` and `seq`, since they name the file the host took, but keeps the
  record's `not_after` and `tagger_date`. The step says `took the delivery
  signed <time>, version <n>, for its newer commits of <what>: configuration
  <commit>, secrets <commit>; the window stays that of the delivery signed
  <time>`.
- A host that is stale takes neither. Only a manifest signed after the record
  renews a window. The step says the file `does not renew its window`, and the
  run is `stale` (exit 26).

The check for older commits comes first. A file that holds an older commit
than a record is `delivery-behind`, whenever it was signed. A diverging
history in a file signed before the record is not a commit that follows it,
so it is nothing newer.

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
configuration <commit>, secrets <commit>`, and exits 0. For a file signed
before the record, `last.new` and the words are those of [The freshness
record never moves back](#the-freshness-record-never-moves-back).

What is recorded, and when:

| Record | Written | By |
|---|---|---|
| The mirrors | After stage two, the check for an older file, and the check of a file signed before the record | The step |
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
| 20 | none | The registry has nothing newer: the file the host took, a file signed before it with no newer commit, or a file past its window while the host's own is open. The mirrors hold what was taken last | |
| 10 | none | The registry could not be reached. The sync ends, as failed, without a notice, and tries again at its next run | If it lasts, read the manifest as under "The read path", below |
| 21 | `delivery-missing` | The registry has no tag for the host's id | `fleetmgr host deliver <host>` |
| 22 | `delivery-refused` | The file failed a check, and the notice names it | Read the reason, below. Usually `fleetmgr host deliver <host>` makes a new file |
| 23 | `time` | The clock is not synchronized, or is earlier than the last delivery was signed, or the manifest in the file was signed in the host's future | `timedatectl` on the host |
| 24 | `delivery-behind` | The file is older than what the host took, for the first three runs in a row | `fleetmgr host deliver <host>`: the registry serves an old file |
| 25 | `rollback` | The same, from the fourth run in a row | As for `delivery-behind`, and look at who can write to the package |
| 26 | `stale` | What the host has is past `not-after`, and no file signed after it passed. Or its first file was already past it | `fleetmgr host deliver --renew` |
| 27 | none | The file in the inbox failed a check. The sync ends, as failed, and logs why; the next run asks the registry | The `host deliver --protocol ssh` that put it there shows the log |

Any other exit is logged as `the delivery step failed with code <n>` and ends
the sync without a notice.

The reason in a `delivery-refused` notice, one line, from `delivery/reason`:

| Reason | From | Likely cause |
|---|---|---|
| `the download did not finish in its sandbox` | The step | The unit failed or timed out: `journalctl -u fleetmgr-delivery-fetch`. A unit that cannot load its credential `bundle-identity` means `<statePath>/bundle.key` is missing: `fleetmgr host enroll <host>` makes it |
| `the download left its file where root cannot trust it`, `the download left no result`, `the download left a result this machine does not know`, `the download left no file root can take` | The step | The hand-off failed a root check. This is not what a good run does |
| `the file is larger than this machine takes` | Stage one | The file is over `maxBytes` |
| `the file is not encrypted with age` | Stage one | The registry served something else |
| `the file does not decrypt with this machine's bundle key, or it is damaged` | Stage one | The file is for another key: the host's record names another bundle key than the host has, the file was made before the host had one, or its id is another host's. `fleetmgr host enroll <host>` updates the record; then `fleetmgr host deliver <host>` |
| `the file does not hold exactly the branches of a delivery`, `the bundle in the file is damaged or not complete`, `git's checks of the objects in the file failed` | Stage one | The bundle was not made by `fleetmgr host deliver`, or was damaged |
| `its bundle does not hold exactly the refs of a delivery`, `its bundle is damaged or not complete`, `git's checks of the objects in its bundle failed` | Stage two | The same, found again as root |
| `its manifest is not an annotated tag`, `its branches are not commits` | Stage two | The bundle's refs are of the wrong kind |
| `its manifest is not signed by a trusted key` | Stage two | The signer is not in the host's signers file. A new signing key must first be added in a commit that an old key signed, and taken by the host, as for commits |
| `its manifest is not in the form of format 1`, `its manifest is not of format 1, the only one this machine reads` | Stage two | A manifest of another form or format |
| `its manifest is the tag of another host`, `... for another host`, `... for another id`, `its manifest names another registry` | Stage two | The file is another host's, or the host's `conf.fleet.delivery` is not what was signed. Deliver again |
| `its manifest's window is longer than twice the fleet's` | Stage two | `windowDays` was lowered, or the manifest's date is wrong. `fleetmgr host deliver` signs a new one |
| `its manifest names another configuration commit than its bundle holds`, `... another secrets commit ...`, `its users are not the ones its manifest lists` | Stage two | The bundle and its manifest disagree |
| `the branch of <user> is older than the commit its manifest sets as its floor, or was rewritten` | Stage two | A user's branch went back, or the floor is not in its history |
| `the registry's manifest for this machine is not that of a delivery` | Stage one | The tag holds something `host deliver` did not push |
| `the registry asks for a token elsewhere than from itself, or for more than reading` | Stage one | The registry's token service is on another host or port, or asks for more than reading |
| `the registry sent the file on to an address this machine does not take it from` | Stage one | The blob host is not in `blobHosts` |
| `the file the registry sent is not the one its manifest names` | Stage one | The registry served another file, or a damaged one |
| `the file does not hold a bundle padded as a delivery's is` | Stage one | The file was not made by this release's `host deliver` |


## Install and first boot

A delivery host is installed from its file in the registry, and takes its first
delivery at its first boot as a sync does. Neither has a rollback record to
compare with yet, so what they rely on is pinned in the install line and in
the manifest.

### How a host gets its address

`fleetmgr host new`, `host enroll` and `host adopt` (of a machine the inventory
does not have) set every host up for deliveries by default, since every host
they set up has secrets. Where the host takes its configuration from depends on
the flags:

- With neither `--delivery` nor `--forge`, the host takes the fleet's registry,
  `deliveryUrl` in the inventory's `lib.mkFleet`. Its files set only its id,
  and its `conf.fleet.delivery.url` comes from `deliveryUrl`: see *The fleet's
  registry* below.
- With `--delivery <oci address>`, the host takes that registry, and its files
  set the address and the id. If the address is the one `deliveryUrl` has, only
  the id is written.
- With `--forge`, the last resort, the host is not set up for deliveries: it
  fetches from the forge, with deploy keys made and registered for it.
  `--forge` cannot be given with `--delivery` or
  `--delivery-id`. On `host enroll` it also moves a host that takes deliveries
  back to the forge: see [The move back to the forge](#the-move-back-to-the-forge).

The id is chosen with `--delivery-id <id>`; without it the id is 16 random
bytes in hexadecimal, made once. The address is `oci://`, a lowercase registry
host with perhaps a port, and a repository path.

With neither `--delivery` nor a `deliveryUrl`, the run **stops before it
changes anything**, saying: `the inventory's lib.mkFleet sets no deliveryUrl, so
there is no registry for the host to take its configuration from: set
deliveryUrl there, name a registry with --delivery, or, as the last resort, put
the host on the forge, with deploy keys, with --forge`. Set `deliveryUrl`, name
a registry, or give `--forge`.

**A host on the forge.** `fleetmgr host enroll` on a running host that
fetches from the forge, with no flags, moves it to the fleet's registry, and
removes its deploy keys at the end, once the proof holds (see
[The proof, and the removal](#the-proof-and-the-removal)). To keep such a host
on the forge, give `--forge`. `host new` and `host adopt` likewise put a host
on the forge only with `--forge`.

The delivery steps are listed in every run except one with `--forge`. When the
host has no registry, the step "Deliver <host> through its registry" is skipped,
with "it has no registry: it fetches from the forge".

| Command | What it writes |
|---|---|
| `host new`, `host adopt` | In the `conf.nix` it writes for the host, `conf.fleet.delivery = { id = …; };` for the fleet's registry, or `conf.fleet.delivery = { url = …; id = …; };` for another one |
| `host enroll` | The host is in the inventory already, so a file of its own, `delivery.nix`, beside its definition (every `.nix` file there is a module of the host). It is shown first, committed once it evaluates, pushed to `main`, and published to the host's branch. It sets only `conf.fleet.delivery.id` for the fleet's registry, and the `url` and `id` for another one. A host whose definition gives it a registry already, its own url or the fleet's through its id, keeps it: nothing is written, and the inventory is only read, so it need not be clean. A `--delivery` that names another registry than the one it has changes the host's files to it, as in [The move to another registry](#the-move-to-another-registry) |

The file `host enroll` writes for the fleet's registry is:

```nix
# laptop3 takes its configuration and secrets from the fleet's registry,
# deliveryUrl in the inventory's lib.mkFleet, as one file encrypted to it,
# instead of from the forge: this is its id there. Written by fleetmgr host enroll.
# Without this file it fetches from the forge again, which needs its deploy
# keys: a host that has none gets them made and registered first.
{ ... }:
{
  conf.fleet.delivery.id = "0123456789abcdef0123456789abcdef";
}
```

Its commit says `Written by fleetmgr host enroll: laptop3 fetches its
configuration and secrets from the fleet's registry, <url>, as one file
encrypted to it, instead of from the forge. Any deploy keys it has stay until
it has taken a delivery.`

**The fleet's registry.** The inventory's flake sets it once, in the call to
`lib.mkFleet`:

```nix
deliveryUrl = "oci://ghcr.io/example-org/fleet";
```

It defaults to `null`, no registry. Every host that sets
`conf.fleet.delivery.id` and no `conf.fleet.delivery.url` of its own takes this
address (as a `mkDefault`). A host with no id gets no url and takes no
deliveries. A host that sets its own url keeps it: the per-host override, so
that hosts can take their deliveries from different registries. Changing the
address a host has, its own url or `deliveryUrl` for every host that inherits
it, is a move from one registry to another: see
[The move to another registry](#the-move-to-another-registry), below.
`fleetLayout`, the output of `lib.mkFleet` that `fleetmgr` reads, holds
`deliveryUrl` too.

A host that has an id and no registry at all, neither its own url nor a
`deliveryUrl`, does not evaluate. The assertion in
`modules/linux/fleet/delivery.nix` says `conf.fleet.delivery.id is set but no
registry is: set conf.fleet.delivery.url, or deliveryUrl in the inventory's
lib.mkFleet, which a host with an id takes.`

An `https://` address is refused in three places. `fleetmgr` says
`conf.fleet.delivery.url "<address>" is not an oci:// address`. The assertion in
`modules/linux/fleet/delivery.nix` says `conf.fleet.delivery.url must be
oci://<registry>/<repository>, a lower-case registry host with an optional port
and a repository path as OCI defines it: the host downloads its file over HTTPS
only.` The installer says `os-install: --delivery must be
oci://<registry>/<repository>: <address>`. This release takes no such
address.

Each then enrolls the host's secrets, registers the deploy keys it has (none
for a host set up for deliveries; with `--forge` it has them), and, unless
given `--forge`, runs `fleetmgr host deliver <host>`. At `ghcr.io` that starts
the workflow, which pushes the host's first file a few minutes later. A
running host that syncs before then records `delivery-missing` once, and the
installer waits. A run that is begun again takes the address and the id from
the folder it wrote, and asks for what the folder says:
a folder with no registry needs `--forge` again, a folder with a registry
refuses `--forge`, and a folder with an explicit url other than the fleet's
needs `--delivery <that url>` again. It refuses a `--delivery` that differs.

### The install line

`fleetmgr install prep <host>` prints the line to run on the installer. For a
host with an address it has three more words after the host's name:

```
curl -sSfL <raw url>/<fleet-manager commit>/bootstrap -o /tmp/bootstrap \
  && echo '<sha256>  /tmp/bootstrap' | sha256sum -c \
  && REV=<fleet-manager commit> FLAKE='<flake>?rev=<inventory commit>' \
     sh /tmp/bootstrap desk1 \
       --delivery oci://ghcr.io/example-org/fleet-delivery \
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
install the host from the forge, unchecked against its registry.

Before it prints the line, prep checks, and stops with what to run if any of
this is wrong:

1. The host's `conf.fleet.delivery` is read with `nix eval`. A host with no
   `url`, its own or the fleet's, gets the line it always had. If the read
   fails, prep says so and prints that line.
2. `fleet/allowed_signers` in the commit the line pins is your trusted copy,
   byte for byte. If the keys changed on purpose, take the change with `fleetmgr
   trust signers` first.
3. The manifest `delivery/<host>` on origin is signed by a key you trust, is the
   host's, has the host's id and address, names the commit the line pins as its
   `config`, has not run out, and is not good for more than twice the window.

For `host new` the host is not enrolled yet, so there is no manifest to check:
`host new` signs it at its end, and the installer waits for it.

### What the installer checks, and seeds

`os-install` takes `--delivery`, `--delivery-id` and `--signers-sha256`. It
refuses them unless the id is 32 hexadecimal digits, the SHA-256 is 64, `--flake`
pins a commit with `?rev=<40 hex>`, and `--no-enroll` is not given, since the
file is made once the host is enrolled.

```
installer                      maintainer                                registry
   |  make the identity, in memory; show the enrollment file's SHA-256
   |---- enrollment file ------>|                                          |
   |-- its SHA-256, by eye ---->|                                          |
   |                            | host new --from <file>                   |
   |                            |   --enroll-sha256 <hash>, or             |
   |                            | secrets host-enroll, push host/<name>,   |
   |                            | host deliver <host> -------------------->|
   |<----------- read the tag <id>, tried until there is a file -----------|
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
with nothing changed.

**From a file.** With `--delivery-file <path>`, which goes only with
`--delivery`, each try takes the file at the path instead of asking the
registry, for an install while the registry is down. Root looks at the path
first, following links: it must be a regular file of at most 32 MiB. If not,
the try says `there is no file at <path> yet`, `<path> is not a file` or that
it is too large, and waits. Root then opens the file and hands it to the same
unit on standard input, for `fleetmgr-delivery fetch --file -`, with
`PrivateNetwork=yes` added, as the host reads its inbox. Everything after that
is a download's, and the file is left where it is. The path need not exist
when `os-install` starts, since the file can only be made once the host is
enrolled: then `fleetmgr host deliver <host> --protocol file --out <dir>`
writes it as `<dir>/<id>.age`, and it goes to the path on a stick or over SSH.
`host new` ends with a delivery through the registry, which fails while the
registry is down; it says so after it has pushed, and the manifest it signed
is on origin for `--protocol file` to use.

The checks, in order:

1. Every object of the file passes git's checks, in a scratch repository.
2. `refs/config/host` is the pinned commit. If the file holds an older one,
   the installer waits, and says to run `fleetmgr host deliver`. If it holds a
   newer one, it stops and says to run `fleetmgr install prep` again. The pin is
   the installer's rollback protection.
3. `fleet/allowed_signers` in that commit has the SHA-256 the line names. If
   not, it stops. A key in it must have signed the commit.
4. The host's own `conf.fleet.delivery`, read by `nix eval` from a checkout of
   that commit, has the line's address and id. Its `windowDays` is the window.
5. `fleetmgr-delivery check`, as on the host, with that signers file: the
   manifest is signed, the host's, inside its window, and names exactly the
   commits the file holds. A clock behind the manifest stops the install and
   says to set the clock. An ended window waits, and says to run `fleetmgr
   host deliver <host> --renew`.

Then it installs from `git+file://` of the file's own configuration, at the
pinned commit. After the install it seeds `/mnt`:

- the mirrors, in `/var/lib/fleet-sync/delivery`, with `fleetmgr-delivery mirror`;
- the secrets, with `fleetmgr-secrets-sync sync` from the secrets mirror, which
  writes the secrets' records, `accepted/host` and `accepted/user-<name>`;
- `/var/lib/fleet-sync/accepted`, the pinned commit, and `accepted.url`, which
  is `conf.fleet.repo.url` as on the forge path;
- `delivery/last`, with the file's digest, version and times, and its
  `source`: `registry`, or `local` for a file, which has no version. Mode 0600.

If the secrets sync does not succeed, for instance because the host is not
enrolled yet, it writes none of these, and removes what it made. The first
boot then does the same steps, with the manifest as the whole check.

### First boot

`fleetmgr-bootstrap.service` runs until `/etc/nixos/.git` exists, after the
network, `time-sync.target` and `systemd-time-wait-sync.service`, and retries
every 60 seconds when it fails. On a delivery host it does not touch the
forge:

1. `fleetmgr-secrets-sync init`: the identity.
2. `fleetmgr-delivery-step`, which must end 0 or 20, or 10 when `last` exists.
   Anything else is a retry. With the records the installer seeded, the answer
   is 20: nothing newer. 10 is a registry that could not be reached: a host
   whose installer took and recorded its file goes on with that delivery, as a
   sync keeps what it has, and one with no record waits for the registry. A
   host installed from a file is offered the registry's file of the same
   manifest, encrypted anew, at its first boot or a later sync. It is as new
   as the one the host has, so it is taken, and the record then names it.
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

### The move to another registry

A host fetches only from the registry its running configuration names, and
stage one refuses a manifest whose `store:` is another one. The commit that
gives a host a new registry can so reach it only from its old one. The move
keeps the host's id, so the new registry's tag is the same name.

**Which hosts are moving.** `fleetmgr host deliver` reads each host's manifest
`delivery/<host>` on origin. A host whose definition names another registry
than that manifest's `store:`, with the same id, is moving. A host that is
leaving for the forge, or has no manifest, is not. Without `--moved`, the run
takes the manifest's `store:` as the host's address: the delivery is cut from
the tips of now, signed for the old registry, and uploaded there, and the run
says `<host>'s registry changed, from <old> to <new>`. CI's `--ci` run does
the same, so it pushes under the maintainer's manifest, as for any host. With
`--moved`, the hosts named have switched: the run says so, signs each manifest
for the address the definition names, and uploads there. `--moved` goes only
with hosts named, and is refused with `--all` or `--ci`: `--moved says that the
hosts named have switched to their new registry, each once it is seen: name
them, without --all or --ci`.

**The write.** `host enroll --delivery <address>` for a host that has another
registry changes the host's files with nixedit, in the host's folder:

- A `conf.fleet.delivery.url` binding gets the new address, or is removed when
  the new address is the fleet's `deliveryUrl`, which the host then takes.
- A host with no url of its own, which takes the fleet's, gets the url added
  beside its `conf.fleet.delivery.id`.
- A url that may be set in a way nixedit does not follow, a url set in more
  than one place, or, for a host with no url of its own, an id not set in
  exactly one place, stops the run, with `change it to <address> by hand, commit
  and push it, and run fleetmgr host enroll <host> again`.

Every changed file must parse. Then the evaluation decides: if the host's
configuration does not take the new address with the same id, the files are
put back as they were. The commit is `feat(hosts): <host> moves to another
registry`. A `--delivery-id` other than the host's is refused, with `<host> has
the id <id> at <old>, not <given>: it keeps its id when it moves`.

**The steps.** `host enroll` then pushes the commit, publishes the host's
branch, and its step
"Deliver <host> through its registry" sends the host its delivery at its old
registry. Three steps follow, which do nothing for a host that is not moving:

| Step | What it does |
|---|---|
| Move <host> to its new registry | Reads `delivery/<host>`. If its `store:` is the address the definition names, the host is not moving. Otherwise it waits for the file at the old registry (every 30 seconds, up to 20 minutes), then syncs the host, twice at most, until `/var/lib/fleet-sync/accepted` is the manifest's `config`. Then it checks that the host took the delivery's configuration and secrets commits, and that its sync has no notice other than `delivery-missing`, which is what a switched host finds at its new registry before the next step. Skipped with `--sync=false` |
| Deliver <host> at its new registry | Runs `fleetmgr host deliver <host> --moved`, with the run's `--flake`, `--repo` and `--yes` |
| Check <host> takes its deliveries from there | What the proof before a removal of deploy keys checks, without the keys: it waits for the file at the new registry, syncs the host once, and checks that `/etc/nixos` fetches from its delivery mirror, that the host took the delivery its manifest names and its commits, and that its sync has no notice |

A run that stops in between is finished by `host enroll <host>` with no flag:
the definition gives the host its new registry already, so nothing is written,
and the manifest still names the old one, so the three steps run.

**The records.** `dev.fleetmgr.seq` is counted at each registry, so the host's
first file at the new one is 1. The freshness record does not look at it: it
looks at `tagger_date`, `not_after` and the commits, which carry on across the
move. `accepted.url` is `conf.fleet.repo.url` throughout. The files at the old
registry stay until you delete them there. The host no longer asks for them,
and only its bundle key decrypts them.

### The move back to the forge

A delivery host fetches only from the registry. So the commit that removes its
`conf.fleet.delivery.url` can reach it only in a delivery. When a host has no
`url` in its definition but the inventory has a manifest `delivery/<host>` for
it, `fleetmgr host deliver` (with `--all`, or naming the host) and `inventory
publish` make it **one last delivery**. It uses the address and the id of the
manifest, which the host still has until it switches, a window worked out from
the manifest, and the tips of now. The report line ends `its last: it moves
back to the forge`. At `ghcr.io` your run signs the last manifest and starts
the inventory's workflow, which pushes the last delivery under it, as for any
host, and the host's line says so. The host takes it at its next sync, switches
to a configuration without `url`, and from then on fetches from the forge with
its deploy keys. `fleetmgr host enroll <host> --forge` makes and registers
them before the last delivery, for a host that has none, and records them on
`host/<host>` in a commit of its own, `host-enroll: <host>, its deploy keys
added`. `host deliver` has a
guard for the rest: it skips a leaving host whose enrollment record names no
deploy key, since the host would have nothing to fetch from the forge with, and
CI skips it too. Its records stay as they were, since `accepted.url` was always
`conf.fleet.repo.url`.

The manifest is kept while the last delivery is inside its window, so a host
that is off for a while still finds it, and a change made meanwhile is
delivered too. It is signed anew only when a tip moved, never for time alone,
so not for `--renew` or for half a window. Once a run finds it past its end
with nothing new, `host deliver` asks, deletes `delivery/<host>` on origin with a
lease on the tag as it read it, and says `moved back to the forge, and its
manifest delivery/<host> is removed`. Later runs skip the host as one without an
address. A host that was off for longer than the window does not take its last
delivery: it runs what it has and shows as `stale`. CI never does any of this,
since it signs nothing. A host that has a manifest but no `host/<name>` in
the inventory is skipped, with the command to delete the tag if it was
retired.

`host enroll --forge` takes `conf.fleet.delivery` out of the host's folder with
nixedit, which removes each binding of it, or of something inside it. A
`delivery.nix` that sets nothing else is deleted. A place it cannot follow, such
as `conf.fleet = common;`, is named when nothing else is found, so that you take
it out by hand. The evaluation after the change decides: if the host's
configuration still has a registry, the files are put back as they were.

It checks the move by syncing the host, twice at most: the first sync takes the
last delivery and switches, the second fetches from the forge. Then three
checks: `/etc/nixos` fetches from `conf.fleet.repo.url`, the host took the
commits of its last delivery, and its sync has no notice.

### Retiring a host

`fleetmgr secrets host-retire <host>`, with the inventory known (`--inventory`,
or the tools' own clone of it), does for a host that took deliveries, in this
order:

1. Deletes `delivery/<host>` on origin, after asking, so that nothing more is
   delivered to it. CI uploads only under a manifest.
2. Deletes the host's branch of the secrets in your clone, as for any host.
3. Forgets your copy of the manifest.
4. Lists what to rotate, with one more: the host's last file stays on its disk,
   its bundle key opens it for good, and it holds the configuration and the
   users' branches as they were. Remove the host's folder from the inventory,
   and publish, so that no `host deliver` asks for it again.

A host with no manifest took no deliveries, and none of this is done.

Nothing of the fleet can delete the host's tag in the registry: your run holds
no registry credential, and the workflow has Write on the package, not Admin,
by design. The step only says so. The host's last encrypted version stays in
the package until you delete it by hand in the package's settings, and nothing
new is delivered to it.

## Trust and threats

### What each party can do

| Party | Can | Cannot |
|---|---|---|
| Anyone on the Internet | Download the newest file of an id they know, which is ciphertext for one host, and list the tags of a public package, which are the ids | Read a file, or write |
| A registry writer: whoever can push to the package, or the registry's own operator | Serve junk, which hosts refuse. Hold updates back, which hosts notice after `not-after` as `stale`. Serve an older file, which the records refuse, and inside the window the floors and `delivery-behind` cover. A file signed before what a host has moves none of its records back. Delete or damage versions, which a new `host deliver` makes again. See the sizes and times of every id | Make a host run anything the maintainer did not sign for it, recently. Decrypt a file, since it holds no host's identity. Sign a manifest |
| CI: the job, or someone who can run code in it | Push a version for a tag, with `packages: write`. Read the inventory with `GITHUB_TOKEN`, and the whole secrets repository with its deploy key, which holds ciphertext, with key names, recipients and listed users in clear | Delete a version. Make a bundle hosts accept that the maintainer's manifest does not name: the manifest, the signed commits and the floors decide. Sign a manifest |
| A user with a branch of their own | Reach the hosts that list them, through CI, with each push, by the floor rule | Change a manifest, another user's branch, a host's branch, or the package. The package gives the Write role to the inventory's workflows only, so a workflow in the secrets repository has no write access to it |
| Root on a delivery host | Everything that root on a host could always do. Read the host's own file, and fetch the whole inventory and secrets repository with the host's deploy keys, if it has any | Decrypt another host's file, which is encrypted to that host's bundle key |
| Whoever takes over stage one, through a flaw in curl, age or git | Read what the host's bundles hold: its configuration, and its secrets as ciphertext. Keep its bundle key | Decrypt the host's secrets: no secrets file is encrypted to the bundle key. Make root take a file that fails stage two's checks |
| Whoever holds the maintainer's signing key | Everything the maintainer can: sign commits and manifests | This is the root of trust, as it was before delivery |

### What the registry is trusted with

The registry is trusted with **history and availability**, and with nothing else. It
is not trusted with integrity: a host checks the signed manifest, the signed
commits and its own records, whatever arrives. It is not trusted with
freshness: that is the manifest's `not-after`, and a host's record of it never
moves back. It is not trusted with
confidentiality: a file is encrypted to its host, and the maintainer's
recovery recipient is not added. What anyone who can see the registry learns is how
many ids there are, their sizes, and when they change.

Everything the package's access rules guard is its history and its
availability. They never decide what a host runs.

### The stated limits

These are what the design does not stop. They are bounded, and each is said
here so that nobody reads more into the checks than they give.

- **Withholding within the window.** A registry, or anyone who sits on the read
  path, can keep serving the last good file. A host cannot tell until
  `not-after`, which is 14 days after signing by default, and then says `stale`.
  `windowDays` is that bound. The maintainer's weekly `host deliver --renew` keeps
  the files of a healthy registry well inside it.
- **The floor.** A host takes a user's branch at its floor or later, so a registry
  can serve a user's branch at the floor, and hold their newer commits back,
  until the maintainer's next `host deliver` raises it. The window bounds this too.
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
  set it, and root on a host can do anything anyway.
- **Timing and sizes** are visible to the registry.

### What the deploy keys still allow

A host needs deploy keys only to fetch from the forge over SSH. `init` makes them
only with `--deploy-keys`, and only the ones that are missing. The enrollment
file names only the keys the host has, and `host new`, `host enroll` and `host
adopt` register only those. A host set up for deliveries gets none: `host
new`, `host enroll` and `host adopt` without `--forge`, `os-install
--delivery` and its first boot pass no `--deploy-keys`. A host with none has
nothing to fetch the whole inventory or the other hosts' branches with.

A host that already has its keys keeps them when it moves to delivery, until
it is shown to take its deliveries. It does not use them to sync, but delivery
changes where the sync reads from, not what the keys can read: root on such a
host can still fetch the whole inventory, with every host's definition, and
every other host's branch of the secrets repository. So the last steps of `host
enroll` and `host adopt` remove them, once the proof below holds. Until then
they stay.

### The proof, and the removal

The proof reads the host as support, the manifest `delivery/<host>` in your
checkout, checked against your copy of the inventory's keys, and the registry,
anonymously. It holds when:

1. the origin of `/etc/nixos` is the delivery mirror,
   `file:///var/lib/fleet-sync/delivery/config.git`, which a sync makes it on
   the first delivery it takes;
2. `/var/lib/fleet-sync/delivery/last`, the freshness record, has a
   `tagger_date` no earlier than the manifest's, and, when its `source` is
   `registry`, an `etag` that is the layer digest of the registry's newest
   version for the host's id. A delivery taken from the inbox has no registry
   digest to compare;
3. `/var/lib/fleet-sync/accepted` is the configuration commit the manifest
   names, and `/var/lib/fleet/accepted/host` the secrets commit: its syncs took
   the delivery's commits, which is when the record moves from `last.new` to
   `last`;
4. `/var/lib/fleet-sync/status` has no `kind=`, so the sync has no notice;
5. the host's `fleetmgr-secrets-sync --help` names `--deploy-keys`. An older
   one makes the keys at every `init`, and would make them again.

When the registry's newest version is under an older manifest, or there is
none, the step asks again every 30 seconds until it has the file, and then
syncs the host once. After 20 minutes without it, the run stops with nothing
removed. When the registry has the file and the host has not taken it, the
step syncs the host once straight away. Then it looks again; whatever still
does not hold is listed, and the run stops with nothing removed. One delivery taken
after the switch is enough: the delivery made after the record changes is the
host's next sync's, and `host check` shows it.

The removal then lists the keys by fingerprint, asks, and goes in an order in
which a run that stops can be repeated: each key's registration on the forge
first (`gh repo deploy-key delete`, found by the key itself, or the forge's
page), since that ends the key's access; then the key files on the host; then
`init` without `--deploy-keys`, whose enrollment file names no deploy keys,
copied and checked on both ends; then the record, `host-enroll: <host>, its
deploy keys removed`, pushed; and last `host deliver`, since the host's
secrets branch moved. A run that stopped after `init` finds the record out of
step with the enrollment file, and updates it in its enrollment steps, as for a
new bundle key. `host check` notes key files left on a host that takes
deliveries.

## Failure modes and debugging

### Where to look

| Where | What | How |
|---|---|---|
| The host's sync | The step's lines start `fleetmgr-delivery:`, and say what it decided | `journalctl -u config-auto-update` |
| The host's stage one | curl's and git's messages, and why it refused a file | `journalctl -u fleetmgr-delivery-fetch`, or `fleetmgr-delivery-file` for the inbox |
| The host's notice | `kind`, `since` and the message in words | `cat /var/lib/fleet-sync/status`, or `fleetmgr-sync-status` |
| The host's delivery state | The freshness record, the last reason and the behind count | `sudo cat /var/lib/fleet-sync/delivery/last`, `reason`, `behind` |
| The maintainer's run | Each step, each request, and one line for each host | `fleetmgr host deliver`, and with `--dry-run` nothing is signed or sent |

### The commands that show state

**`fleetmgr host check <host> --flake <inventory>`** has a step called
Delivery for a host whose manifest your checkout has, and shows, in this order:

- the manifest and its end: `its manifest, signed <time>, good until <time>`,
  or a failure, `its manifest ran out at <time>: run fleetmgr host deliver --renew`;
- the registry's newest version for the host's id, found by reading its
  manifest: `the registry's newest version is <n>, <bytes> bytes, under a
  manifest signed at <time>; its digest is <digest>`, a note over 8 MiB, or a
  failure when the registry has none: `<address> has no version for <host>'s id:
  run fleetmgr host deliver <host>`;
- what the host last accepted, from `delivery/last` on the host: that it has
  the newest, or which version it took and that its next sync takes the
  newest, or that it has accepted none yet.

It needs your trusted copy of the keys (`fleetmgr trust signers`). The health
step beside it shows the freshness record, `delivery format 1, version 3,
signed <time>, good until <time>`, with `delivered over SSH` instead of the
version for a file from the inbox, and fails once that time has passed, and
shows the notice with its hint.

**`fleetmgr host deliver`** prints one line for each host, and sets its exit status:

| Line | Means |
|---|---|
| `desk1: delivered 3 66317` | Version 3 was uploaded, 66,317 bytes. A host that moves back to the forge adds `, its last: it moves back to the forge` |
| `desk1: unchanged` | The registry has this content already. A leaving host adds `, its last delivery: it moves back to the forge` |
| `desk1: left to the inventory's workflow, started on example-org/inventory` | The registry asked for credentials this run does not have, and the workflow was started to push the bundle. The push is not done yet: `gh run list --workflow deliver.yml` shows whether it was. A host moving back to the forge adds `, for its last delivery: it moves back to the forge` |
| `desk1: skipped: <reason>` | Not delivered, for a reason `host deliver` decided on, or one that went wrong |
| `desk1: moved back to the forge, and its manifest delivery/desk1 is removed` | The last delivery ran its window |
| `desk1: delivered over SSH 66317, and it took it` | `--protocol ssh`: the file, 66,317 bytes, went into the host's inbox, the host's sync ran, and its freshness record names that file |
| `desk1: written /media/stick/<id>.age 66317` | `--protocol file`: the file was written to `--out` |
| `...; its manifest is not on origin yet: the next host deliver pushes it` | With `ssh` or `file`, after either line above: the manifest was signed, but origin could not take it |
| `desk1: <what it would do>` | `--dry-run`: nothing was signed or sent |

| Exit | Means |
|---|---|
| 0 | Every host was delivered, unchanged, left to the inventory's workflow, sent over SSH or written |
| 2 | A host was skipped. Routine in CI when a manifest is behind: the maintainer's next `host deliver` signs a new one. Not routine when a host's enrollment record names no bundle key |
| 1 | An error, or a host that failed. Its line still says `skipped:`, with the cause |

The reason after `skipped:` says which of these it is:

| Reason | Means |
|---|---|
| `it does not deliver through a registry (conf.fleet.delivery.url is not set)` | A host that was named has no `conf.fleet.delivery.url` |
| `user/<u> at <commit> does not descend from <floor>, its floor in the manifest: the branch was rewritten` | The host's manifest stays as it is. Look at it with the user. CI adds `hosts would refuse it` |
| `it has no manifest yet`, `its manifest names config <c>, but host/<h> of the inventory is at <c>` (or `secrets`, or `another id or registry`, or `other users`), `its manifest ran out at <time>` | CI only. Each ends with what the maintainer's `host deliver`, or `host deliver --renew`, does |
| `origin has no host/<h> of the inventory: publish it first` | `fleetmgr inventory publish <h>` |
| `origin has no host/<h> of the secrets: enroll it first` | The host is not enrolled |
| `no clone of its secrets repository … add one with fleetmgr repo add, or give --repo` | |
| `the recipient of enroll on host/<h>, <age1…>, is not one hosts/<h>.yaml is encrypted to: re-key or re-enroll the host first` | The record's `age_recipient` is not the host's key in its secrets file. The record is stale, and its `bundle_recipient` may name a key the host no longer has |
| `its enrollment record names no bundle key: run fleetmgr host enroll <h> to add one` | Enrolled before hosts had a bundle key. See [Hosts from before the bundle key](delivery-runbook.md#hosts-from-before-the-bundle-key) |
| `enroll on host/<h> of the secrets: the enrollment file names a classic bundle key, <age1…>; a bundle key is post-quantum, age1pq1…`, `… malformed bundle_recipient in the enrollment file`, `… bundle_recipient in the enrollment file is the same as age_recipient; the bundle key is a key of its own` | The record's `bundle_recipient` is not one `init` makes. The host fails, and `host deliver` exits 1 |
| `<dir> is a shallow clone, and a bundle needs the full history` | `git fetch --unshallow` there |
| `delivery/<h> on origin is not a manifest you can build on: …` | The tag is not signed by a trusted key, or not this host's. The message says how to delete it and start afresh |
| `origin's delivery/<h> changed since this run fetched it: run this again` | Someone signed a manifest meanwhile |
| `asking <registry>: …`, `pushing to <registry>: …` | The registry's answer, as under "What a refusal at the registry means". The registry's own errors read `<METHOD> <url>: the registry answered <status> <text>: <detail>` |
| `its registry holds version <n>, under a manifest signed at <time>, newer than this one's <time>; hosts would refuse this one` | A registry holds a version under a newer manifest than this one. The next `host deliver` signs a new one |
| `its bundle is the inventory's workflow's to push, and it was not started: <why>; run gh workflow run deliver.yml --repo <owner>/<name> --ref main` | `gh` is missing or failed, or the inventory's origin is not on `github.com`. Run the command |
| `asking <registry>: the tag <id> at <address> holds something that is not a fleetmgr delivery: …` | The tag holds something `host deliver` did not push |
| `its bundle is the inventory's workflow's to push, and it was not started: gh is not installed; run gh workflow run deliver.yml --repo <owner>/<name> --ref main` | The same skip, when `gh` is not on the machine |
| `its bundle is the inventory's workflow's to push, and it was not started: the inventory's origin, <origin>, is not a repository on github.com, where the workflow runs; set FLEETMGR_REGISTRY_USERNAME and FLEETMGR_REGISTRY_PASSWORD to push from here` | The same skip, when the origin is not on `github.com` |
| `no credentials to push to <registry>: the inventory's workflow passes GITHUB_TOKEN, with packages: write, for ghcr.io; for another registry, set FLEETMGR_REGISTRY_USERNAME and FLEETMGR_REGISTRY_PASSWORD (<cause>)` | CI only. The registry is not `ghcr.io`, and no `FLEETMGR_REGISTRY_USERNAME` and `FLEETMGR_REGISTRY_PASSWORD` were given. A failure, not a skip: exit 1 |
| `pushing to <registry>: …` | The registry refused the push |

**The read path.** Anyone can look at what a host would get, without its
identity: the registry's manifest for the id's tag, read as in
[Stage one](#stage-one), after an anonymous token from the registry's
`realm`. The layer's digest in it is the SHA-256 of the file, so `sha256sum` of
a downloaded file must equal it. A 404 is a tag that does not exist.
`fleetmgr host check` reads the same manifest and shows its digest, size and
version.

**The manifest itself.** In your inventory checkout, `git cat-file tag
refs/fleet/delivery/<host>` prints it, and `git -c
gpg.ssh.allowedSignersFile=<your copy of the keys> verify-tag
refs/fleet/delivery/<host>` verifies it.

### What a refusal at the registry means

A refusal comes from the registry, and `fleetmgr host deliver` prints its status in
the line `pushing to <registry>: …`. At `ghcr.io`, a 401 or a 403 on an
upload mostly means the workflow lacks `packages: write`, or the package does
not give the inventory's repository the Write role. [The GHCR
package](delivery-runbook.md#the-ghcr-package) says how it is set. A 429 is the
registry's own rate limit: run it again later.

### What a host's notice means

The table of [The status kinds](#the-status-kinds) says what each notice means
and what to do. In short, in the order a person meets them:

- **No notice, but the last sync failed:** the registry could not be reached
  (exit 10), the file in the inbox was refused (exit 27), or the step failed
  with a code it does not know. The sync log says which.
- **`delivery-missing`:** nothing in the registry for the id. Deliver it.
- **`delivery-refused`:** read `reason`. Stage one's reasons are about the file's
  form. Stage two's are about the manifest.
- **`time`, `stale`:** the clock, or the maintainer's weekly renewal.
- **`delivery-behind`, then `rollback`:** the registry serves an older file
  than the host took.

The words of each notice, which every account at the machine sees. Each ends
with `It keeps running its current configuration.`:

| Notice | It begins |
|---|---|
| `delivery-missing` | `The registry has no update for this machine, so it is not updating.` |
| `delivery-refused` | `The latest update for this machine from the registry failed its checks (<reason>), so it is not taking it.` |
| `delivery-behind` | `The registry holds an older update for this machine than the one it has (of <commits>), so it is not updating for now.` |
| `rollback` | `The registry has served this machine an older update than the one it has (of <commits>) several runs in a row; it could be an attempt to take the machine back.` |
| `stale` | `The update this machine has from the registry is past the date the maintainer vouched for it until, and no newer one has arrived, so it is not updating.` |
| `time` | `This machine's clock is not synchronized, or reads earlier than its last update was signed, so it cannot tell whether an update is current and is not updating.` |

The installer, when it cannot go on, says why and waits. Its words for the
registry are `the registry has no file for <host> yet`, `the registry could not
be reached`, `the registry's file was refused (<reason>); before it is
enrolled, a host's file is not for this identity`, and, when the file holds
another commit than the line pins, `the registry's file holds <commit>, not
<commit>, the commit the line pins: run fleetmgr host deliver <host>`. With
`--delivery-file` they are `there is no file at <path> yet`, `<path> is not a
file`, `<path> is larger than 33554432 bytes, which no host's file is`, and the
refusal and the commit messages name `the file at <path>` instead of the
registry's file. The first boot, with the registry down, says `the registry
could not be reached; going on with the delivery the installer took`.

## Scaling and evolution

### Sizes

A host's file is one host's slice and nothing of the others. In a measurement on
real repositories it came to about 50 KB after a few weeks of commits, and grew
by about 1.5 KB for each commit more, since sops encrypts each value on its own
and git packs the rest. The three axes:

- **More hosts** make no file bigger. The registry and CI do more work in proportion.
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
| The registry's manifest | 64 KiB | The host and `host deliver` refuse a larger one |
| `fleetmgr host deliver`, at `maxBytes` | the host's `maxBytes` | The file goes without padding, with a note |
| The address | 255 characters after `oci://` | A longer one is refused |
| `fleetmgr host deliver` | 8 MiB | A note on the line of any bundle over it |
| `fleetmgr host check` | 8 MiB | A note on the registry's newest version over it |
| The host | `conf.fleet.delivery.maxBytes`, 32 MiB | The file is refused as too large |

### The format line

Every manifest says `format: 1`, and a host refuses any other. Each notice a
delivery host records says `delivery_format=1`, the newest format it reads, and
`host check` shows it. There is only format 1, and `host deliver` does not read
that field. It is there for a later change: `host deliver` would make a newer format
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
   increments, since the registry cannot decrypt, and root keeps a persistent
   checked repository instead of a fresh one each run.
4. **A signed fleet manifest.** One signature over a tree of all the hosts'
   entries, for thousands of hosts or a signing key that needs a touch each
   time. Each bundle carries its entry and the proof, and the leaves are hashes,
   so no host learns about another.
5. **Reads from a CDN in front of a registry of your own.** A change of
   `blobHosts`, and of `lib/delivery-oci.nix` for the installer.

<!-- book:bottom -->
---

[← 10. Delivery: hosts that fetch from a registry](delivery.md) · [Contents](README.md) · [12. The fleetmgr tool →](fleetmgr.md)
<!-- /book:bottom -->
