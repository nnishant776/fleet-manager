# Plan: deliveries through OCI registries

Split out of the home hosting plan (`docs/plans/edge-device-plan.md`, on
draft PR #81 as `home-hosting-plan.md`) on 2026-12-12. Moving delivery to
OCI registries is a change to fleet-manager for the whole fleet, not part of
hosting at home, so it has its own plan. The home hosting plan keeps what is
self-hosted: a private deployment's registry on the LAN ("A local OCI
registry for private deployments" there).

**Status:** the direction is the user's decision of 2026-12-08 (confirmed
decision 18 of the home hosting plan). Nothing is built. The open questions
below are not decided.

Builds on delivery as merged (#75–#80, `docs/plans/host-delivery-plan.md`):
the manifest, the signed tag `delivery/<host>`, the age-encrypted bundle, and
the host's two stages stay as they are. Only the transport changes, from
`fleetmgr-store` to an OCI registry.

## The decision

- **Bundles go through OCI registries only.** GHCR serves the public fleet.
  A private deployment uses a registry of its own; which one, and running
  it, are in the home hosting plan.
- **`fleetmgr-store` is removed** once the OCI path works. Nothing uses it
  yet, since it was never deployed.
- **The deploy-key method stays** as it is.

## Delivery through GHCR (research of 2026-12-07)

**What works:**
- A public package is pulled with no credential: an anonymous token from
  `ghcr.io/token`, the manifest by tag, the blob by digest (a 307 redirect
  to `pkg-containers.githubusercontent.com`). The host needs no secret.
- "Has it changed" is a `HEAD` of the manifest, reading
  `Docker-Content-Digest`; it plays the ETag's role in the freshness design,
  which checks `not-after` first whatever the answer.
- Custom media types are accepted (a single layer: the age file); 10 GB per
  layer.
- CI pushes with the job's own `GITHUB_TOKEN` (`packages: write`): no stored
  secret.
- No store, VM, tunnel or DMZ to run for delivery, and the self-delivery
  deadlock disappears.

The flow, with the maintainer holding no registry token:

```mermaid
sequenceDiagram
    participant M as Maintainer's machine
    actor U as Users
    participant I as Inventory (private, GitHub Actions)
    participant G as GHCR (public package)
    participant H as Fleet host

    Note over M: fleetmgr deliver
    M->>M: fetch tips, sign the manifest
    M->>I: push tag delivery/#lt;host#gt;
    M->>I: gh workflow run deliver
    Note over I: Actions job on main<br/>GITHUB_TOKEN, packages: write<br/>package role: Write, not Admin
    I->>I: fetch host/#lt;host#gt; branches
    I->>I: check the manifest matches
    I->>I: git bundle, age to the host
    I->>G: push one layer, tag #lt;id#gt;
    Note over G: #lt;owner#gt;/#lt;pkg#gt;:#lt;id#gt;
    U->>I: push user/#lt;u#gt;
    Note over I,G: the same job on a schedule picks the users' pushes up

    Note over H: stage 0: clock gate,<br/>the recorded not-after is checked first
    Note over H: stage 1 (unprivileged)
    H->>G: anonymous token, HEAD manifest
    G-->>H: Docker-Content-Digest
    alt digest unchanged and window open
        H->>H: done
    else digest changed or window closed
        H->>G: GET manifest by digest, check it
        H->>G: GET blob (307 to *.githubusercontent.com, no token sent)
        G-->>H: the age file
        H->>H: hash while streaming, size capped,<br/>decrypt with the host's age identity
        Note over G,H: stage 2 (root): fetch the bundle with fsck into root's own repository,<br/>verify the tag and commits, the manifest's host/id/window/tips,<br/>the rollback records, then mirrors and today's sync and switch
    end
```

**What it costs, and the setup that limits it:**

| Risk | How bad | What to do |
|---|---|---|
| Anyone can list a public package's tags: every host's delivery id and ciphertext can be downloaded | Medium: confidentiality rests on age alone (it always did for anyone who knew an id) | Treat ids as public; pad sizes if host count matters; a post-quantum recipient later (D4) against harvest-now-decrypt-later |
| The package page shows the owner, publish times, per-version download counts, and possibly a linked repository's name and README | Low to medium; the linked private repository would break the rule of no private names in public | Do not link the package to the inventory (no `org.opencontainers.image.source`); create it by a first push, then grant the inventory access under "Manage Actions access"; check the page logged out before making it public; a neutral package name; an owner that suits the workflow's token (open question 1) |
| Public is irreversible; over 5,000 downloads of a version, deleting needs GitHub support | Low | Accept |
| Tags are mutable; there are no immutable tags or retention rules | Availability only: hosts' records refuse an older bundle | Withhold Admin from every token |
| A token that can push can delete if it has Admin | Medium (history and availability) | Give the inventory's Actions the **Write** role only, never Admin. The review confirmed that Write cannot delete; it can still retag, which hosts' records catch |
| The maintainer's push token: GHCR takes only classic PATs, and `write:packages` reaches every package the account can write | High if leaked | Maintainer pushes nothing: CI does every upload; the maintainer signs the manifest, pushes the tag, and starts the workflow (`gh workflow run`, the maintainer's normal `gh` login, not a registry token) |
| GitHub sees hosts' addresses and polling times; free use is "currently free" with a month's notice of change, no documented rate limit | Low | Poll with jitter; another OCI registry is the fallback (open question 3), since `fleetmgr-store` is removed |
| A forged age file (age is public-key: anyone can encrypt to a host) | Integrity holds: the host checks the signed manifest before using anything | Already in the design: stage 1 unprivileged, root re-fetches with fsck |

