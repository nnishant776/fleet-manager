# 7. Signing commits and trusting them

<!-- book:top — written by `fleetmgr docs` from SUMMARY.md and the headings; do not edit -->
[← 6. Networking](networking.md) · [Contents](README.md) · [8. Secrets →](secrets.md)
<!-- /book:top -->

A fleet host builds only commits signed by a key it trusts, and never goes
back to an older one. The maintainer's tools hold themselves to the same
rules, with their own copy of the keys and of the commits they trusted last.
This chapter covers the signers file, signing your commits, those copies, the
tools' own clones, reviewing new commits, and rotating keys. Read it before
[Secrets](secrets.md) and [A private fleet](private-fleet.md), which build on
it.

<!-- book:sections -->
In this chapter:

- [The signers file](#the-signers-file)
- [Signing your commits](#signing-your-commits)
- [Your own copy of the keys](#your-own-copy-of-the-keys)
- [Your own copy of the trusted commits](#your-own-copy-of-the-trusted-commits)
- [The tools' own clones](#the-tools-own-clones)
- [Reviewing new commits](#reviewing-new-commits)
- [Keys in your agent](#keys-in-your-agent)
- [Merging](#merging)
- [Rotating or removing a key](#rotating-or-removing-a-key)
<!-- /book:sections -->

## The signers file

A fleet host refuses to build anything it fetched unless the commit is signed by
a key in `conf.fleet.signing.allowedSignersFile`. This repository keeps that
list in `fleet/allowed_signers`, one key per line:

```
<label> namespaces="git" <key-type> <key>
```

The label is free text. Git does not compare it with the commit's author, so it
does not have to be an email address. The file holds public keys only, and it
is committed so every machine carries it. A host uses it with
`conf.fleet.signing.allowedSignersFile = ../../fleet/allowed_signers;`.

## Signing your commits

To sign your commits to this repository only, run this in the checkout:

```bash
git config gpg.format ssh
git config user.signingKey ~/.ssh/<signing key>.pub   # the private key must be in your agent
git config commit.gpgSign true
git config tag.gpgSign true
git config gpg.ssh.allowedSignersFile ~/.local/state/fleet/repos/github.com/<owner>/<repo>/allowed_signers
```

## Your own copy of the keys

Point git at a copy of the keys kept outside
every checkout, not at the checkout's `fleet/allowed_signers`. A pushed commit
could add a key to that file and be signed with it; after a `git pull`, the
checkout's file would vouch for the very commit that changed it. Hosts are not
fooled this way, because they check against the file of the system they
already run. The `fleetmgr` tool keeps one copy per repository, in
`$XDG_STATE_HOME/fleet/repos/<host>/<owner>/<repo>/` (`~/.local/state` by
default):

- `fleetmgr trust signers --flake <checkout>` shows the checkout's keys with their
  fingerprints, marks yours, and keeps them once you approve. Later, it takes
  a change only through a commit signed by a key already in your copy, and
  shows the keys added and removed first. It also points the checkout's git
  (`gpg.ssh.allowedSignersFile`) at the copy, so that `git verify-commit` there
  checks against it too.
- `fleetmgr setup` makes the copy and points git there, for the configuration
  checkout and the secrets checkout alike.
- Every command that reads a checkout starts by comparing its keys with your
  copy, and warns when they differ. If you expected the change, update the
  repository's trust with `fleetmgr trust signers`.
- `fleetmgr install prep` and `fleetmgr host enroll` check commits against your
  copies. The secrets tools refuse to run while git checks against a file
  inside a checkout.

## Your own copy of the trusted commits

A signed commit is not always a new
one: someone who can push can serve an old signed commit again. `fleetmgr inventory
publish` would then cut every host's branch from it as a new commit signed by
you, which the hosts accept, so your signature would hide the rollback. Hosts
refuse an older commit with their own records; your machine keeps the same, one
per repository and branch, next to the copy of the keys:
`$XDG_STATE_HOME/fleet/repos/<host>/<owner>/<repo>/trusted/<branch>` (a branch
with a `/` is a nested path, such as `trusted/host/laptop1`). The file holds one
line, a full commit hash, and is readable by you only.

- The first time a branch is checked, its tip is accepted and recorded, and the
  tool says so. After that a tip is accepted only when it is the recorded
  commit or follows it. Otherwise the tool stops and names the record, because
  the branch could be an old commit served again. The signature is always
  checked first.
- A tip that passes moves the record to it. After a tool pushes a commit of its
  own, the record moves to what it pushed. A commit that was not pushed moves
  nothing.
- A commit fleetmgr pushes to an inventory, to `main` or to a host's branch, is
  checked against your copy of the inventory's keys first, as hosts check it.
  An unsigned commit, or one signed by a key not in that copy, is not pushed
  and not recorded. For `main` the run stops with `the commit to push, <commit>,
  is not signed by a key you trust (<keys file>), so no host would take it`, and
  names what to run: set `commit.gpgSign` and a `user.signingKey` of yours in
  the checkout, sign the commit with `git -C <checkout> commit --amend -S
  --no-edit`, and run the command again. For a host's branch, `fleetmgr
  inventory publish` stops with `the commit cut for host/<host>, <commit>, is
  not signed by a key you trust`: the checkout's `user.signingKey` must be a key
  of yours in the keys file.
- A fleet-manager commit that is pinned (the one `fleetmgr install prep` takes
  the installer from, or in an inventory's `flake.lock`) must be on the
  trusted line of fleet-manager's `main`: the recorded commit, one before it,
  or one after it, which moves the record. The pin and every commit it brings
  over the previous pin (or else over the recorded commit) must each be signed
  by a key you trust: a signed commit on top does not vouch for unsigned ones
  under it.
- `fleetmgr install prep`, `fleetmgr inventory publish` (`main` and each host's
  branch), `fleetmgr host enroll`, the commands that change a host's or user's
  files in the secrets repository (`fleetmgr host secret`, `fleetmgr secrets …`) and
  `fleetmgr user …` check and record. `host-retire` and `user-retire` remove the
  branch's record.
- If the history was rewritten on purpose, a repository that has a name
  (`fleetmgr repo add`) is reviewed and accepted with `fleetmgr repo sync <name>
  --accept-rewrite <branch>`, described below. For a checkout without a name,
  remove the record file the message names and run the command again: the tip
  you see is then trusted afresh.
- The records go by the address of the clone's `origin`, so a clone of a
  repository on this machine needs a `file://` address
  (`git remote set-url origin file:///path/to/repo.git`). A shallow clone
  cannot tell whether a tip follows the record, and says so: fetch the rest
  with `git fetch --unshallow`.

## The tools' own clones

Checking a checkout you work in is not the same as
checking what the tools read, because you may have edited it. `fleetmgr repo add
<address>` keeps a clone of a repository just for the tools, under
`$XDG_DATA_HOME/fleet/repos/<host>/<owner>/<repo>` (`~/.local/share` by
default), and gives it a name. You never edit it by hand. `--flake <name>` and `--repo
<name>` then mean that clone, and every command that is given a name first
fetches it, takes `main`'s newest commit only if a key you trust signed it and
it follows the commit you trusted last, and leaves the clone there. A path
works too, and is not fetched. `fleetmgr repo list` shows the names,
and the commits you trust.

Run `fleetmgr repo add` three times. Each time it says which repository it adds
next: fleet-manager first, whose address it knows, then your inventory, then
your secrets repository, and asks for the address of the one it needs. You can
also give each address yourself, in the same order:

```
fleetmgr repo add git@github.com:example-org/fleet-manager.git
fleetmgr repo add git@github.com:example-org/inventory.git
fleetmgr repo add git@github.com:example-org/secrets.git --signers-from inventory
```

Each clone is named after the last part of its address, unless you give
`--name`. The secrets repository has no `fleet/allowed_signers`, so its
commits are checked against your inventory's keys, as the hosts check them.
When `fleetmgr repo add` asks for the secrets repository itself, it takes the
inventory's name. With an address you give, `--signers-from` names the
inventory (or fleet-manager, if its own hosts use the secrets), and on a
terminal you are asked if you leave it out. Edit in a checkout of your own. In
the clone only the tools work: they fetch it, and the secrets commands commit
there and push from there, as they do in a checkout. A commit
a command does not push stays in the clone, and the command says how to push
it.

## Reviewing new commits

`fleetmgr repo sync [NAME...]` is how the commits you trust move forward. It
fetches the clone of each repository you name (every one by default), and for
`main`, each host's branch and each user's branch it lists the new commits
since the ones you trusted: date, author, subject, and the key that signed
each. A repository whose keys have their own file is looked at first, because
the others, such as the secrets repository, are checked against its keys. You
are asked "Accept these?", or give `--yes`; then the commits you trust and the
clone move to what you saw, and nothing is written before that. A repository is
refused whole, and nothing is written for it, when a branch went backwards or
was rewritten, when the newest commit of `main` or of a host's branch is not
signed by a key you trust, or when the list of keys changed in a commit that no
key you already trust signed. Every new commit of `main` and of a host's
branch must be signed by a key you trust, not only the newest, because a signed
commit on top does not vouch for the ones under it. If one is not, the
repository is refused; at a terminal, but not with `--yes`, you can accept
them by typing the branch's name. If the history was rewritten on purpose and
you know why, `fleetmgr repo sync <name> --accept-rewrite <branch>` shows the commits
that were dropped and the new ones, and takes the branch once you type its
name; this needs a terminal, even with `--yes`. A user's branch is signed by
the user's own key, which only the encrypted files name, so when it is not
signed by one of your keys it is shown and left alone: the secrets commands
check it against the user's key. Accepting a rewrite of a user's branch drops
its record, and the next secrets command takes the branch afresh after that
check.

## Keys in your agent

While the key is in your agent, any program running as you can sign with it.
`ssh-add -c` makes the agent ask you before each signature, and `ssh-add -t`
removes the key after a set time.

## Merging

Merge pull requests on your own machine and push the result, for example with
`git merge --ff-only`. A forge's merge buttons either drop your signature or
replace it with the forge's own, and the fleet does not trust the forge's key.

## Rotating or removing a key

A host checks a new commit against the file in the configuration it already
runs, not the one it just fetched, so a pushed commit cannot add a key and
approve itself. Rotating a key means adding the new one in a commit signed by a
key already trusted, waiting for the fleet to converge, then removing the old
one. fleetmgr does it in three steps:

1. `fleetmgr signing-key add` makes the new key, unless its file is there: on
   a security key (`--kind hardware`, the default, a touch for every commit),
   or a software key with a passphrase, classic (`software`) or post-quantum
   (`pq`). It adds the key beside the others in the inventory's
   `fleet/allowed_signers`, in a commit signed with your current key. It
   checks that every host reads that file, pushes, publishes each host's
   branch if hosts have their own, and updates your copy of the inventory's
   keys. With `--fleet-manager` and your checkout of fleet-manager, it also
   adds the key to fleet-manager's list, on a branch of its own, and opens a
   pull request for you to merge. Your copy of that list takes the key with
   `fleetmgr repo sync` once you have merged it.
2. `fleetmgr signing-key use` switches your checkouts and the tools' own
   clones to the new key. First it checks that the key signs, that your
   copies of the lists have it, and that every host runs a configuration
   whose list has it, by reading over SSH the commit each host runs. Until
   then a host would refuse your commits, so it changes nothing and names the
   hosts to sync. `--skip-host` leaves out a host that does not sync. That
   host then refuses every new commit until it is switched at its console.
3. `fleetmgr signing-key remove` takes the old key out of both lists the same
   way, once nothing signs with it. It never empties a list.

A lost or stolen key is removed the same way, in a commit signed by a key
still trusted. If it was the key you signed with, add and use another one
first. Do not rely on `valid-before` for that:
Git checks it against the commit's own date, which the signer chooses, so a
stolen key can still sign backdated commits; the option only suits retiring a
key on a planned date.

<!-- book:bottom -->
---

[← 6. Networking](networking.md) · [Contents](README.md) · [8. Secrets →](secrets.md)
<!-- /book:bottom -->
