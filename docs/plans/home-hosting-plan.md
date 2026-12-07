# Plan: hosting the bundle delivery, apps, an identity provider and a VPN at home

A living plan, updated as each question is settled in discussion. Started
2026-12-06 as a push-only device plan for pi1; rewritten 2026-12-07
when the direction changed, and again the same day with three research
results (OCI delivery, certificates, IPv6 prefixes and the router). Nothing
here is built yet, apart from what is merged on main (delivery, #75–#80).

How to read it: **Confirmed** is what the user has stated or chosen.
**Leaning** is the current direction, not yet final. **Open** is still under
discussion, with what research found. **Dropped** keeps the options we left,
and why, so they are not proposed again.

Names: `pi1` is the test Raspberry Pi; `example.org` stands for the one
domain, `lab.example.org` for its subdomain at deSEC; addresses are from
the documentation ranges.

## The architecture at a glance

The target, as the decisions below stand (one VM host; ways A and B of
connecting it are in "Networking"):

```mermaid
flowchart TB
    net["Internet<br/>(IPv6 direct, IPv4 only via Cloudflare, CGNAT)"]

    subgraph router["TP-Link router"]
        rt["· /64 to the LAN by SLAAC (may change)<br/>· IPv6 firewall: one pinhole per VM<br/>· IPv4 NAT, behind the ISP's CGNAT"]
    end

    subgraph vmhost["VM host"]
        hostnote["an ordinary fleet host, NixOS<br/>· prefix watcher → router pinholes, deSEC AAAA<br/>· keeps the VMs off the LAN"]
        vmapps["VM: apps (k3s)<br/>Traefik, cert-manager,<br/>external-dns"]
        vmidp["VM: IdP"]
        vmvpn["VM: VPN<br/>WireGuard"]
        hostnote --- vmapps & vmidp & vmvpn
    end

    cf["Cloudflare<br/>zone example.org<br/>NS lab → deSEC<br/>tunnel names"]
    desec["deSEC<br/>zone lab.example.org<br/>AAAA per VM (60 s)<br/>CNAME per app"]
    ghcr["GHCR (public package)<br/>one encrypted bundle per fleet host"]
    fleet["fleet hosts (any network)"]

    net -->|inbound IPv6| rt
    rt <-->|"flat LAN (the prefix watcher rewrites the pinholes)"| hostnote
    net -->|IPv4, via Cloudflare| cf
    hostnote -.->|outbound tunnel, optional| cf
    hostnote -->|prefix watcher and external-dns write the records| desec
    cf -->|NS delegation| desec
    fleet -->|anonymous pull| ghcr
```

## The setting (confirmed facts)

- **Free tiers only:** Cloudflare's free plan, GitHub Free; the inventory is
  a private repository.
- **The network:** an ordinary consumer router (a TP-Link router), no DMZ
  or VLANs, so every machine sits on one flat LAN.
- **IPv4 is behind the ISP's CGNAT:** no public IPv4, so nothing at home can
  be reached over IPv4 from outside except through an outbound tunnel (or a
  relay with a public address).
- **IPv6 is native:** the router gives the LAN a global /64 by SLAAC; the
  ISP may change that prefix from time to time. Inbound IPv6 needs firewall
  pinholes on the router, which key on the full address.
- **One domain only:** registered with Google Cloud Domains; its DNS zone is
  on Cloudflare (free plan). No second domain will be bought.
- **The router's IPv6 firewall rules can be written by a program:** they
  sit under the router's security settings, and the user has a working
  client that creates and updates them through the `tplinkrouterc6u`
  library's logged-in session (the library has no named method for them;
  the endpoint is used directly).
- **pi1** (a Raspberry Pi 5) is a **test machine** for now. Other
  machines take its roles later, and it comes back into the fleet as an
  ordinary host.
- **Delivery is merged** (#75–#80): opt-in per host, deploy keys kept on
  every host, nothing changed for hosts without it.

## Confirmed decisions

1. **pi1 is not retired.** It moves in and out of the fleet with a
   switch in its own definition, in the private inventory.
2. **The switch is its repository URL.** Out of the fleet means both
   `conf.fleet.repo.url` and `conf.secrets.repo.url` are null (an assertion
   forbids clearing only the first). Everything that depends on fleet
   secrets follows the same switch:
   - its admin's login keys come from the secrets repository in the fleet
     and from the definition outside it (otherwise it is locked out);
   - the hotspot (its password is a fleet secret) is on only in the fleet;
   - the edge-only parts are on only outside it.
3. **`/etc/nixos` stays.** It holds only pi1's own slice (its
   `host/pi1` branch), so the framework keeps working on it for
   manual edits and updates. Its secrets snapshot likewise holds only its
   own branch.
4. **Updates on it are manual:** `conf.fleet.autoUpdate.enable = false`,
   then `fleet-sync-now` (or `fleetmgr host sync`) when wanted;
   `resetLocalChanges = false` so local edits survive a sync.
5. **Deploy keys stay on the device.** Deregistering them on GitHub while it
   is out is **optional, behind a flag**; the same keys are registered
   again when it returns (their public halves are in its enrollment record).
   No cleanup ever deletes the key files or the age identity.
6. **The machine that runs a bundle store must not take its own deliveries
   from it** (a broken store would block its own fix; a compromised store
   could withhold its host's security updates). With a registry instead of
   a store of our own (below), this question disappears.
7. **VMs get their own IP addresses**, so each service is reachable on its
   own.
8. **The VPN server lives in its own VM.**
9. **One Cloudflare Tunnel can carry many hostnames**, one per app, routed by
   hostname. On the free plan, Universal SSL covers the apex and one level of
   wildcard (`app.example.org`, not `app.sub.example.org`).
10. **The identity provider gets its own VM** (2026-12-07), like the VPN;
    the k3d cluster's VM holds the other apps.
11. **IPv4 is not a priority.** First goal: the apps working and reachable
    from the internet in at least one way (directly over IPv6, or through
    the tunnel).
12. **A single root domain.** Everything (names, certificate validation,
    dynamic records) works within the one domain.
13. **DNS records are managed by external-dns in the cluster, at deSEC**
    (desec.io), for the dynamic `A`/`AAAA` records; how deSEC and the
    Cloudflare zone share the one domain is in "Open: DNS and certificates".
14. **The machine is not chosen yet, and may or may not have Ethernet.** The
    plan documents both: VMs bridged onto the LAN (Ethernet), and VMs routed
    behind the host (Wi-Fi). The choice is made at implementation.
15. **The router's IPv6 pinholes are kept current by a program** using the
    router's own API (see "Networking").
16. **fleet-manager gets no VM handling** (2026-12-08): no fleet module for
    VMs and no `fleetmgr vm` command. A VM host declares its VMs in its own
    definition, with microvm.nix, as the `pi-gw` design does.

The test Pi's switch (decisions 1 to 5):

```mermaid
stateDiagram-v2
    direction LR
    state "In the fleet" as infleet
    state "Out of the fleet" as outfleet

    infleet --> outfleet: repo URLs null (the change rides its last sync)
    outfleet --> infleet: URLs set again, push once, then host enroll re-registers keys

    infleet: conf.fleet.repo.url = inv
    infleet: conf.secrets.repo.url = sec
    infleet: syncs (by hand, manual)
    infleet: login keys from its secrets
    infleet: hotspot on
    infleet: deploy keys registered

    outfleet: conf.fleet.repo.url = null
    outfleet: conf.secrets.repo.url = null
    outfleet: no sync, edits and rebuilds by hand in /etc/nixos
    outfleet: login keys from its config
    outfleet: hotspot off, edge parts on
    outfleet: deploy keys kept on disk, deregistered if flagged

    note right of infleet
        always kept: /etc/nixos (its own slice), its age identity, its key files
    end note
```

## Leaning

- **Bundle delivery through GHCR** (a public package) instead of the
  self-hosted store; details, risks and the setup that makes it safe are in
  "Open: delivery through GHCR".
- **Apps in a native k3s cluster, one VM per node,** on a fleet host. The
  user planned k3d, then asked about k3s node VMs to simulate real nodes;
  the comparison ("The cluster's shape") favours k3s node VMs: one server
  and one or two agents to start, grouped so they start and stop together.
  For the user to confirm.
- **The `CNAME` split for DNS:** the host's prefix watcher keeps one `AAAA`
  per VM current at deSEC (60 s TTL), and external-dns publishes each app's
  name as a `CNAME` to it.
- **TLS terminated inside the cluster** (cert-manager, a publicly trusted
  CA), so clients reach the cluster directly over IPv6, not through
  Cloudflare's proxy.

## Open

### Delivery through GHCR (research of 2026-12-07)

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
| The package page shows the owner, publish times, per-version download counts, and possibly a linked repository's name and README | Low to medium; the linked private repository would break the rule of no private names in public | Do not link the package to the inventory (no `org.opencontainers.image.source`); create it by a first push, then grant the inventory access under "Manage Actions access"; check the page logged out before making it public; a neutral package name; ideally a dedicated account or organization that owns only this package |
| Public is irreversible; over 5,000 downloads of a version, deleting needs GitHub support | Low | Accept |
| Tags are mutable; there are no immutable tags or retention rules | Availability only: hosts' records refuse an older bundle | Withhold Admin from every token |
| A token that can push can delete if it has Admin | Medium (history and availability) | Give the inventory's Actions the **Write** role only, never Admin (to test with a throwaway package: whether Write really blocks deletes is unconfirmed) |
| The maintainer's push token: GHCR takes only classic PATs, and `write:packages` reaches every package the account can write | High if leaked | Maintainer pushes nothing: CI does every upload; the maintainer signs the manifest, pushes the tag, and starts the workflow (`gh workflow run`, the maintainer's normal `gh` login, not a registry token) |
| GitHub sees hosts' addresses and polling times; free use is "currently free" with a month's notice of change, no documented rate limit | Low | Poll with jitter; the self-hosted store stays as a fallback |
| A forged age file (age is public-key: anyone can encrypt to a host) | Integrity holds: the host checks the signed manifest before using anything | Already in the design: stage 1 unprivileged, root re-fetches with fsck |