**The client a host needs** (in stage 1, unprivileged): the anonymous token;
`HEAD` the manifest by tag; if the digest changed, `GET` the manifest by
digest and check its hash; cap the manifest (about 64 KB), require exactly
one layer of the expected media type with a capped size; `GET` the blob,
following the redirect only to `*.githubusercontent.com` and never sending
the token there; hash while streaming; refuse a mismatch.

**Code it needs:** an OCI backend for `fleetmgr deliver` (CI uploads) and for
the host's stage 1 fetch; `conf.fleet.delivery.url` taking an `oci://ghcr.io/
<owner>/<name>` form beside `https://`. The manifest and the bundle stay as they are, and so do the host checks,
except that three of those checks accept only
`https://` today and must learn `oci://` first ("The review's points");
`fleetmgr-store` is removed once the OCI path works ("The decision").

**Docker Hub** is the weaker fallback: 100 anonymous pulls per 6 hours per
address, and CI needs a stored token (OIDC needs a paid plan).

## How pushes and pulls authenticate

The API is the same on every registry. A registry answers an unauthenticated request with `401` and a
`WWW-Authenticate` challenge, of one of two kinds:
- **`Bearer`** (GHCR, and Zot if set up so): the client asks the named token
  service for a short-lived token for `repository:<name>:pull` or
  `repository:<name>:push,pull`, anonymously or with a username and
  password, then retries with that token.
- **`Basic`** (Distribution's htpasswd, Zot's htpasswd): the username and
  password go with each request.

One client handles both and looks credentials up by registry host: for
example `oras-go`, in Go, which also reads Docker-style credential stores
and helpers. Each deployment's hosts point at one registry
(`conf.fleet.delivery.url = "oci://…"`). A push names its registry the same
way, so pushing to GHCR or to the LAN registry is only a different URL and
a different stored credential.

| | Hosts pull | CI pushes | The maintainer pushes |
|---|---|---|---|
| **GHCR** (a public package) | an anonymous token: no credentials on hosts | the workflow's `GITHUB_TOKEN`, with `packages: write`, granted Write under "Manage Actions access"; it dies with the job | a classic PAT with `write:packages` only (no `delete:packages`) and an expiry; fine-grained PATs do not work with GHCR. Better: push to GHCR only from CI |

