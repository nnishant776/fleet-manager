# 13. Delivery runbook

<!-- book:top — written by `fleetmgr docs` from SUMMARY.md and the headings; do not edit -->
[← 12. Secrets runbooks](secrets-runbooks.md) · [Contents](README.md) · [Appendix A. Configuration reference →](configuration.md)
<!-- /book:top -->

How to set up delivery from start to end, and to run it afterwards: the store
machine, Cloudflare, the inventory's GitHub settings and workflow, moving a
host to the store, the weekly renewal, and what `host check` shows. The
examples use the hosts `desk1` and `laptop3`, the store `store.example.org`,
and the repositories `example-org/inventory` and `example-org/secrets`. Use
your own names. What delivery is, and how it keeps a host safe, is in
[Delivery: hosts that fetch from a store](delivery.md).

Delivery is optional, and a host without it is not touched. Do the parts in
this order. The store machine, Cloudflare, GitHub and the workflow need no host
at all, and nothing changes for a host until you move it in
[Moving a host to delivery](#moving-a-host-to-delivery).

<!-- book:sections -->
In this chapter:

- [Before you start](#before-you-start)
- [The store machine](#the-store-machine)
- [cloudflared and Cloudflare](#cloudflared-and-cloudflare)
- [GitHub settings for the inventory](#github-settings-for-the-inventory)
- [The workflow](#the-workflow)
- [Moving a host to delivery](#moving-a-host-to-delivery)
- [Delivering and renewing](#delivering-and-renewing)
- [Moving a host back](#moving-a-host-back)
- [What host check shows](#what-host-check-shows)
- [When something is wrong](#when-something-is-wrong)
<!-- /book:sections -->

## Before you start

- **The store machine.** A NixOS machine that is yours alone. It is never a
  delivery host of its own store: it syncs from the forge as hosts do today,
  or you manage it by hand. A store that is down must not stop you repairing
  the machine it runs on.
- **A Cloudflare zone** for the store's hostname, and `cloudflared` on the
  store machine, which only makes outgoing connections.
- **An inventory with host branches.** A host's file holds its own branch,
  `host/<name>`, so `hostBranches = true` in `lib.mkFleet`, as in
  [A private fleet](private-fleet.md). The runner of the workflow below
  needs the apps of your inventory on `x86_64-linux`, so list it in
  `extraSystems` if no host of yours is one.
- **A fleet-manager new enough to know `conf.fleet.delivery`,** pinned in the
  inventory. If it is not, run `fleetmgr inventory pin` first.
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

## The store machine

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
| `oidc.ref`, `oidc.environment` | `refs/heads/main`, `delivery` | The branch the workflow runs from, and the Actions environment its job runs in |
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

At Cloudflare, add these. They save the service some work and stop some junk
early. **None of them is the boundary:** the service enforces every rule
itself, and holds with Cloudflare out of the way.

- **A Cache Rule** for paths that start with `/v1/`: bypass the cache. The
  service already answers `Cache-Control: no-store`.
- **WAF custom rules** that block, for `/v1/bundles/`, any method but `GET`
  and `HEAD`; for `/v1/upload/`, any method but `PUT`; for `/v1/retire/`,
  `/v1/revive/` and `/v1/check`, any method but `POST`. For the first:

  ```
  (starts_with(http.request.uri.path, "/v1/bundles/") and not http.request.method in {"GET" "HEAD"})
  ```
- **A rate limit** on the write paths, and a cap on the size of a request's
  body, as far as your plan allows.

Do not put Cloudflare Access in front of the store. A token for it would be a
secret stored in CI, in front of an endpoint that checks every request itself.

Check that it answers, from anywhere:

```bash
curl -i https://store.example.org/v1/bundles/00000000000000000000000000000000   # 404
curl -i -X DELETE https://store.example.org/v1/bundles/00000000000000000000000000000000   # 405, or 403 from a WAF rule
```

## GitHub settings for the inventory

**The numeric ids.** The store pins them, not the names:

```bash
gh api repos/example-org/inventory --jq .id            # repositoryId
gh api repos/example-org/inventory --jq .owner.id      # repositoryOwnerId
```

Put them in the store's `oidc` options and rebuild the store machine.

**The environment `delivery`.** It holds the deploy key, and only `main` may
use it. Environments, with their secrets and branch rules, are for private
repositories on GitHub Pro, Team and Enterprise plans; a free plan has them
for public repositories only. In the inventory's repository:
Settings, Environments, New environment, named `delivery`. Under Deployment
branches and tags, choose Selected branches and tags, then Add deployment
branch or tag rule, type Branch, name `main`. The same by `gh`:

```bash
echo '{"deployment_branch_policy":{"protected_branches":false,"custom_branch_policies":true}}' |
  gh api --method PUT repos/example-org/inventory/environments/delivery --input -
gh api --method POST repos/example-org/inventory/environments/delivery/deployment-branch-policies \
  -f name=main -f type=branch
```

**The deploy key of the secrets repository,** a new key for CI alone, read-only.
GitHub takes a key on one repository only, so it is not one of any host's:

```bash
ssh-keygen -t ed25519 -N "" -C "inventory CI, delivery" -f deliver_key
gh repo deploy-key add deliver_key.pub --repo example-org/secrets --title "inventory CI, delivery"
gh secret set SECRETS_DEPLOY_KEY --env delivery --repo example-org/inventory < deliver_key
shred -u deliver_key deliver_key.pub
```

`deploy-key add` makes a read-only key unless it is given `--allow-write`.
The secret belongs to the environment, so no other workflow reads it.

## The workflow

Copy [`examples/deliver.yml`](examples/deliver.yml) to
`.github/workflows/deliver.yml` in the inventory, change `SECRETS_REPO` to
your secrets repository, and commit and push it to `main` as any signed
commit. The name of the file is part of what the store pins
(`oidc.workflowRef`), and so is `main`. What it does:

- Its triggers are `schedule`, every 15 minutes, and `workflow_dispatch`.
  Nothing else may start it, and a copy on another branch gets no token the
  store takes. A scheduled run can be late when GitHub is busy.
- It has `permissions: contents: read` at the top and `id-token: write` on the
  one job, which runs on a GitHub-hosted runner in the environment `delivery`.
  Its only actions are GitHub's `actions/checkout` and
  `cachix/install-nix-action`, pinned by commit as fleet-manager's own are.
- It sets up ssh for the deploy key with `IdentitiesOnly=yes`,
  `BatchMode=yes` and GitHub's published host keys, those of
  `lib/forge-host-keys.nix`. Update them there and here if GitHub changes
  them.
- It runs `nix run .#fleetmgr -- deliver --all --ci --flake . --repo <the
  secrets clone>`: the fleetmgr of your inventory's own pin, so CI runs the
  code the hosts run. It signs nothing and asks nothing.
- **Exit status 2 does not fail the job.** It means a host was skipped because
  its manifest names older commits than the branches now have. That is
  routine after you push a branch: your next `fleetmgr deliver` signs a new
  manifest. Status 1, an error, fails the job.

Run it once by hand: Actions, deliver, Run workflow, on `main`. With no
delivery host yet it says so and succeeds. If the store refuses it, the
journal on the store machine says which pin differed.

## Moving a host to delivery

1. Make the host's id, 32 hexadecimal digits that nothing else uses:

   ```bash
   openssl rand -hex 16
   ```

2. In the host's definition, in the inventory's `main`:

   ```nix
   conf.fleet.delivery = {
     url = "https://store.example.org";
     id = "0123456789abcdef0123456789abcdef";
   };
   ```

   `windowDays` (14) and `maxBytes` (32 MiB) are the other options, and the
   defaults are right to start with. The host keeps its deploy keys and its
   `conf.fleet.repo.url`.
3. Commit it signed, push `main`, and publish:

   ```bash
   fleetmgr inventory publish --flake inventory --repo secrets
   ```

   Publish pushes the host's branch, then does what `deliver` does for every
   host that has a store: it signs the manifest, the tag `delivery/desk1`,
   pushes it, and uploads the host's file. You see `desk1: delivered 1 48213`:
   version 1, and its size in bytes. Only you make the first upload of an id.
4. The host takes the change at its next sync, over the forge, as before; run
   `fleetmgr host sync desk1 --flake inventory` to hurry it. From the sync
   after that it asks the store only.
5. Check it: `fleetmgr host sync desk1`, then
   `fleetmgr host check desk1 --flake inventory`.

The host's records of what it accepted stay as they are, since the commits are
the same ones. A user who pushes to their branch of the secrets repository is
delivered by CI within the quarter of an hour; the host takes it at its next
sync.

## Delivering and renewing

`fleetmgr deliver --all --flake inventory --repo secrets` is what publish does
for the hosts that have a store. Run it when you want a host's file brought
up to date. The commands that push a host's branch of the secrets,
`fleetmgr host secret`, `fleetmgr secrets user-keys`, `user-enroll` and
`user-retire`, end by running it for that host. `--dry-run` shows what it
would do. Its exit status is 0 when every host was delivered or unchanged, 2
when any was skipped, and 1 on an error.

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

Unset `conf.fleet.delivery.url`, or remove `conf.fleet.delivery`, and
publish. The deploy keys are still there, so the host can fetch from the forge
again. There is one catch. A delivery host fetches from the store only, and
`deliver` and `publish` leave a host without a `url` alone, so the change that
moves it back is not uploaded to the store. Until the tools do it, reach the
host once by another way, as you would any machine you repair over SSH, so that
it takes its branch from the forge.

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
| `delivery-missing` | The store has no file for the host's id | `fleetmgr deliver desk1`, or revive the id if it was retired |
| `delivery-refused` | Its newest file failed the host's checks, and the notice says which | `journalctl -u config-auto-update -u fleetmgr-delivery-fetch` on the host, then deliver again |

A store that cannot be reached shows nothing: the host tries again at its next
sync.

## When something is wrong

- **CI fails with 401 or 403.** The store's journal has the reason in its
  `result` field: a repository or owner id, the workflow's name, the branch,
  the environment or the audience that is not the pinned one. Compare them
  with the store machine's `oidc` options.
- **CI fails with 409, "a newer manifest is stored".** A run fetched just
  before you delivered. The next run is right.
- **CI skips a host,** and exits 2: the manifest names older commits than the
  branches. Run `fleetmgr deliver`.
- **A refusal with 507.** The store's disk has less than `minFreeBytes` free,
  or CI's cap for an id was reached; the prune clears the second.
- **A host says `delivery-refused`.** Its file failed a check. `deliver` makes
  a new one, which is right unless the cause is on the host.

<!-- book:bottom -->
---

[← 12. Secrets runbooks](secrets-runbooks.md) · [Contents](README.md) · [Appendix A. Configuration reference →](configuration.md)
<!-- /book:bottom -->