**The client a host needs** (in stage 1, unprivileged): the anonymous token;
`HEAD` the manifest by tag; if the digest changed, `GET` the manifest by
digest and check its hash; cap the manifest (about 64 KB), require exactly
one layer of the expected media type with a capped size; `GET` the blob,
following the redirect only to `*.githubusercontent.com` and never sending
the token there; hash while streaming; refuse a mismatch.

**Code it needs:** an OCI backend for `fleetmgr deliver` (CI uploads) and for
the host's stage 1 fetch; `conf.fleet.delivery.url` taking an `oci://ghcr.io/
<owner>/<name>` form beside `https://`. The manifest, the bundle and every
host check stay as they are; `fleetmgr-store` stays as the alternative.

**Docker Hub** is the weaker fallback: 100 anonymous pulls per 6 hours per
address, and CI needs a stored token (OIDC needs a paid plan).

### DNS and certificates on one domain (research of 2026-12-07)

**How Cloudflare and deSEC share the domain.** Cloudflare cannot forward
queries for its own zone to another provider. What works on the free plan:

- **The zone stays on Cloudflare; one subdomain is delegated to deSEC**, for
  example `lab.example.org`, with `NS` records (and a `DS` record for
  DNSSEC) in the Cloudflare zone. Direct names live under it
  (`app.lab.example.org`); tunnel names stay in the Cloudflare part
  (`app.example.org`). **Recommended.**
- Moving the whole zone to deSEC would lose Cloudflare Tunnel hostnames on
  the free plan: a tunnel's `cfargotunnel.com` target only serves names in a
  zone of the same Cloudflare account, and a "partial" setup needs a
  Business plan.

The layout, with the `CNAME` split (see "Dynamic records" below):

```mermaid
flowchart TB
    reg["registrar (Google Cloud Domains)<br/>NS for example.org → Cloudflare"]

    subgraph cf["Cloudflare zone"]
        cfrec["zone example.org (free plan, DNSSEC signed)<br/>example.org, www …<br/>proxied or tunnel names<br/>(Cloudflare ends TLS)"]
        cfns["lab NS → ns1.desec.io, ns2.desec.org"]
        cfds["lab DS → the deSEC child zone's key"]
    end

    subgraph desec["deSEC zone"]
        a["zone lab.example.org (delegated, DNSSEC signed)<br/>k8s AAAA 2001:db8::…:aaaa, TTL 60<br/>idp AAAA 2001:db8::…:bbbb, TTL 60<br/>vpn AAAA 2001:db8::…:cccc, TTL 60"]
        c["app1 CNAME k8s.lab.example.org<br/>app2 CNAME k8s.lab.example.org"]
        t["_acme-challenge.app1 TXT …"]
    end

    watcher["host's prefix watcher<br/>(dynDNS, prefix only,<br/>own scoped token)"]
    extdns["external-dns<br/>(webhook provider,<br/>own scoped token)"]
    certman["cert-manager<br/>(deSEC webhook, token:<br/>TXT at these names only)"]

    reg -->|"NS for example.org"| cf
    cf -->|"lab NS and DS delegate the lab zone"| desec
    a -->|"AAAA records written by"| watcher
    c -->|"CNAME records written by"| extdns
    t -->|"TXT records written by"| certman
```

A prefix change rewrites three `AAAA` records; every `CNAME` stays as it
is.

**deSEC's limits that shape the design:**
- **Minimum TTL** for records written through its API is about 3600 s (on
  request, deSEC grants lower). Records written through its **dynDNS**
  endpoint get 60 s, and that endpoint can update **just the prefix** of
  existing `AAAA` records (`ipv6=<prefix>/64`), which fits VMs whose suffix
  never changes.
- **Rate limits:** 300 record writes per domain per day, 2,000 API requests
  per account per day (reads included).
- **Scoped tokens:** a token can be limited by domain, **exact** subname,
  record type and write permission (no wildcards, so one policy per
  `_acme-challenge.<name>`); a restricted token can still read every record;
  a token allowed to manage tokens can lift its own limits, so none gets
  that.

**Dynamic records: who writes what.**
- external-dns reaches deSEC through a community webhook provider (deSEC
  is not built in): `desec-community/external-dns-desec-webhook-rs` (aware
  of deSEC's rate limits and minimum TTL) or `michelangelomo/…` (still in
  development).
- If external-dns wrote every app's `AAAA`, a prefix change would leave
  stale addresses for up to an hour (the 3600 s TTL), and it needs to see
  the VM's current global address (see "k3d or native k3s").
- **The split that avoids both:** the prefix watcher on the host (the same
  one that rewrites the router's pinholes) keeps one `AAAA` per VM current
  through deSEC's dynDNS endpoint, 60 s TTL, prefix only (for example
  `k8s.lab.example.org`); external-dns manages each app's name as a `CNAME`
  to it, which never changes with the prefix. Or ask deSEC for a lower
  minimum TTL and let external-dns write `AAAA` directly.

**Certificates (TLS ends in the cluster).**
- **Cloudflare has no publicly trusted certificate an origin can install**
  (its Origin CA is trusted only by its proxy; edge certificates are not
  exportable).
- **The CA:** either Let's Encrypt (free, no account) or **Google Trust
  Services through the user's Google Cloud project** (free; an External
  Account Binding key from `gcloud publicca external-account-keys create`,
  used within 7 days, one ACME account per key; directory
  `https://dv.acme-v02.api.pki.goog/directory`). That the domain is
  registered at Google Cloud Domains does not matter: validation is by DNS.
  cert-manager handles both, with `externalAccountBinding` for GTS.
- **The DNS-01 challenge at deSEC:** no RFC2136 there, so a community
  cert-manager webhook; `pr0ton11/cert-manager-desec-webhook` is the most
  active (v0.1.7, October 2026; needs cert-manager 1.19+; arm64 and amd64).
  cert-manager does not endorse webhooks: pin its version.
- **Its token:** a deSEC token whose policies allow only `TXT` writes at the
  exact `_acme-challenge.<name>` subnames in the `lab` zone, and nothing by
  default. This is the single-domain way to narrow it: no second domain
  needed. Stolen, it can still pass DNS-01 for those names, and read the
  zone's records.
- **The 3600 s TTL on `TXT` records** can make rapid ACME retries see a
  stale value; a renewal every few weeks is fine. Use the CA's staging
  directory while setting up.