A LAN registry's rows (Zot, Distribution) are in the home hosting plan.

- **What a pusher may do:** create and update, since each host's tag moves
  with every delivery; never delete.
- **What registry credentials guard:** availability and freshness, not the
  bundles. The content is age-encrypted and the manifest is signed. A
  stolen push credential can at worst retag a host's bundle to an older or
  junk version, which hosts catch (`delivery-behind`, then `rollback`;
  review I8).
- **Where the maintainer's credentials live:** in a credential helper (the
  desktop keyring or `pass`), not in plain text in `~/.docker/config.json`.

## Tests

**Tests need a local registry anyway:** NixOS VM tests cannot reach GHCR.
Distribution, already in nixpkgs, is the easy registry for the test suite,
whichever registry the private deployment uses.

## The review's points (L4 of `docs/plans/home-hosting-review.md`)

- **The first push** needs a classic PAT with `write:packages`, deleted the
  same hour. Then:
  1. "Manage Actions access" gives the inventory's workflows the Write role;
  2. check the package page logged out;
  3. only then make it public (irreversible).
- **Who owns the package:** "a dedicated account that owns only the
  package" conflicts with the workflow's own `GITHUB_TOKEN`, which is
  granted to same-owner repositories only. An organization holding both
  the private inventory and the public package satisfies both.
- **The host side changes after all.** Three checks accept only `https://`
  today:
  - the manifest's `store:` is validated as `https://` (`validStore` in
    `manifest.go`);
  - `fleetmgr-delivery check` compares it with `--store`;
  - `delivery.nix` asserts `https://` on `conf.fleet.delivery.url`.

  All three must learn `oci://` before any host moves, inside `format: 1`.
- **Write cannot delete** (confirmed: deleting needs Admin), but it can
  retag. Hosts' records cover that: `delivery-behind`, then `rollback`
  (review I8). Keep the workflow on first-party actions, pinned by commit.
- **Every host's ciphertext history becomes public and permanent.** Move D4
  (a post-quantum recipient) earlier, and pad sizes.
- **The OCI fetch must not follow redirects blindly:**
  - check that `Location` is `https://`, on a `*.githubusercontent.com`
    host;
  - fetch it without the `Authorization` header.

## Decided (2026-12-12)

1. **The package belongs to the user's own account,** the owner of every
   fleet repository for now. The inventory's workflow, under the same owner,
   can then be granted Write on it ("Manage Actions access").
2. **Security comes first: the strongest widely available encryption.** The
   user's requirement. Today that is age's post-quantum hybrid, ML-KEM-768 +
   X25519 (`age-keygen -pq`), which stays secure as long as either half
   holds. Checked on 2026-12-12: age 1.3.2 makes and uses such keys, and
   sops 3.13.3 encrypts and decrypts to them; sops-nix builds on the same
   sops 3.13.3 and age 1.3.1, so hosts should decrypt them (not yet tried on
   a host). D4 of the host delivery plan moves before the first public
   bundle.
   - Confirmed by the user on 2026-12-12, after weighing a later switch:
     every key moves to post-quantum (hosts, users, recovery, and the
     bundle key).
3. **The enrollment file may travel over SSH** (the user, 2026-12-12), so
   its outgrowing the QR code does not block the move.
4. **The host's screen shows a hash of the enrollment file,** which the
   maintainer's tool checks (2026-12-12). An installer's SSH host key is
   new and unknown, so SSH alone does not show the file came from that
   machine; the screen does.
5. **A key of its own for the bundle, made on every host** (2026-12-12;
   the section below).
6. **The move to post-quantum starts with pi1,** to test remote
   administration and key rotation (2026-12-12). Its plan is
   `docs/plans/post-quantum-keys-plan.md`.

