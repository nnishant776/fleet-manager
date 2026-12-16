# 14. Delivery runbook

<!-- book:top — written by `fleetmgr docs` from SUMMARY.md and the headings; do not edit -->
[← 13. Secrets runbooks](secrets-runbooks.md) · [Contents](README.md) · [Appendix A. Configuration reference →](configuration.md)
<!-- /book:top -->

How to set up delivery from start to end, and to run it afterwards: the store
machine, Cloudflare, the inventory's GitHub settings and workflow, giving a
host its store, moving it back and retiring it, the weekly renewal, and what
`host check` shows. The
examples use the hosts `desk1` and `laptop3`, the store `store.example.org`,
and the repositories `example-org/inventory` and `example-org/secrets`. Use
your own names. What delivery is, and how it keeps a host safe, is in
[Delivery: hosts that fetch from a store](delivery.md), and the exact formats,
rules and failures are in [How delivery works inside](delivery-internals.md).

Everything here runs on free plans: Cloudflare's free plan, and GitHub Free
with a private inventory. Where a paid plan or a public repository does it
differently, the text says so.

**Use a registry.** Deliver through GitHub's `ghcr.io`, as in
[The GHCR package](#the-ghcr-package). Then there is no store machine, no
Cloudflare and no OIDC pin to set up, and you can skip those three parts. They
are for the `https://` store, which works in this release and is removed in the
next.

Delivery is optional, and a host without it is not touched. Do the parts in
this order. The store machine, Cloudflare, GitHub and the workflow need no host
at all, and nothing changes for a host until you move it in
[Moving a host to delivery](#moving-a-host-to-delivery).

<!-- book:sections -->
In this chapter:

- [Before you start](#before-you-start)
- [The GHCR package](#the-ghcr-package)
- [The store machine](#the-store-machine)
- [The store machine in a DMZ](#the-store-machine-in-a-dmz)
- [cloudflared and Cloudflare](#cloudflared-and-cloudflare)
- [GitHub settings for the inventory](#github-settings-for-the-inventory)
- [The workflow](#the-workflow)
- [Moving a host to delivery](#moving-a-host-to-delivery)
- [Delivering and renewing](#delivering-and-renewing)
- [Moving a host back](#moving-a-host-back)
- [Retiring a host](#retiring-a-host)
- [What host check shows](#what-host-check-shows)
- [Hosts from before the bundle key](#hosts-from-before-the-bundle-key)
- [When something is wrong](#when-something-is-wrong)
<!-- /book:sections -->

## Before you start

- **A registry,** which is the way to deliver: a public package on `ghcr.io`,
  set up in [The GHCR package](#the-ghcr-package). With one, the next two
  items (the store machine and the Cloudflare zone) are not needed.
- **`gh`, for a registry like `ghcr.io`.** Your run starts the inventory's
  workflow with it, so `gh` has to be installed and logged in with the right to
  run the inventory's workflows. Without it, the hosts at such a registry are
  skipped, and the run says the command to run by hand.
- **The store machine.** For the `https://` store only. A NixOS machine that
  is yours alone. It is never a delivery host of its own store: it syncs from
  the forge as hosts do today, or you manage it by hand. A store that is down
  must not stop you repairing the machine it runs on. Best of all it is a
  standalone host in a DMZ, with no secrets but its tunnel's credential, as in
  [The store machine in a DMZ](#the-store-machine-in-a-dmz).
- **A Cloudflare zone** for the store's hostname, for the `https://` store
  only, and `cloudflared` on the store machine, which only makes outgoing
  connections.
- **An inventory with host branches.** A host's file holds its own branch,
  `host/<name>`, so `hostBranches = true` in `lib.mkFleet`, as in
  [A private fleet](private-fleet.md). The runner of the workflow below
  needs the apps of your inventory on `x86_64-linux`, so list it in
  `extraSystems` if no host of yours is one.
- **A fleet-manager new enough to know `conf.fleet.delivery`,** pinned in the
  inventory. To install a host from its store, one whose `bootstrap` carries the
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

## The GHCR package

The hosts read a public package on `ghcr.io`, and the inventory's workflow
writes to it. Set it up in this order. The order matters, because a public
package cannot be made private again.

1. **Choose the owner and the name.** An organization that holds both the
   private inventory and the package is simplest. Give the package a neutral
   name, such as `example-org/fleet-delivery`, with no word from your
   private repositories in it.
2. **The first push, by hand, with a short-lived token.** A package is made
   by its first push. GHCR takes only classic personal access tokens, so
   create one with the scope `write:packages` and no other (not
   `delete:packages`), with the shortest expiry, and **delete it the same
   hour**. Push any small file as the first version, tagged `init`, with
   [`oras`](https://oras.land) or `docker`, for example:

   ```bash
   oras login ghcr.io
   oras push ghcr.io/example-org/fleet-delivery:init README.txt
   oras logout ghcr.io
   ```

   The login keeps the token in a file, so log out at once. The version `init`
   stays, and is public once the package is, until you delete it in the
   package's settings. Do not set `org.opencontainers.image.source` or any
   label that names a repository: that would link the package page to the
   private inventory. Instead of this step you can run `fleetmgr deliver` for a
   host with `FLEETMGR_REGISTRY_USERNAME` and `FLEETMGR_REGISTRY_PASSWORD` set
   to your user name and the token, which makes the package with a real
   delivery.
3. **Give the inventory's workflows the Write role.** On the package's page,
   Package settings, Manage Actions access, add the inventory repository and
   give it **Write**. Never Admin: Write cannot delete a version, which is
   what you want. Do not skip this step. GitHub warns that a package first
   pushed from the command line, and never connected to a repository, is one
   that a workflow's token cannot push to.
4. **Check the package page logged out.** Open it in a private window. It
   must show no link to the private inventory, no repository name and no
   README that names one. Expect it to show the owner, the times a version was
   published, and the download counts.
5. **Only then make it public**, in Package settings, Danger Zone. This is
   irreversible, and a version with more than 5,000 downloads can be deleted
   only by GitHub's support. An organization may not allow public packages,
   and the step then fails: ask an owner of the organization. Do not point a
   host at the package before this step: until it is public, the host cannot
   read it, and is `unreachable` with no notice.
6. **Delete the personal access token,** if the hour is not up.

The secrets repository's read-only deploy key for CI is as it is today, under
[GitHub settings for the inventory](#github-settings-for-the-inventory). The
workflow needs no other secret, and a host needs no registry credential at
all.

Then point a host at it, with `conf.fleet.delivery.url =
"oci://ghcr.io/example-org/fleet-delivery"`, as in
[Moving a host to delivery](#moving-a-host-to-delivery). The default
`conf.fleet.delivery.blobHosts` for `ghcr.io` already lists the host ghcr.io
redirects downloads to today.

**What you cannot do from CI.** Delete a version. Retiring a host leaves its
last encrypted version in the package, and so does every renewal and change:
each adds a version, and nothing of the fleet deletes one. When a host is gone
for good, or you want fewer versions, delete them by hand in the package's
settings. Until then they are public, and only their host's key opens them.
The secrets repository's workflows cannot write to the package, unless you add
it under Manage Actions access.

**A registry of your own.** Set `FLEETMGR_REGISTRY_USERNAME` and
`FLEETMGR_REGISTRY_PASSWORD` where `fleetmgr deliver` runs, and `deliver`
uploads to it directly. The credentials are read from the environment only, and
go to every registry the run pushes to, `ghcr.io` included. Set them only for
a run whose hosts are all at that registry. The run says
`<registry>: pushing with the credentials in FLEETMGR_REGISTRY_USERNAME and
FLEETMGR_REGISTRY_PASSWORD`. Such a registry needs, in this order:

- **Anonymous reads.** A host sends no credential. A registry that asks for a
  password is `unreachable` to it.
- **A token service on its own host and port,** if it has one, over
  `https://`. A registry whose token service is elsewhere, such as a separate
  auth host, is refused with `reason=token`.
- **A TLS certificate the hosts trust.** A host uses `https://` only.
- **Blob hosts.** One that redirects downloads to another host needs
  `conf.fleet.delivery.blobHosts` set to that host. The installer has no host
  configuration yet, so it takes only the default list for the registry, which
  is empty for a registry of your own: such a registry that redirects cannot
  install a host until its blob host is in `lib/delivery-oci.nix`.
- **A way for CI to push, or no CI for its hosts.** The example workflow
  passes no credentials for it, so `deliver --ci` fails such a host with `no
  credentials to push to <registry>: …`, and the scheduled job fails with exit
  status 1. CI pushes to it only if the workflow passes
  `FLEETMGR_REGISTRY_USERNAME` and `FLEETMGR_REGISTRY_PASSWORD` as secrets and
  its runner can reach it. Otherwise leave such hosts out of CI, and run
  `fleetmgr deliver` yourself after each push of a user's branch.

## The store machine

This part, with Cloudflare and the OIDC pins below, is for the `https://`
store, which is removed in the next release.

Import the flake's module in the store machine's configuration, and turn the
service on:

```nix
{ inputs, ... }: {
  imports = [ inputs.fleet-manager.nixosModules.fleetmgr-store ];

  services.fleetmgr-store = {
    enable = true;
    hostname = "store.example.org";
    # The inventory's fleet/allowed_signers, by path.
    allowedSignersFile = ./allowed_signers;
    oidc = {
      enable = true;
      repositoryId = "123456789";        # from GitHub, below
      repositoryOwnerId = "987654321";   # from GitHub, below
      workflowRef = "example-org/inventory/.github/workflows/deliver.yml@refs/heads/main";
      # environment = "delivery";        # only with an environment, below
    };
    backup.copyTo = "/var/backup/fleetmgr-store";
  };
}
```

Leave `oidc` out until you have the two ids; CI cannot upload without it, and
you can. These are the options:

| Option | Default | What it is |
|---|---|---|
| `hostname` | none | The store's public hostname. A signed request names it, and a token's audience is `fleet-store:<hostname>` |
| `allowedSignersFile` | none | The inventory's `fleet/allowed_signers`. Each line is rewritten at build time to the namespace `fleet-store`, so a commit signature never passes as a request. A line with any other option stops the build |
| `oidc.enable` | `false` | Take uploads from the inventory's workflow, with GitHub's OIDC token |
| `oidc.repositoryId`, `oidc.repositoryOwnerId` | none | The inventory's numeric ids and its owner's, which survive a rename |
| `oidc.workflowRef` | none | `<owner>/<inventory>/.github/workflows/deliver.yml@refs/heads/main`, which the token's `job_workflow_ref` and `workflow_ref` must both equal |
| `oidc.ref` | `refs/heads/main` | The branch the workflow runs from |
| `oidc.environment` | none | The Actions environment the job runs in. Leave it unset for a repository without environments, a private one on GitHub's free plan: the token must then carry none. Set it, to `delivery`, when the job runs in an environment, and a token from any other is refused |
| `oidc.issuer`, `oidc.audience` | GitHub's, `fleet-store:<hostname>` | Change them for tests only |
| `ciKeys` | none | For a forge whose Actions issue no token: a name and an SSH key for CI, which may upload to an id that exists. A stored secret, unlike the token |
| `dataDir` | `/var/lib/fleetmgr-store` | The store, the one place the service may write |
| `socketGroup` | `cloudflared` | The group that may open the socket |
| `limits.maxBodyBytes` | 32 MiB | The largest upload |
| `limits.minFreeBytes` | 2 GiB | An upload is refused when less than this would be free |
| `limits.ciMaxVersions`, `limits.ciMaxBytes` | 50, 1 GiB | CI adds nothing to an id that holds this much, until it is pruned |
| `limits.perMinute`, `limits.unverifiedPerMinute` | 60, 10 | Requests a minute for each identity, and for each client address whose identity fails |
| `pruneKeep`, `pruneInterval` | 20, `hourly` | The newest versions each id keeps, and when the prune runs |
| `backup.snapshotCommand`, `backup.copyTo`, `backup.interval` | none, none, `hourly` | A snapshot command, or a directory root copies the store to, so that what a taken-over service could delete is kept. For you: hosts never read it |
| `memoryMax`, `tasksMax` | `512M`, 128 | The service's limits |

The module makes the user `fleetmgr-store`, the store directory (mode 0750),
the socket `/run/fleetmgr-store/store.sock` (owned by root, group
`cloudflared`, mode 0660, so no port is open), the service, started with the
machine and sandboxed so that it can write nothing but the store, and the
prune timer. The service reaches the network for one thing: GitHub's token
keys, from `token.actions.githubusercontent.com`.

Rebuild the store machine whenever a key in the inventory's
`fleet/allowed_signers` changes. The store's own copy is made at build time,
so until then it still takes a key you removed. Check the unit:

```bash
systemctl status fleetmgr-store.socket fleetmgr-store.service
ls -l /run/fleetmgr-store/store.sock
journalctl -u fleetmgr-store
```

The journal has one line for each request, with who made it and the result,
and the reason for a refusal. It never has a token or a signature.

If the machine has `conf.secrets.repo.url` set, the build warns: such a machine
holds an age identity and deploy keys, and a store open to the internet should
hold no secrets. The next section is the way out.

## The store machine in a DMZ

The store is open to the internet, so it is the machine in this setup that
anyone can reach. Give it as little as you can, and put it where its loss costs
you nothing else: in a DMZ, a network of its own that your own network does not
trust, and that cannot reach your own network.

**A standalone host.** Set neither `conf.fleet.repo.url` nor
`conf.secrets.repo.url` on it. It then has no sync, no deploy keys, no age
identity and no support account: nothing on it reaches the forge, and nothing
at the forge or in your secrets reaches it. You deploy it by push, from your
own network:

```bash
nixos-rebuild switch --flake .#store --target-host root@store.example.org
```

or in whatever way you usually push a configuration to a machine. Keep that
configuration with you, in a repository of your own and not in
fleet-manager's public one, since it names the store's hostname and the
inventory's numeric ids. Rebuild the machine when a key in
`fleet/allowed_signers` changes, as above.

**What is on it.**

- the bundles, which are ciphertext, and their `.meta` files;
- the store's signers file, which holds public keys;
- the OIDC pins, which are numeric ids and names;
- the logs, which name who made each request, never a token or a signature;
- `cloudflared`'s tunnel credential, the one secret on the machine, which only
  root reads.

There is no signing key, no deploy key, no age identity and no token.

**The network.** Set these in the DMZ's firewall, which is your router's, not
only the machine's own:

- *Inbound from the internet:* nothing. The tunnel dials out, so no port is
  forwarded.
- *Inbound from your own network:* SSH, with keys only, from your own machine
  and nothing else.
- *Outbound:* `cloudflared`'s connection to Cloudflare (port 7844, TCP and
  UDP), NTP, name lookups through a resolver that is not on your own network,
  and, only if CI uploads with an OIDC token, GitHub's token keys at
  `token.actions.githubusercontent.com`. Nothing else, and every range of your
  own network is blocked outbound, so that a taken-over store cannot look
  around it.

**History and logs.** A snapshot or a copy on the box does not survive whoever
has root on it. So a machine on your own network pulls a copy, and the box
never reaches into your network. Give the box a read-only account for it: a
user in the groups `fleetmgr-store`, which may read the store (directories
0750, files 0640) and write none of it, and `systemd-journal`, which may read
the logs. Tie its key to the address it pulls from:

```nix
users.users.store-pull = {
  isNormalUser = true;
  extraGroups = [ "fleetmgr-store" "systemd-journal" ];
  openssh.authorizedKeys.keys = [ "from=\"192.0.2.20\" ssh-ed25519 AAAA… store pull" ];
};
```

Then, from the machine at `192.0.2.20`, once a day just after midnight, on a
timer:

```bash
rsync -rlt --ignore-existing -e "ssh -i ~/.ssh/store_pull" \
  store-pull@192.0.2.10:/var/lib/fleetmgr-store/ /srv/store-history/
ssh -i ~/.ssh/store_pull store-pull@192.0.2.10 \
  'journalctl -u fleetmgr-store -o short-iso --since yesterday --until today' \
  > "/srv/store-logs/store-$(date -d yesterday +%F).log"
```

With no `--delete`, a box that is wiped does not empty the copy. Pull
`cloudflared`'s log the same way if you want it. Nothing pushes from the box to
your own network, so there is no log shipping from it, to Loki or anything like
it: your log system reads what the pull brought.

**If you suspect it.**

1. Cut it off: block the DMZ at the router, or stop `cloudflared`.
2. Rotate the tunnel. Make a new one, with a new credential, route the hostname
   to it, and delete the old one, so that the old credential no longer
   answers for the hostname.
3. Rebuild the box from nothing, and push its configuration again with the new
   credential. Put the store back from your pulled copy.
4. Read the uploads in your copy of the log, not the box's, for an identity you
   do not know: a `principal=` or `key=` that is not yours, or a
   `repository_id=` that is not the inventory's. There is nothing else on the
   box to rotate.

**What a full takeover can and cannot do.** It can serve junk, which hosts
refuse; hold updates back, or serve an older file, which hosts notice as
`stale` or refuse by their records; and fill the disk. It can learn metadata:
the hosts' public addresses, when each fetches, and the sizes and times of the
files. It can never change what a host runs, read a file, or sign a manifest.
The table of what each party can do is in
[Trust and threats](delivery-internals.md#what-each-party-can-do).

## cloudflared and Cloudflare

Make a tunnel and give it the one hostname:

```bash
cloudflared tunnel create store
cloudflared tunnel route dns store store.example.org
```

Then run it on the store machine, with the hostname sent to the service's
socket, and its unit in the socket's group:

```nix
services.cloudflared = {
  enable = true;
  tunnels."<tunnel id>" = {
    credentialsFile = "/var/lib/cloudflared/<tunnel id>.json";
    default = "http_status:404";
    ingress."store.example.org" = "unix:/run/fleetmgr-store/store.sock";
  };
};
systemd.services."cloudflared-tunnel-<tunnel id>".serviceConfig.SupplementaryGroups = [ "cloudflared" ];
```

Keep cloudflared's log level at `info`, its default, or above. At `debug` it
logs request headers, and with them the tokens CI sends.

Everything used here is in Cloudflare's free plan: the Tunnel, one Cache Rule,
one WAF custom rule and one rate-limiting rule. No paid feature is needed. The
rules save the service some work and stop some junk early. **None of them is the
boundary:** the service enforces every rule itself, and holds with Cloudflare out
of the way. Cloudflare changes the free plan's limits now and then, and the
dashboard shows the current ones.

- **A Cache Rule** for paths that start with `/v1/`: bypass the cache. The
  service already answers `Cache-Control: no-store`.
- **A WAF custom rule** that blocks a wrong method for each path. The free plan
  has only a few custom rules, so the four method rules are one expression: for
  `/v1/bundles/`, any method but `GET` and `HEAD`; for `/v1/upload/`, any method
  but `PUT`; for `/v1/retire/`, `/v1/revive/` and `/v1/check`, any method but
  `POST`. The action is Block, and the expression is:

  ```
  (starts_with(http.request.uri.path, "/v1/bundles/") and not http.request.method in {"GET" "HEAD"})
  or (starts_with(http.request.uri.path, "/v1/upload/") and http.request.method ne "PUT")
  or (starts_with(http.request.uri.path, "/v1/retire/") and http.request.method ne "POST")
  or (starts_with(http.request.uri.path, "/v1/revive/") and http.request.method ne "POST")
  or (http.request.uri.path eq "/v1/check" and http.request.method ne "POST")
  ```
- **One rate-limiting rule** on the write paths, which is all the free plan
  allows. It counts requests for each IP address over a short period, ten
  seconds on the free plan, and blocks past a threshold. The expression is:

  ```
  (http.request.method in {"PUT" "POST"} and starts_with(http.request.uri.path, "/v1/"))
  ```

  A threshold of 50 requests in 10 seconds is above what one CI run sends,
  since the service itself holds an identity to 60 a minute.
- **No rule for the size of a body.** The free plan's cap on a request is 100 MB,
  above the store's 32 MiB, and the service refuses a larger upload itself
  (413), before it reads the body.

There is no Cloudflare Access in front of the store, and no other paid feature.
A token for Access would be a secret stored in CI, in front of an endpoint that
checks every request itself.

Check that it answers, from anywhere:

```bash
curl -i https://store.example.org/v1/bundles/00000000000000000000000000000000   # 404
curl -i -X DELETE https://store.example.org/v1/bundles/00000000000000000000000000000000   # 405, or 403 from a WAF rule
```

## GitHub settings for the inventory

**For an `oci://` registry,** only the deploy key below, and the Actions
minutes, apply. The numeric ids, the environment and the OIDC pins are for the
`https://` store.

**The numeric ids.** The store pins them, not the names:

```bash
gh api repos/example-org/inventory --jq .id            # repositoryId
gh api repos/example-org/inventory --jq .owner.id      # repositoryOwnerId
```

Put them in the store's `oidc` options and rebuild the store machine.

**GitHub Free, with a private inventory.** A private repository on the free
plan has no Actions environments, so the job runs in none, and the store's
`oidc.environment` stays unset: it then takes a token that carries no
environment, and refuses one that has. The deploy key is a repository secret,
which any workflow on any branch of the inventory can read. That is a smaller
guard than an environment's, but it is enough here: only you can push to the
inventory, the key is read-only and opens a repository of ciphertext, and the
store's pins still take an upload only from the workflow on `main`, run by the
schedule or by hand.

**The deploy key of the secrets repository,** a new key for CI alone, read-only.
GitHub takes a key on one repository only, so it is not one of any host's:

```bash
ssh-keygen -t ed25519 -N "" -C "inventory CI, delivery" -f deliver_key
gh repo deploy-key add deliver_key.pub --repo example-org/secrets --title "inventory CI, delivery"
gh secret set SECRETS_DEPLOY_KEY --repo example-org/inventory < deliver_key
shred -u deliver_key deliver_key.pub
```

`deploy-key add` makes a read-only key unless it is given `--allow-write`.

**Actions minutes.** The free plan gives a private repository 2,000 minutes a
month. The workflow runs every 3 hours, 8 times a day and about 240 times a
month, and each run, with Nix set up, `fleetmgr` fetched and the uploads made,
takes a few minutes: at 3 minutes, about 720 of the 2,000. Every 15 minutes
would be about 2,900 runs, past the allowance on its own. Hosts sync once a
day, so 3 hours of delay loses nothing. For a change that cannot wait, run
`fleetmgr deliver` yourself, then `fleetmgr host sync desk1`, as in
[Moving a host to delivery](#moving-a-host-to-delivery). GitHub's billing page
shows the minutes used.

**A paid plan, or a public repository: the environment `delivery`.** Where
environments are available, the deploy key can be kept in one that only `main`
may use, so that no other workflow reads it. Environments, with their secrets
and branch rules, are for private repositories on GitHub Pro, Team and
Enterprise plans; a free plan has them for public repositories only. In the
inventory's repository: Settings, Environments, New environment, named
`delivery`. Under Deployment branches and tags, choose Selected branches and
tags, then Add deployment branch or tag rule, type Branch, name `main`. The same
by `gh`:

```bash
echo '{"deployment_branch_policy":{"protected_branches":false,"custom_branch_policies":true}}' |
  gh api --method PUT repos/example-org/inventory/environments/delivery --input -
gh api --method POST repos/example-org/inventory/environments/delivery/deployment-branch-policies \
  -f name=main -f type=branch
```

Then set the key in the environment instead of the repository, with
`gh secret set SECRETS_DEPLOY_KEY --env delivery --repo example-org/inventory < deliver_key`,
which only the workflow's job in that environment, on `main`, reads. Add
`environment: delivery` to the workflow's job, as its comments say, and set
`oidc.environment = "delivery"` on the store, so that it refuses a token from
any other environment. The schedule can be shorter there too, where the minutes
are no limit.

## The workflow

Copy [`examples/deliver.yml`](examples/deliver.yml) to
`.github/workflows/deliver.yml` in the inventory, change `SECRETS_REPO` to
your secrets repository, and commit and push it to `main` as any signed
commit. For an `https://` store the name of the file is part of what the store
pins (`oidc.workflowRef`), and so is `main`. What it does:

- Its triggers are `schedule`, every 3 hours, and `workflow_dispatch`.
  Nothing else may start it, and a copy on another branch gets no token the
  store takes. A scheduled run can be late when GitHub is busy.
- It has `permissions: contents: read` at the top and, on the one job,
  `packages: write`, which lets the job's own `GITHUB_TOKEN` push to the
  package, and `id-token: write`, which goes with an `https://` store and is
  dropped once every host uses a registry. The step that runs
  `fleetmgr deliver` gets `GITHUB_TOKEN` in its environment, and Actions sets
  `GITHUB_ACTOR`. The checkout also keeps that token in `.git/config` for
  `git fetch origin`, so every later step can read it, and it can push to the
  package: that is one reason every action is pinned to a commit. The job runs on
  a GitHub-hosted runner, in no environment. For a paid plan or a public
  repository, its comments tell how to run the job in the environment
  `delivery`. Its only actions are GitHub's `actions/checkout` and
  `cachix/install-nix-action`, pinned by commit as fleet-manager's own are.
- It sets up ssh for the deploy key with `IdentitiesOnly=yes`,
  `BatchMode=yes` and GitHub's published host keys, those of
  `lib/forge-host-keys.nix`. Update them there and here if GitHub changes
  them.
- It runs `nix run .#fleetmgr -- deliver --all --ci --flake . --repo <the
  secrets clone>`: the fleetmgr of your inventory's own pin, so CI runs the
  code the hosts run. It signs nothing and asks nothing.
- **Exit status 2 does not fail the job.** It means a host was skipped. When
  its manifest names older commits than the branches now have, that is
  routine after you push a branch: your next `fleetmgr deliver` signs a new
  manifest. When its enrollment record names no bundle key, it is not: see
  [Hosts from before the bundle key](#hosts-from-before-the-bundle-key). The
  job's log has a line for each host skipped, with the reason. Status 1, an
  error, fails the job.

With an `oci://` address, you do not wait for the schedule: `fleetmgr deliver`
signs the manifests and pushes their tags. If the registry asks for
credentials it does not have, as `ghcr.io` does, it starts the workflow itself
with `gh workflow run deliver.yml`, and the workflow does the upload. So the
workflow runs every 3 hours, and when your `fleetmgr deliver` starts it. It
pushes each delivery host's bundle that changed: after a user's push, or under
a manifest you just signed, first versions included. This needs `gh`, as under
[Before you start](#before-you-start). The workflow works from `main` on
origin, so push first. The run ends with a line that says the host was left to
the workflow, and with exit status 0: the push is not done yet.
`gh run list --workflow deliver.yml --repo example-org/inventory` shows whether
it was. If `gh` is missing or fails, the host is skipped, the run exits with
status 2, and it says the command to run by hand. At an open registry, or with
`FLEETMGR_REGISTRY_USERNAME` and `FLEETMGR_REGISTRY_PASSWORD` set, `deliver`
uploads itself.

Run it once by hand: Actions, deliver, Run workflow, on `main`. With no
delivery host yet it says so and succeeds. If an `https://` store refuses it,
the journal on the store machine says which pin differed. If the registry
refuses it, check that the inventory has the Write role under Manage Actions
access ([The GHCR package](#the-ghcr-package)).

## Moving a host to delivery

The command that sets a host up makes its id and writes its definition, so
nobody makes an id by hand. Give it `--delivery <store url>`:

| The host is | Run |
|---|---|
| New | `fleetmgr host new desk1 --delivery https://store.example.org --flake inventory --repo secrets` and its other flags |
| In the inventory, and running | `fleetmgr host enroll desk1 --delivery https://store.example.org --flake inventory --repo secrets` |
| A running NixOS machine the inventory does not have | `fleetmgr host adopt desk1 --delivery https://store.example.org --flake inventory --repo secrets` and its other flags |

**A host that already runs needs an order.** The file is encrypted to the
host's bundle key, which only a release that has bundle keys makes. `host
enroll` runs the host's own `fleetmgr-secrets-sync init`, so on a host still on
an older release it stops: `desk1's own fleetmgr-secrets-sync makes no bundle
key: sync desk1 to a fleet-manager that has bundle keys, then run this again`.
So, for a host that already runs:

1. Pin a fleet-manager that has bundle keys and the OCI path in the inventory
   (`fleetmgr inventory pin --publish`).
2. Sync the host, so that it runs that release.
3. Run the command in the table above, with
   `--delivery oci://ghcr.io/example-org/fleet-delivery`. It makes the host's
   bundle key, records its `bundle_recipient`, and gives the host its address.

A host that already takes deliveries, enrolled before hosts had a bundle key,
has an order of its own:
[Hosts from before the bundle key](#hosts-from-before-the-bundle-key).

Each command in the table:

1. makes the host's id, 32 random hexadecimal digits, and writes it with the
   store's URL as `conf.fleet.delivery` into the host's definition.
   `--delivery-id` gives an id of your own. `host new` and `host adopt` write it
   into the `conf.nix` they write. `host enroll`, whose host the inventory has
   already, writes `delivery.nix` beside the definition, shows it, commits it,
   pushes `main` and publishes the host's branch;
2. enrolls the host's secrets and registers its deploy keys, as without
   `--delivery`;
3. then runs `fleetmgr deliver desk1`, which signs the manifest, the tag
   `delivery/desk1`, pushes it, and uploads the host's file. You see
   `desk1: delivered 1 48213`: version 1, and its size in bytes. Only you make
   the first upload of an id.

Then:

- **A new host** is installed from its file. The install line that `host new`
  shows, and that `fleetmgr install prep desk1` prints again, has the store,
  the id and the SHA-256 of your signers file after the host's name. The
  installer shows the path and the SHA-256 of the host's enrollment file, which
  `host new` asks for with the file, and takes the host's file from the store
  once `host new` has enrolled the host and delivered it. See
  [Installing a machine](installing.md).
- **A running host** takes the change at its next sync, over the forge as
  before. `fleetmgr host sync desk1 --flake inventory` hurries it. From the sync
  after that it asks the store only.

Check it: `fleetmgr host sync desk1`, then
`fleetmgr host check desk1 --flake inventory`.

The host's records of what it accepted stay as they are, since the commits are
the same ones. A user who pushes to their branch of the secrets repository is
delivered by CI within 3 hours; the host takes it at its next
sync.

A host cannot move straight from one address to another. It fetches only from
the address it has, and refuses a manifest that names another. Move it back to
the forge first, as under [Moving a host back](#moving-a-host-back), then give
it the new address with `fleetmgr host enroll desk1 --delivery <oci address>`.

**By hand.** The tools write nothing you cannot write. Set
`conf.fleet.delivery = { url = "https://store.example.org"; id = "<id>"; };` in
the host's definition, with an id from `openssl rand -hex 16` that nothing else
uses, commit it signed, push `main`, and run
`fleetmgr inventory publish --flake inventory --repo secrets`. Publish pushes the
host's branch, then does what `deliver` does for every host that has a store.

## Delivering and renewing

`fleetmgr deliver --all --flake inventory --repo secrets` is what publish does
for the hosts that have a store. Run it when you want a host's file brought
up to date. The commands that push a host's branch of the secrets,
`fleetmgr host secret`, `fleetmgr secrets user-keys`, `user-enroll` and
`user-retire`, end by running it for that host, and so do `host new`,
`host enroll` and `host adopt` with `--delivery`. `--dry-run` shows what it
would do. Its exit status is 0 when every host was delivered, unchanged or left
to the inventory's workflow, 2 when any was skipped, and 1 on an error. The
lines it prints, and what each reason for a skip means, are in
[The commands that show state](delivery-internals.md#the-commands-that-show-state).

A host skipped also stops the command that ran `deliver` for it: the commands
named above, and `inventory publish`, `inventory pin`, and `signing-key add`
and `remove`, end with an error at that step, after they have pushed.

A manifest is good for `windowDays`, 14 days by default. A host that holds one
that has run out stops updating, and says `stale`; it keeps running what it has.
So renew every host's manifest weekly:

```bash
fleetmgr deliver --all --renew --flake inventory --repo secrets --yes
```

`--renew` signs every manifest anew and reads every tip again, which also
raises the floors. A plain `deliver` signs a new one when less than half the
window is left, so a week is early enough and a missed week does no harm. Two
missed weeks do. Each renewal is a new file for every host, which hosts take
at their next sync.

A user timer on your machine is one way to run it. It needs the signing key
to be in an agent that the timer can reach, so it does not suit a key that
asks for a touch or a passphrase; set a calendar reminder instead.

```ini
# ~/.config/systemd/user/fleetmgr-renew.service
[Unit]
Description=Renew the delivery manifests

[Service]
Type=oneshot
Environment=SSH_AUTH_SOCK=<the socket of your agent>
ExecStart=<path to fleetmgr> deliver --all --renew --flake inventory --repo secrets --yes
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

## Moving a host back

Remove `conf.fleet.delivery` from the host's definition (for a host that was
given its store by `host enroll --delivery`, delete its `delivery.nix`), commit
it signed, push `main`, and publish:

```bash
fleetmgr inventory publish desk1 --flake inventory --repo secrets
```

A delivery host fetches from the store only, so the commit that unsets the
store reaches it only in a delivery. For a host that has a manifest and no
`url` any more, publish, and `fleetmgr deliver desk1`, make it one last
delivery, with the store and the id of its manifest, which the host still has
until it switches. The host's line in the run says that this is its last
delivery, and that it moves back to the forge. At `ghcr.io` your run signs the
last manifest and starts the inventory's workflow, which pushes the last
delivery under it, as for any host. CI never signs or deletes a manifest. The
host takes it at its next sync (`fleetmgr host sync desk1` hurries it),
switches, and from then on fetches from the forge with its deploy keys, which
it still has. Its records stay as they were. There is no switching by hand.

The manifest `delivery/desk1` stays while that delivery is inside its window,
so that a host that is off for a while still finds it, and a change you make in
the meantime is delivered too. It is signed anew only when a tip moves, never
for time alone. A later `deliver` or `publish`, once the window has run, asks
and deletes the tag on origin, and says `moved back to the forge, and its
manifest delivery/desk1 is removed`. After that the host is a host without a
store. At a registry, your run removes the manifest only if the registry holds
that last delivery. If it never got there, your run signs a new manifest
instead, with a fresh window. `fleetmgr deliver --all` also looks for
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
3. it retires the host's id at the store, with a request signed with your key.
   The store then answers 404 to the host and refuses uploads for it. The files
   stay in the store's history. For a host on an `oci://` address nothing of
   the fleet can delete the host's tag: your run sends the registry nothing,
   and the workflow has Write and not Admin. The step says so, and the host's
   last encrypted version stays in the package until you delete it by hand in
   the package's settings;
4. it lists what to rotate, with one more: the host's last file stays on its
   disk, its bundle key opens it for good, and it holds the host's
   configuration and its users' branches as they were. Remove the host's
   folder from the inventory and publish, so that no `deliver` asks for it
   again.

A host with no manifest took no deliveries, and none of this is done.

**Reviving.** A host retired by mistake has no source, since the store is its
only one, so it learns nothing new. `fleetmgr store revive desk1 --flake
inventory` takes the store and the id from the host's `conf.fleet.delivery`, or
from `--delivery` and `--delivery-id` if its folder is gone, and undoes the
retire. The manifest went with the retire, so then run `fleetmgr deliver desk1`.

## What host check shows

`fleetmgr host check desk1 --flake inventory` has a step called Delivery for a
host whose manifest your checkout has, which is so once `deliver` or
`publish` has run in it. It needs your copy of the inventory's keys
(`fleetmgr trust signers`). It shows:

- the manifest, `its manifest, signed <time>, good until <time>`, or a
  failure, `its manifest ran out at <time>: run fleetmgr deliver --renew`;
- the store's newest version, `the store's newest version is 3, 48213
  bytes`, with a note when it is over 8 MiB, since a host takes up to 32 MiB
  by default; or a failure when the store has none for the host's id, with
  `fleetmgr deliver desk1` to run;
- what the host last accepted: `desk1 accepted the newest version, good until
  <time>`, or the version it did accept and that its next sync takes the
  newest, or that it has accepted no delivery yet.

The health step shows the host's freshness record beside the last sync
(`delivery format 1, version 3, signed <time>, good until <time>`), and fails
once that time has passed. It also shows the notice every account at the host
gets when a sync stops, with what to do:

| Notice | It means | What to do |
|---|---|---|
| `stale` | What the host has is past its window, and nothing newer passed | `fleetmgr deliver --renew` |
| `time` | The host's clock is not synchronized, or reads earlier than its last delivery was signed | Look at `timedatectl` on the host |
| `delivery-behind` | The store serves a file older than the one the host took, for three runs; then it is `rollback` | `fleetmgr deliver desk1` |
| `delivery-missing` | The store has no file for the host's id | `fleetmgr deliver desk1`, or `fleetmgr store revive desk1` if it was retired |
| `delivery-refused` | Its newest file failed the host's checks, and the notice says which | `journalctl -u config-auto-update -u fleetmgr-delivery-fetch` on the host, then deliver again |

A store that cannot be reached shows nothing: the host tries again at its next
sync. A package that is not public, or a registry that asks for a password, is
`unreachable` to a host too, and records no notice. Only the journal of
`fleetmgr-delivery-fetch` on the host says so, with "is it public?".
`fleetmgr host check` reads the registry anonymously, as a host does, and shows
it as a failure.

## Hosts from before the bundle key

A host's file at the store is encrypted to its bundle key, which
`fleetmgr-secrets-sync init` makes and the host's enrollment record names as
`bundle_recipient`. A host enrolled before fleet-manager had bundle keys has
neither. `fleetmgr deliver` skips it, with `its enrollment record names no
bundle key: run fleetmgr host enroll desk1 to add one`, and exits 2. The
commands that deliver at their end stop there with an error, after they have
pushed: `inventory publish`, `inventory pin`, `signing-key add` and `remove`,
`host secret`, `host rekey` and the `secrets` commands that push the host's
branch. CI skips the host too.

`fleetmgr host enroll desk1` makes the key with the host's own
`fleetmgr-secrets-sync`, so only once the host runs a fleet-manager that has
bundle keys. On an older one it stops, with `desk1's own fleetmgr-secrets-sync
makes no bundle key: sync desk1 to a fleet-manager that has bundle keys, then
run this again`, and enrolls nothing. A delivery host on an older
fleet-manager also opens its file with its age key, not a bundle key. So move
the delivery hosts in this order:

1. From the inventory checkout, move the inventory to the fleet-manager with
   bundle keys, with the fleetmgr of the pin as it is now, which still
   encrypts to the age key:
   `nix run .#fleetmgr -- inventory pin --publish --flake .`. Do this once for
   all the delivery hosts, before step 2 for any of them: a newer fleetmgr
   would skip them. Each host takes that delivery and switches. Until step 2,
   its syncs say `delivery-refused`, with `the download did not finish in its
   sandbox`, since it has no `bundle.key` yet.
2. For each host, with your own fleetmgr, run
   `fleetmgr host enroll desk1 --delivery https://store.example.org --flake
   inventory --repo secrets`, with the store the host has already. If the host
   has not switched yet, it stops with the message above: run
   `fleetmgr host sync desk1 --flake inventory`, then this again. The host's
   `init` makes `bundle.key`, and the record on `host/desk1` is updated in a
   commit of its own, `host-enroll: desk1, its bundle key`, and pushed. The
   push moved the host's branch, so `--delivery` then delivers the host a new
   file, encrypted to its bundle key, and the run syncs and checks the host,
   which now opens its file. Without `--delivery`, run `fleetmgr deliver
   desk1` yourself.

A host that syncs from the forge needs only step 2, without `--delivery`, once
it has synced to the new pin, and only before it moves to a store. A new host
gets its bundle key from the installer, which comes from the fleet-manager the
inventory pins: pin one with bundle keys before `fleetmgr host new
--delivery`.

## When something is wrong

- **CI fails to push to the registry (401, 403 or 404).** Usually the job
  lacks `packages: write`, or the inventory does not have the Write role under
  the package's Manage Actions access, or the package was pushed by hand and
  never given that role. Fix the role or the workflow's permissions. Never
  grant Admin.
- **A host says `delivery-refused`: "the registry's manifest for this machine
  is not that of a delivery", or "the file does not hold a bundle padded as a
  delivery's is".** The tag holds something `fleetmgr deliver` did not push, or
  the file was not made by this release's `deliver`. `fleetmgr deliver` makes
  a new one.
- **A host says `delivery-refused`: "the registry sent the file on to an
  address this machine does not take it from".** Usually the redirect's host is
  not in `conf.fleet.delivery.blobHosts`. `journalctl -u
  fleetmgr-delivery-fetch` on the host names it.
- **A host is `unreachable` for a registry, with no notice.** Is the package
  public? The journal of `fleetmgr-delivery-fetch` says "is it public?" when
  the registry lets no one read it without a credential.
- **CI fails with 401 or 403 at an `https://` store.** The store's journal has
  the reason in its `result` field: a repository or owner id, the workflow's
  name, the branch, the environment or the audience that is not the pinned one.
  A job in an environment against a store with none pinned is refused, and so
  is a job in none against a store that pins `delivery`. Compare them with the
  store machine's `oidc` options and the job's `environment:`.
- **CI fails with 409, "a newer manifest is stored".** A run fetched just
  before you delivered. The next run is right.
- **CI skips a host,** and exits 2. If the manifest names older commits than
  the branches, run `fleetmgr deliver`. If the host's enrollment record names
  no bundle key, see
  [Hosts from before the bundle key](#hosts-from-before-the-bundle-key).
- **A refusal with 507.** The store's disk has less than `minFreeBytes` free,
  or CI's cap for an id was reached; the prune clears the second.
- **A host says `delivery-refused`.** Its file failed a check. `deliver` makes
  a new one, which is right unless the cause is on the host. Two causes are
  the bundle key. `the download did not finish in its sandbox`, with a unit
  that cannot load its credential `bundle-identity`, means the host has no
  `bundle.key`. `the file does not decrypt with this machine's bundle key, or
  it is damaged` means the host's record names another bundle key than the
  host has. For both, run `fleetmgr host enroll desk1 --flake inventory`, then
  `fleetmgr deliver desk1`. On a host whose fleet-manager predates bundle keys,
  `host enroll` stops with a message: see
  [Hosts from before the bundle key](#hosts-from-before-the-bundle-key).
- **Install prep says the manifest names another commit,** is missing or has
  run out. Run `fleetmgr deliver desk1`, then prep again. If it says
  `fleet/allowed_signers` in the pinned commit is not your copy, take the change
  with `fleetmgr trust signers`.
- **The installer says there is nothing to take yet.** It waits, and says why:
  the store has no file for the host (enroll it and deliver it), the file was
  refused, or it holds a commit older than the line pins (deliver). Enter tries
  again. If the file holds a newer commit than the line pins, run install prep
  again. A file refused with `(decrypt)` after `--identity` means the document
  had no bundle key: see [Variants](secrets-runbooks.md#variants) in
  *Secrets runbooks*.

The store's refusals, the host's notices and their reasons are each listed in
[Failure modes and debugging](delivery-internals.md#failure-modes-and-debugging).

<!-- book:bottom -->
---

[← 13. Secrets runbooks](secrets-runbooks.md) · [Contents](README.md) · [Appendix A. Configuration reference →](configuration.md)
<!-- /book:bottom -->