- **Plan for 45-day certificates** (Let's Encrypt's default falls to 64 days
  in Feb 2027 and 45 in Feb 2028).
- **CAA** in both zones: `issue "letsencrypt.org; validationmethods=dns-01;
  accounturi=…"` or `issue "pki.goog"`, and check what Cloudflare actually
  serves for its zone (it adds its own CAA records for Universal SSL). CAA
  stops a stranger, not someone holding the DNS token.

How a certificate is issued and renewed (inside the apps' VM):

```mermaid
sequenceDiagram
    participant CM as cert-manager<br/>(Certificate for app1.lab.example.org)
    participant CA as ACME CA<br/>(Let's Encrypt, or GTS with the Google Cloud EAB key)
    participant W as deSEC webhook
    participant D as deSEC
    participant T as Traefik

    CM->>CA: 1. new order
    CA-->>CM: 2. challenge, put TXT at _acme-challenge.app1
    CM->>W: 3. present the challenge
    W->>D: 3. TXT _acme-challenge.app1.lab… (scoped token)
    CA->>D: 4. look up the TXT (DNSSEC-signed)
    CA-->>CM: 5. certificate
    CM->>T: the certificate in a Secret
    Note over D,T: Traefik serves app1.lab.example.org with it
    Note over CM,T: renewed by cert-manager well before the 45-day end
```

A visitor's request, end to end (IPv6, TLS ends in the cluster):

```mermaid
sequenceDiagram
    participant B as browser
    participant DNS as DNS (deSEC)
    participant R as router pinhole
    participant H as VM host
    participant V as apps VM
    participant T as Traefik
    participant S as app1's Service
    participant P as pod

    B->>DNS: app1.lab.example.org?
    DNS-->>B: CNAME k8s.lab… then AAAA #lt;current prefix#gt;::aaaa
    B->>R: TLS (IPv6) to ::aaaa, port 443
    R->>H: allowed by the pinhole
    Note over R,H: bridged or routed
    H->>V: to the apps VM
    V->>T: Traefik, certificate from cert-manager
    T->>S: app1's Service
    S->>P: pod
```

**IPv4 clients** (not a priority, confirmed decision 11): behind CGNAT they
cannot reach a direct name. When wanted, a tunneled name in the Cloudflare
zone serves them, where Cloudflare sees plaintext. The identity provider
keeps one issuer URL, so it stays on its direct name.

### k3d or native k3s inside the VM (research of 2026-12-07)

- **k3d has no first-class IPv6** (its issue is open; one user patched it
  in), and its nodes are Docker containers: its load balancer would publish
  container addresses, so external-dns would need a fixed `target`
  annotation, which does not follow a prefix change.
- **Native k3s** in the VM publishes the node's own addresses for a
  `LoadBalancer` Service, by the Service's IP families (`PreferDualStack` or
  IPv6 single-stack, or it publishes the private IPv4). Dual-stack must be
  chosen when the cluster is created; with router advertisements supplying
  the default route, `accept_ra=2`. A prefix change likely needs a k3s
  restart to refresh node addresses (unconfirmed); the `CNAME` split above
  makes that irrelevant for DNS.
- **Inside a VM, k3d's isolation argument no longer applies** (the VM is the
  boundary), so its IPv6 gaps decide it: **native k3s in the VM is the
  better fit.** For the user to confirm.

### The cluster's shape: k3d's container nodes or k3s node VMs (2026-12-08)

The user's question: to simulate real Kubernetes nodes, k3d with several
nodes in one VM, or native k3s with one VM per node?

| | k3d: several nodes in one VM | k3s: one VM per node |
|---|---|---|
| What a node is | A privileged Docker container; every node shares the VM's kernel | A VM with its own kernel, systemd and network stack |
| Failing a node | Stop or kill its container; a partition by `docker network disconnect`. No reboot, no kernel or disk failure | Stop, crash or reboot the VM; a partition by host firewall rules on its interface; kernel and OS failures are real |
| Upgrading a node | Replace the container (k3d recreates); no OS or kubelet upgrade path | A real rolling upgrade: drain, new NixOS system and k3s for that VM, restart it, return it |
| Limits per node | Docker limits per container (`--agents-memory`), one shared scheduler | Each VM's own memory and CPUs |
| Isolation between nodes | None: privileged containers on one kernel | A kernel each: an escape on one node does not reach another |
| Networking | A Docker bridge; k3d's nginx load balancer maps the VM's ports; weak IPv6 | Real addresses on the VMs' bridge; native IPv6; one ingress node exposed |
| Storage | `local-path` inside containers (host folders mounted) | Each VM's own disk: real node-local behaviour; shared storage only if added |
| Building and resetting | Seconds (`k3d cluster create/delete`) | Minutes (VM builds and boots) |
| Memory | Low: one kernel, containers | A kernel and a k3s agent per VM (about 0.3–0.5 GB each, plus about 1.6 GB for the server) |
| Managed by | A k3d config file and its CLI | NixOS: `services.k3s` per VM, all in the VM host's definition |
| How real it is | Good for testing manifests and scheduling | Close to separate machines |

**To simulate real nodes, k3s with one VM per node.** k3d is the tool for
fast, throwaway clusters; its nodes are containers, so node failures,
upgrades, limits and isolation are all only approximations, and its IPv6
gaps work against this plan's direct exposure.

**On one host, several node VMs still share one machine:** they add
isolation between groups of apps, per-node limits and rolling upgrades, not
availability. They also bring node-to-node networking on the VMs' bridge and
the storage question (`local-path` ties a pod's volume to one node; moving
it needs shared storage such as NFS from the host, or Longhorn).

**Suggested start:** one server VM (SQLite, the default) and one or two agent
VMs, for example one for public-facing apps and one for the rest; more agents
when wanted. Three servers with embedded etcd only when the cluster spans
several physical machines. The IdP stays in its own VM, outside the cluster
(confirmed decision 10). For the user to choose.

**Pinholes with several node VMs:** only the entry points need one, and the
entry point need not be a server node:
- **the ingress node:** Traefik and ServiceLB run on one node chosen with a
  label (ServiceLB only on nodes labelled
  `svccontroller.k3s.cattle.io/enablelb=true`). `k8s.lab.example.org` points
  at it, and its pinhole carries every app; inside the cluster, Traefik
  reaches pods on any node;
- **the IdP VM** and **the VPN VM**, each its own;
- **never** the Kubernetes API (port 6443) or the kubelet: those stay inside
  the VMs' bridge.
If the ingress node is down, the apps are unreachable until it is back; on
one host there is nothing to fail over to anyway.

### The cluster's internals: its own network, the server's address, the join tokens (2026-12-08)

Not designed before; this is how the node VMs find the server and prove
they may join. The VMs are declared in the VM host's own definition
(confirmed decision 16), so everything below lives there and in that host's
secrets.

**A network for the cluster alone.** Each node VM gets a second interface on
a host-only bridge, `brk3s`, with fixed addresses (for example `10.77.0.10`
for the server, `.11` and `.12` for the agents, and a ULA if IPv6 is wanted
inside). It has no uplink, never touches the LAN, is the same with Ethernet
or Wi-Fi, and does not change when the ISP changes the prefix.
- k3s uses it for everything between nodes: `services.k3s.nodeIP` is the
  node's `brk3s` address, `--flannel-iface=<that interface>` in
  `extraFlags`, and the API is reached at `https://10.77.0.10:6443`.
- Each node VM keeps its LAN-side interface (way A or B) for going out
  (image pulls); only the ingress node's has a pinhole.
- The IdP VM can have an address on `brk3s` too, for the stable internal
  back channel ("Signing in"), with bridge rules allowing only the nodes
  to reach it on 443.

```mermaid
flowchart TB
    LAN["LAN side (way A bridge or way B routed)<br/>outbound for every VM, pinholes: ingress node, IdP"]
    subgraph host["VM host"]
        subgraph brk3s["brk3s: host-only bridge, fixed addresses, no uplink"]
            S["k3s server VM<br/>10.77.0.10<br/>API :6443"]
            A1["agent VM 1 (ingress)<br/>10.77.0.11"]
            A2["agent VM 2<br/>10.77.0.12"]
            I["IdP VM<br/>10.77.0.20 :443"]
        end
    end
    A1 -- "join, API, kubelet,<br/>flannel VXLAN" --> S
    A2 -- "join, API, kubelet,<br/>flannel VXLAN" --> S
    A1 -- "OIDC back channel :443" --> I
    A2 -- "OIDC back channel :443" --> I
    S --- LAN
    A1 --- LAN
    A2 --- LAN
    I --- LAN
```