## Post-quantum: what it has to cover

Breaking the bundle's encryption would expose:
- the host's inventory branch, in plain text: its definition, its users,
  its network;
- the secrets branches (`host/<name>`, each `user/<u>`): their files' names,
  keys and recipient lists in plain text, their values still sops-encrypted.

The sops layer is no independent second key, though. Its values are
encrypted to the same host identity as the bundle, and also to each user's
identity and the recovery key. So the attack that matters, recovering an
X25519 private key from its public key (a future quantum computer), opens
both layers at once, and recovering **any** one recipient opens the
secrets. The sops layer only helps if the bundle's encryption fails on its
own, as a bug in one file's handling would. Hence:

- **Every recipient becomes post-quantum:** each host's identity, each
  user's, and the recovery key; the bundle and every sops file are
  encrypted to them.
- **Old ciphertext cannot be upgraded.** A bundle is `git bundle create` of
  whole branches, so it carries their full history: every earlier version of
  every secrets file, encrypted to the recipients of its day. Re-encrypting
  the tips is not enough while older versions of live secrets ride along in
  public bundles (open question 2).
- **Recipients get long:** a post-quantum recipient is 1959 characters
  (X25519: 62). Enrollment files, each sops file's metadata, and the
  installer's QR code (`fleetmgr-identity --qr`) all carry them; the QR code
  was measured ("The QR code", below).
- **Signatures stay Ed25519** (SSH commit and tag signatures). They are not
  exposed to harvest-now-decrypt-later: forging one needs a quantum computer
  at the time, and OpenSSH has no post-quantum signature yet.

## Switching to post-quantum later (checked 2026-12-12)

Asked by the user, who then confirmed decision 2 (post-quantum
everywhere). Kept for the record.

What was checked, with throwaway keys:
- **age refuses to mix** a post-quantum and a classic recipient in one
  file ("incompatible recipients"). A bundle cannot be sealed to the old
  and the new key at once; the switch is a flip, with the host holding
  both identities until the first bundle sealed to the new one arrives
  (`age -d` with both identities opens either).
- **sops accepts the mix:** each recipient gets its own stanza. A secrets
  file is then only as strong as its weakest recipient, so it is switched
  only once its last recipient is post-quantum.
- **fleetmgr's checks already accept post-quantum recipients**
  (`^age1[0-9a-z]+$` in `flows/secrets_users.go` and `lib/secrets-sync.nix`).
  Keys are made with plain `age-keygen` in three places (`setup.go`,
  `user_init.go`, `lib/secrets-sync.nix`), which would take `-pq`.
- **Re-key commands:** `secrets host-rekey` exists; there is no command
  that rotates the recovery key or a user's key. Step 0 needs them either
  way.

What makes later dearer than now is not the mechanics:
- **What was published stays classic.** A public bundle can be pulled and
  kept by anyone, and the Write role cannot delete versions; deleting
  would not help anyway. With one key for both layers, every secret that
  ever rode in a classic bundle must be changed at the switch.
- **More to roll over:** each host, user and the recovery key, and each
  delivery host flipped from afar.

An option between the two (not decided): **the bundle key post-quantum
from the start, the other keys classic for now.**
- Everything on the public registry is post-quantum from the first bundle.
- The bundle key is new anyway, so it needs no migration.
- The enrollment file holds one post-quantum key: 2,280 B, a 166-column
  QR code, which fits.
- sops files stay small, and sops-nix with post-quantum keys (untried on a
  host) can wait.
- Left exposed: the private secrets repository and its history, to a
  future quantum attacker who also gets into it. The later switch of the
  sops layer is ordinary re-keying, plus changing the secrets that matter.

## Tools for post-quantum (checked 2026-12-12)

### The tools themselves: no blocker

