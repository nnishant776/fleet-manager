# 8. Secrets

<!-- book:top — written by `fleetmgr docs` from SUMMARY.md and the headings; do not edit -->
[← 7. Signing commits and trusting them](signing-and-trust.md) · [Contents](README.md) · [9. A private fleet →](private-fleet.md)
<!-- /book:top -->

How passwords, keys and other secrets reach a host without ever entering
fleet-manager: the secrets repository and its files, who can decrypt what, what
a host does with its secrets, and the rules for working in it. It builds on
[Signing commits and trusting them](signing-and-trust.md). What to do, step by
step, is in [Secrets runbooks](secrets-runbooks.md); the options are under
[`conf.secrets`](configuration.md#confsecrets) in *Configuration reference*.

Secrets never enter fleet-manager, which is public: the ciphertext lives in a
separate **private** repository, with one read-only deploy key for each host
that fetches from the forge, and branch protection where the forge offers it
(GitHub does not, for a private
repository on its free plan). It holds sops ciphertext and nothing else. Each
host has a branch of its own, `host/<name>`, fetches only that one with its
deploy key, verifies the commit signature, and decrypts the files at
activation with sops-nix. A user can have a branch of their own too, which
the hosts that list them read as well.

<!-- book:sections -->
In this chapter:

- [The secrets repository](#the-secrets-repository)
- [Users with a branch of their own](#users-with-a-branch-of-their-own)
- [Trust model](#trust-model)
- [On the host](#on-the-host)
- [Host secrets](#host-secrets)
- [Rules](#rules)
- [The tools](#the-tools)
<!-- /book:sections -->

## The secrets repository

One branch per host, and one per user who changes their own files. `main` holds
only a README and the repository's tooling; no host reads it.

```
main
  README.md
  .gitignore
  .githooks/pre-commit        the commit check that fleetmgr setup installs a reviewed copy of

host/laptop1                  the only branch laptop1 fetches
  hosts/laptop1.yaml          secrets of laptop1, readable by laptop1 + maintainer
  users/alice/laptop1.yaml    alice's secrets on laptop1, readable by laptop1 + maintainer
  enroll                      laptop1's public enrollment record

host/server1
  hosts/server1.yaml
  users/alice/server1.yaml    alice's secrets on server1: a different SSH key, if any
  enroll

user/bob                      bob's own branch; a host reads it only if its hosts/<h>.yaml lists bob
  users/bob/laptop1.yaml      bob's secrets on laptop1, readable by bob + laptop1 + maintainer
  users/bob/server1.yaml      the same for each host bob has an account on
  enroll                      bob's public enrollment record
```

Every file is encrypted to exactly one host plus the maintainer's recovery
recipient, and the file says so in its sops metadata. A file on a user's branch
is encrypted to the user as well. A user with accounts on three hosts has three
files, with three different SSH keys. Losing one host exposes only that host's
files, and the host never has another host's branch on disk, only the branches
of the users its own file lists.

| File | Key | Read when | Written by |
|---|---|---|---|
| `users/<u>/<h>.yaml` | `password` | `accounts.<u>.secrets.password` (default `true`) | `fleetmgr secrets user-password` |
| | `ssh_key`, `ssh_key_pub` | `accounts.<u>.secrets.sshKey = true` | `fleetmgr secrets user-key` |
| | `authorized_keys` | `accounts.<u>.secrets.authorizedKeys = true`; for `support`, `conf.fleet.support.keysFromSecrets = true` | `fleetmgr secrets user-keys`, or `fleetmgr user keys` on a user's own branch |
| | `sudo_keys` | `accounts.<u>.secrets.sudoKeys = true` (privileged accounts only) | the same |
| | `secrets.<name>` | `accounts.<u>.secrets.own = true`, read with `fleetmgr-user-secret <name>` | `fleetmgr user secret` |
| `hosts/<h>.yaml` | `support_password` | `conf.fleet.support.consolePassword = true` | `fleetmgr host secret`, or `sops` by hand |
| | any `<name>` | a module declares `sops.secrets.<name>` | `fleetmgr host secret`, or `sops` by hand |
| | `users` | reserved: the users whose branch the host reads (each with `signing_key` and `age_recipient`) | `fleetmgr secrets user-enroll`, `user-retire` |
| `enroll` | | not read by the host; a record of the identity the branch was made for, from which `fleetmgr host deliver` takes the bundle key to encrypt to | `fleetmgr secrets host-enroll`; on `user/<u>`, `fleetmgr secrets user-enroll` |

`authorized_keys` and `sudo_keys` hold public keys, one per line. On a host
with secrets they are the only place its login and sudo keys can be: keys in the
configuration are a build error there, and sshd does not read
`~/.ssh/authorized_keys`. A change applies at the host's next sync, with no
rebuild.

There is no registry of hosts and no `.sops.yaml`. Each file lists who can
decrypt it in its own sops metadata: the host's age recipient and the
maintainer's recovery recipient, and nobody else. A new file for a host is
encrypted to the same two recipients as `hosts/<host>.yaml`, so a file is
readable by exactly one host plus the maintainer's recovery key. The recovery
recipient is read from `recovery.pub` in the `fleetmgr` folder of
`$XDG_STATE_HOME` (`~/.local/state` when it is unset), which `fleetmgr setup`
writes once, asking for the recovery identity's passphrase. While you move to
a new recovery key, files name both recovery keys until the move ends (see
[Rotating the recovery key](secrets-runbooks.md#rotating-the-recovery-key)).
A host file holds whatever that machine needs; `support_password` is a reserved name. No key of
the host's own is stored there: the host makes its keys itself, and they never
leave it.

A host opts in with `conf.secrets.repo.url`:

```nix
# hosts/laptop1/default.nix
conf.hardware.disk = { enable = true; device = "/dev/nvme0n1"; encrypt = true; volumes.swap.size = "32G"; };
conf.fleet.repo.url = "https://github.com/org/fleet-config.git";
conf.fleet.signing.allowedSignersFile = ../../fleet/allowed_signers;
conf.secrets.repo.url = "git@github.com:example-org/secrets.git";
conf.fleet.support.keysFromSecrets = true;   # support's keys are in its file on the host's branch
conf.users.accounts.alice = { fullName = "Alice"; };   # password from secrets; no SSH key yet
```

The secrets repository is checked against the same signers file, so its
commits, including the ones `fleetmgr secrets` makes, must be signed too. Set up
commit signing in that checkout as well (see
[Signing commits and trusting them](signing-and-trust.md)).

## Users with a branch of their own

A user can have a branch of their own, `user/<name>`, holding their files for
every host they have an account on. A host reads it only when its own file,
`hosts/<host>.yaml`, lists the user under the reserved key `users`, with the
user's SSH signing key and age recipient; the list is encrypted like any other
value, and only the maintainer changes it. A commit on a user's branch is
accepted when it is signed by that user's key or by a key in the signers
file. A user who is not listed has their files on the host's branch, as alice
does here. A user with a branch of their own changes their files themselves,
without the maintainer: they run `fleetmgr user init` once, which makes their age
identity, an SSH signing key and the enrollment file to give the maintainer,
and after that `fleetmgr user password`, `fleetmgr user keys` and `fleetmgr user secret`
change their files on their own branch, sign the commit with their own key and
push it.

## Trust model

| Key | Lives | Can |
|---|---|---|
| Maintainer **recovery identity** (age) | `~/.fleet/recovery.age`, passphrase-encrypted, plus an offline copy | decrypt and re-encrypt every file |
| Maintainer **recovery recipient** (its public half) | `recovery.pub` in the `fleetmgr` folder of `${XDG_STATE_HOME:-~/.local/state}`, written by `fleetmgr setup` | nothing but be encrypted to; lets the tools encrypt without the passphrase |
| Maintainer **signing key** (SSH) | the maintainer's machine, ideally a hardware key | sign commits; hosts accept only commits signed by a key in the `allowed_signers` their configuration comes with |
| User **age identity** | `~/.fleet/user.age`, passphrase-encrypted, on the user's machine; made by `fleetmgr user init` | decrypt that user's files, on their branch, for every host they have an account on |
| User **signing key** (SSH) | `~/.ssh/fleet_user_signing_key`, on the user's machine | sign commits to the user's own branch; a host accepts them because its file lists the key |
| Host **age key** | `/var/lib/fleet/age.key`, on the host only | decrypt that host's files |
| Host **bundle key** | `/var/lib/fleet/bundle.key`, on the host only | decrypt the delivery bundles, in stage one; never a recipient of any secrets file |
| Host **secrets deploy key** (SSH) | `/var/lib/fleet/secrets_deploy_key`, on the host only | *read* the secrets repository (registered read-only); only a host that fetches from the forge has one |
| Host **configuration deploy key** (SSH) | `/var/lib/fleet/config_deploy_key`, on the host only | *read* a private configuration repository (registered read-only there); only a host that fetches it over SSH has one |

Host private keys are generated on the host and never leave it, except through
an explicit `fleetmgr-identity --export` for a reinstall. The maintainer only sees
their public halves, in the host's **enrollment file**, which is also kept on
its branch as `enroll`:

```yaml
version: 1
host: laptop1
created: 2026-10-11T09:00:00Z
age_recipient: age1pq1…
bundle_recipient: age1pq1…
secrets_deploy_pubkey: ssh-ed25519 AAAA… fleet-secrets@laptop1
config_deploy_pubkey: ssh-ed25519 AAAA… fleet-config@laptop1
```

The two deploy keys are optional, and so are their two lines. The file names
a deploy key only for a key the host has. A host that takes deliveries (see
[Delivery](delivery.md)) has none, and its file names only the two age
recipients.

The enrollment file is not secret, but its **integrity** matters: whoever
substitutes their own `age_recipient` receives that host's secrets, and whoever
substitutes the `bundle_recipient` receives its deliveries, which the host then
cannot open. So the installer shows the file's SHA-256 on its own screen, and
`fleetmgr secrets host-enroll`, `secrets host-rekey` and `fleetmgr host new`
refuse a file that does not match it (`--enroll-sha256`); the file itself can
then come any way, on a USB stick or over SSH. `fleetmgr host enroll` copies
it from a running host over SSH, to a host whose key it knows, and compares
the SHA-256 on both ends.

A user's enrollment file (`version`, `user`, `age_recipient`, `signing_key`) is
public too, and its integrity matters in the same way: whoever substitutes their
own `age_recipient` or `signing_key` reads or writes that user's files. Take it
from the user through a channel you trust. A host reads a user's branch only
because its own file, which only the maintainer changes, lists the user, so a
user can touch their own files and no one else's. A commit on `user/<u>` counts
when it is signed by the user's key or by a key in `allowed_signers`.

One limit: a deploy key cannot be limited to a branch on GitHub, so root on a
host that has one could use it to fetch the other branches. It still cannot
decrypt
them, because their files are encrypted to other hosts.

**Post-quantum keys.** Every age key the tools make is post-quantum:
`fleetmgr setup` and `fleetmgr user init` make them with `age-keygen -pq`, and
so does `fleetmgr-secrets-sync init` on a host. Such a key mixes ML-KEM-768
with X25519. A file encrypted to it stays closed even to someone who keeps a
copy until a quantum computer can break X25519. Its recipient starts with
`age1pq1` and is about 2,000 characters long, so messages show only its
start. A new enrollment must name one: `secrets host-enroll`, `host-rekey` and
`user-enroll` refuse a classic key and say how to make a new one.
A host's bundle key must be post-quantum too, and a key of its own: each
command that reads an enrollment file, and `fleetmgr host deliver`, refuses a
`bundle_recipient` that is classic or the same as `age_recipient`. A host
enrolled with a classic key moves to a post-quantum one with
`fleetmgr host rekey` (see [Secrets runbooks](secrets-runbooks.md#day-2-runbooks)).
`fleetmgr host check` notes every file of a host that still names a classic
key, the host's own or another, and a bundle key that is classic. A recovery
identity made before is classic.
`fleetmgr secrets recovery rotate`, then `finish`, move it to a post-quantum one
(see [Rotating the recovery key](secrets-runbooks.md#rotating-the-recovery-key)).

## On the host

Each host has an identity of two keys, and of two more if it fetches from the
forge. All are root-only files in `conf.secrets.statePath`, which is its own
volume (`fleetmgr`), so a rebuild or a manual reinstall that keeps the volume
leaves it alone: an age key (`age.key`) that decrypts, a second age key
(`bundle.key`) that decrypts only the delivery bundles, and, for a host that
fetches from the forge, an SSH secrets deploy key (`secrets_deploy_key`) that
only fetches ciphertext and an SSH configuration deploy key
(`config_deploy_key`) that fetches a private configuration, from an SSH
`conf.fleet.repo.url`. `fleetmgr-secrets-sync init` makes the deploy keys only
when it is given `--deploy-keys`, and only the ones that are missing; without
the flag it makes none and keeps any the host already has. A host that takes
deliveries needs neither. The public halves are `age_recipient`,
`bundle_recipient`, `secrets_deploy_pubkey` and `config_deploy_pubkey` in its
enrollment file, the last two for a key the host has.

The bundle key exists so that stage one, which handles what comes from the
network, never holds `age.key`: a flaw there gives away the bundles and not the
key to all of the host's secrets. No secrets file is encrypted to the bundle
key. Each key can change without the other. A new bundle key needs only the
host's record updated, which `fleetmgr host enroll` does, and nothing in the
secrets re-encrypted; a host gets one when it has none, or with a new identity
at a reinstall, and no command replaces it alone. A new age key, from
`fleetmgr host rekey`, leaves the bundle key alone, or makes one for a host
that has none. See
[Variants](secrets-runbooks.md#variants).

`os-install` erases the whole disk, so it generates new keys, or restores them
with `--identity`. No copy exists anywhere else, so a reinstall either carries
the identity over by hand or re-keys the host.

Each sync fetches the host's branch of the secrets repository into a
temporary repository (with the secrets deploy key when the repository is
reached over SSH; a repository on the machine, such as the mirror a delivery
fills, needs no key, and an SSH fetch without the key stops with exit code
14), verifies the commit signature, checks that the commit
follows the one it accepted last (kept in `<statePath>/accepted/host`), and
reads only this host's files, with no checkout. For each user its file
lists, it fetches the user's branch and checks that its newest commit is
signed by the user or the maintainer, follows the one accepted last
(`accepted/user-<name>`), and holds a file for this host encrypted to exactly
the user, this host and the recovery recipient, with a `password`, if any,
that is a password hash. A user whose branch fails a check
keeps the file the host had, and the others carry on; the problem is listed at
every login, in `fleetmgr-sync-status` and in `fleetmgr host check`, until a good
commit fixes it. The files go into a snapshot in `<statePath>/secrets`, with a
`manifest` saying which commit each file came from, named after the manifest,
so a sync that brings nothing new changes nothing; sops-nix decrypts the
snapshot at activation, and a snapshot that changed while the configuration
did not is activated again. Before building, the sync also refuses a new
configuration that needs a secret the snapshot lacks.

| Path | Owner / mode | Used by |
|---|---|---|
| `/run/secrets-for-users/password/alice` | root, 0400 | Account creation (`hashedPasswordFile`), available before accounts exist |
| `/run/secrets/users/alice/ssh_key` | alice, 0400 | Her SSH client and git signing; only if `secrets.sshKey` is on |
| `/run/secrets/users/alice/ssh_key.pub` | alice, 0400 | For reference |
| `/run/secrets/users/alice/authorized_keys` | alice, 0400 | sshd, as an `AuthorizedKeysFile` with `%u`, so a file admits only its own account; only if `secrets.authorizedKeys` is on (or for support, `fleet.support.keysFromSecrets`). sshd opens it as the account, which is why the file is hers |
| `/run/secrets/users/admin/sudo_keys` | root, 0400 | sudo's SSH-agent check, for that account only; only if `secrets.sudoKeys` is on. Root's, so the account cannot add a key |
| `/run/secrets/users/alice/all` | alice, 0400 | The whole of alice's file, so that she can read what she keeps in it herself, with `fleetmgr-user-secret <name>`; only if `secrets.own` is on |
| `/run/secrets/<host secret>` | per module | Whichever module declared it |

A user's secrets are that user's alone. Every secret read from a file under
`users/<name>/`, whichever module or host declares it, must belong to that
account or to root, with mode 0400, or the host does not build. sops-nix sets
whatever is declared, and its default group is the owner's, which on NixOS is
usually `users`, so 0440 would let every account read it. The names
`users`, `password`, `users/…` and `password/…` are the users' own: a host
secret named so does not build either.

`/run/secrets` is kept in memory, in a ramfs that is never swapped, and rebuilt at every activation and boot, and the key is
deliberately not placed in `~/.ssh`: nothing is copied to disk, and the Home
Manager baseline points SSH and git at the `/run/secrets` path. Anyone with
root on a machine can read what is encrypted to it, which is no more than root
can read from `/etc/shadow` already.

## Host secrets

`hosts/<host>.yaml` starts empty (`{}`) and holds whatever the machine needs.
A module reads key `<name>` from this file by declaring
`sops.secrets."<name>" = { };`. The default file is the host's own, and the
decrypted value appears at `/run/secrets/<name>`. `fleetmgr host secret`
writes that declaration in the host's folder for you.

Secrets can be grouped. A `/` in the name nests it, both in the file and
under `/run/secrets`:

```yaml
hotspot:
  wlu001a2b3c4d5e: …   # sops.secrets."hotspot/wlu001a2b3c4d5e", at /run/secrets/hotspot/wlu001a2b3c4d5e
wifi:
  home: …              # sops.secrets."wifi/home", at /run/secrets/wifi/home
```

With sops directly, the path is `'["hotspot"]["wlu001a2b3c4d5e"]'`. sops
encrypts the values only, so the names of keys and groups stay readable in
the file. A group can't also hold a value of its own.

Names the fleet itself uses, at the top level:

- `support_password`: a yescrypt hash for console login as `support`, read
  when `conf.fleet.support.consolePassword = true`.
- `users`: reserved, the users whose branch the host reads (see the table
  above). Do not set it by hand.

A host secret of your own cannot be named `users` or `password`, nor start with
`users/` or `password/`: those names are taken by the users' secrets.

A secret that every host needs still goes into each host's file separately.
There is deliberately no shared file, because one compromised host would then
expose it for everyone.

How to set one is under
[Host secrets](secrets-runbooks.md#host-secrets) in *Secrets runbooks*.

## Rules

1. **Never commit plaintext.** Files under `hosts/` and `users/` are created by
   `fleetmgr` or edited with `sops`, which re-encrypts on save. The pre-commit
   hook enforces this. Don't bypass it with `--no-verify`.
2. **Sign every commit** on a host branch with a key in the configuration's
   `allowed_signers`. A host verifies the commit at the tip of its branch and
   refuses anything else (sync exit code 11), so one unsigned commit on top
   stops secret updates for that host. On a user's branch a commit is signed
   by the user or by the maintainer; if it is not, the host keeps the user's
   previous file and names the user in its notices. The tools refuse to build on a branch
   whose tip is not signed by a trusted key, or that does not follow the commit
   you trusted last on it (an old commit served again). Do not merge on the forge:
   GitHub's merge buttons drop your signature or replace it with GitHub's own,
   which no host trusts.
3. **Don't touch a host branch with a plain checkout.** The commands work in a
   temporary worktree of the branch and leave the clone on `main`. For a
   manual edit, use `git worktree add` yourself and remove it afterwards.
4. **One change per commit.** The commands commit their own change.
5. **Push the branch after every change.** `fleetmgr host enroll`,
   `fleetmgr host secret`, `fleetmgr secrets user-keys`, `user-enroll` and
   `user-retire` push for you. The other `fleetmgr secrets` commands do not: they
   say so, and you run `git push origin host/<h>` (or `user/<u>`). Hosts pick it
   up on their next sync; nothing is pushed to them.
6. **Keys live in the secrets repository, not in the configuration.** On a host
   with secrets, login and sudo keys go in the account's file. Listing keys in
   the configuration is a build error on that host, by design: one place for
   them.

## The tools

`fleetmgr secrets …` is the maintainer's tool, run in a clone of the secrets
repository, with `--recovery ~/.fleet/recovery.age` for the passphrase-protected
recovery identity. age asks for the passphrase itself. The unlocked identity
stays in the run's memory, and only its `sops` commands get it. On Linux they
get it as a sealed file in memory (`SOPS_AGE_KEY_FILE=/dev/fd/N`), not in
their environment, which `ps eww` would show; on macOS it is `SOPS_AGE_KEY`.
Any program running as you can still open that file through `/proc` while a
`sops` command runs. For a host it has `host-enroll`, `host-rekey`, `host-retire`,
`user-password`, `user-key` and `user-remove`. The clone stays on
`main`: a command for a host works in a temporary worktree of that host's
branch, commits there, and removes the worktree, and it refuses to build on a
branch whose newest commit no trusted key signed. `host-enroll` makes the
branch, or, for a host enrolled with the same identity whose record names no
bundle key or another one, updates the record alone, in a commit
`host-enroll: <host>, its bundle key`, and refuses if the deploy keys are not
the record's. A file that names no deploy keys, where the record names some,
also updates the record alone, in a commit `host-enroll: <host>, its deploy
keys removed`: that is the last step of removing a delivery host's keys. A file
that names deploy keys, where the record names none, does the same in a commit
`host-enroll: <host>, its deploy keys added` (`its bundle key, and its deploy
keys added` with a new bundle key): that is `fleetmgr host enroll <host>
--forge`, which moves a delivery host back to the forge.
`host-rekey` replaces the host's recipient in every file on it,
`user-remove` deletes a user's file from it once nothing on the host needs the
file, and `host-retire` deletes it. None of them pushes; push the branch afterwards with
`git push origin host/laptop1` (`fleetmgr host enroll`, `fleetmgr host secret`, `fleetmgr secrets user-keys`, `user-enroll` and
`user-retire` push for themselves). For a user the host's file lists,
`user-password` and `user-key` (and `fleetmgr secrets user-keys`) work on the user's
branch instead, and `host-rekey` replaces the host's recipient in the user's
files there too. `user-keys` refuses to leave the support account's file
without a login key, which would lock the maintainer out. Two more: `fleetmgr secrets user-enroll <name> --from <name>.enroll` gives a
user a branch of their own, and `fleetmgr secrets user-retire <name>` takes the
user off every host's list. A user with a branch of their own uses `fleetmgr user`
instead, in their own clone of the secrets repository, with their own identity
(`~/.fleet/user.age`, asked for its passphrase) and signing key: `fleetmgr user
init`, `fleetmgr user password [HOST…|--all-hosts]`, `fleetmgr user keys` (the same
flags as `fleetmgr secrets user-keys`), and `fleetmgr user secret set|unset NAME`.
Each fetches the branch, refuses to build on a newest commit that neither their
own key nor a key in their copy of the configuration repository's signers
(`fleetmgr trust signers`, or `--signers FILE`) signed, makes one signed commit with
their key (their git configuration is not touched) and pushes the branch; a
change that changes nothing makes no commit. The commands that encrypt need your recovery
recipient in the cache `fleetmgr setup` fills, and stop with "run fleetmgr setup"
without it. `fleetmgr setup` also installs, in the secrets
clone, a copy of the repository's pre-commit hook, which refuses a file under
`hosts/` or `users/` that is not ciphertext. `fleetmgr-secrets-sync` (`init`,
`sync` and `check`, which the sync and the installer run, and `rekey`, which
`fleetmgr host rekey` runs) and `fleetmgr-identity` are installed on opted-in
hosts. `fleetmgr-identity` prints the host's enrollment file, and with `--sum`
its SHA-256 in groups of four, as the installer shows it; it needs `sudo`,
since the state directory is root's. `sudo fleetmgr-identity --export` prints
the private identity document for a planned reinstall: `version`, `host`, and
the private keys as `age_key`, `bundle_key`, `secrets_deploy_key` and
`config_deploy_key`, each only if the host has it. A host that has no bundle key
yet exports none, and a host that has no deploy keys exports none of them.
`os-install --identity` restores what the document holds, and makes a key it
lacks, such as the bundle key, anew; the deploy keys only for a host that is
not installed with `--delivery`, since a host that takes deliveries has none.
The identity is the document's: a deploy key the state directory has and the
document lacks is not kept. It refuses a `bundle_key` that is not an age key. For a local
test without a hosting service, `nix run .#secrets-harness` stands in for the
secrets repository and the configuration upstream; see
[`tests/secrets/README.md`](../tests/secrets/README.md).

`nix run .#fleetmgr-secrets` is kept as another name for `fleetmgr secrets`, for
what still runs it. It takes `--repo` and `--recovery` before the command, as it
always did, and runs `fleetmgr secrets` with them after it, saying so in one
line. `fleetmgr secrets` asks before it changes anything unless it gets `--yes`,
and takes a password from its own prompt or from `--password-stdin`. The
runbooks use `fleetmgr secrets`.

<!-- book:bottom -->
---

[← 7. Signing commits and trusting them](signing-and-trust.md) · [Contents](README.md) · [9. A private fleet →](private-fleet.md)
<!-- /book:bottom -->