**The server's address.** Each agent's definition sets
`services.k3s.serverAddr = "https://10.77.0.10:6443"`. The server's API
certificate carries its node address among its names; `--tls-san` adds a
name if one is wanted. The API is never published: `kubectl` from the
maintainer's machine goes through SSH to the VM host and a port forward to
the server's `brk3s` address. The server's admin kubeconfig
(`/etc/rancher/k3s/k3s.yaml`) stays on the server VM; a copy on the
maintainer's machine is a cluster-admin credential.

**The tokens.**
- **Two secrets,** generated once (`openssl rand -hex 32`): the **server
  token** (`tokenFile` on the server; another server would join with it)
  and the **agent token** (`agentTokenFile` on the server, `tokenFile` on
  each agent). An agent token lets a node join as an agent, never as a
  server.
- **Pinning the server's CA.** A bare token makes an agent's first join
  trust whatever CA answers (trust on first use; on a host-only bridge, a
  small risk). To pin it, bring the server up first, then take its full
  agent token (format `K10<the CA's hash>::node:<secret>`, in the server's
  `/var/lib/rancher/k3s/server/`), and store that as the agents' token:
  agents then check the server's CA on every join. So the first bring-up
  has two steps: the server, then the agents.
- **Where they live:** in the VM host's file in the secrets repository
  (`k3s/server_token`, `k3s/agent_token`), encrypted to the host and the
  recovery key, reaching the host through the fleet's normal secrets path.
- **How they reach a VM** (the `pi-gw` design's way: secrets as systemd
  credentials, never in the Nix store or on a VM's disk):

```mermaid
flowchart LR
    SR["secrets repository<br/>VM host's file:<br/>k3s/server_token, k3s/agent_token"]
    subgraph host["VM host"]
        SN["sops-nix<br/>one secret per VM, same key,<br/>readable by that VM's QEMU user only"]
        Q["QEMU (as guest-&lt;vm&gt;)<br/>microvm.credentialFiles"]
    end
    subgraph vm["node VM"]
        C["system credential<br/>k3s-token"]
        K["k3s.service<br/>ImportCredential=k3s-token<br/>--token-file /run/credentials/k3s.service/k3s-token"]
    end
    SR -- "fleet sync, decrypted<br/>with the host's identity" --> SN
    SN -- "/run/secrets/k3s-token-&lt;vm&gt;" --> Q
    Q -- "passed at boot" --> C
    C --> K
```

  In Nix, roughly (names to confirm at implementation):

  ```nix
  # On the VM host, per node VM:
  sops.secrets."k3s-token-k3s-agent1" = {
    key = "k3s/agent_token"; group = "guest-k3s-agent1"; mode = "0440";
  };
  microvm.vms.k3s-agent1.config = {
    microvm.credentialFiles.k3s-token = "/run/secrets/k3s-token-k3s-agent1";
    services.k3s = {
      enable = true; role = "agent";
      serverAddr = "https://10.77.0.10:6443";
      tokenFile = "/run/credentials/k3s.service/k3s-token";
      nodeIP = "10.77.0.11";
      extraFlags = [ "--flannel-iface=enp0s5" ];   # the brk3s interface
    };
    systemd.services.k3s.serviceConfig.ImportCredential = "k3s-token";
  };
  ```

- **Rotation:** a new token in the secrets repository, the host's next sync,
  then the server's token changed (k3s has a `token rotate` command; its
  exact use to confirm) and the node VMs restarted (the group target makes
  that one command).

### Node to node, inside the cluster (2026-12-08)