| Where                        | age   | sops   | sops-nix's sops-install-secrets |
|------------------------------|-------|--------|---------------------------------|
| flake nixpkgs (26.11)        | 1.3.2 | 3.13.3 | built on sops 3.13.3, age 1.3.1 |
| flake nixpkgs-unstable       | 1.4.0 | 3.13.3 | (same sops-nix)                 |
| the inventory's pin, d289b33 | 1.3.2 | 3.13.3 | the same sops-nix revision      |

- Hosts already run versions that read post-quantum keys, even at the
  current pin, so no host has to update before its secrets move.
- sops-install-secrets copies the host's key file into place and leaves
  the rest to the sops library. The sops binary that was tested is built
  on the same age library (1.3.1), so the test covered the host's path.
  What was not run is a boot with sops-nix (gap 6).
- fleetmgr is wrapped with the flake's own age and sops
  (`tools/fleetmgr/package.nix`), so the maintainer and CI get these
  versions; stage one (`lib/delivery.nix`) and `fleetmgr-secrets-sync` use
  the host's.
- Passed, with throwaway keys:
  - making a key, and reading its recipient;
  - a passphrase-protected identity (`age-keygen -pq | age -p`), as the
    recovery and user identities are kept;
  - sops: encrypt, decrypt, `rotate` from a classic to a post-quantum key
    and between two post-quantum keys (the old key refused after);
  - `.sops.yaml` listing post-quantum recipients, and `updatekeys`;
  - an identity passed in `SOPS_AGE_KEY`, as fleetmgr passes the recovery
    key;
  - one key file holding an old classic key and a new post-quantum one:
    sops and age open files sealed to either.

### Gaps in our code (step 0)

1. **Keys are made classic** in three places, which take `-pq`:
   `lib/secrets-sync.nix` (the host), `flows/setup.go` (recovery),
   `flows/user_init.go` (users).
2. **The QR code breaks the installer.** `fleetmgr-identity --qr` fails
   once the file passes about 2.9 KB, and `lib/apps/os-install.nix` runs
   it under `set -euo pipefail`. With a post-quantum bundle key the
   install stops right after the keys are made. It becomes the SSH copy
   and the screen hash (decisions 3 and 4).
3. **A host cannot move its key in place.** `secrets-sync init` keeps an
   existing `age.key`, and `--force` replaces it at once, which would leave
   sops-nix unable to open the host's files until they are re-keyed. The
   move needs:
   - the new key added beside the old one in `age.key` (tested: works);
   - the enrollment file to record only the new recipient (today
     `age-keygen -y` on such a file prints two lines, which would break
     it);
   - the old key removed once the host's files open with the new one
     alone (secrets-sync already checks that its files open).
4. **No command rotates the recovery key or a user's key.** Only
   `secrets host-rekey` exists.
5. **Nothing reports a classic recipient left behind.** sops accepts the
   mix, so a file with one classic recipient stays weak without a word. A
   check should list such files, and the flows should refuse to add a
   classic recipient once the move is done.
6. **Tests:** nine test files make classic keys, and no VM test boots a
   host with a post-quantum key (sops-nix, `fleetmgr-secrets-sync`, stage
   one).
7. **Display:** four messages print the whole recipient, 1959
   characters; they should shorten it.

### Limits that stay

- **age will not seal one file to a classic and a post-quantum key.** The
  bundle flips from one key to the other, the host holding both meanwhile.
- **No post-quantum hardware keys** (such as `age-plugin-yubikey`). None
  is used. The recovery key stays a passphrase-protected file; that
  protection is symmetric (scrypt), which quantum computers weaken far
  less, given a strong passphrase.
- **Signatures stay Ed25519** (see above).
- **sops files grow** by about 4 KB per recipient, per version.

## A key of its own for the bundle (decided 2026-12-12)

Today one age identity, `age.key`, opens both the bundle and the host's
secrets. The unprivileged first stage, the part that handles what comes
from the registry, is handed that key (`LoadCredential` in
`modules/linux/fleet/delivery.nix`). A flaw in that stage would give away
the key to every secret the host has.

