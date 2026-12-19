# 14. Delivery runbook

<!-- book:top — written by `fleetmgr docs` from SUMMARY.md and the headings; do not edit -->
[← 13. Secrets runbooks](secrets-runbooks.md) · [Contents](README.md) · [15. How fleetmgr is built →](fleetmgr-architecture.md)
<!-- /book:top -->

How to set up delivery from start to end, and to run it afterwards: the
registry's package, the inventory's forge settings and workflow, giving a
host its registry address, moving it back and retiring it, the weekly renewal,
and what `host check` shows. The examples use the hosts `desk1` and `laptop3`,
the registry `ghcr.io`, and the repositories `example-org/inventory` and
`example-org/secrets`. Use your own names. What delivery is, and how it keeps a
host safe, is in [Delivery: hosts that fetch from a registry](delivery.md), and
the exact formats, rules and failures are in
[How delivery works inside](delivery-internals.md).

The steps assume the least a forge offers: a private inventory repository with
no deployment environments. Where your forge offers environments, or the
inventory is public, the text says so. The exact steps are shown for GitHub, in
labelled examples.

Delivery is optional, and a host without it is not touched. Do the parts in
this order. The package, the forge settings and the workflow need no host at all, and
nothing changes for a host until you move it in
[Moving a host to delivery](#moving-a-host-to-delivery).

<!-- book:sections -->
In this chapter:

- [Before you start](#before-you-start)
- [The registry package](#the-registry-package)
- [Forge settings for the inventory](#forge-settings-for-the-inventory)
- [The workflow](#the-workflow)
- [Moving a host to delivery](#moving-a-host-to-delivery)
- [Moving a host to another registry](#moving-a-host-to-another-registry)
- [Delivering and renewing](#delivering-and-renewing)
- [Pruning the registry](#pruning-the-registry)
- [When the registry is down](#when-the-registry-is-down)
- [Moving a host back](#moving-a-host-back)
- [Retiring a host](#retiring-a-host)
- [What host check shows](#what-host-check-shows)
- [A host without a bundle key](#a-host-without-a-bundle-key)
- [When something is wrong](#when-something-is-wrong)
<!-- /book:sections -->

## Before you start

- **A registry** that hosts can read without a credential (anonymous reads
  over `https://`), and a way for CI to push to it.
  [The registry package](#the-registry-package) sets one up, with `ghcr.io` as
  the worked example.
- **A forge token, for a registry that only the inventory's workflow can push
  to** (`ghcr.io` is one). Your run starts the inventory's workflow through the
  forge's API, with a token that may run the inventory's workflows in
  `FLEETMGR_FORGE_TOKEN`. fleetmgr starts the workflow for an inventory whose
  origin is on github.com, where `export FLEETMGR_FORGE_TOKEN=$(gh auth token)`
  takes the token of `gh`'s login. Without the token, the hosts at such a
  registry are skipped, and the run names the workflow's page, where you start
  it by hand. For an inventory with its origin elsewhere, set
  `FLEETMGR_REGISTRY_USERNAME` and `FLEETMGR_REGISTRY_PASSWORD` to push from
  your run.
- **An inventory with host branches.** A host's file holds its own branch,
  `host/<name>`, so `hostBranches = true` in `lib.mkFleet`, as in
  [A private fleet](private-fleet.md). The runner of the workflow below
  needs the apps of your inventory on `x86_64-linux`, so list it in
  `extraSystems` if no host of yours is one.
- **A fleet-manager new enough to know `conf.fleet.delivery`,** pinned in the
  inventory. To install a host from its registry, one whose `bootstrap` carries the
  line `# delivery-installs: 1`, which install prep checks. If it is not new
  enough, run `fleetmgr inventory pin --publish` first.
- **Your own machine set up as the maintainer's** with `fleetmgr setup`: a
  signing key that is in `fleet/allowed_signers` and in your agent, and the
  tools' own clones of the inventory and the secrets repository, named
  `inventory` and `secrets` below
  ([The tools' own clones](signing-and-trust.md#the-tools-own-clones)).
  `fleetmgr doctor` checks that `git`, `nix`, `age` and `ssh-keygen` are
  there.
- **Hosts that are enrolled** in the secrets, with a recipient on file, as in
  [Onboarding a machine](secrets-runbooks.md#onboarding-a-machine). A host
  needs `conf.secrets.repo.url` and `conf.fleet.repo.url`, which a private
  fleet host has.

## The registry package

The hosts read a package at the registry without a credential, and the
inventory's workflow writes to it. Set it up in this order. The order matters:
a registry that lets anyone read the package makes its versions public, so plan
for that before the first push. Some registries cannot make a public package
private again; `ghcr.io` cannot. The steps for `ghcr.io` follow the list.

1. **Choose the owner and the name.** An organization that holds both the
   private inventory and the package is simplest. Give the package a neutral
   name, such as `example-org/fleet-delivery`, with no word from your
   private repositories in it.
2. **The first push, by hand, with a short-lived credential.** A package is
   made by its first push. Use a credential that can push packages and do
   nothing else, valid for as short a time as the registry allows, and
   **delete it the same hour**. Push any small file as the first version,
   tagged `init`, with [`oras`](https://oras.land) or `docker`. The version
   `init` stays, and is readable by anyone once the package is, until you
   delete it in the package's settings. Do not set
   `org.opencontainers.image.source` or any label that names a repository: a
   registry that links a package to the repository a label names would show the
   private inventory on the package's page (`ghcr.io` does). Instead of this
   step you can run `fleetmgr host deliver` for a host with
   `FLEETMGR_REGISTRY_USERNAME` and `FLEETMGR_REGISTRY_PASSWORD` set to your
   user name and the credential, which makes the package with a real delivery.
3. **Let the inventory's workflow push to it.** The workflow pushes with the
   job's own credential, so the registry must accept that credential for this
   package. Do this before the first workflow run, and do not skip it.
4. **Check the package page logged out.** Open it in a private window. It
   must show no link to the private inventory, no repository name and no
   README that names one. A registry's page typically shows the owner, the
   times a version was published, and the download counts.
5. **Only then make it public,** readable without a credential, where the
   registry has such a setting. Check first whether that can be undone, and who
   can delete versions afterwards. Do not point a host at the package before
   this step: until the registry serves it without a credential, the host
   cannot read it, and is `unreachable` with no notice.
6. **Delete the credential you made in step 2,** if the hour is not up.

**On ghcr.io:**

- Step 2: `ghcr.io` takes only classic personal access tokens, so create one
  that can push packages and do nothing else, with the shortest expiry. For
  example:

  ```bash
  oras login ghcr.io
  oras push ghcr.io/example-org/fleet-delivery:init README.txt
  oras logout ghcr.io
  ```

  The login keeps the token in a file, so log out at once.
- Step 3: on the package's page, Package settings, Manage Actions access, add
  the inventory repository, so that its workflows can push versions. A package
  first pushed from the command line is not connected to any repository, and a
  workflow's token cannot push to it until you add one.
- Step 5: Package settings, Danger Zone. This cannot be undone, and a version
  with more than 5,000 downloads can be deleted only by GitHub's support. An
  organization may forbid public packages, and the step then fails: ask an
  owner of the organization.
- Step 6: delete the personal access token.

The secrets repository's read-only deploy key for CI is set up under
[Forge settings for the inventory](#forge-settings-for-the-inventory). At
`ghcr.io` the job pushes with its own credential, so the workflow needs no other
secret for the registry, and a host needs no registry credential at all. For
any other registry, see **A registry other than ghcr.io** below.

Then point a host at it, with `conf.fleet.delivery.url =
"oci://ghcr.io/example-org/fleet-delivery"`, as in
[Moving a host to delivery](#moving-a-host-to-delivery). Where a registry
redirects downloads to another host, `conf.fleet.delivery.blobHosts` must list
that host. The default knows the redirect host of `ghcr.io`, so for `ghcr.io`
you set nothing.

**Old versions.** Every renewal and change adds a version, and retiring a host
leaves its last one in the package. They are readable by anyone, and only their
host's key opens them. `fleetmgr registry prune` deletes those no host takes,
as in [Pruning the registry](#pruning-the-registry).

**A registry other than ghcr.io.** Set `FLEETMGR_REGISTRY_USERNAME` and
`FLEETMGR_REGISTRY_PASSWORD` where `fleetmgr host deliver` runs, and `host deliver`
uploads to it directly. The credentials are read from the environment only, and
go to every registry the run pushes to, `ghcr.io` included. Set them only for
a run whose hosts are all at that registry. The run says
`<registry>: pushing with the credentials in FLEETMGR_REGISTRY_USERNAME and
FLEETMGR_REGISTRY_PASSWORD`. In CI (`--ci`), fleetmgr pushes to `ghcr.io` with
the job's `GITHUB_ACTOR` and `GITHUB_TOKEN`, and to any other registry with
`FLEETMGR_REGISTRY_USERNAME` and `FLEETMGR_REGISTRY_PASSWORD`. Such a registry
needs, in this order:

- **Anonymous reads.** A host sends no credential. A registry that asks for a
  password is `unreachable` to it.
- **A token service on its own host and port,** if it has one, over
  `https://`. A registry whose token service is elsewhere, such as a separate
  auth host, is refused with `reason=token`.
- **A TLS certificate the hosts trust.** A host uses `https://` only.
- **Blob hosts.** One that redirects downloads to another host needs
  `conf.fleet.delivery.blobHosts` set to that host. The installer has no host
  configuration, so it takes only the default list for the registry. The
  default is known for `ghcr.io` only and is empty for any other registry: such
  a registry that redirects cannot install a host until its blob host is in
  `lib/delivery-oci.nix`.
- **A way for CI to push, or no CI for its hosts.** The example workflow
  passes no credentials for it, so `host deliver --ci` fails such a host with `no
  credentials to push to <registry>: …`, and the scheduled job fails with exit
  status 1. CI pushes to it only if the workflow passes
  `FLEETMGR_REGISTRY_USERNAME` and `FLEETMGR_REGISTRY_PASSWORD` as secrets and
  its runner can reach it. Otherwise leave such hosts out of CI, and run
  `fleetmgr host deliver` yourself after each push of a user's branch.

## Forge settings for the inventory

The workflow needs three things of the forge: a read-only deploy key on the
secrets repository, that key stored as the inventory's CI secret
`SECRETS_DEPLOY_KEY`, and CI time for its schedule. Where the forge offers
deployment environments, the key can be kept in one. The exact steps are shown
for GitHub, under **On GitHub**.

**Without deployment environments.** Where the inventory's forge offers no
environments for a private repository (on GitHub, the free plan offers none),
the job runs in none. The deploy key is then a repository secret, which any
workflow on any branch of the inventory can read. That is a smaller guard than
an environment's, but it is enough here: only you can push to the inventory,
the key is read-only and opens a repository of ciphertext, and only the
inventory's workflows can push to the package.

**The deploy key of the secrets repository,** a new key for CI alone,
read-only, and not one of any host's. Make the key, register its public half read-only as
a deploy key on the secrets repository, store its private half as the
inventory's CI secret `SECRETS_DEPLOY_KEY`, and delete both files.

On GitHub:

```bash
ssh-keygen -t ed25519 -N "" -C "inventory CI, delivery" -f deliver_key
gh repo deploy-key add deliver_key.pub --repo example-org/secrets --title "inventory CI, delivery"
gh secret set SECRETS_DEPLOY_KEY --repo example-org/inventory < deliver_key
shred -u deliver_key deliver_key.pub
```

`deploy-key add` makes a read-only key unless it is given `--allow-write`.

**CI minutes.** A forge may meter CI time. The workflow runs every 3 hours, 8
times a day and about 240 times a month, and each run, with Nix set up,
`fleetmgr` fetched and the uploads made, takes a few minutes. Each
`fleetmgr host deliver` that leaves a push to the workflow starts one more run,
a few minutes each, and so does each weekly renewal. Every 15 minutes would be
about 2,900 runs. Hosts sync once a day, so 3 hours of delay loses nothing. For a
change that cannot wait, run `fleetmgr host deliver` yourself, then
`fleetmgr host sync desk1`, as in
[Moving a host to delivery](#moving-a-host-to-delivery). Check your forge's
allowance and its usage page. On GitHub Free, a private repository has 2,000
minutes a month, so 240 runs at 3 minutes use about 720 of them, and every 15
minutes would pass the allowance on its own. GitHub's billing page shows the
minutes used.

**Where deployment environments are available: the environment `delivery`.**
The deploy key can be kept in an environment that only `main` may use, so that
no other workflow reads it. On GitHub, environments, with their secrets and
branch rules, are available for public repositories, and for private ones on
the Pro, Team and Enterprise plans. There, in the inventory's repository:
Settings, Environments, New environment, named `delivery`. Under Deployment
branches and tags, choose Selected branches and tags, then Add deployment
branch or tag rule, type Branch, name `main`. The same by `gh`:

```bash
echo '{"deployment_branch_policy":{"protected_branches":false,"custom_branch_policies":true}}' |
  gh api --method PUT repos/example-org/inventory/environments/delivery --input -
gh api --method POST repos/example-org/inventory/environments/delivery/deployment-branch-policies \
  -f name=main -f type=branch
```

Then set the key in the environment instead of the repository, with
`gh secret set SECRETS_DEPLOY_KEY --env delivery --repo example-org/inventory < deliver_key`,
which only the workflow's job in that environment, on `main`, reads. Add
`environment: delivery` to the workflow's job, as its comments say. The
schedule can be shorter there too, where CI time is not metered.

## The workflow

Copy [`examples/deliver.yml`](examples/deliver.yml), as `deliver.yml`, into the
inventory's CI workflow directory (on GitHub, `.github/workflows/deliver.yml`),
change `SECRETS_REPO` to your secrets repository, and commit and push it to
`main` as any signed commit. What it does:

- Its triggers are `schedule`, every 3 hours, and `workflow_dispatch`, the
  manual trigger. Nothing else may start it. A scheduled run can be late when
  the forge's runners are busy.
- It has `permissions: contents: read` at the top and, on the one job,
  `packages: write`, which lets the job's own `GITHUB_TOKEN` push to the
  package. In CI, fleetmgr pushes to `ghcr.io` with that `GITHUB_TOKEN` and the
  job's `GITHUB_ACTOR`, and to any other registry with
  `FLEETMGR_REGISTRY_USERNAME` and `FLEETMGR_REGISTRY_PASSWORD`, which the
  example workflow does not pass (see **A registry other than ghcr.io** in
  [The registry package](#the-registry-package)). The step that runs
  `fleetmgr host deliver` gets `GITHUB_TOKEN` in its environment, and Actions
  sets `GITHUB_ACTOR`. The checkout also keeps that token in `.git/config` for
  `git fetch origin`, so every later step can read it, and it can push to the
  package: that is one reason every action is pinned to a commit. The job runs
  on a hosted runner, in no environment. Where the forge offers environments,
  its comments tell how to run the job in the environment `delivery`. Its only
  actions are `actions/checkout` and `cachix/install-nix-action`, pinned by
  commit as fleet-manager's own are.
- It sets up ssh for the deploy key with `IdentitiesOnly=yes`,
  `BatchMode=yes` and the forge's published ssh host keys. For GitHub, those
  are the keys of `lib/forge-host-keys.nix`; for another forge, they are the
  keys set as `forge.sshHostKeys` in `lib.mkFleet`. Update them if the forge
  changes them.
- It runs `nix run .#fleetmgr -- host deliver --all --ci --flake . --repo <the
  secrets clone>`: the fleetmgr of your inventory's own pin, so CI runs the
  code the hosts run. It signs nothing and asks nothing.
- **Exit status 2 does not fail the job.** It means a host was skipped. When
  its manifest names older commits than the branches now have, that is
  routine after you push a branch: your next `fleetmgr host deliver` signs a new
  manifest. When its enrollment record names no bundle key, it is not: see
  [A host without a bundle key](#a-host-without-a-bundle-key). The
  job's log has a line for each host skipped, with the reason. Status 1, an
  error, fails the job.

You do not wait for the schedule: `fleetmgr host deliver`
signs the manifests and pushes their tags. If the registry asks for
credentials your run does not have (`ghcr.io` does), it starts the workflow,
`deliver.yml`, itself through the forge's API, and the workflow does the upload.
fleetmgr starts the workflow for an inventory whose origin is on github.com.
For an inventory elsewhere it skips such hosts, with `the inventory's origin,
<origin>, is not a repository on github.com, where the workflow runs; set
FLEETMGR_REGISTRY_USERNAME and FLEETMGR_REGISTRY_PASSWORD to push from here`.
So the
workflow runs every 3 hours, and when your `fleetmgr host deliver` starts it. It
pushes each delivery host's bundle that changed: after a user's push, or under
a manifest you just signed, first versions included. This needs the token, as under
[Before you start](#before-you-start). The workflow works from `main` on
origin, so push first. For each such host the run prints
`desk1: left to the inventory's workflow, started on example-org/inventory`
and exits 0: the push is not done yet.
The workflow's page,
`https://github.com/example-org/inventory/actions/workflows/deliver.yml`,
shows whether it was. Without the token, or when the forge refuses the call, the
host is skipped, the run exits with status 2, and it says why and names that
page, where the button that runs a workflow by hand (on GitHub, **Run
workflow**) on `main` starts it. At an open registry, or with
`FLEETMGR_REGISTRY_USERNAME` and `FLEETMGR_REGISTRY_PASSWORD` set, `host deliver`
uploads itself.

Run the workflow once by hand from the forge's CI page, on `main`; on GitHub:
Actions, deliver, Run workflow. With no delivery host yet it says so and
succeeds. If the registry refuses it, check that the workflow's credential may
push to the package ([The registry package](#the-registry-package); at
`ghcr.io`, the package's Manage Actions access).

## Moving a host to delivery

**The fleet's registry.** Name the registry once, in the inventory's flake, as
`deliveryUrl` in `lib.mkFleet`, next to `hostBranches`:

```nix
fleet-manager.lib.mkFleet {
  # ...
  hostBranches = true;
  deliveryUrl = "oci://ghcr.io/example-org/fleet-delivery";
}
```

Its default is `null`: no registry. Every host that sets
`conf.fleet.delivery.id` and no `conf.fleet.delivery.url` of its own takes
this address as its url, so the host's own files then need only the id. A host
with no id gets no url and takes no deliveries. A host that sets its own
`conf.fleet.delivery.url` keeps it: this is the per-host override, so that
hosts can take their deliveries from different registries. Changing the
address a host has, its own url or `deliveryUrl` for every host that inherits
it, moves the host to another registry: see
[Moving a host to another registry](#moving-a-host-to-another-registry). A
host that sets an id and has no
registry at all, no url of its own and no `deliveryUrl`, does not evaluate:

```text
conf.fleet.delivery.id is set but no registry is: set conf.fleet.delivery.url,
or deliveryUrl in the inventory's lib.mkFleet, which a host with an id takes.
```

Set `deliveryUrl` before you run the commands below. `fleetmgr` reads it from
the inventory: it is part of the `fleetLayout` that `lib.mkFleet` gives it.

**The commands set a host up for deliveries by default.** Every host that
`host new`, `host enroll` and `host adopt` set up has secrets, so each takes
its bundles from the fleet's registry unless you say otherwise:

| The host is | Run |
|---|---|
| New | `fleetmgr host new desk1 --flake inventory --repo secrets` and its other flags |
| In the inventory, and running | `fleetmgr host enroll desk1 --flake inventory --repo secrets` |
| A running NixOS machine the inventory does not have | `fleetmgr host adopt desk1 --flake inventory --repo secrets` and its other flags |

The choices, the same for the three:

- **No flag:** the fleet's registry, `deliveryUrl`. The host's files set only
  its id, a new random one (`--delivery-id` gives an id of your own).
- **`--delivery <oci address>`:** that registry. The url and the id are written
  into the host's files. If the address is the one `deliveryUrl` has, only the
  id is written. Give it when the host is to take its deliveries from a
  registry other than the fleet's.
- **`--forge`:** the last resort. The host is put on the forge, with deploy
  keys made and registered. It cannot be given with `--delivery` or
  `--delivery-id`. It is also how a host stays on the forge: without it,
  `host enroll` on a running host that fetches from the forge moves it to the
  fleet's registry, and removes its deploy keys at the end. Moving a host back
  is [below](#moving-a-host-back).
- **Neither, and the inventory has no `deliveryUrl`:** the run stops before it
  changes anything, and says `the inventory's lib.mkFleet sets no deliveryUrl,
  so there is no registry for the host to take its configuration from: set
  deliveryUrl there, name a registry with --delivery, or, as the last resort,
  put the host on the forge, with deploy keys, with --forge`.

`host enroll` on a host whose definition already gives it a registry, its own
url or the fleet's through its id, writes nothing: it only reads the inventory,
which need not be clean. `--delivery` naming another registry than the host
has moves the host there, as under
[Moving a host to another registry](#moving-a-host-to-another-registry).

A run that goes on from a folder an earlier run wrote must ask for what the
folder says. A folder with no registry needs `--forge` again, a folder with a
registry refuses `--forge`, and a folder with an explicit url other than the
fleet's needs `--delivery <that url>` again.

**A host that already runs** is moved with the command in the table above. The
file is encrypted to the host's bundle key, so `host enroll` runs the host's
own `fleetmgr-secrets-sync init`, which makes the key, and copies the
enrollment file here. The run records the `bundle_recipient` and gives the host
its id, which takes the fleet's address. It logs in as the host's admin
account; on a host whose only account with sudo is `support`, give `--admin
support`, and, for a key on a security key, `--key` with its `.pub`, which your
agent holds ([The admin login](how-it-works.md#reaching-a-host)). When the
enrollment file names no bundle key, the run stops, and the message says what
to run: see [A host without a bundle key](#a-host-without-a-bundle-key).

Each command in the table:

1. makes the host's id, 32 random hexadecimal digits, and writes it into the
   host's definition: as `conf.fleet.delivery.id` alone for the fleet's
   registry, or with the registry address as `conf.fleet.delivery` for
   another one, given with `--delivery`. `--delivery-id` gives an id of your
   own. `host new` and `host adopt` write it into the `conf.nix` they write,
   inside `conf.fleet`:

   ```nix
         # It takes its configuration and secrets from the fleet's registry,
         # deliveryUrl in the inventory's lib.mkFleet, as one file encrypted to it,
         # instead of from the forge, and needs no deploy keys: this is its id there.
         delivery = {
           id = "0123456789abcdef0123456789abcdef";
         };
   ```

   `host enroll`, whose host the inventory has already, writes `delivery.nix`
   beside the definition, shows it, commits it, pushes `main` and publishes the
   host's branch:

   ```nix
   # desk1 takes its configuration and secrets from the fleet's registry,
   # deliveryUrl in the inventory's lib.mkFleet, as one file encrypted to it,
   # instead of from the forge: this is its id there. Written by fleetmgr host enroll.
   # Without this file it fetches from the forge again, which needs its deploy
   # keys: a host that has none gets them made and registered first.
   { ... }:
   {
     conf.fleet.delivery.id = "0123456789abcdef0123456789abcdef";
   }
   ```

   With `--delivery` naming another registry, `delivery.nix` holds a
   `conf.fleet.delivery = { url = ...; id = ...; };` block instead. The
   commit says that desk1 fetches its configuration and secrets from the
   fleet's registry, with its url, as one file encrypted to it, instead of
   from the forge, and that any deploy keys it has stay until it has taken a
   delivery;
2. enrolls the host's secrets. A host that does not have deploy keys has none
   registered: `host new` and `host adopt` make none without `--forge`, and
   the register steps say `it has no deploy key: it takes its secrets from its
   deliveries` and `it has no configuration key: it takes its configuration
   from its deliveries`. A running host that has its keys keeps them
   registered until the end of the run, below;
3. then runs `fleetmgr host deliver desk1`, which signs the manifest, the tag
   `delivery/desk1`, and pushes it. When your run has no credentials for the
   registry (`ghcr.io` is one), it then starts the workflow, which pushes the
   host's first file a few minutes later: you see
   `desk1: left to the inventory's workflow, started on example-org/inventory`.
   With the registry's credentials set, `host deliver` pushes the
   file itself, and you see `desk1: delivered 1 66317`: version 1, and its
   size in bytes. Every file is at least 64 KiB, padded.

Then:

- **A new host** is installed from its file. The install line that `host new`
  shows, and that `fleetmgr install prep desk1` prints again, has the registry address,
  the id and the SHA-256 of your signers file after the host's name. The
  installer shows the path and the SHA-256 of the host's enrollment file, which
  `host new` asks for with the file, and takes the host's file from the
  registry once `host new` has enrolled the host and delivered it. See
  [Installing a machine](installing.md).
- **A running host** takes the change at the sync `host enroll` runs at its
  end, over the forge, since it still runs its configuration from
  there. From the sync after that it asks the registry only. A host that has
  deploy keys then loses them, as described next. With `--sync false` the run
  ends before that, and the keys stay: `fleetmgr host sync desk1 --flake
  inventory` hurries the change, and a later `fleetmgr host enroll desk1`
  proves it and removes the keys.

Check it: `fleetmgr host sync desk1`, then
`fleetmgr host check desk1 --flake inventory`.

The host's records of what it accepted stay as they are, since the commits are
the same ones. A user who pushes to their branch of the secrets repository is
delivered by CI within 3 hours; the host takes it at its next
sync.

**Its deploy keys.** A running host that fetched from the forge has two deploy
keys, which still work once it takes deliveries: root on it could fetch the
whole inventory and every branch of the secrets repository with them. So the
last steps of `host enroll` and `host adopt` remove them, once the host is
shown to take its deliveries. Until then they stay.

The step `Prove desk1 takes its deliveries` reads the host as support. It
checks that `/etc/nixos` fetches from the host's delivery mirror; that the
delivery it took last is the one `delivery/desk1` names, and, from the
registry, the registry's newest file; that its syncs took that delivery's
commits; and that its sync has no notice. [The proof, and the removal](delivery-internals.md#the-proof-and-the-removal)
says what each check reads.

Where the inventory's workflow pushes the file, it comes a few minutes after
the manifest. Until the registry has it, the step asks every 30 seconds, for
up to 20 minutes, with a line each time, such as `after 30
seconds: no version yet`. Once the file is there, it syncs the host once and
looks again. Whatever still does not hold is listed, and the run stops:
`the deploy keys stay until desk1 has taken a delivery: run fleetmgr host
enroll desk1 again`. Nothing is removed. `fleetmgr host check desk1` shows a
notice the host has. Mend what is wrong, then run the same command again: the
steps that are done are skipped, so it goes straight to the proof.

The step `Remove desk1's deploy keys` lists the keys by fingerprint and asks
first, unless `--yes` is given. Then, in this order:

1. it deletes each key where it is registered: on the secrets repository, and
   on the configuration repository when the host reaches it over SSH. Through
   the forge's API, with the token in `FLEETMGR_FORGE_TOKEN`, it finds the key
   by the key itself, deletes it by its id, and checks it is gone. Without the
   token, it names the repository and the key's fingerprint, for you to delete
   it under Settings → Deploy keys, and waits for you. This is what ends the
   keys' access;
2. it deletes `/var/lib/fleet/secrets_deploy_key` and `config_deploy_key`, and
   their `.pub` files, on the host;
3. it runs `fleetmgr-secrets-sync init` on the host without `--deploy-keys`,
   which writes the enrollment file without them, copies it here, checks its
   SHA-256 on both ends, and checks it names the same age key and bundle key
   as before;
4. `fleetmgr secrets host-enroll` updates the record on `host/desk1`, in a
   commit of its own, `host-enroll: desk1, its deploy keys removed`, and it is
   pushed;
5. `fleetmgr host deliver desk1` delivers the host again, since its secrets
   branch moved. The host takes that delivery at its next sync, without keys.

A run that stops halfway is finished by the next: each part is skipped when it
is done. `fleetmgr host check desk1` notes deploy key files left on a host that
takes deliveries, and names `host enroll` to remove them. Once a host's
definition has a registry, `host enroll` takes it from there, so
`fleetmgr host enroll desk1` needs no flag.

**By hand.** The tools write nothing you cannot write. Set
`conf.fleet.delivery = { url = "oci://ghcr.io/example-org/fleet-delivery"; id = "<id>"; };` in
the host's definition, with an id from `openssl rand -hex 16` that nothing else
uses, commit it signed, push `main`, and run
`fleetmgr inventory publish --flake inventory --repo secrets`. Publish pushes the
host's branch, then does what `host deliver` does for every host that has a registry address.

## Moving a host to another registry

A host fetches only from the registry its running configuration names, and
refuses a manifest that names another (`its manifest names another registry`).
So the commit that gives it a new registry can reach it only from its old one.
`fleetmgr host enroll` makes the move in that order. The host keeps its id.

**One host.** To move desk1 from the registry it has to another:

```sh
fleetmgr host enroll desk1 --flake inventory --repo secrets \
  --delivery oci://registry2.example.org/example-org/fleet
```

The run:

1. In the step "Write desk1's registry into the inventory" it changes
   `conf.fleet.delivery.url` where desk1's files set it. For a host that takes
   the fleet's registry, it adds the url beside the id. When the new address is
   the fleet's `deliveryUrl`, it takes the url out instead, and the host takes
   the fleet's. It shows each file as it becomes, and asks. It checks that the
   host evaluates with the new address and the same id, and commits
   `feat(hosts): desk1 moves to another registry`. The inventory must be clean,
   level with origin's `main`, and that commit signed by a key you trust.
2. It pushes the commit to `main`, and publishes desk1's branch when the
   inventory sets `hostBranches`.
3. In the step "Deliver desk1 through its registry" it runs `fleetmgr host
   deliver desk1`. desk1 still fetches from its old registry, so the delivery
   goes there, and carries the commit with the new address. The run says
   `desk1's registry changed, from <old> to <new>`, and that
   `fleetmgr host enroll desk1 finishes the move`.
4. In the step "Move desk1 to its new registry" it waits for that file at the
   old registry. Where the inventory's workflow pushes the file, it comes a few
   minutes after the manifest, so the run asks every 30 seconds, for up to 20
   minutes.
   Then it syncs desk1, twice at most, until desk1 has taken that delivery's
   commits. desk1 now runs the configuration with the new registry, which has
   no file for it yet: its sync shows `delivery-missing`, which this step
   expects.
5. In the step "Deliver desk1 at its new registry" it runs
   `fleetmgr host deliver desk1 --moved`. That signs desk1's manifest for the
   new registry, and sends its file there.
6. In the step "Check desk1 takes its deliveries from there" it waits for that
   file, the same way, then syncs desk1 once. It checks what the proof before a
   removal of deploy keys checks: `/etc/nixos` fetches from its delivery
   mirror, desk1 took the delivery its manifest names, which is the registry's
   newest file, its syncs took that delivery's commits, and its sync has no
   notice.

A run that stops partway is finished by the next. `fleetmgr host enroll
desk1`, with no flag, finds that desk1's manifest names another registry than
its definition, writes nothing, and goes on from step 3. With `--sync=false`
the run stops before step 4: desk1 then takes the change at its own next sync,
and fetches from its new registry, which has nothing for it until a later
`fleetmgr host enroll desk1` finishes the move.

The step "Write desk1's registry into the inventory" changes only what it can
read. It stops, and changes nothing, when the url may be set in a way it does
not follow, such as `conf.fleet = common;`, when the url is set in more than
one place, or when the host takes the fleet's registry and its id is not set in
exactly one place to add the url beside. Each message ends `change it to <new
address> by hand, commit and push it, and run fleetmgr host enroll desk1
again`. The next run then finds the move already written. `--delivery-id` with
another id than desk1's is refused: a host keeps its id when it moves.

**While a host moves.** Until step 5, every delivery for desk1 goes to its old
registry, under a manifest that names that registry: your runs of
`host deliver` and `inventory publish`, and CI's. Each run says so. Once
desk1's manifest names the new registry, its deliveries go there. Each
registry counts its own versions, so desk1's first file at the new registry is
version 1. Its records do not look at that number: they look at the signed
time and the commits, so nothing in them moves back. The files at the old
registry are not deleted. desk1 no longer asks for them, and only its bundle
key decrypts them. Delete them when you retire that registry.

`fleetmgr host deliver <host> --moved` is the step the run takes once it has
seen the host switch. Give it by hand only when `fleetmgr host check <host>`
shows that the host runs the configuration with its new registry: a host that
has not switched would find nothing at its old registry. It goes only with
hosts named, not with `--all` or `--ci`.

**Moving the fleet's registry.** A host that takes `deliveryUrl` moves when
`deliveryUrl` changes. To move every host in stages:

1. Move the hosts you choose, one at a time, with
   `fleetmgr host enroll <host> --delivery <new address>`. Each gets the new
   address in its own files, so the change of `deliveryUrl` does not move it
   again.
2. Change `deliveryUrl` in the inventory's `lib.mkFleet` to the new address,
   commit it signed, push `main`, and run
   `fleetmgr inventory publish --flake inventory --repo secrets`. Every host
   that still takes the fleet's registry is now moving. Publish sends each its
   delivery at the old registry, and names `fleetmgr host enroll <host>` for
   it.
3. Run `fleetmgr host enroll <host> --flake inventory --repo secrets`, with no
   flag, for each of those hosts. Each run writes nothing, and makes steps 3
   to 6 above.

Step 1 may cover no host, or every host. A host moved in step 1 keeps the url
in its files after step 2. It is the fleet's address then, so nothing changes
for that host. Keep the old registry, and your access to it, until every host
has moved: hosts that have not moved yet still take their deliveries there.

## Delivering and renewing

`fleetmgr host deliver --all --flake inventory --repo secrets` is what publish does
for the hosts that have a registry address. Run it when you want a host's file brought
up to date. The commands that push a host's branch of the secrets,
`fleetmgr host secret`, `fleetmgr secrets user-keys`, `user-enroll` and
`user-retire`, end by running it for that host, and so do `host new`,
`host enroll` and `host adopt`, unless they are given `--forge`.
`--dry-run` shows what it would do. Its exit status is 0 when every host was
delivered, unchanged or left to the inventory's workflow, 2 when any was
skipped, and 1 on an error. The lines it prints, and what each reason for a
skip means, are in [The commands that show state](delivery-internals.md#the-commands-that-show-state).

A host skipped also stops the command that ran `host deliver` for it: the commands
named above, and `inventory publish`, `inventory pin`, and `signing-key add`
and `remove`, end with an error at that step, after they have pushed.

A manifest is good for `windowDays`, 14 days by default. A host that holds one
that has run out stops updating, and says `stale`; it keeps running what it has.
So renew every host's manifest weekly:

```bash
fleetmgr host deliver --all --renew --flake inventory --repo secrets --yes
```

`--renew` signs every manifest anew and reads every tip again, which also
raises the floors. A plain `host deliver` signs a new one when less than half the
window is left, so a week is early enough and a missed week does no harm. Two
missed weeks do. Each renewal is a new file for every host, which hosts take
at their next sync.

A user timer on your machine is one way to run it. It needs the signing key
to be in an agent that the timer can reach, so it does not suit a key that
asks for a touch or a passphrase; set a calendar reminder instead. When your
run has no credentials for the registry (`ghcr.io` is one), it also needs the
forge token in `FLEETMGR_FORGE_TOKEN`, which the timer must set; without it,
each host is skipped, with exit status 2.

```ini
# ~/.config/systemd/user/fleetmgr-renew.service
[Unit]
Description=Renew the delivery manifests

[Service]
Type=oneshot
Environment=SSH_AUTH_SOCK=<the socket of your agent>
ExecStart=<path to fleetmgr> host deliver --all --renew --flake inventory --repo secrets --yes
```

```ini
# ~/.config/systemd/user/fleetmgr-renew.timer
[Timer]
OnCalendar=Mon 09:00
Persistent=true

[Install]
WantedBy=timers.target
```

```bash
systemctl --user enable --now fleetmgr-renew.timer
```

## Pruning the registry

Each renewal and each change adds a version to the package, and the version
before it is left untagged. A retired host's last version stays too. No host
takes any of these, and they stay public until they are deleted. To delete
them, put a forge token that may list and delete the package's versions in
`FLEETMGR_FORGE_TOKEN`, look first, then run it:

```bash
fleetmgr registry prune --flake inventory --dry-run
fleetmgr registry prune --flake inventory
```

It reads the hosts' settings and the manifests on origin, lists the versions
at each registry they name, through the forge that runs the registry, and
shows each version it would delete, with why:

```text
  oci://ghcr.io/example-org/fleet-delivery 1000123: untagged, 3 days old
✓ oci://ghcr.io/example-org/fleet-delivery: 9 versions, 1 that no host takes
```

The dry run stops there. The run without `--dry-run` shows the same, asks
`Delete 1 version?` once, and says `deleted <registry> <version>` for each.

What it deletes, and what it keeps:

- **An untagged version a day old or more is deleted.** A host fetches by its
  tag alone. The day leaves a host that read the tag just before it moved the
  time to finish its download.
- **A version tagged only with ids no host uses is deleted once it is older
  than twice the longest window** of the hosts' manifests, 28 days by default.
  A host refuses a manifest whose window is longer than twice its own, so no
  host takes such a file. An id is in use when a host's
  `conf.fleet.delivery.id` sets it, or when a manifest on origin,
  `delivery/<host>`, names it. So a host that leaves for the forge, or moves
  to another registry, keeps its id in use for as long as its manifest is on
  origin.
- **Every version of an id in use is kept,** and so is a version with any tag
  that is not an id, such as `init`.

It stops, and deletes nothing, when:

- it finds no id in use: `no host's id is in use, so nothing is deleted:
  check that --flake names the fleet's inventory`;
- a manifest on origin does not parse: `delivery/<host> on origin is not a
  manifest, so the ids in use are not known: …`. Look at it with
  `git cat-file tag delivery/<host>` in a clone of the inventory;
- the forge that runs a registry is not one the tools know:
  `<registry>: no forge the tools know runs this registry, so its versions
  cannot be listed`. The tools know `ghcr.io`, through GitHub's API, and the
  registry of a Gitea or Forgejo that the inventory's `lib.mkFleet` names as
  its `forge`, on that forge's host;
- the forge cannot be asked: no token in `FLEETMGR_FORGE_TOKEN`, or the list
  is refused (`listing the versions at <registry>: …`, with the forge's
  answer).

When the forge refuses a delete, the run stops at it with `<registry>
<version> was not deleted: …` and the forge's answer. The versions before it
are deleted; run it again once the cause is fixed.

## When the registry is down

When the registry cannot be reached, refuses your pushes, or holds back a
host's file, deliver over SSH instead:

```bash
fleetmgr host deliver desk1 --protocol ssh --flake inventory --repo secrets
```

`--all` and `--renew` work as they do for the registry, and `--dry-run` shows
what would happen. The run signs and pushes the manifests as usual, and
builds each host's file exactly as for the registry. Then, for each host in
turn, it:

1. logs in to the host as support, as `fleetmgr host check` does;
2. copies the file into the host's inbox, `/var/lib/fleet-sync/delivery/inbox`,
   which only root can write;
3. starts the host's sync, which takes the file from the inbox instead of
   asking the registry, with every check it runs on a download, and waits for
   it;
4. reads the host's freshness record, which must name this very file;
5. checks that the host runs the configuration commit the manifest names.

A host that took its file gets the line `desk1: delivered over SSH 66317, and
it took it`. A host that fails does not stop the others; the run ends with
exit status 1.

To carry a host's file yourself, for an install from a file, write it to a
directory instead:

```bash
fleetmgr host deliver laptop3 --protocol file --out /media/stick --flake inventory --repo secrets
```

It writes `<id>.age`, readable by you alone, and prints `laptop3: written
<path> <size>`. The file is encrypted to the host's bundle key and padded, so the stick
shows no more than its name and a rounded size. On the installer, add
`--delivery-file <path to the file>` to the install line; see
[From a file](installing.md#from-a-file).

**When the forge is down too.** `--protocol ssh` and `file` go on with what
your clones have: a fetch that fails is a note. A manifest that origin cannot
take is delivered all the same and kept in your checkout as
`refs/fleet/pending/desk1`, and the host's line ends `; its manifest is not on
origin yet: the next host deliver pushes it`. The next `host deliver` does so
first, whatever its protocol. One through the registry that still cannot push
it fails the host, since CI would build on the older manifest on origin.

**When the registry is back,** run a plain `fleetmgr host deliver --all --flake
inventory --repo secrets`, so that the registry holds what the hosts took. Until
then a host that took newer commits over SSH than the registry has says
`delivery-behind`, then `rollback`, at its syncs. A host that only had its
window renewed over SSH says nothing: the registry's older file is nothing
newer to it, and never shortens the window it has.

## Moving a host back

Run `host enroll` with `--forge`, the last resort:

```bash
fleetmgr host enroll desk1 --forge --flake inventory --repo secrets
```

`--forge` and `--delivery` cannot be given together. The run goes in this
order:

1. It logs in as the host's admin account, as `host enroll` does. Its
   "Look at desk1" step says `its definition gives it a registry, <url>:
   --forge moves it back to the forge`.
2. It runs `fleetmgr-secrets-sync init --deploy-keys` on the host, which makes
   the two deploy keys a forge host needs
   (`/var/lib/fleet/secrets_deploy_key` and `config_deploy_key`). It copies the
   enrollment file here and checks it.
3. It updates the record on `host/desk1` of the secrets repository in a commit
   of its own, `host-enroll: desk1, its deploy keys added` (with a new bundle
   key at the same time: `host-enroll: desk1, its bundle key, and its deploy
   keys added`), and pushes it.
4. It registers both keys read-only, as for any host on the forge: through the
   forge's API, on the web page, or with `--register-with`.
5. In the step "Take desk1's registry out of the inventory" it removes
   `conf.fleet.delivery` from the host's folder in the inventory. `delivery.nix`
   (the file `host enroll` writes) is deleted when it sets nothing else. In
   other files, only the bindings that set `conf.fleet.delivery` (or something
   inside it) go. It shows you what goes, asks, and checks that the
   host's configuration has no registry left before it commits `feat(hosts):
   desk1 fetches from the forge again`. The inventory checkout must be clean,
   level with origin's `main`, and that commit signed by a key you trust.
   - If nothing in the host's folder sets it in a way fleetmgr changes (for
     example it is set in a shared module), it stops and names where it may be
     set. Take it out there by hand, commit, push, and run the command again.
   - If the configuration still has a registry after the change, the files are
     put back as they were and the run stops.
6. It pushes `main`, and publishes `host/desk1` when the inventory uses host
   branches.
7. It runs `fleetmgr host deliver desk1`, which sends the host its one last
   delivery. The host's line in the run says that this is its last delivery,
   and that it moves back to the forge. When your run has no credentials for
   the registry (`ghcr.io` is one), it signs the last manifest and starts the
   inventory's workflow, which pushes the last delivery under it, as for any
   host. CI never signs or deletes a manifest.
8. In the step "Move desk1 to the forge" it waits until the registry has that
   last delivery. Where the inventory's workflow pushes the file, it asks every
   30 seconds, for up to 20 minutes, the same wait as the proof. Then it syncs the host, twice at most. The first
   sync takes the last delivery and switches to the configuration without a
   registry. The second fetches from the forge with the new keys. It then
   checks that `/etc/nixos` fetches from `conf.fleet.repo.url`, that the host
   took the commits of its last delivery, and that its sync has no notice, and
   says `desk1 fetches from <url>, took the commits of its last delivery, and
   its sync has no notice`. If that does not hold, the run stops. The keys are
   registered, and running the same command again checks it.
9. As every `host enroll` ends, it syncs and checks the host. The steps that
   remove deploy keys at the end are skipped, with `it fetches from the forge,
   which needs its deploy keys`.

A run that stops is finished by the next: the steps that are done are skipped.
For a host that already fetches from the forge, the move steps are skipped,
with `it fetches from the forge already`.

A host that still has its deploy keys can also move back by hand. Remove
`conf.fleet.delivery` from the host's definition (for a host that was given its
address by `host enroll`, delete its `delivery.nix`), commit it
signed, push `main`, and publish:

```bash
fleetmgr inventory publish desk1 --flake inventory --repo secrets
```

The host takes its last delivery at its next sync (`fleetmgr host sync desk1`
hurries it), switches, and from then on fetches from the forge with its deploy
keys. With `--forge` a host that has its keys is found with them, and they are
not made again.

A host without deploy keys, such as one set up with `host new` without
`--forge`, or one whose keys `host enroll` removed, cannot move back this way.
Its last delivery would leave it with nothing to fetch with. So `host
deliver` (and `inventory publish`, which runs it) gives no last delivery to a leaving host
whose enrollment record names no deploy keys. It skips the host with `it no
longer sets conf.fleet.delivery.url, so its last delivery would move it to the
forge, but its enrollment record names no deploy keys to fetch from there with:
fleetmgr host enroll desk1 --forge makes and registers them first, then sends
it`. CI skips such a host too. Unsetting the address by hand and publishing is
not enough for it: `host enroll --forge` is the way.

A delivery host fetches from the registry only, so the commit that unsets the
address reaches it only in a delivery. For a host that has a manifest and no
`url`, the last delivery carries the address and the id of its
manifest, which the host still has until it switches.

The manifest `delivery/desk1` stays while that delivery is inside its window,
so that a host that is off for a while still finds it, and a change you make in
the meantime is delivered too. It is signed anew only when a tip moves, never
for time alone. A later `host deliver` or `publish`, once the window has run, asks
and deletes the tag on origin, and says `moved back to the forge, and its
manifest delivery/desk1 is removed`. After that the host is a host without a
registry address. Your run removes the manifest only if the registry holds
that last delivery. If it never got there, your run signs a new manifest
instead, with a fresh window. `fleetmgr host deliver --all` also looks for
manifests left behind.

A host that was off for longer than the window does not take its last
delivery. It runs what it has and shows as `stale` in `host check`. Reach it
another way, as you would any machine you repair over SSH, to switch it back.

## Retiring a host

`fleetmgr secrets host-retire` does it for a host that took deliveries, if it
knows your inventory (`--inventory`, or the tools' own clone of it):

```bash
fleetmgr secrets host-retire desk1 --inventory inventory --repo secrets
```

In this order, and asking before it deletes:

1. it deletes `delivery/desk1` on origin, so that nothing more is delivered to
   the host. CI uploads only under a manifest;
2. it deletes the host's branch of the secrets in your clone, as for any host;
3. it forgets your copy of the manifest. The run sends the registry nothing:
   the host's last encrypted version stays in the package, and the step says
   so. `fleetmgr registry prune` deletes it once it is older than twice the
   longest manifest window ([Pruning the registry](#pruning-the-registry));
4. it lists what to rotate, with one more: the host's last file stays on its
   disk, its bundle key opens it for good, and it holds the host's
   configuration and its users' branches as they were. Remove the host's
   folder from the inventory and publish, so that no `host deliver` asks for it
   again.

A host with no manifest took no deliveries, and none of this is done.

## What host check shows

`fleetmgr host check desk1 --flake inventory` has a step called Delivery for a
host whose manifest your checkout has, which is so once `host deliver` or
`publish` has run in it. It needs your copy of the inventory's keys
(`fleetmgr trust signers`). It shows:

- the manifest, `its manifest, signed <time>, good until <time>`, or a
  failure, `its manifest ran out at <time>: run fleetmgr host deliver --renew`;
- the registry's newest version,
  `the registry's newest version is 3, 66317 bytes, under a manifest signed at
  <time>; its digest is <digest>`, with a note when it is over 8 MiB, since a
  host takes up to 32 MiB by default; or a failure when the registry has none
  for the host's id: `<address> has no version for desk1's id: run fleetmgr
  host deliver desk1`;
- what the host last accepted: `desk1 accepted the newest version, good until
  <time>`, or the version it did accept and that its next sync takes the
  newest, or that it has accepted no delivery yet;
- deploy keys left on the host, which it does not need: `desk1 still has
  deploy keys (/var/lib/fleet/secrets_deploy_key, …), which a host that takes
  deliveries does not need: fleetmgr host enroll desk1 removes them, and their
  registrations on the forge, once it shows that desk1 takes its deliveries`.
  It looks at the files on the host only.

The health step shows the host's freshness record beside the last sync
(`delivery format 1, version 3, signed <time>, good until <time>`), and fails
once that time has passed. A delivery that came over SSH has no version, and
says so: `delivery format 1, signed <time>, delivered over SSH, good until
<time>`. It also shows the notice every account at the host
gets when a sync stops, with what to do:

| Notice | It means | What to do |
|---|---|---|
| `stale` | What the host has is past its window, and nothing newer passed | `fleetmgr host deliver --renew` |
| `time` | The host's clock is not synchronized, or reads earlier than its last delivery was signed | Look at `timedatectl` on the host |
| `delivery-behind` | The registry serves a file older than the one the host took, for three runs; then it is `rollback` | `fleetmgr host deliver desk1` |
| `delivery-missing` | The registry has no tag for the host's id | `fleetmgr host deliver desk1` |
| `delivery-refused` | Its newest file failed the host's checks, and the notice says which | `journalctl -u config-auto-update -u fleetmgr-delivery-fetch` on the host, then deliver again |

A registry that cannot be reached shows nothing: the host tries again at its
next sync. A package the registry does not serve without a credential (at
`ghcr.io`, a package that is not public), or a registry that asks for a
password, is `unreachable` to a host too, and records no notice. Only the
journal of `fleetmgr-delivery-fetch` on the host says so, with "is it
public?". `fleetmgr host check` reads the registry anonymously, as a host does,
and shows it as a failure.

## A host without a bundle key

A host's file in the registry is encrypted to its bundle key, which
`fleetmgr-secrets-sync init` makes and the host's enrollment record names as
`bundle_recipient`. A host whose record names no bundle key cannot be sent a
file. You see it in two places:

- `fleetmgr host deliver` skips the host, with `its enrollment record names no
  bundle key: run fleetmgr host enroll desk1 to add one`, and exits 2. The
  commands that deliver at their end stop there with an error, after they have
  pushed: `inventory publish`, `inventory pin`, `signing-key add` and `remove`,
  `host secret`, `host rekey` and the `secrets` commands that push the host's
  branch. CI skips the host too.
- `fleetmgr host enroll desk1`, and `host adopt`, which takes the same step,
  stop when the enrollment file they copy from the host names no bundle key:
  `the enrollment file from desk1 names no bundle key: sync desk1 to the
  inventory's pin (fleetmgr host sync desk1), then run this again`.

To give the host a bundle key, sync it to the inventory's pin, then enroll it:

1. `fleetmgr host sync desk1 --flake inventory`.
2. `fleetmgr host enroll desk1 --flake inventory --repo secrets`. The host's
   `init` makes `bundle.key`, and the record on `host/desk1` is updated in a
   commit of its own, `host-enroll: desk1, its bundle key`, and pushed. Unless
   it is given `--forge`, the same run also moves the host to the fleet's
   registry, as under [Moving a host to delivery](#moving-a-host-to-delivery);
   with `--forge` the host stays on the forge.

`fleetmgr host rekey` makes a bundle key for a host that has none, too.

## When something is wrong

- **CI fails to push to the registry (401, 403 or 404).** The job's credential
  is not allowed to push to the package. Check that the workflow passes a
  credential the registry accepts for this package (the job's own token, or
  `FLEETMGR_REGISTRY_USERNAME` and `FLEETMGR_REGISTRY_PASSWORD`), and that the
  registry lets it write to the
  package. At `ghcr.io`, the job needs `packages: write`, and the inventory must
  be under the package's Manage Actions access, which a package pushed by hand
  is not until you add it: add it there, or fix the workflow's `permissions:`.
- **A host says `delivery-refused`: "the registry's manifest for this machine
  is not that of a delivery", or "the file does not hold a bundle padded as a
  delivery's is".** The tag holds something `fleetmgr host deliver` did not push, or
  the file was not made by `host deliver`. `fleetmgr host deliver` makes
  a new one.
- **A host says `delivery-refused`: "the registry sent the file on to an
  address this machine does not take it from".** Usually the redirect's host is
  not in `conf.fleet.delivery.blobHosts`. `journalctl -u
  fleetmgr-delivery-fetch` on the host names it.
- **A host is `unreachable` for a registry, with no notice.** Is the package
  readable without a credential (at `ghcr.io`, public)? The journal of
  `fleetmgr-delivery-fetch` says "is it public?" when the registry lets no one
  read it without a credential.
- **CI skips a host,** and exits 2. If the manifest names older commits than
  the branches, run `fleetmgr host deliver`. If the host's enrollment record names
  no bundle key, see
  [A host without a bundle key](#a-host-without-a-bundle-key).
- **A host says `delivery-refused`.** Its file failed a check. `host deliver` makes
  a new one, which is right unless the cause is on the host. Two causes are
  the bundle key. `the download did not finish in its sandbox`, with a unit
  that cannot load its credential `bundle-identity`, means the host has no
  `bundle.key`. `the file does not decrypt with this machine's bundle key, or
  it is damaged` means the host's record names another bundle key than the
  host has. For both, run `fleetmgr host enroll desk1 --flake inventory`, then
  `fleetmgr host deliver desk1`. When `host enroll` stops because the enrollment
  file names no bundle key, see
  [A host without a bundle key](#a-host-without-a-bundle-key).
- **Install prep says the manifest names another commit,** is missing or has
  run out. Run `fleetmgr host deliver desk1`, then prep again. If it says
  `fleet/allowed_signers` in the pinned commit is not your copy, take the change
  with `fleetmgr trust signers`.
- **The installer says there is nothing to take yet.** It waits, and says why:
  the registry has no file for the host (enroll it and deliver it), the file was
  refused, or it holds a commit older than the line pins (deliver). Enter tries
  again. If the file holds a newer commit than the line pins, run install prep
  again. A file refused with `(decrypt)` after `--identity` means the document
  had no bundle key: see [Variants](secrets-runbooks.md#variants) in
  *Secrets runbooks*.

- **`host deliver --protocol ssh` says `desk1 did not take the file`.** The run
  shows the end of the host's sync log, which says why. A file refused from the
  inbox raises no notice at the host; its sync fails, with `the file in the
  inbox was refused`, and the next one asks the registry again. A file signed
  before the delivery the host has, with no newer commits, is not taken either:
  the host has it already. `journalctl -u config-auto-update -u
  fleetmgr-delivery-file` on the host has the whole story.
- **A manifest stays pending.** Every `host deliver` tries to push
  `refs/fleet/pending/desk1` first. If it fails its checks, the host's line
  gives the commands to look at it and to drop it.

The registry's refusals, the host's notices and their reasons are each listed in
[Failure modes and debugging](delivery-internals.md#failure-modes-and-debugging).

<!-- book:bottom -->
---

[← 13. Secrets runbooks](secrets-runbooks.md) · [Contents](README.md) · [15. How fleetmgr is built →](fleetmgr-architecture.md)
<!-- /book:bottom -->