Each node VM has two interfaces: one on `brk3s`, the host-only cluster
bridge (fixed addresses, no uplink), and one on the LAN side (way A's bridge
or way B's routed bridge) for going out, and for the ingress node, for
coming in. **All node-to-node traffic uses `brk3s`:** `nodeIP` is the
`brk3s` address and flannel's interface is the `brk3s` one, so the nodes
never talk to each other over the LAN side.

**What crosses `brk3s` between node VMs** (each allowed only between node
VMs, by the host's `bridge` rules on that bridge):

| Port | From → to | What it carries |
|---|---|---|
| 6443/TCP | agents → server | joining, and the API (k3s's supervisor shares the port) |
| 10250/TCP | server → every node, nodes → nodes | the kubelet: logs, `exec`, metrics |
| 8472/UDP | every node ↔ every node | flannel's VXLAN: all pod-to-pod traffic between nodes, encapsulated |
| 2379–2380/TCP | servers ↔ servers | etcd, only with several servers (not at first) |
| 443/TCP | node VMs → the IdP VM | the sign-in back channel (the IdP has a `brk3s` address too) |

Pods talk to pods on other nodes inside VXLAN, so the host sees only
node-to-node UDP 8472; which pod may talk to which is the cluster's
NetworkPolicies' job. VXLAN is unencrypted, which is fine on a bridge that
exists only in the host's memory; flannel's WireGuard backend would encrypt
it once nodes span several physical machines.

**What the node VMs may not do:**
- reach each other over the LAN side (the host drops VM-to-VM traffic
  there, so `brk3s` is the only path between VMs, and only on the ports
  above);
- reach any LAN machine, the router's admin page or the VM host;
- be reached from the LAN.

**Pods going out.** A pod's traffic to the internet leaves through its node:
k3s rewrites it to the node's LAN-side address (masquerade), and it goes out
like the node's own (way A: through the router; way B: through the host's
NAT). Traffic from a pod to a LAN address is rewritten the same way, then
dropped by the host's rules; a NetworkPolicy denying the private ranges
stops it earlier, inside the cluster.

**A visitor's request across nodes:** the router's pinhole → the ingress
node's LAN-side interface, port 443 → Traefik (ServiceLB) → the app's
Service → a pod, on this node or another, reached over VXLAN on `brk3s`.

```mermaid
flowchart TB
    NET["Internet"]
    R["Router<br/>pinhole: ingress node :443"]
    LAN["LAN machines"]
    subgraph host["VM host"]
        LS["LAN side<br/>(way A bridge or way B routed)<br/>VM-to-VM dropped, LAN dropped"]
        subgraph n1["ingress agent VM"]
            n1l["LAN-side interface"]
            T["Traefik, ServiceLB"]
            n1k["brk3s 10.77.0.11"]
        end
        subgraph n2["agent VM"]
            n2k["brk3s 10.77.0.12"]
            P["app pod"]
            n2l["LAN-side interface"]
        end
        subgraph s["server VM"]
            sk["brk3s 10.77.0.10<br/>API :6443"]
            sl["LAN-side interface"]
        end
        BR["brk3s bridge (host-only)<br/>allowed: 6443, 10250, 8472/UDP between nodes"]
    end
    NET --> R
    R -- ":443" --> LS
    LS --> n1l
    n1l --> T
    T -- "to the Service's pod" --> n1k
    n1k -- "VXLAN 8472/UDP" --> BR
    BR --> n2k
    n2k --> P
    n2k -- "kubelet, flannel" --- BR
    sk -- "API, join" --- BR
    n2l -- "pods' and nodes' egress:<br/>internet only" --> LS
    sl -- "internet only" --> LS
    LS -. "dropped" .-x LAN
```

### Exposing apps through a Cloudflare Tunnel (2026-12-08)

The user asked whether a tunnel inside one of the VMs, which works like a
hole through the router's firewall, is safe in this arrangement.

**What the hole is.** cloudflared dials out to Cloudflare; visitors' requests
come back down that connection, so the router's firewall never sees them as
inbound. The hole ends at cloudflared, inside the VM it runs in, and goes
on to whatever cloudflared forwards to. **It is as safe as what cloudflared
will forward to, and what its VM can reach.**

**The risks, and what closes each:**

| Risk | What closes it |
|---|---|
| **The Cloudflare account is a remote control for the tunnel.** Whoever controls the account, or an API token with tunnel or network write rights, can add a private-network route (a CIDR, "WARP to Tunnel") to it, and since cloudflared 2023.9.0 every connector proxies traffic to any routed range: the `warp-routing` switch is gone, and no connector-side setting refuses it. With a dashboard-managed tunnel (a token) they can also send any public name anywhere the VM reaches; whether the edge can push ingress rules to a locally managed one is not documented | **Bound cloudflared's reach; the account cannot be shut out.** A locally managed tunnel (ingress rules in the NixOS configuration, `services.cloudflared.tunnels.<id>.ingress`, a credentials file), no private routes in the account, and cloudflared in **a VM of its own** whose way out the host limits (next row). A route added in the account then reaches nothing new |
| **cloudflared's reach is its VM's reach** | On the ingress node VM that reach includes the k3s API, the other nodes' kubelets and the IdP, which the node itself needs, so the host cannot take them away; only the unit's own `IPAddressDeny=` can, and root in that VM undoes it. In **its own VM** the host enforces it: out to Cloudflare's edge on 7844 TCP and UDP (443 is optional: update checks and error reports; cloudflared runs without it, with `--no-autoupdate` and updates from nixpkgs), DNS and NTP, and to the ingress node's tunnel entrypoint on `brk3s`; nothing on the LAN, not the router, not the host, no other VM or port |
| **A wildcard route sends every name to Traefik**, so an app meant to stay internal becomes public as soon as it has a router under the zone | One explicit public name per app in the tunnel's ingress, no wildcard, and a **dedicated Traefik entrypoint** for tunnel traffic with only the public apps' routers attached; anything else answers 404 |
| **Apps that trust the source address:** requests from the tunnel arrive from cloudflared, a local address, so an app (or a middleware) that treats local addresses as trusted would let anyone in | No trust by source address anywhere; the visitor's address comes from `CF-Connecting-IP`, believed only on the tunnel entrypoint; sign-in through the IdP for every app |
| **The tunnel credential,** stolen, lets someone run a connector for the tunnel and take a share of its traffic | It lives only on the tunnel's VM, as a systemd credential, never in the Nix store; rotate it (a new tunnel credential) on any suspicion |
| **Cloudflare sees plaintext,** since it ends visitors' TLS | Accept it for those apps, or keep them on the direct IPv6 path; the IdP stays direct ("DNS and certificates") |
| **The Cloudflare account itself** controls the zone's DNS and the tunnels | Hardware-key two-factor; API tokens scoped to the least they need |
| **An admin app exposed by mistake** | Cloudflare Access (free for small teams) in front of admin-only names, as a second gate; the k3s API never through the tunnel |

**Where to run cloudflared: in a small VM of its own** (suggested; revised
2026-12-08, as the `warp-routing` switch an earlier version relied on no
longer exists). The tunnel VM joins `brk3s` with a fixed address (for
example `10.77.0.30`), and the host's bridge rules let it reach only the
ingress node's tunnel entrypoint (for example `10.77.0.11:8081`, Traefik's
tunnel entrypoint, exposed by ServiceLB); its LAN-side interface may go out
only to 7844. It holds no secret but the tunnel credential. A compromised
cloudflared, a stolen account or a route added in the dashboard then all
end at Traefik's public routers. The cost: one more VM of a few hundred MB.
(On the ingress node VM instead, the LAN, the router and the host stay
safe, by the host's rules, but the cluster's insides are guarded only by
the unit's `IPAddressDeny=` inside that VM; in a pod, only by a
NetworkPolicy.)

```mermaid
flowchart LR
    V["Visitor (IPv4 or IPv6)"]
    CF["Cloudflare edge<br/>ends TLS, DDoS protection,<br/>optional Access"]
    subgraph host["VM host"]
        subgraph tun["tunnel VM"]
            CD["cloudflared (systemd)<br/>locally managed ingress:<br/>app1.example.org → 10.77.0.11:8081"]
        end
        subgraph ing["ingress node VM"]
            T["Traefik<br/>tunnel entrypoint :8081<br/>(public apps' routers only)"]
        end
        X["k3s API, kubelets, IdP,<br/>the host, other VMs and ports"]
    end
    LANR["LAN machines, the router's admin page"]
    P["app1 pods"]
    V -- "HTTPS to app1.example.org" --> CF
    CD -- "outbound only: 7844 TCP and UDP" --> CF
    CF -. "requests come back<br/>down the tunnel" .-> CD
    CD -- "brk3s, :8081 only" --> T
    T -- "to the app's pods" --> P
    CD -. "blocked by the host" .-x X
    CD -. "blocked by the host" .-x LANR
```

**Verdict:** with a locally managed tunnel, no private routes, explicit
names, a dedicated entrypoint, cloudflared in its own VM limited at the
host, and no trust by source address, the tunnel exposes exactly the listed
apps, much as a pinhole to Traefik would, with Cloudflare's protection in
front and its view of the plaintext as the price. What remains is outside
the host's reach: the Cloudflare account (it controls the zone's DNS
either way) and the tunnel credential (whoever holds it can serve the
tunnel's names).

### Signing in: an app in the cluster, the IdP in its own VM (2026-12-08)

The apps and the IdP talk through OpenID Connect (the authorization code
flow with PKCE). The **redirects go through the visitor's browser**
("front channel"); only the code exchange and the key download go **from
the app to the IdP directly** ("back channel"). So the two VMs need only
one narrow path between them.

The example: Grafana in the cluster at `grafana.lab.example.org`, signing in
through the IdP at `idp.lab.example.org` (any OIDC provider; for example
Kanidm, which has a NixOS module).

**What is set up beforehand (the control plane of it):**
- In the IdP (its VM's NixOS configuration): a client `grafana`, its secret,
  its allowed redirect URI
  `https://grafana.lab.example.org/login/generic_oauth`, and the scopes
  `openid profile email`.
- In Grafana (cluster config and a Kubernetes Secret): the IdP's issuer URL
  `https://idp.lab.example.org`, the client id and secret, the same redirect
  URI.
- Certificates: Grafana's from cert-manager in the cluster; the IdP's from
  the IdP VM's own ACME client (NixOS `security.acme`, whose lego library has
  a deSEC provider; a deSEC token limited to `TXT` at
  `_acme-challenge.idp`).
- DNS: `grafana` is a `CNAME` to `k8s.lab.example.org` (the ingress node),
  `idp` an `AAAA` of its own; both kept current as in "DNS and certificates".
- Pinholes: the ingress node's and the IdP VM's, port 443 each.

**The sign-in, step by step:**

```mermaid
sequenceDiagram
    autonumber
    actor U as Visitor's browser
    participant G as Grafana (apps VM, via Traefik)
    participant I as IdP (IdP VM)
    U->>G: GET https://grafana.lab.example.org/
    G-->>U: 302 to https://idp.lab.example.org/authorize<br/>client_id=grafana, redirect_uri, scope=openid profile email,<br/>state, nonce, code_challenge (PKCE)
    U->>I: GET /authorize (follows the redirect)
    I-->>U: sign-in page
    U->>I: credentials (password, passkey)
    I-->>U: 302 to https://grafana.lab.example.org/login/generic_oauth<br/>?code=…&state=…
    U->>G: GET /login/generic_oauth?code=…&state=…
    Note over G,I: back channel: Grafana's pod to the IdP VM, port 443
    G->>I: POST /token (code, code_verifier, client id and secret)
    I-->>G: ID token (a JWT signed by the IdP), access token
    G->>I: GET /jwks (the IdP's public keys, cached)
    I-->>G: keys
    Note over G: checks the ID token's signature, issuer, audience,<br/>nonce and expiry, then creates its own session
    G-->>U: 302 to / with Grafana's session cookie
    U->>G: GET / (signed in)
```

Steps 1–9 are redirects carried by the browser: the IdP and Grafana never
need to reach each other for them, and the browser only needs to reach both
public names. Steps 10–13 are the only direct traffic between the VMs.

**Where the packets go:**

```mermaid
flowchart LR
    B["Visitor's browser<br/>(internet)"]
    R["TP-Link router<br/>pinholes: ingress node :443, IdP VM :443"]
    subgraph host["VM host"]
        subgraph apps["k3s node VMs"]
            ING["ingress node<br/>Traefik"]
            GP["Grafana pod<br/>(any node)"]
        end
        IDP["IdP VM<br/>:443"]
    end
    B -- "front channel: steps 1–9 (redirects)" --> R
    R --> ING
    R --> IDP
    ING --> GP
    GP -- "back channel: steps 10–13<br/>only allowed VM-to-VM path" --> IDP
```

**What the host must allow between VMs:** on a shared bridge, VM-to-VM
packets never reach the host's routing, so they are filtered at the bridge
(nftables `bridge` family, per VM interface) in both ways A and B:
- the cluster's node VMs to the IdP VM, TCP 443: allowed (the back channel);
- node VMs among themselves: what k3s needs (6443, 10250, flannel's VXLAN
  8472/UDP);
- everything else between VMs, and between VMs and other LAN machines:
  dropped.
**DNS goes out; the packets stay in.** The back channel uses the IdP's
public name, so its certificate matches. Resolving that name goes out like
any lookup (the pod's CoreDNS → the VM's resolver → the internet → deSEC,
cached for the record's TTL), but the address it returns is the IdP VM's
own, on the same /64 as the cluster's VMs, so the connection stays inside
the host and never goes out through the router. Two consequences:
- **Sign-ins depend on outside DNS:** if the internet or deSEC is down and
  the answer is no longer cached, the back channel cannot find the IdP,
  even though it is next door.
- **Just after a prefix change,** a cached old address (up to the 60 s
  TTL) points nowhere until it expires.
Both go away with a stable internal address for the IdP (on the cluster's
internal network, below) and a local answer for its name: a CoreDNS
`hosts` entry in the cluster mapping `idp.lab.example.org` to that internal
address. The name, and so the certificate, stay the same; only the lookup
becomes local. Optional; the plain public lookup works when the internet
does.

**Variations:**
- **Apps with no OIDC of their own** sit behind Traefik's `forwardAuth`
  middleware with an auth proxy (for example oauth2-proxy) in the cluster:
  the proxy does the same flow as Grafana above and gives the app the
  signed-in user in a header. The back channel is then the proxy's.
- **The VPN** can use the IdP for its sign-in the same way (its VM to the
  IdP VM, 443), or stay on keys alone; with keys alone, it still works when
  the IdP is down.

**When the IdP is down:** new sign-ins fail; sessions already made in each
app continue until they expire. Hence the break-glass way in (see "Risks").

**Clocks:** ID tokens carry issue and expiry times, so both VMs need time
sync.


### Networking: two ways, chosen at implementation (confirmed decision 14)

Common to both:
- **Each VM has a fixed MAC and a stable interface identifier** (EUI-64 or a
  static token; not the RFC 7217 "stable privacy" kind, which changes with
  the prefix), so its global address is always "current prefix + its own
  suffix".
- **One prefix watcher on the host** (`ip -6 monitor address`, plus a
  periodic check) reacts to a new prefix: it rewrites the router's
  pinholes, updates the VMs' `AAAA` records at deSEC (dynDNS, prefix only),
  and (Wi-Fi way only) the proxy entries and routes.
- **The host keeps the VMs off the LAN:** a VM may reach the router and the
  internet, not other LAN machines; LAN machines may not reach a VM, except
  the maintainer's SSH where wanted. The rules differ by way (below).
- IPv4 for the VMs: outbound only (CGNAT), through the router's NAT.

What happens when the ISP changes the prefix:

```mermaid
flowchart TB
    isp["ISP: new /64"] --> ra["router's RA"]
    ra --> link["host's LAN link gets 2001:db8:new::/64"]
    ra -.-> vms["VMs follow<br/>way A: SLAAC from the router<br/>way B: radvd re-advertises the new prefix on the VMs' bridge<br/>either way: new prefix + same suffix"]
    link --> watcher["ip -6 monitor address<br/>(prefix watcher on the host)"]

    watcher -->|new prefix seen| ru["router updater<br/>one login, rewrite each VM's IPv6 pinhole<br/>to new prefix + its suffix, logout"]
    watcher -->|new prefix seen| dd["deSEC dynDNS<br/>prefix-only update of k8s/idp/vpn AAAA, TTL 60<br/>CNAMEs untouched"]
    watcher -->|new prefix seen| wb["way B only<br/>proxy NDP entry and /128 route per VM<br/>old ones removed"]
```

**A. Ethernet: VMs bridged onto the LAN.**
- A host bridge holds the physical NIC; each VM's tap joins it. Each VM is
  an ordinary LAN host: SLAAC from the router, which follows a prefix change
  by itself.
- Isolation: nftables rules in the `bridge` family on the host, per VM port
  (allow the router's MAC and addresses, drop the LAN's IPv4 range and its
  IPv6 /64 otherwise).
- Changes needed: the bridge and the per-port rules in a fleet module; no
  proxying, no radvd.

```mermaid
flowchart TB
    router["router"]
    lan["LAN (Ethernet)"]
    other["other LAN machines"]
    router --- lan
    lan --- other

    subgraph vmhost["VM host"]
        eth0["eth0"]
        br0["br0 (bridge)"]
        rules["nftables bridge rules per VM port<br/>VM ↔ router and internet: allowed<br/>VM ↔ other LAN machines: dropped"]
        tap1["tap1"]
        tap2["tap2"]
        tap3["tap3"]
        vm1["apps VM"]
        vm2["IdP VM"]
        vm3["VPN VM"]
        note["each VM: its own MAC, SLAAC address from the router<br/>= prefix + its EUI-64 suffix"]
        eth0 --- br0
        br0 --- tap1 & tap2 & tap3
        tap1 --- vm1
        tap2 --- vm2
        tap3 --- vm3
        rules -.- br0
        note -.- vm2
    end

    lan --- eth0
```

**B. Wi-Fi: VMs routed behind the host.** A Wi-Fi client interface cannot
join a bridge (it would need 4-address mode, which consumer routers do not
offer), so:
- an internal bridge for the VMs; radvd on it re-advertises whatever prefix
  the LAN has (`prefix ::/64 { Base6Interface <lan>; }`, re-read on every
  advertisement), so VMs follow a new prefix;
- the prefix watcher adds one proxy-NDP entry on the LAN link and one `/128`
  route to the bridge per VM, and drops the old ones (kernel and networkd
  proxy NDP are per address). ndppd 0.2.x (in nixpkgs) can proxy a whole
  prefix instead, but is in maintenance, and its 1.0 rewrite changes its
  config format;
- with forwarding on, `IPv6AcceptRA=yes` on the LAN link, or the host loses
  its own address and route;
- IPv4 for the VMs through NAT on the host;
- isolation: ordinary `forward` rules on the host;
- how the router reaches a VM: it asks "who has this address?" on the LAN,
  the host answers for the VM (proxy NDP) with its own MAC, then routes the
  packet to the bridge.

```mermaid
flowchart TB
    router["router"]
    lan["LAN (Wi-Fi)"]
    other["other LAN machines"]
    router --- lan
    lan --- other

    subgraph vmhost["VM host"]
        wlan0["wlan0<br/>LAN address by SLAAC, IPv6AcceptRA=yes, forwarding on"]
        fwd["forward rules<br/>VM ↔ internet allowed, VM ↔ LAN dropped<br/>IPv4 NAT"]
        brvm["brvm (internal bridge, fe80::1)<br/>radvd: advertises wlan0's prefix"]
        vm1["apps VM"]
        vm2["IdP VM"]
        vm3["VPN VM"]
        note["each VM: its own MAC, address = advertised prefix<br/>+ its EUI-64 suffix, gateway fe80::1"]
        wlan0 -->|"routes: 2001:db8:…::aaaa/128 → brvm (one per VM)"| fwd
        fwd --> brvm
        brvm --- vm1 & vm2 & vm3
        note -.- vm2
    end

    router -->|"who has 2001:db8:…::aaaa?"| wlan0
    wlan0 -->|"the host answers with its own MAC (proxy NDP entry per VM)"| router
    lan --- wlan0
```

**Considered: an OpenWrt VM as the VMs' router.** Its `odhcpd` can relay the
LAN's /64 to the VMs behind it (router advertisements, DHCPv6 and proxy NDP
in "relay" mode) and should follow a prefix change; its firewall can match
only a VM's suffix (`dest_ip '::23/-64'` in rules), which survives prefix
changes. But: its WAN must be bridged to Ethernet (so it does not help on
Wi-Fi); relay mode is reported fragile; it is not NixOS, so not managed by
the fleet (and not a microvm.nix guest); and **the TP-Link still filters
inbound IPv6 first, so its pinholes are needed anyway.** Not recommended:
way A or B on the NixOS host does the same with fewer parts.

**The router updater.**

- **The router's pinholes follow through a program** (confirmed decision
  15). The router keys IPv6 rules on the full address, so each prefix
  change needs each rule rewritten. The library has no named method for the
  IPv6 rules, but its logged-in session reaches them (the user's working
  client). The design:
  - **one updater, on one trusted LAN host** (a fleet host, never a VM or
    anything exposed): the prefix is the same for the whole LAN and each
    VM's suffix is fixed, so one service computes every VM's new address and
    rewrites every rule; one copy of the router's password;
  - **triggered by the host seeing a new prefix** (`ip -6 monitor address`),
    with a periodic check as a backstop;
  - **the router's admin password** in that host's fleet secrets, read
    through a systemd credential, in a sandboxed unit whose only network is
    the router; HTTPS to the router if its firmware allows it. The password
    controls the whole LAN (DNS, DHCP, forwards, firmware), so no other
    machine holds it;
  - one login per run, then `logout()`: the router allows one web session
    at a time, and a held session locks out its web UI;
  - packaged locally (`buildPythonPackage` from PyPI; its dependencies are
    in nixpkgs), pinned to a version, since new firmware can break it.