With a second identity used only for the bundle:
- **The first stage gets only the bundle key.** A flaw there exposes the
  plain-text inventory slice and the shape of the secrets files, not their
  values; `age.key` stays with root and sops-nix.
- **The two rotate apart.** A new bundle key needs no re-encryption of the
  secrets repository, and a new secrets key needs no new delivery setup.
- **It does not help against breaking the algorithm itself:** both keys
  would fall to the same attack. That is the post-quantum hybrid's job.

(Corrected 2026-12-12: an earlier draft said the bundle key's public half
would stay out of the secrets repository. It does not: it is recorded in
`enroll` on `host/<name>`, beside the identity's. That costs nothing, since
a public key may be public. What holds is that it is never a recipient of
any sops file, so it cannot open a secret.)

### Nothing secret is handed out

age is public-key encryption. Each host has its own bundle key pair; the
private half is made on the host and never leaves it. CI and the
maintainer only ever use the public half, the recipient, which travels in
the enrollment record as the identity's does today. Neither holds a
private age key, now or after this change: what vouches for a bundle is the
maintainer's signed manifest and signed commits, not its encryption.

Rejected: one shared key for every bundle, held by CI. CI would hold a
secret, every host could read every other host's bundle, and one leak
would open the whole fleet.

### The wiring, step by step

1. **The host makes it.** `fleetmgr-secrets-sync init`
   (`lib/secrets-sync.nix`) makes `bundle.key` beside `age.key`
   (post-quantum, after step 0) and writes `bundle_recipient:` into
   `<host>.enroll`.
   - On every host (decision 5), as `config_deploy_key` is today, so that a
     host that turns delivery on later needs no new trip to it.
2. **It is carried over** like the other keys: `fleetmgr-identity --export`
   adds `bundle_key`, and `init` restores it from an identity document. A
   document without one gets a new key (as `config_deploy_key` does), so
   the record changes and must be recorded again.
3. **The maintainer records it.** The enrollment file reaches the
   maintainer as today (see the QR code below).
   - `fleetmgr secrets host-enroll` and `fleetmgr host enroll` check that
     `bundle_recipient` is an age recipient that differs from
     `age_recipient`.
   - They commit `enroll` on `host/<name>`, signed, as today.
   - The sops files stay encrypted to `age_recipient`, the users and the
     recovery key. The bundle recipient is added to none of them.
4. **CI or the maintainer seals the bundle.** `fleetmgr deliver` (or
   `deliver --ci`) reads `enroll` at the trusted commit of `host/<name>`
   (`flows/deliver_manifest.go`), as today.
   - It keeps the check that `age_recipient` is one `hosts/<name>.yaml` is
     encrypted to, since that shows the record is the current one.
   - It seals with `age -r <bundle_recipient>` instead of the identity's
     recipient.
   - A delivery host whose record has no `bundle_recipient` is skipped,
     with the reason.
   - The content id already includes the recipient, so a new bundle key
     makes a new bundle.
5. **The host opens it.** In `delivery.nix`, stage one's credential becomes
   `bundle.key` instead of `age.key`, and so does the installer's first
   delivery (`lib/apps/os-install.nix`). Stage two, as root, never needed a
   key; sops-nix keeps `age.key`.

### Rotation, a stale record, retirement

- **The bundle key alone:**
  - the host makes a new one and keeps the old as `bundle.key.old`;
  - the maintainer records the new `enroll`, in a commit that changes
    nothing else (no re-encryption);
  - stage one is given both keys until a bundle opens with the new one,
    then the old one is deleted.
- **The secrets key alone:** `host-rekey` as today; bundles keep opening.
- **A record that falls behind** (the host made a bundle key no one
  recorded): stage one cannot open the bundle and the sync says so. The
  host fails closed and nothing leaks.
- **Retirement:** as today; both keys go with the host's state.

### When to build it