### The VPN for IPv4 clients

With CGNAT, a VPN at home is reachable over IPv6 only. Options: a relay
with a public IPv4 (a small VPS or a free cloud VM), an overlay that
traverses NAT (Tailscale-style, or self-hosted Headscale published through
the tunnel), or Cloudflare's private-network routing with WARP clients
(that needs private routes, so a connector meant to reach the routed
ranges, with its own VM and rules: not the app tunnel's VM, whose point is
reaching nothing).

### Which machine hosts the VMs

pi1 was the first candidate, but the user said earlier it would not
host VMs. To settle: which machine, KVM on it, and Ethernet (which makes
bridged VMs possible).

### The DMZ inside the host: one policy for every VM (2026-12-08)

The router has no DMZ, so the VM host is the DMZ: it stands between the
internet, the LAN and every VM, and enforces one default-deny policy for
**all** VMs, the k3s node VMs as much as the IdP and the VPN. Each VM's own
NixOS firewall is a second layer; inside the cluster, NetworkPolicies and
Pod Security are a third.

```mermaid
flowchart TB
    NET["Internet"]
    R["Router (flat LAN, pinholes:<br/>ingress node :443, IdP :443, VPN UDP)"]
    LAN["LAN machines"]
    subgraph host["VM host: the DMZ firewall (nftables, default deny)"]
        subgraph k3s["k3s node VMs (on brk3s)"]
            SRV["server"]
            ING["ingress agent"]
            AG["agent"]
        end
        IDP["IdP VM"]
        VPN["VPN VM"]
    end
    NET --> R
    R -- "443 only" --> ING
    R -- "443 only" --> IDP
    R -- "WireGuard UDP only" --> VPN
    ING -- "k3s ports on brk3s" --> SRV
    AG -- "k3s ports on brk3s" --> SRV
    ING -- "443" --> IDP
    AG -- "443" --> IDP
    SRV -- "443" --> IDP
    VPN -- "only the destinations<br/>VPN clients may use" --> LAN
    LAN -. "dropped (but the maintainer's<br/>SSH to the host)" .-x host
```

**The policy, per VM** (everything not listed is dropped):

| VM | In from the internet | In from other VMs | Out |
|---|---|---|---|
| k3s server | nothing | agents on `brk3s`: 6443 (API), 10250 (kubelet), 8472/UDP (flannel) | the internet (image pulls) 443, DNS, NTP; the IdP 443 on `brk3s`; agents on `brk3s` (kubelet, flannel) |
| k3s ingress agent | 443 (and 80 for redirects) through its pinhole | the server and agents: the k3s ports; the tunnel VM: the tunnel entrypoint (8081) on `brk3s` | as the server |
| tunnel VM (if a tunnel is used) | nothing (its tunnel is outbound) | nothing | Cloudflare's edge 7844 TCP and UDP, DNS, NTP; the ingress node's tunnel entrypoint on `brk3s` |
| k3s agent | nothing | the server and agents: the k3s ports | as the server |
| IdP | 443 through its pinhole | the node VMs: 443 on `brk3s` (the back channel) | the internet 443 (its ACME account, the CA), DNS, NTP; mail if it sends any |
| VPN | its WireGuard UDP port through its pinhole | nothing | **what VPN clients may reach, listed explicitly** (for example some LAN machines, the apps' internal names); the internet if clients route through it |
| every VM | | | never the router's admin page, never the VM host, never other LAN machines (the VPN's list aside) |

**How the host enforces it:**
- **Anti-spoofing first:** each VM's interface may send only from that VM's
  own MAC and addresses (nftables `bridge` rules per interface), so a
  compromised VM cannot pose as another or as the router (no forged ARP,
  neighbour or router advertisements).
- **Way A (bridged on the LAN):** `bridge`-family rules per VM interface.
  Inbound from the router with a source outside the LAN's ranges is the
  internet (allowed to the VM's listed ports); a source inside the LAN's
  IPv4 range or /64 is a LAN machine (dropped).
- **Way B (routed):** the host's `forward` rules, plus `bridge` rules on the
  VMs' bridge for VM-to-VM traffic, which never reaches routing.
- **`brk3s`:** `bridge` rules per interface: the k3s ports between node VMs,
  443 from node VMs to the IdP, the tunnel VM to the tunnel entrypoint,
  nothing else.
- **The host itself:** SSH from the maintainer's LAN address only; it runs no
  exposed service; VMs cannot reach it (DNS and NTP come from outside, or
  from a resolver on the host bound only to the VMs' bridges if chosen).

**The VPN is the one deliberate path from the internet to the LAN.** Its
VM's compromise reaches exactly its list of destinations, so that list
stays short, WireGuard keys are the only way in, and nothing else runs in
that VM.

**The VM host is now the most critical machine at home:** whoever holds it
holds every VM and the router's password. It is an ordinary fleet host on
the LAN that exposes nothing; keep it that way.

### Controlling the VMs, and upgrading them (2026-12-08)

From microvm.nix's own options and CLI (the version pinned in this
repository):

- **Each VM is its own systemd service on the host**
  (`microvm@<name>.service`): `systemctl start|stop|restart
  microvm@<name>` acts on that VM alone. `autostart` (per VM, default on)
  decides whether it starts at boot. `microvm -l` lists them.
- **Groups of VMs** (checked in microvm.nix's host module): it has one
  group of its own, `microvms.target`, which pulls in the VMs that start at
  boot; stopping a target does not stop units it merely wants, so it does
  not stop them. A group of our own is plain systemd, using the same
  drop-in mechanism microvm.nix itself uses for `microvm@<name>`:

  ```nix
  # In the VM host's own definition (fleet-manager has no VM module).
  systemd.targets.k3s-cluster = {
    description = "The k3s cluster's node VMs";
    wantedBy = [ "multi-user.target" ];   # or not, to start it by hand
  };
  systemd.slices.k3s-cluster.sliceConfig.MemoryMax = "12G";  # the group's ceiling
  systemd.services = lib.genAttrs [ "microvm@k3s-server" "microvm@k3s-agent1" "microvm@k3s-agent2" ] (unit: {
    overrideStrategy = "asDropin";
    partOf = [ "k3s-cluster.target" ];    # stop/restart the target: these follow
    wantedBy = [ "k3s-cluster.target" ];  # start the target: these start
    serviceConfig.Slice = "k3s-cluster.slice";
  }) // {
    # Agents start after the server and stop before it.
    "microvm@k3s-agent1".after = [ "microvm@k3s-server.service" ];
    "microvm@k3s-agent2".after = [ "microvm@k3s-server.service" ];
  };
  # These VMs then leave microvm.nix's own autostart list.
  ```

  Then `systemctl stop k3s-cluster.target` stops every node VM (agents
  first), `start` brings them up (server first), `restart` restarts the lot,
  and `systemd-cgtop` shows the group's memory and CPU together. The IdP and
  VPN VMs stay outside the group. Stopping is a shutdown of each VM, with no
  drain: for a whole-cluster stop that is fine; for one node, drain it with
  `kubectl` first. Exact option names to confirm at implementation.
- **Each VM's system is upgraded in one of two ways**, chosen per VM:
  - **Declared with the host** (`microvm.vms.<name>.config`, as the `pi-gw`
    design does): built with every host rebuild. `restartIfChanged`
    (default on for these) restarts the VM when its system changed. Set to
    off, the new system is installed but takes effect only when that VM is
    restarted, so each VM's upgrade happens when chosen (the VPN and the IdP
    at a quiet hour).
  - **From a flake of its own** (`microvm.vms.<name>.flake` and
    `updateFlake`): `microvm -u <name> -R` rebuilds and restarts just that
    VM from its flake, without touching the host or the other VMs. A VM can
    then follow its own nixpkgs pin, for example the IdP held back while the
    apps move on. Such an update bypasses the fleet's checks of signed
    commits; fleet-manager will not handle VMs (confirmed decision 16), so
    a VM updated this way relies on the person running `microvm -u` having
    checked the flake's commit.
- **No VM updates itself:** in the `pi-gw` design each VM boots from its own
  store image holding only its closure (no shared host store, no Nix inside
  the guest), so every change is built on the host.
- **State survives upgrades** on the VM's volumes (for example `/var` as an
  image); the rest is rebuilt from the store. Back the volumes up.