No host takes deliveries yet (`fleetmgr-store` was never deployed). If the
key is built before the first host turns delivery on, no host has to be
moved over. It fits step 0, which makes every identity anew anyway.

### The QR code (measured 2026-12-12)

The enrollment file, with throwaway keys and `qrencode`'s lowest error
correction:

| Enrollment file                | Size    | QR code                 |
|--------------------------------|---------|-------------------------|
| today (X25519)                 | 383 B   | 78 columns              |
| post-quantum identity          | 2,280 B | 166 columns             |
| plus a post-quantum bundle key | 4,258 B | too big for any QR code |

Post-quantum public keys are random and do not compress. The file travels
over SSH instead, checked by a hash on the screen (decisions 3 and 4).

## Compressing the bundles (measured 2026-12-12; not suggested)

- **Compression has to come before encryption:** age's output is random, so
  a registry or a later step cannot shrink it.
- **Before encryption there is little to gain:** a git bundle is already
  compressed (zlib per object, deltas between versions). A bundle of this
  repository's `main`, 2.88 MB, shrinks to 97% with `zstd -19` or `xz -9`.
- **What post-quantum adds:** the bundle's own age overhead grows from 216
  B to 1,675 B, nothing next to its contents. Each secrets file grows more:
  a small sops file with 3 recipients went from 2.6 KB to 15.3 KB, about 4
  KB per recipient, mostly random stanzas that do not compress. In a bundle
  that is roughly 12 KB per version of each secrets file in its history,
  which open question 2's choice keeps short or long.
- **A whole-bundle compressor would add a risk:** one compression context
  across a user's own branch, which the user controls, and everything else,
  with bundle sizes public in the registry, is the setting length side
  channels need. Padding (open question 3) would blunt it, at the cost of
  the space saved.
- **Space on GHCR:** storage for public packages is free. What grows is
  old versions, since the Write role cannot delete them.

## Open questions

1. **The fallback if GHCR's free use changes:** another OCI registry, with
   the same client (Docker Hub is the weaker one; a self-hosted registry, as
   in the home hosting plan, the other). The user comes back to it later.
2. **The secrets' history in public bundles** (suggested, for the user to
   choose):
   - rotate every secret value at the switch to post-quantum, so old
     ciphertext protects only dead secrets; or
   - start the secrets branches' history afresh at the switch, and reset
     hosts' rollback records once, so bundles carry nothing older; or
   - make bundles carry only the commits since the host's last accepted
     one, so history never travels in full (the installer's first bundle
     still would).
3. **Padding bundle sizes,** so their sizes do not tell hosts apart.

## Order of work

0. **Post-quantum first, before any bundle is public:** every identity
   (hosts, users, recovery) moves to the hybrid; the secrets are
   re-encrypted; the history question (open question 2) is settled and
   carried out. The code it needs is listed in "Tools for post-quantum"
   (gaps 1–7); the work, starting with pi1, is in
   `docs/plans/post-quantum-keys-plan.md`.
1. **The OCI path,** in `fleetmgr deliver` (push) and the host's stage 1
   (pull).
   - The three `https://`-only checks learn `oci://` (review L4).
   - The fetch handles the registry's token step and redirects safely
     (review L4).
   - It is tested against Distribution in a VM test.
2. **Hosts move** to `oci://` URLs, through a normal fleet update.
3. **`fleetmgr-store` is removed:**
   - its command and its `internal/store` package;
   - its NixOS module and its tests;
   - its runbooks and flows;
   - the book's pages on it.

   The deploy-key method is untouched.

## Related

- `docs/plans/host-delivery-plan.md`: delivery as built, and its reviews
  (`host-delivery-review.md`, `host-delivery-review-2.md`).
- `docs/plans/edge-device-plan.md`: hosting at home, including a private
  deployment's LAN registry.
- `docs/plans/home-hosting-review.md`: the review whose L4 is quoted above.