- **Apps inside the VMs:**
  - in the k3s VM, workloads are upgraded the Kubernetes way (new image
    tags or chart versions, by `kubectl`, Helm or GitOps) with no NixOS
    rebuild; only k3s itself and anything declared in `services.k3s.manifests`
    move with the VM's system. So: the VM's OS, k3s and the base add-ons
    (Traefik, cert-manager, external-dns) declared; the apps outside it.
    GitOps from a private repository puts a read credential in the cluster;
  - in the IdP and VPN VMs the app is a NixOS service, so its version moves
    with that VM's system (its nixpkgs pin), at the time that VM is
    restarted.
- **From the maintainer's machine:** over SSH as support, `sudo systemctl …
  microvm@<name>` or `microvm …`. fleet-manager does not handle VMs and
  will not (confirmed decision 16); the VMs are declared in the host's own
  definition, as the `pi-gw` design does.

## Risks and caveats to keep in view

**Where each secret lives, and what it gives if stolen:**

| Secret | Lives on | Stolen, it gives |
|---|---|---|
| The router's admin password | the VM host only (the updater, as a systemd credential) | the whole router: DNS, DHCP, forwards, firmware |
| The prefix watcher's deSEC token | the VM host | dynDNS updates of the VMs' `AAAA` records |
| external-dns's deSEC token | the apps VM | the app names it manages in `lab` |
| cert-manager's deSEC token | the apps VM | `TXT` at the exact `_acme-challenge` names: certificates for those names |
| Certificate private keys | the apps VM (Kubernetes Secrets, encrypted at rest) | impersonating that app |
| The IdP's signing keys and database | the IdP VM only | a login to every app that trusts it |
| The tunnel credential (if a tunnel is used) | the VM that runs cloudflared | serving the tunnel's names |
| `GITHUB_TOKEN` (CI) | the delivery job, for minutes | pushing bundles (Write role: no delete) |
| A host's age identity | each fleet host, root only | that host's own bundle and secrets |
| Deploy keys | fleet hosts (kept on the test Pi; unregistered when out, if flagged) | reading the inventory or secrets repository |

None of them lives on more than one kind of machine, and none of the VMs
holds the router's password or anything of the fleet's.

**The identity provider (in its own VM, confirmed decision 10):**
- **Its signing keys are the most valuable thing at home:** whoever gets
  them can mint a login for every app that trusts it, and for the VPN if it
  uses it. Its VM holds nothing else, and nothing else runs in it.
- **Through the tunnel, Cloudflare sees its passwords, tokens and sessions.**
  Directly over IPv6 with TLS in the cluster it does not, but then
  IPv4-only clients cannot log in at all (CGNAT).
- **Directly exposed, nothing filters in front of it:** rate limits and
  lockouts against password guessing are the IdP's own job.
- **Availability:** a host rebuild that restarts the cluster's VM, or a k3d
  upgrade (which recreates the cluster), logs people out or stops logins.
  Its database must live on a volume outside the k3d node containers, or a
  recreate loses it; back it up off the machine.
- **Lock-out:** if admin access or the VPN depend on the IdP and it is down,
  keep a break-glass way in (local accounts, SSH keys).

**Elsewhere:**
- **One machine for every VM** is one point of failure: its reboot stops
  everything; its disk needs backups off the machine.
- **k3d upgrades recreate the cluster:** every app's data must sit on
  mounted volumes.
- **DNS tokens** (cert-manager's, external-dns's, the prefix watcher's) each
  control DNS records if stolen; keep them separate and scoped (deSEC
  token policies), and none allowed to manage tokens.
- **Community webhooks** for cert-manager and external-dns at deSEC are not
  endorsed by those projects: pin their versions and review them.
- **deSEC's daily limits** (300 writes per domain, 2,000 requests per
  account) cap how often records can change and how chatty external-dns may
  be.
- **The router's admin password,** if any automation holds it, controls the
  whole LAN; keep it off exposed machines.
- **Direct IPv6 names show the address** of what they point at.
- **Clock:** tokens, certificates and the delivery window all need time sync.

## Known facts that shape the design

- **k3d** hard-codes privileged node containers, is meant for local
  development, and upgrades by recreating the cluster (research of
  2026-12-06). Acceptable only inside a VM, which is the boundary.
- **k3s** needs about 1.6 GB of RAM before workloads, an SSD rather than an
  SD card, and on a Pi 5 `cgroup_enable=memory` after the firmware's
  `cgroup_disable=memory`. Pod security defaults to "privileged" and k3s
  ships no network policies: both must be set.
- **A host's rebuild restarts a microVM only if that VM's system changed**
  (microvm.nix `restartIfChanged`); a restart is seconds to a minute; a host
  reboot stops every VM. A VPN or identity provider drops sessions, so their
  VMs can be restarted by hand at quiet times instead.
- **A Cloudflare Tunnel always ends TLS at Cloudflare's edge.** It works with
  CGNAT (it dials out) and for IPv4 and IPv6 visitors alike. It cannot carry
  inbound UDP, so not a WireGuard VPN. Non-HTTP TCP needs `cloudflared` on
  the client.

## Dropped

| Option | Why it was dropped |
|---|---|
| A dedicated DMZ machine for the store | No DMZ on the router; the user moved to VMs on a fleet host, then towards GHCR |
| pi1 as a push-only device with its own sops secrets (sops-nix with its SSH host key) | Replaced by keeping it in the fleet with the switch, and manual updates |
| k3d directly on a host | Privileged node containers: a pod escape is root on the host |
| A store's host taking deliveries from it, with an opt-in | See confirmed decision 6 |
| Cloudflare Access in front of the store | A stored secret in CI, in front of an endpoint that checks every request itself |
| The identity provider inside the k3d cluster | A pod escape there would reach its signing keys; it gets its own VM |
| A second domain for certificate validation | The user keeps a single root domain; a deSEC token scoped to the exact `_acme-challenge` names narrows the challenge token instead |
| Moving the whole zone to deSEC | Loses Cloudflare Tunnel hostnames on the free plan; a delegated subdomain keeps both |
| An OpenWrt VM routing for the other VMs | Needs Ethernet anyway, relay mode is fragile, not fleet-managed, and the router's pinholes are still needed |
| A "CA from Cloudflare" for origin certificates | None exists that browsers trust; Cloudflare DNS is used for DNS-01 instead |

## What is already built and merged

Delivery (#75–#80): the manifest, `fleetmgr deliver`, `fleetmgr-store`, the
host's two stages and mirrors, install and enrollment with `--delivery`,
moving a host back to the forge, the free-plan workflow and the DMZ notes.
The GHCR path adds a backend; the manifest, the bundle and every host check
stay as they are.
