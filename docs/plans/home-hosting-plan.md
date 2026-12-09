# Plan: hosting the bundle delivery, apps, an identity provider and a VPN at home

A living plan, updated as each question is settled in discussion. Started
2026-12-06 as a push-only device plan for pi1; rewritten 2026-12-07
when the direction changed, and again the same day with three research
results (OCI delivery, certificates, IPv6 prefixes and the router). Nothing
here is built yet, apart from what is merged on main (delivery, #75–#80).

**Status: exploring, not final.** Only the user marks this plan final. Until
then:
- the decisions below are choices made so far, and can still change;
- the open sections are options under evaluation.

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
    (desec.io); how deSEC and the Cloudflare zone share the one domain is in
    "Open: DNS and certificates". Refined 2026-12-08: external-dns manages
    **the app names only, each a `CNAME` to `k8s.lab.example.org`** (an
    annotation per app); the fixed names (`k8s`, `idp`, `vpn`) and their
    `AAAA` records belong to the host's prefix watcher, and external-dns's
    token cannot write them ("Security fixes: M2").
14. **The machine is not chosen yet, and may or may not have Ethernet.** The
    plan documents both: VMs bridged onto the LAN (Ethernet), and VMs routed
    behind the host (Wi-Fi). The choice is made at implementation.
15. **The router's IPv6 pinholes are kept current by a program** using the
    router's own API (see "Networking").
16. **fleet-manager gets no VM handling** (2026-12-08): no fleet module for
    VMs and no `fleetmgr vm` command. A VM host declares its VMs in its own
    definition, with microvm.nix, as the `pi-gw` design does.
17. **Native k3s, one VM per node** (2026-12-08). Its shape is suggested,
    not yet confirmed: one server, tainted ("Security fixes: H2"), and two
    agents that both run apps and both serve as ingress ("The ingress"). A
    private cluster may follow ("Two app clusters"), also not yet
    confirmed.
18. **Bundles go through OCI registries only** (2026-12-08, revised the
    same day). GHCR serves the public fleet, and a self-hosted registry on
    the LAN serves a private deployment ("A local OCI registry"). The HTTP
    upload store (`fleetmgr-store`) is removed once the OCI path works;
    nothing uses it yet, since it was never deployed. The deploy-key method
    stays as it is.
19. **No Cloudflare Tunnel at first** (2026-12-08): apps are reached
    directly over IPv6. The tunnel VM ("Exposing apps through a Cloudflare
    Tunnel") is for later, if IPv4 visitors are wanted.
20. **Let's Encrypt is the CA** (2026-12-08), through cert-manager in the
    cluster and `security.acme` on the IdP VM. The user confirmed it on the
    condition that the steps to obtain the certificates are final. The steps
    ("Let's Encrypt: the steps") were checked against the pinned nixpkgs and
    the projects' docs on 2026-12-08. One choice in them is still the
    user's: the scope of cert-manager's token.
21. **Every VM is declared with the host, with `restartIfChanged` off for
    all of them** (2026-12-08). A host rebuild restarts no VM; the
    maintainer rolls them, node by node, for upgrades without downtime
    ("Zero-downtime upgrades").
22. **The lab's code lives in the host definitions that run it**
    (2026-12-08). There is no shared library code for the lab, in the
    inventory or in fleet-manager, and nothing is upstreamed for general
    use ("Where the lab's code lives").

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

- **TLS terminated inside the cluster** (cert-manager, a publicly trusted
  CA), so clients reach the cluster directly over IPv6, not through
  Cloudflare's proxy.

## Open

### Addressing: automatic by default (2026-12-09, exploring)

**The user's concern:** the plan writes fixed addresses everywhere, and the
user does not want to manage addresses in the lab's Nix code. A fixed value
only where it is truly needed: for outside traffic, or for dedicated
routing. Everything else should be automatic, with as little code as
possible.

**Why the plan had fixed addresses.** Nobody chose them. `brk3s` is a
host-only bridge with no router and no DHCP, so the first drafts wrote each
VM's address by hand to make the pieces concrete. Everything after was
built on those addresses and never questioned: the k3s join address, the
firewall table, the IdP's CoreDNS entry, keepalived's peers, the ULA
prefixes, the WireGuard subnets. The LAN side already avoided them (SLAAC
and the prefix watcher), apart from the VIP and the fixed MACs.

**The rule: names and ports instead of addresses.**
- **A VM is known by its name** (DNS on the bridge), not by its address.
- **A VM's firewall identity is its port** (the tap, named after the VM),
  not its address. A rule says "the ingress agent's port may reach the
  server's port on 6443". A VM that changes its source address gains
  nothing.
- **What cannot be discovered is derived in Nix** from the VM's name: its
  MAC addresses (microvm.nix requires one per interface), so nobody writes
  them.

**What does the work, on each VM host:**
- **dnsmasq on each bridge** (`brk3s`, `brint`), as libvirt's default
  network does: it hands out IPv4 leases, and makes each VM's name
  resolvable as `<vm>.brk3s.home.arpa` (`home.arpa` is reserved for home
  networks). The VMs learn the server and the domain by DHCP, and
  systemd-resolved sends only `*.brk3s.home.arpa` to it.
- **IPv6 on `brk3s`: link-local only.** It comes by itself and is enough
  for keepalived. The ULA prefixes go.

**Each fixed value, and what replaces it:**

| Was | Becomes |
|---|---|
| Node addresses (`10.77.0.10`, `.11`, `.12`) | DHCP leases from dnsmasq; nothing reads them |
| Agents join `https://10.77.0.10:6443` | `https://k3s-server.brk3s.home.arpa:6443`, with that name in the server's `--tls-san` |
| `nodeIP` per VM | `--flannel-iface` alone: with no `--node-ip`, k3s takes the node IP from that interface (its one IPv4). The interface gets a fixed name in the VM from a networkd `.link` matching its derived MAC |
| Bridge rules by address (`set nodes`, `ip daddr 10.77.0.20`) | rules by port name in an nftables `bridge` table, default drop: `iifname "k3-ing" oifname "k3-srv" tcp dport 6443 accept`. Not the bridge's `isolated` flag: the kernel drops isolated-to-isolated frames before nftables sees them, so no rule could allow a pair |
| Anti-spoofing by address (L1) | per port: source MAC = the VM's derived MAC; on the LAN side, the IPv6 interface ID = the EUI-64 of that MAC (a masked match, independent of the prefix) |
| CoreDNS `hosts` entry `idp → 10.77.0.20` | a CoreDNS block for the IdP's name forwarding to the bridge's dnsmasq (the bridge's `.1`). dnsmasq answers it with `cname=idp.lab.example.org,idp.brk3s.home.arpa`, which follows the IdP VM's lease |
| keepalived unicast peers `fd77::11`, `fd77::12` | multicast VRRP on `brk3s` (`ff02::12`), sent from the interface's own link-local address: no peers, no addresses. keepalived only logs an info line that the first VIP is not link-local |
| Fixed MACs (`02:00:00:00:01:20`) | derived from the VM's name and the interface, by one small Nix function |
| unbound `local-data` `int.lab… A 10.78.0.11` | forwarded to `brint`'s dnsmasq, by name |
| `lan4` = the LAN's IPv4 range | the private ranges (RFC 1918), a constant; `lan6` stays with the prefix watcher |
| Pinholes and DNS for each VM's LAN address | prefix + EUI-64 of the derived MAC, computed by the updater from the VM names |

**Checked in the sources** (k3s v1.36.6, the version in nixpkgs 26.11;
dnsmasq 2.93; systemd 262; keepalived 2.4.3; the kernel's bridge code):
- **Names:** dnsmasq serves each DHCP client's hostname under `domain=`
  (networkd's DHCP client sends the hostname by default). A `cname=` may
  point at a lease name, and resolves while that lease lives.
- **Routing in the VM:** `UseDomains=route` makes the DHCP domain a routing
  domain. resolved then sends `*.brk3s.home.arpa` only to `brk3s`'s DNS, and
  everything else to the LAN link.
- **Do addresses stay put?** Mostly, and nothing depends on them. dnsmasq
  reuses a client's lease by its MAC, and otherwise picks the address from
  a hash of the MAC; a clash in the hash can move it. The leases are kept in
  `/var/lib/dnsmasq`. k3s puts the node's current addresses in the server's
  certificate by itself; only the server's name needs `--tls-san`.
- **The server's name** is not added to its certificate unless the VM's
  hostname is that full name, hence `--tls-san`.

**A VM's life, with names (2026-12-09).** The user asked whether joining,
adding VMs and naming work out of the box. They do, apart from two lines.

Adding a k3s agent VM: its host definition declares the VM, its name and
role. Its MAC, tap name and hostname are computed from the name. Then, on
their own:
1. **Address:** dnsmasq hands it a lease from the bridge's range. There is no
   list of clients to update.
2. **Name:** the VM's DHCP request carries its hostname, and dnsmasq
   registers `<vm>.brk3s.home.arpa`. dnsmasq does not invent names; it takes
   the one the VM sends.
3. **Join:** k3s reaches `k3s-server.brk3s.home.arpa` (the same line on every
   agent), takes its node IP from the bridge interface, and joins under its
   hostname. Started before the server has a lease, it retries until the
   name resolves, so the boot order does not matter.
4. **Rules:** written by role (every `k3-*` port may reach the server's
   6443), or generated from the VM list, they cover the new VM unedited.
5. **Token:** its copy of the agent token comes from the VM host's secrets,
   generated from the VM list (as "The cluster's internals" already has).

Restarts and caches:
- dnsmasq answers its own names with a TTL of 0 by default, so neither
  resolved nor CoreDNS keeps an old address.
- The lease file keeps the names, so they survive a restart of dnsmasq or of
  the VM host.
- A stopped VM's name goes when its lease expires: right, as nothing
  should reach it.

The two lines that are not out of the box:
1. **dnsmasq offers itself as the default gateway.** The VMs would send
   internet traffic into the bridge, which the host does not forward. One
   line on either side: no router option in dnsmasq, or `UseGateway=no` in
   the VM's DHCP client for `brk3s`. The default route stays on the LAN side.
2. **A VM rebuilt under the same name.** k3s pairs a node name with a
   password the VM keeps in `/etc/rancher/node`. A fresh disk makes a new
   one, and the server refuses it as a duplicate. Keep `/etc/rancher/node`
   on the VM's persistent volume (automatic), or run `kubectl delete node`
   first.

Smaller points:
- **VM names** must be unique and valid DNS labels; the hostname is set from
  the name.
- **Removing a VM** leaves its Node object until `kubectl delete node`; k3s
  does not clean it up.

These come from k3s's and dnsmasq's documentation; not checked in their
sources.

**What stays written by hand, and why:**
1. **One IPv4 prefix per bridge** (for example `10.77.0.0/24`, the host
   taking `.1`). Something has to choose it; one line per bridge.
2. **The VIP's suffix.** Outside traffic needs one address: the `AAAA`
   record and the router's pinhole point at it.
3. **The router's address, MAC and certificate fingerprint.** They are
   pinned on purpose, so no LAN device can pose as the router (M3, M5).
4. **VPN clients' addresses.** WireGuard has no DHCP: each client is one
   `AllowedIPs` line. (Headscale would assign them by itself, at the cost of
   running it.)

**Code:** less than before. Added: dnsmasq's settings (about ten lines per
bridge), the MAC function, a DHCP client on each VM's `brk3s` interface.
Removed: the address tables, the address sets in the rules, the CoreDNS
hosts entry, keepalived's peers, the ULA prefixes and their routes, the IPv4
reservations.

**Across several machines** ("Node VMs across several machines"):
- **Per host:** its own bridge prefix, and its dnsmasq under its own
  subdomain (`h1.brk3s.home.arpa`), forwarding the other hosts' subdomains
  to them.
- **keepalived:** multicast does not cross the WireGuard routing. Two ways:
  - **VRRP on the LAN side, where the VIP lives** (textbook VRRP): no
    addresses, and the heartbeat fails together with the visitors' path, so
    no split brain from a broken tunnel. It needs one exception to "no
    VM-to-VM on the LAN side": protocol 112, multicast, from the two ingress
    ports only. LAN devices could forge adverts; `auth_hmac` (keepalived
    2.4.0+, nixpkgs ships 2.4.3) stops that, with a shared key.
  - **Unicast peers over WireGuard:** needs the peers' addresses, so fixed
    addresses come back for exactly these two VMs.
- **WireGuard between the hosts stays** (2026-12-09, the user asked). It
  carries everything between the hosts:
  - cluster traffic between nodes on different hosts (the API, kubelets,
    flannel's pod network);
  - the sign-in back channel, when the IdP is on the other host;
  - name lookups for the other host's VMs (the forwarded subdomains);
  - keepalived's adverts, only with the unicast option above.

  Per host, it needs:
  - its own key (a secret, not an address);
  - each peer host's endpoint, by name if the LAN resolves host names,
    otherwise its address. The only per-machine address left, and only
    when several machines are used;
  - each peer's bridge range (for example `10.77.2.0/24`), for the tunnel's
    `AllowedIPs` and the routes: the bridge prefix already written once,
    reused.

  Adding or removing a VM changes nothing in the tunnel: its lease falls in
  a range the tunnel already routes. flannel's own WireGuard backend would
  not replace it: the nodes sit on host-only bridges, so the hosts must
  route between them anyway, and both would run.

**Considered: the cluster directly on the LAN** (no `brk3s`, no dnsmasq).
The least code, but it drops the isolation from the LAN that the DMZ
section builds, and node addresses depend on the router's DHCP. Unless the
router serves local DNS for its DHCP clients (not checked for this router),
the server would again be found by address. Not suggested.

### Delivery through GHCR (research of 2026-12-07)

Decided: confirmed decision 18. The review's points on it are L4, under
"Security fixes".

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
<owner>/<name>` form beside `https://`. The manifest and the bundle stay as they are, and so do the host checks,
except that three of those checks accept only
`https://` today and must learn `oci://` first ("Security fixes", review
L4); `fleetmgr-store` is removed once the OCI path works (confirmed
decision 18).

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
- **Minimum TTL** for records written through its API: 900 s by default in
  deSEC's source (earlier 3600, which older domains may keep; read
  `minimum_ttl` from `GET /api/v1/domains/lab.example.org/`). Records written through its **dynDNS**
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
  is not built in): **`desec-community/external-dns-desec-webhook-rs`,
  chosen** (v0.1.3; aware of deSEC's rate limits and minimum TTL; needs
  `--txt-prefix=externaldns-%{record_type}.`), pinned by digest;
  `michelangelomo/external-dns-desec-provider` is the other (in
  external-dns's README, but still in development). The setup and the
  token's policies: "Security fixes: M2".
- If external-dns wrote every app's `AAAA`, a prefix change would leave
  stale addresses for up to an hour (the minimum TTL), and it needs to see
  the VM's current global address (see "k3d or native k3s").
- **The split that avoids both:** the prefix watcher on the host (the same
  one that rewrites the router's pinholes) keeps one `AAAA` per VM current
  through deSEC's dynDNS endpoint, 60 s TTL, prefix only (for example
  `k8s.lab.example.org`); external-dns manages each app's name as a `CNAME`
  to it, which never changes with the prefix (confirmed decision 13).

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
  active (v0.1.7, October 2026; needs cert-manager 1.19+; arm64 and amd64);
  cert-manager's own docs list `aellwein/cert-manager-webhook-desec`
  (releases November 2026). cert-manager does not endorse webhooks: pin
  whichever is chosen.
- **Its token:** two ways ("Let's Encrypt: the steps").
  - *Suggested:* `TXT` writes in the `lab` zone, denied at the fixed names
    (the same deny policies as external-dns's token), so a new app needs no
    new policy.
  - *Stricter:* the exact `_acme-challenge.<app>` names only, at the cost
    of one policy per new app.

  Stolen, with the ACME account key beside it in the cluster, it can get
  certificates for app names, never for `idp` or `vpn`.
- **The minimum TTL on `TXT` records** can make rapid ACME retries see a
  stale value; a renewal every few weeks is fine. Use the CA's staging
  directory while setting up.
- **Plan for 45-day certificates** (Let's Encrypt's default falls to 64 days
  in Feb 2027 and 45 in Feb 2028).
- **CAA is required in the `lab` zone** (review M2 and M3): `issue` only
  for your own ACME accounts (`accounturi`), only by `dns-01`, no wildcards;
  the records, and where to find the account URIs, are in "Security fixes:
  M2". In the Cloudflare zone, check what Cloudflare actually serves (it
  adds its own CAA records for Universal SSL). With `accounturi`, CAA stops
  even someone holding a DNS token, unless they can point a name at a
  domain of their own with a `CNAME` (see M2).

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

**Why a bridge of its own** (asked 2026-12-08):
- **Addresses that never change.** k3s builds each node's address into
  `nodeIP`, the server URL, the API certificate's names and flannel's
  endpoints. On the LAN side, every IPv6 address changes with the prefix,
  and IPv4 comes from the router's DHCP (way A) or the host (way B). On
  `brk3s` the addresses are fixed, whatever the ISP, the router, or the
  choice of Ethernet or Wi-Fi does.
- **Cluster traffic off the LAN.** VXLAN carries pod traffic unencrypted
  and unauthenticated: whatever can send UDP 8472 to a node can put packets
  into the pod network. `brk3s` is attached to no physical interface, so
  nothing on the LAN can reach it, whatever the rules say. On the LAN side,
  the host's rules would be the only guard.
- **Simple rules.** The LAN side keeps one absolute rule: no VM-to-VM
  traffic. Everything between VMs is on `brk3s`, by port:
  - the k3s ports;
  - the IdP's back channel;
  - the VIP's heartbeat;
  - later, the tunnel VM, and `brint` for the private cluster.
- **The cost:** a second interface per VM, and one bridge on the host.
- **Without it,** nodes would talk over their LAN-side interfaces.
  - In way A, that needs DHCP reservations on the router (the cluster
    then breaks if the router is reset or replaced) or static addresses,
    plus per-port exceptions to the no-VM-to-VM rule on the LAN side.
  - In way B, `brvm` is already host-only and could carry the cluster with
    fixed IPv4 addresses, so `brk3s` would be redundant there.

  Keeping `brk3s` in both ways gives one design, whatever the machine.
- **A further step it allows (not decided):** the server, and the agents
  that serve no visitors, could drop their LAN-side interface and go out
  through NAT on the host over `brk3s`. The host would then route for them
  in way A too, under the same rules as "Security fixes: M4".
- **How the clouds compare** (their docs, read 2026-12-08). The clouds
  allow all traffic between a cluster's nodes:
  - EKS's cluster security group allows inbound "All / All / Self": "the
    default rules allow all traffic to flow freely between your cluster and
    nodes".
  - GKE creates `gke-…-vms` (TCP and UDP 1–65535, and ICMP, from the node
    range) and `gke-…-all` (all protocols from the pod range, "as required
    by the Kubernetes networking model").

  They need it: their pods have real network addresses (the AWS VPC CNI,
  GKE's VPC-native alias ranges), so pod traffic crosses between nodes on
  any port. Here, flannel wraps all pod traffic in VXLAN, so three ports
  between nodes suffice. Only components on a node's own network that are
  reached from other nodes need more: for example node-exporter's 9100,
  added when such a component comes.

  | In the cloud | Here |
  |---|---|
  | the private subnet the nodes sit in | `brk3s` |
  | the node security group or firewall rules: everything between nodes | the host's bridge rules on `brk3s`: 6443, 10250 and 8472/UDP between nodes (stricter) |
  | the managed control plane, in the provider's own network, running no workloads of yours | the server VM, tainted ("Security fixes: H2") |
  | the hypervisor refusing forged source addresses | the host's anti-spoofing rules, per port |
  | a managed load balancer: a stable address, health checks | the keepalived VIP and the router's one pinhole ("The ingress") |
  | a NAT gateway for nodes with no public address | NAT on the host over `brk3s` (the further step above) |
  | the public subnet, or a node's public interface | the LAN-side interface |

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
- **Pinning the server's CA.** With a bare token an agent "implicitly
  trusts the CA bundle presented by the server" (k3s docs), on every join,
  not only the first (on a host-only bridge, a small risk). To pin it, bring the server up first, then take its full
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
| 10250/TCP | metrics-server's node → every node | the kubelet's metrics; logs and `exec` go through the agents' tunnel to 6443, so nothing else needs it |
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
- reach any LAN machine, the router (beyond DHCP and neighbour discovery:
  "Security fixes: M4") or the VM host;
- be reached from the LAN.

**Pods going out.** A pod's traffic to the internet leaves through its node:
k3s rewrites it to the node's LAN-side address (masquerade; for IPv6 only
with `--flannel-ipv6-masq`, review L5), and it goes out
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

Not used at first (confirmed decision 19); kept for when IPv4 visitors are
wanted.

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
only to Cloudflare's edge on 7844, DNS and NTP. It holds no secret but the tunnel credential. A compromised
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
  (with Kanidm, per client: `https://idp.lab.example.org/oauth2/openid/grafana`),
  the client id and secret, the same redirect URI.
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

**What the host must allow between VMs** (revised 2026-12-08, "Security
fixes: M1"): VM-to-VM traffic crosses only `brk3s`, filtered per port
(nftables `bridge` family):
- the cluster's node VMs to the IdP VM at `10.77.0.20`, TCP 443: allowed
  (the back channel);
- node VMs among themselves: what k3s needs ("Node to node");
- everything else between VMs, including all VM-to-VM traffic on the LAN
  side, and between VMs and other LAN machines: dropped.

**The lookup stays in, and so do the packets.** The back channel uses the
IdP's public name, so its certificate matches, but the cluster answers that
name itself: a CoreDNS entry maps `idp.lab.example.org` to `10.77.0.20`, the
IdP's address on `brk3s`. **This entry is required:** looked up publicly,
the name gives the IdP's address on the LAN side, where VM-to-VM traffic is
dropped, and sign-ins time out at the token exchange. It also ends two
weaknesses of the public lookup: sign-ins no longer depend on outside DNS,
and a prefix change no longer leaves a stale address cached. The snippets
are in "Security fixes: M1".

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
  periodic check) reacts to a new prefix, once it has held and only if the
  router announced it ("Security fixes: M3"): it rewrites the router's
  pinholes, updates the VMs' `AAAA` records at deSEC (dynDNS, prefix only),
  and (Wi-Fi way only) the proxy entries and routes.
- **The host keeps the VMs off the LAN:** a VM may reach the internet, and
  the router only for DHCP and neighbour discovery ("Security fixes: M4"),
  not other LAN machines; LAN machines may not reach a VM, except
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
- Changes needed: the bridge and the per-port rules, in the VM host's own
  definition (no fleet module: confirmed decisions 16 and 22); no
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
    with a periodic check as a backstop that compares prefixes locally and
    logs in only on a change ("Security fixes: M5");
  - **the router's admin password** in that host's fleet secrets, read
    through a systemd credential, in a sandboxed unit whose only network is
    the router; HTTPS to the router, pinned to its certificate's
    fingerprint, and its MAC pinned on the host ("Security fixes: M5"). The password
    controls the whole LAN (DNS, DHCP, forwards, firmware), so no other
    machine holds it;
  - one login per run, then `logout()`: the router allows one web session
    at a time, and a held session locks out its web UI;
  - the library packaged in that host's own definition
    (`buildPythonPackage` from PyPI; its dependencies are in nixpkgs),
    pinned to a version, since new firmware can break it.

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
| every VM | | | the router only for DHCP and neighbour discovery ("Security fixes: M4"), never the VM host, never other LAN machines (the VPN's list aside) |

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
- **Each VM's system is upgraded in one of two ways.** Decided: declared
  with the host, with `restartIfChanged` off for every VM (confirmed
  decision 21, "Zero-downtime upgrades"). The two ways:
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

### Two app clusters: public and private (2026-12-08)

The user may run two app clusters:
- **public:** apps on the internet;
- **private:** apps reached only through the VPN.

The VPN never reaches the public cluster. Its apps are public anyway, so they
are reached by their public names. The two clusters never reach each other.
Designed for now; built when wanted. The public cluster comes first.

**Why two clusters, not one cluster with a private node pool.** One cluster
shares a control plane, a CA, a datastore and its Secrets. A public app that
breaks out, or a flaw in the API server, then reaches the private apps' data
too, and one NetworkPolicy mistake exposes a private app. Two clusters share
nothing but the VM host and the IdP.

**The cost:**
- **Upgrades:** two control planes to upgrade, and two cert-manager installs.
- **Memory:** a second server, about 1.6 GB, plus its agent.

The private cluster needs much less than the public one:
- no external-dns, since its names are not in public DNS;
- no pinholes;
- no ingress failover;
- it can start as a server and one agent.

Rough sizing for both clusters, the IdP and the VPN: 16 GB of RAM on the
VM host.

**Networks.**
- **`brk3s` (10.77.0.0/24):** the public cluster's host-only bridge, as
  before.
- **`brint` (10.78.0.0/24):** the private cluster's own host-only bridge.
- **The IdP VM** has an address on each: 10.77.0.20 and 10.78.0.20. Each
  cluster's back channel uses its own bridge, with the CoreDNS entry of
  "Security fixes: M1" in each. The IdP does not forward between them
  (forwarding is off in the VM), and the bridge rules allow only the nodes
  to the IdP on 443.
- **The VPN VM** is on `brint` only (10.78.0.40). One rule allows it to the
  private ingress node at `10.78.0.11:443`. It is never on `brk3s`.
  - The VPN VM masquerades its clients onto `brint`, so the private ingress
    sees one source.
  - This settles review L3.

**Names and certificates for the private apps.**
- **Not in public DNS:** no records name the private apps, and no private
  addresses appear in public DNS. The VPN VM runs a resolver that answers
  every name under `int.lab.example.org` with the private ingress:
  ```nix
  services.unbound.settings.server = {
    interface = [ "10.79.0.1" ];          # its WireGuard address
    access-control = [ "10.79.0.0/24 allow" ];
    local-zone = [ ''"int.lab.example.org." redirect'' ];
    local-data = [ ''"int.lab.example.org. A 10.78.0.11"'' ];
  };
  ```
- **VPN clients:** a split tunnel. `AllowedIPs` covers the WireGuard subnet
  and `10.78.0.0/24`, and DNS is the VPN VM. Public apps and the IdP's
  sign-in pages go over the client's own internet.
- **One wildcard certificate, `*.int.lab.example.org`,** from Let's Encrypt
  by DNS-01, through the private cluster's own cert-manager.
  - **The names stay private:** individual certificates would publish every
    private app's name in Certificate Transparency logs, while the wildcard
    publishes only `int`.
  - **The trade-off:** its key is shared by the private apps. Inside the
    VPN, that is accepted.
- **The private cert-manager's deSEC token:** TXT at `_acme-challenge.int`
  only.
- **CAA at `int.lab.example.org`,** the nearest CAA for every name under
  it. It allows the wildcard for the private account only, and nothing
  else. RFC 8659 ignores `issue` for wildcard names once `issuewild` exists.
  ```
  0 issuewild "letsencrypt.org; validationmethods=dns-01; accounturi=https://acme-v02.api.letsencrypt.org/acme/acct/<private cert-manager>"
  0 issue ";"
  ```
- **The public side's tokens:** add `int` and `_acme-challenge.int` to the
  deny policies of external-dns's and cert-manager's tokens, and run
  external-dns with `--exclude-domains=int.lab.example.org`.

```mermaid
flowchart LR
    NET["Internet"]
    VC["VPN clients<br/>(split tunnel)"]
    R["Router<br/>pinholes: public VIP :443, IdP :443, VPN UDP"]
    subgraph host["VM host"]
        subgraph pub["public cluster, brk3s 10.77.0.0/24"]
            PI["two ingress agents<br/>Traefik, keepalived VIP"]
            PS["server"]
        end
        subgraph priv["private cluster, brint 10.78.0.0/24"]
            QI["ingress agent 10.78.0.11"]
            QS["server"]
        end
        IDP["IdP VM<br/>10.77.0.20 and 10.78.0.20"]
        VPN["VPN VM 10.78.0.40<br/>resolver: *.int.lab.example.org"]
    end
    NET --> R
    VC -. "over the internet" .-> R
    R -- "443" --> PI
    R -- "443" --> IDP
    R -- "WireGuard" --> VPN
    VPN -- "brint: 10.78.0.11:443 only" --> QI
    PI -- "back channel on brk3s" --> IDP
    QI -- "back channel on brint" --> IDP
    VPN -. "never" .-x PI
    QI -. "never" .-x PI
```

### The ingress: controller and failover (2026-12-08)

The user asked about other load balancers and ingress controllers. Research
of 2026-12-08, from the projects' docs and advisories; nothing tested yet.

**The constraint is the address, not the controller.** With an IPv4-only pod
network (review L5), a `hostPort` cannot carry IPv6 to a pod: the CNI
portmap plugin does not forward across address families. So IPv6 must
arrive at a proxy on the node's own network, whichever controller it is.

Every Kubernetes load balancer that gives a floating address is ruled out:
MetalLB L2, kube-vip, and Cilium's LB-IPAM with L2 announcements.
- **They need a dual-stack cluster,** fixed when the cluster is created.
- **They handle a prefix change badly:** MetalLB keeps a removed pool's
  addresses until its Services are re-created.

**The controllers, now:**

| | Gateway API | Notes |
|---|---|---|
| Traefik (k3s's own, v3.7.19 in k3s v1.35.11) | conformant, v1.7.0 | no extra parts; frequent CVEs, so pin one patch ahead of k3s's (3.7.20 or later); vendor-led |
| Envoy Gateway v1.10 | conformant, v1.6.1 | heavier; 2026 CVEs include unauthenticated xDS in one mode |
| Istio 1.32 | conformant, v1.7.0 | a service mesh; ambient mode is light; worth it only for mTLS between pods; much more to run |
| Cilium 1.20 | core, v1.6 | replaces flannel and kube-proxy; can bind `::` on the host network; about 440 MB per node |
| NGINX Gateway Fabric 2.9 | conformant, v1.7.0 | F5; several 2026 config-injection CVEs |
| HAProxy Unified Gateway 1.1 | v1.7.0, not on the conformance list | young (1.0 in March 2026) |
| ingress-nginx | | retired: archived 2026-03-24, no more fixes |

**Suggested: Traefik through the Gateway API,** run as a DaemonSet on the
host network of the two ingress agents, listening on `::` and `0.0.0.0`.
- **ServiceLB is not needed:** disable it with `--disable=servicelb` on the
  server.
- **The Gateway API helps external-dns and cert-manager:**
  - external-dns reads the target annotation from the Gateway, so one
    annotation on the public Gateway publishes every attached route;
  - attaching an HTTPRoute to that Gateway is what makes an app public, and
    `allowedRoutes` limits which namespaces may attach;
  - cert-manager issues for the Gateway's listeners
    (`config.gatewayAPI.enabled`, "Let's Encrypt: the steps").
- **Istio** can be added later for mTLS between pods, without changing the
  ingress.

**Where Traefik runs, and how a request reaches a pod.**

"Host network" here means Kubernetes' `hostNetwork: true`: the Traefik pod
shares the network of the node it runs on. **That node is the ingress agent
VM, not the VM host.**

**Traefik is still a pod in the cluster.** k3s deploys it as a DaemonSet in
`kube-system`, on the two ingress agents only. It watches the Kubernetes
API for Gateways, HTTPRoutes and their Services' endpoints. Only its
sockets are the VM's own: it listens on `[::]:443` and `0.0.0.0:443` in the
VM. That covers:
- the agent's own address;
- the VIP, while that agent holds it;
- its `brk3s` address.

**Traefik reaches pods as a proxy.** It ends the visitor's connection, then
opens a new one to a pod's address (`10.42.x.y`), taken from the Service's
endpoints. The node's routes send that connection:
- to the local pod bridge, if the pod is on the same node;
- otherwise through flannel's VXLAN over `brk3s`, to the pod's node.

These are two connections, so the visitor's IPv6 and the pod's IPv4 never
meet in one packet. That is what a `hostPort` cannot do: it rewrites the
address of the same packet. Traefik also sees each visitor's real address,
with no NAT in between.

**The VM host runs no proxy.**
- In way A, it switches the frames to the ingress agent's port.
- In way B, it routes them.

Either way, its rules allow 443 to that port and nothing else.

```mermaid
sequenceDiagram
    autonumber
    actor B as Visitor's browser
    participant R as Router
    participant H as VM host (bridge or routes)
    participant T as Traefik, on ingress agent 1's own network
    participant P as Grafana pod on agent 2
    B->>R: TCP to the VIP, port 443 (IPv6)
    R->>H: the pinhole allows it, to agent 1's MAC
    H->>T: the host's rules allow 443 to agent 1's port
    Note over T: ends TLS with Grafana's certificate,<br/>matches the HTTPRoute,<br/>picks a pod from the Service's endpoints
    T->>P: a new connection to 10.42.2.15:3000 (IPv4),<br/>flannel VXLAN from 10.77.0.11 to 10.77.0.12 over brk3s
    P-->>T: the response
    T-->>B: the response, on the visitor's connection
```

- **Pod Security:** Traefik in `kube-system` is exempt (`hostNetwork` is
  refused everywhere else). It is trusted infrastructure, pinned, and the
  only pod on the host network. From there it reaches what its node
  reaches, much as any pod would: the API at 6443 (still needing
  credentials), the IdP, the internet.
- **Traefik's other entrypoints bind to `127.0.0.1` only:** its API and
  dashboard, metrics, and ping. On the host network they would otherwise
  listen on every address of the VM, `brk3s` included.
- **keepalived also watches Traefik,** through a `vrrp_script` on its ping
  endpoint. A dead Traefik on a live VM then hands the VIP over too.
- **The alternative is Traefik, or HAProxy, as a plain NixOS service on the
  ingress VM,** outside Kubernetes. It would have to be told about every
  app and its certificate by hand. Inside the cluster, it reads them from
  the API.

```yaml
# k3s: /var/lib/rancher/k3s/server/manifests/traefik-config.yaml (values to confirm against the chart)
apiVersion: helm.cattle.io/v1
kind: HelmChartConfig
metadata: { name: traefik, namespace: kube-system }
spec:
  valuesContent: |-
    deployment: { kind: DaemonSet }
    hostNetwork: true
    nodeSelector: { node.example.org/ingress: "true" }
    image: { tag: v3.7.20 }                      # one patch ahead of the bundled one
    providers: { kubernetesGateway: { enabled: true } }
    service: { enabled: false }
    ports:
      web:       { port: 80 }
      websecure: { port: 443 }                   # needs NET_BIND_SERVICE
---
apiVersion: gateway.networking.k8s.io/v1
kind: Gateway
metadata:
  name: public
  namespace: ingress
  annotations:
    external-dns.kubernetes.io/target: k8s.lab.example.org   # every attached route becomes this CNAME
    cert-manager.io/cluster-issuer: le-prod
spec:
  gatewayClassName: traefik
  listeners:
    - name: grafana
      hostname: grafana.lab.example.org
      port: 443
      protocol: HTTPS
      tls: { certificateRefs: [ { name: grafana-tls } ] }
      allowedRoutes: { namespaces: { from: Selector, selector: { matchLabels: { exposure: public } } } }
```
external-dns then runs with `--source=gateway-httproute` instead of
`--source=traefik-proxy` ("Security fixes: M2").

**Failover: keepalived on the two ingress agents, outside Kubernetes.**
- **One address:** a virtual IPv6 address (the VIP) is the current prefix
  plus a fixed suffix. It sits on whichever agent is active, and Traefik,
  listening on `::`, serves it there.
- **Failover takes about 4 s,** with VRRPv3 at a 1 s advert interval.
- **Planned stops hand over at once:** a clean shutdown sends a priority-0
  advert.
- **Fewer things to keep current:** `k8s.lab.example.org` has one `AAAA`,
  the VIP, and the router one pinhole for it. The agents' own addresses
  need none.
- **No dual-stack cluster** is needed.

How it fits the rest:
- **The prefix:** each ingress agent derives the VIP from its own prefix,
  learnt from the router's advertisements, and rewrites and reloads
  keepalived when the prefix changes. No channel from the host into the
  VMs is needed. Expect a short gap at each prefix change.
- **VRRP's own traffic** goes over `brk3s`, between the two agents only.
  Give `brk3s` IPv6 addresses from a ULA (for example `fd77::11` and
  `fd77::12`) for keepalived's unicast peers. The bridge rules allow IP
  protocol 112 between those two ports. The LAN side's no-VM-to-VM rule
  stays absolute. Exact keepalived configuration to confirm at build.
- **In way B,** the host proxies the VIP like a VM's address.
- **The fallback:** two `AAAA` records, one per agent, with no keepalived.
  Simpler, but a dead address can stall a browser for the system's connect
  timeout before it tries the other.

```mermaid
flowchart LR
    V["Visitor, IPv6"]
    R["Router<br/>one pinhole: the VIP :443"]
    subgraph host["VM host"]
        A1["ingress agent 1<br/>Traefik on the host network<br/>keepalived: holds the VIP"]
        A2["ingress agent 2<br/>Traefik on the host network<br/>keepalived: standby"]
    end
    V --> R
    R -- "VIP = prefix + fixed suffix" --> A1
    R -. "after failover, about 4 s" .-> A2
    A1 <-- "VRRP adverts over brk3s" --> A2
```

### Which IdP (2026-12-08)

The user asked for alternatives to Kanidm, as a NixOS module, docker compose
or a small Kubernetes deployment. Research of 2026-12-08: the projects'
releases, GitHub security advisories, the OpenID Foundation's list, and
nixpkgs.

| | OpenID certified | Forward-auth | Config as code | 2026 advisories (critical/high) | nixpkgs | Notes |
|---|---|---|---|---|---|---|
| **Authelia** 4.39 | yes (2025) | native, Traefik included | YAML | 3 (0/0) | module | Go; issuer key in a file (sops); users in a YAML file or LDAP; no SAML |
| **Kanidm** 1.12 | no | through oauth2-proxy | NixOS provisioning | 10 (1/3) | module | Rust; mostly one developer; upgrades one minor at a time; issuer per client |
| **Rauthy** 0.38 | no | native | first boot only | 6 (0/1) | package only | Rust; the only one with a public audit; one maintainer |
| Pocket ID 2.19 | yes (2026) | through a proxy | Terraform (dev) | 18 (1/6) | module | passkeys only, no TOTP; young |
| Keycloak 26.8 | old (2022) | through a proxy | Terraform | 18 (1/12) | module | mature, CNCF; 2 GB, JVM; oversized here |
| authentik 2026.11 | yes (2026) | native | blueprints | 35 (6/24) | none | heavy; forward-auth bypass criticals in November |
| Zitadel 4.21 | old (2021) | | Terraform | 57 (7/33) | stale package | account-takeover advisories in 2026 |

**Suggested: Authelia, as a NixOS module in the IdP VM.** Kanidm is the
runner-up. For the user to confirm. Why Authelia:
- **The record:** the cleanest of the group, and certified OIDC.
- **Forward-auth:** native support with Traefik, for apps without OIDC, so
  there is no oauth2-proxy to run.
- **The OIDC signing key is a file,** so sops handles it and a restore does
  not bring old keys back (review L6).

What changes with Authelia:
- **The issuer** is `https://idp.lab.example.org` itself (the per-client
  issuer was Kanidm's).
- **Users** are declared in its users file, through sops.
- **Lockout:** its own limits cover the password step only.
- **Forward-auth makes Traefik ask the IdP on every request,** over the
  back channel. While the IdP VM restarts, apps behind forward-auth refuse
  requests. Apps with their own OIDC only lose new sign-ins.

### Let's Encrypt: the steps (2026-12-08, checked)

There is no CA to create: Let's Encrypt is the CA. Each ACME client
registers an **account** with it on its first run:
- cert-manager, in the cluster;
- lego (`security.acme`), on the IdP VM.

CAA then names exactly those accounts.

Checked on 2026-12-08 against:
- the pinned nixpkgs: k3s's `autoDeployCharts` and `manifests`;
  `security.acme` with lego 4.35.2 (its units, its account directory);
  `cmctl` 2.5.0;
- cert-manager's docs, in its own repository;
- the deSEC webhook's README;
- lego's deSEC page;
- Let's Encrypt's docs on CAA and rate limits.

Untested: only the commands that talk to live services.

**Facts that shape the steps:**
- **Email is optional everywhere.** Let's Encrypt sends no expiry mail any
  more, and nixpkgs uses a placeholder when none is set. Monitor expiry
  yourself: cert-manager's metrics, or a check on the certificates' dates.
- **Lifetimes:** 90 days now, 64 days from 2027-02-10, 45 days from
  2028-02-16. Both clients renew on their own.
- **Rate limits are counted on `example.org`,** shared with the apex:
  - 50 certificates per 7 days;
  - 5 per exact set of names per 7 days;
  - 5 failed validations per name per hour.

  Experiment on staging.
- **CAA is checked before every issuance,** and staging accounts have URIs
  of their own. So staging is tested before CAA exists (step 5), and CAA
  comes last (step 8).

**The one choice left, for the user: the scope of cert-manager's deSEC
token.**
- **(a) Suggested:** TXT at any name in `lab`, denied at the fixed names
  (the same deny policies as external-dns's token). A new app needs
  nothing new. external-dns's token already has this power.
- **(b) Stricter:** TXT at the exact `_acme-challenge.<app>` names only. The
  maintainer adds one policy for each new app.

**The steps:**
1. **DNSSEC for `lab`.** Add the `DS` record that deSEC shows for
   `lab.example.org` at Cloudflare, in the `example.org` zone. deSEC may
   delete an unsigned domain after four weeks (review I7).
2. **Two deSEC tokens,** made once by the maintainer with the admin token,
   using the commands in "Security fixes: M2" (`resp=…` and `pol`):
   - **cert-manager's:** the default deny, then either (a) `TXT` at any
     subname plus the deny pairs, or (b) `TXT` at each
     `_acme-challenge.<app>`;
   - **the IdP VM's:** the default deny, then only
     `{"domain":"lab.example.org","subname":"_acme-challenge.idp","type":"TXT","perm_write":true}`.

   Each secret is returned once: put it straight into sops.
3. **cert-manager and the webhook, declared on the server VM.** k3s installs
   them; the charts are fetched at build time, pinned by hash.
   ```nix
   services.k3s.autoDeployCharts = {
     cert-manager = {
       repo = "oci://quay.io/jetstack/charts/cert-manager";
       version = "v1.21.3";
       hash = "sha256-…";                      # the first build prints it
       targetNamespace = "cert-manager";
       createNamespace = true;
       values = {
         crds.enabled = true;
         config.gatewayAPI.enabled = true;    # only with the Gateway API ("The ingress")
       };
     };
     desec-webhook = {
       repo = "oci://ghcr.io/pr0ton11/helm/cert-manager-desec-webhook";
       version = "0.1.7";
       hash = "sha256-…";
       targetNamespace = "cert-manager";
     };
   };
   ```
   - The webhook needs cert-manager 1.19 or later; v1.21.3 is the current
     stable release.
   - With the Gateway API, its CRDs must exist before cert-manager starts,
     or cert-manager must be restarted after they are installed.
4. **The token into the cluster, by hand, once.** A Secret never goes in the
   Nix store, which is where `manifests` would put it. The webhook reads
   the Secret `desec-token`, key `token`, in the `cert-manager` namespace:
   ```sh
   sops -d --extract '["desec_cert_manager"]' <the maintainer's secrets file> \
     | kubectl -n cert-manager create secret generic desec-token --from-file=token=/dev/stdin
   ```
5. **The issuers, declared, with staging tested first,** before any CAA:
   ```nix
   services.k3s.manifests.le-issuers.content = map (env: {
     apiVersion = "cert-manager.io/v1";
     kind = "ClusterIssuer";
     metadata.name = "le-${env.name}";
     spec.acme = {
       server = env.server;
       privateKeySecretRef.name = "le-${env.name}-account-key";   # the account key
       solvers = [ { dns01.webhook = {
         groupName = "acme.pr0ton11.github.com";
         solverName = "desec";
         config.apiKeySecretRef = { name = "desec-token"; key = "token"; };
       }; } ];
     };
   }) [
     { name = "staging"; server = "https://acme-staging-v02.api.letsencrypt.org/directory"; }
     { name = "prod";    server = "https://acme-v02.api.letsencrypt.org/directory"; }
   ];
   ```
   Then request a test `Certificate` for one app's name against
   `le-staging`, and watch `kubectl describe certificate` until it is
   Ready.
6. **Production, once.** Request a `Certificate` against `le-prod` (or set
   the Gateway's annotation), then:
   - read the account URI:
     `kubectl get clusterissuer le-prod -o jsonpath='{.status.acme.uri}'`;
   - back up the account key, encrypted to the maintainer's age recipient,
     off the host:
     `kubectl -n cert-manager get secret le-prod-account-key -o yaml | age -r <recipient> > le-prod-account-key.yaml.age`;
   - add `disableAccountKeyGeneration = true;` to the production issuer.
     A lost key then fails loudly, instead of quietly making a new account
     that CAA would refuse.
7. **The IdP VM:**
   ```nix
   security.acme = {
     acceptTerms = true;
     certs."idp.lab.example.org" = {
       dnsProvider = "desec";
       credentialFiles.DESEC_TOKEN_FILE = "/run/credentials/…/desec-token";   # however the token reaches the VM
       # server = "https://acme-staging-v02.api.letsencrypt.org/directory";  # for a first try
     };
   };
   ```
   After the first production run:
   - the account URI is `registration.uri` in the `account.json` that
     `find /var/lib/acme/.lego/accounts -name account.json` shows (lego
     4.35.2, as pinned);
   - back that directory up the same way as cert-manager's key.

   Changing the email, the key type or the server makes a new account,
   with a new URI.
8. **CAA at `lab.example.org`, last,** with the command in "Security fixes:
   M2":
   - one `issue` record per production account (cert-manager's, the IdP
     VM's), each with `validationmethods=dns-01` and its `accounturi`;
   - `issuewild ";"`;
   - a short TTL while checking.
9. **Prove that each client still gets through CAA.** Both must succeed:
   - `cmctl renew <certificate> -n <namespace>`;
   - on the IdP VM, `systemctl start acme-order-renew-idp.lab.example.org.service`
     (the unit that orders and renews, in the pinned nixpkgs).

   Then raise the CAA TTL.

**Later:**
- **Rotating an account:** add the new account's CAA record first, and
  remove the old one last. A lock-out is fixed by editing CAA at deSEC, not
  through ACME.
- **The private cluster, if built,** follows the same order (staging,
  production, account backup, CAA, the renewal check), with:
  - its own cert-manager and token (TXT at `_acme-challenge.int` only);
  - one wildcard certificate;
  - CAA at `int` ("Two app clusters").

### Zero-downtime upgrades of the cluster (2026-12-08)

Decided (confirmed decision 21): every VM is declared with the host, with
`restartIfChanged` off. A host rebuild installs every VM's new system and
restarts none of them. Each VM moves to its new system when it is
restarted, one at a time, by the maintainer.

**The roll, after a rebuild.** A small script in the VM host's definition
does it; this is not fleetmgr (confirmed decision 16):
1. The server first. The Kubernetes API is down while it restarts (about a
   minute); the apps keep serving.
2. Then each agent, one at a time:
   1. drain it, which respects disruption budgets;
   2. restart its VM;
   3. wait for it to be Ready;
   4. uncordon it.

   An ingress agent's clean shutdown hands the VIP to the other one at once.

k3s's version rule holds: servers before agents.
```sh
# a hint, not tested
until kubectl get --raw /readyz >/dev/null 2>&1; do sleep 5; done
systemctl restart microvm@k3s-server
sleep 20; until kubectl get --raw /readyz >/dev/null 2>&1; do sleep 5; done
for n in k3s-agent1 k3s-agent2; do
  kubectl drain "$n" --ignore-daemonsets --delete-emptydir-data --timeout=10m
  systemctl restart "microvm@$n"
  kubectl wait --for=condition=Ready "node/$n" --timeout=10m
  kubectl uncordon "$n"
done
```

**What zero downtime needs:**
- **Two ingress agents** with the VIP ("The ingress").
- **Apps:** at least two replicas each, spread over the agents
  (`topologySpreadConstraints`), with a `PodDisruptionBudget` each.
- **Storage that does not tie an app to one node.** `local-path` does: a
  stateful app on a restarting node is down until the node is back. Per
  app, either accept that, use replicated storage (Longhorn), or use the
  app's own replication.
- **The control plane:** with one server, the API is down while the server
  restarts. Running apps are unaffected, but nothing is scheduled or healed
  in that minute. Three servers (embedded etcd) remove even that, at three
  times the server's memory. Accepting the minute is suggested.

**What cannot be zero-downtime on one machine:**
- **The VM host's own reboot** (a kernel update) stops every VM.
- **The IdP VM's restart:** while it restarts, there are no new sign-ins,
  and apps behind forward-auth are down.
- **The VPN VM's restart** drops the tunnels.

Do these at a quiet hour.

### Node VMs across several machines (2026-12-08)

**Explored, not chosen.** The user builds on one machine first. This is a
viable alternative to switch to later, kept here so that the switch is
understood.

The user asked whether the design holds when one cluster's node VMs run on
different machines. It does, with changes in five places. It also brings
what one machine cannot: a host's reboot no longer stops everything.

**1. `brk3s` becomes routed: one subnet per host, joined by WireGuard
between the hosts.** A host-only bridge cannot reach another machine. Each
VM host:
- keeps its own `brk3s`, with its own subnet (`10.77.1.0/24`,
  `10.77.2.0/24`, plus ULA `/64`s for keepalived);
- takes the `.1` address on it;
- routes to the other hosts' subnets through a WireGuard tunnel, over the
  LAN or a dedicated cable.

Consequences:
- **Node addresses stay fixed.** flannel's VXLAN needs only routes between
  the nodes' addresses, so it works across subnets.
- **On the LAN, cluster traffic is inside WireGuard:** authenticated and
  encrypted, so nothing on the LAN can read or inject it. Without a tunnel
  between the hosts, flannel's `wireguard-native` backend does the same,
  node to node.
- **The host's rules for traffic between hosts move** from the bridge to
  its `forward` chain, with the same ports. The tunnel accepts only the
  other hosts' keys.
- **The hosts now route for the cluster,** and trust each other's cluster
  traffic as much as their own.
- **MTU:** WireGuard (80 bytes over IPv6) and VXLAN (50 bytes) shrink the
  room in a packet. Set the node VMs' `brk3s` interface MTU to the
  tunnel's (for example 1420), so flannel derives its own (1370) from it.
  Otherwise large packets vanish.

```nix
# VM host 1 (host 2 mirrors it); a hint, not tested.
systemd.network.netdevs."40-wg-k3s" = {
  netdevConfig = { Kind = "wireguard"; Name = "wg-k3s"; MTUBytes = "1420"; };
  wireguardConfig = { PrivateKeyFile = "/run/secrets/wg-k3s-key"; ListenPort = 51900; };
  wireguardPeers = [ {
    PublicKey = "<host 2's key>";
    Endpoint = "192.0.2.12:51900";        # host 2's fixed LAN address (a reservation, or a ULA on the host)
    AllowedIPs = [ "10.77.2.0/24" "fd77:2::/64" ];
  } ];
};
systemd.network.networks."40-wg-k3s" = {
  matchConfig.Name = "wg-k3s";
  routes = [ { Destination = "10.77.2.0/24"; } { Destination = "fd77:2::/64"; } ];
};
systemd.network.networks."30-brk3s".address = [ "10.77.1.1/24" "fd77:1::1/64" ];
```

**2. The ingress across hosts.** Put one ingress agent on each host, so the
VIP survives the loss of a host.
- **Way A (bridged):** it works unchanged. The VIP's announcement moves the
  router's traffic to the other host's VM, and keepalived's heartbeat goes
  over the routed `brk3s` (unicast peers).
- **Way B (routed):** the host that proxies the VIP must be the one whose VM
  holds it, so keepalived's notify scripts would have to move the proxy
  entry between hosts. Prefer Ethernet (way A) on hosts that run an
  ingress agent.

**3. The control plane.** One server stays the simplest choice. A reboot of
its host takes the API away for a while, and the apps keep serving.
Removing that gap needs three servers (embedded etcd) on three machines. On
two machines, one host would hold two of the three servers, and losing it
would stop etcd anyway.

**4. Storage.** `local-path` still ties a volume to one node, and now to
one machine. Replicated storage (Longhorn) copies over the link between the
hosts, which wants Ethernet at 1 Gb/s or more, not Wi-Fi.

**5. Where the cluster is declared.** There is no shared module: the
inventory holds host configuration, not logic, and this lab's wiring is not
a library. Each VM host's definition states, as plain values, what it
needs:
- its own VMs and their addresses (confirmed decision 16);
- the other hosts' WireGuard keys, endpoints and `brk3s` subnets;
- in its agents' configuration, the server's address;
- in its own secrets, the agent token, encrypted to each VM host that runs
  an agent.

A few constants (the server's address, the subnets) then appear in more
than one host's definition. A mismatch fails closed: a node does not join,
or the tunnel does not come up. Nothing goes into fleetmgr.

**Unchanged:**
- the IdP and VPN VMs (each on one host, as before);
- the DMZ policy, per host;
- the prefix watcher and the router updater (one of each, on one host);
- DNS (one VIP);
- the security fixes.

**Gained:** a host's reboot (a kernel update) no longer stops the apps,
provided every app has replicas on both hosts and each host runs an ingress
agent. That closes the one gap "Zero-downtime upgrades" could not.

```mermaid
flowchart LR
    R["Router<br/>one pinhole: the VIP"]
    subgraph h1["VM host 1"]
        B1["brk3s 10.77.1.0/24"]
        S["server 10.77.1.10"]
        I1["ingress agent 10.77.1.11<br/>holds the VIP"]
    end
    subgraph h2["VM host 2"]
        B2["brk3s 10.77.2.0/24"]
        I2["ingress agent 10.77.2.11<br/>standby"]
        A2["agent 10.77.2.12"]
    end
    WG["WireGuard between the hosts,<br/>over the LAN or a cable"]
    R -- "VIP :443" --> I1
    R -. "after failover" .-> I2
    S --- B1
    I1 --- B1
    I2 --- B2
    A2 --- B2
    B1 <--> WG
    WG <--> B2
```

### Where the lab's code lives (2026-12-08, decided)

Decided (confirmed decision 22): the lab's code lives inside the host
definitions that run it, in the private inventory, beside their
configuration. Nothing becomes shared code for the lab:
- no shared module in the inventory;
- no module or library in fleet-manager;
- nothing upstreamed for general use.

Where each piece goes:
- **Per-VM host users** ("Security fixes: H1"): `pi-gw`'s files are copied
  into the VM host's definition and adapted, not imported from
  fleet-manager. Its VM test moves with them.
- **The prefix watcher and the router updater** (M3, M5), with the router
  library's package expression: in the definition of the host that runs
  them.
- **keepalived's VIP script:** in the ingress agents' configuration, which
  the VM host's definition declares ("The ingress").
- **The roll script:** in the VM host's definition ("Zero-downtime
  upgrades").
- **A LAN registry's package and service (Zot):** in the definition of the
  host that runs it ("A local OCI registry").
- **Facts that several hosts share** (several machines): plain values in
  each host's definition ("Node VMs across several machines", point 5).

**What is shared, then.** Nothing for the lab. Three things are shared by
design, and none of them is lab code:
- **fleet-manager itself,** used by every host. Its planned changes are
  fleet features that any host can use:
  - OCI delivery and the store's removal (confirmed decision 18);
  - for the test Pi's switch (confirmed decisions 2 and 5), a flag in
    `fleetmgr` to deregister deploy keys, and the assertion that a host
    cannot clear only `conf.fleet.repo.url`. Neither exists yet: today's
    assertions on the repository URLs are delivery's only.
- **Upstream projects, used as they are:** nixpkgs (the k3s,
  `security.acme`, Authelia and Kanidm modules), microvm.nix, and the Helm
  charts. We configure them; we do not change them.
- **Code shared between the VMs of one host,** such as the agents' k3s
  settings: an ordinary `let` binding inside that host's definition, still
  confined to it.

**The cost: copies instead of sharing.**
- **`pi-gw`'s per-VM users code** exists twice: in fleet-manager's `pi-gw`
  host, and in the VM host's definition. A microvm.nix change that breaks
  it breaks both. Each copy's VM test catches that, and the fix is made
  twice.
- **On one machine,** nothing else is duplicated.
- **On several machines** (explored only), each VM host would carry its own
  copy of that code, of the guests' k3s settings and of the rules. That is
  acceptable for two hosts; revisit it if the number grows.

### A repository of the lab's own (2026-12-08, explored)

The user asked whether a separate repository for the lab, independent of
the inventory and the secrets, would help, and whether fleet-manager could
still manage it. fleet-manager is made for this:
- **It is a library for private fleets.** A fleet is any private flake that
  calls `fleet-manager.lib.mkFleet` on its folder of hosts
  (`lib/mkFleet.nix`). The inventory is one such flake.
- **`fleetmgr` works with several.** It keeps one clone per repository
  (`$XDG_DATA_HOME/fleet/repos/<id>`) under a name (`--flake inventory`,
  `--flake lab`), and checks trust per repository: a new commit is taken
  only when a trusted key signed it.

Three shapes:

1. **The lab as a fleet of its own (suggested if wanted).** A private
   repository, a flake calling `mkFleet` with only the lab's hosts: the VM
   host, and later others.
   - **Lab hosts follow it:** `conf.fleet.repo.url` points at it, and
     `conf.secrets.repo.url` at a lab secrets repository, or at their own
     branches in the existing one.
   - **Lab code can be shared inside it,** between lab hosts: per-VM users,
     the watcher, the cluster's values. It is the lab's own repository, not
     the inventory and not fleet-manager. The duplication that decision 22
     brings with several machines goes away.
   - **`fleetmgr` works unchanged** (`--flake lab`): enrolling, syncing,
     pinning fleet-manager, delivering, secrets.
   - **The two fleets are isolated:** a compromise of one repository does
     not reach the other fleet's hosts, since they do not follow it.
   - **The costs:**
     - two repositories, two trust setups, and two pins of fleet-manager to
       move;
     - the VM host leaves the inventory and enrolls in the lab fleet;
     - the main fleet's tools see the lab's hosts only when run against
       `lab`.
   - **To confirm:** two fleets side by side on the maintainer's machine,
     end to end. The tooling is designed for it, but the tests exercise one
     inventory.
   - Decision 22 would then read: the lab's code lives in the lab's
     repository.
2. **A lab repository as an input of the inventory: not suggested.** Each
   host builds its own system from its checkout, so Nix would fetch the
   private input on every host:
   - that needs a credential for it;
   - it happens outside fleet sync's checks;
   - it cannot work for hosts on delivery bundles, which carry only the
     inventory and the secrets.

   It also brings back shared code imported into the inventory.
3. **A repository for the cluster's workloads only:** Kubernetes manifests,
   Helm values, the apps' settings.
   - **Applied by GitOps (Flux) or by hand:** NixOS (the VM host, the VMs,
     k3s) stays with fleet-manager, and the apps stay with Kubernetes'
     tools.
   - **Its secrets** would be sops-encrypted in that repository, with an
     age key in the cluster: a secret path apart from the fleet's.
   - **Useful in any layout,** with shape 1 or without it, once there are
     enough apps for GitOps to pay.

4. **A lab flake managed by hand, outside fleetmgr** (the user's plan,
   2026-12-08; exploring). Its host definitions follow the fleet's format,
   code shared within the flake is fine, and fleetmgr does not manage it.
   It works as things are, checked against fleet-manager's code:
   - **The flake:** `inputs.fleet-manager`, pinned in its own lock file,
     and its outputs from
     `fleet-manager.lib.mkFleet { inherit self; hosts = ./hosts; }`.
     - The lab's shared code sits in the flake (for example `./modules/`),
       and its hosts import it by relative path.
     - Any extra inputs of its own reach host modules as
       `inputs.self.inputs.<name>`.
   - **Out of the fleet:** each lab host sets `conf.fleet.repo.url = null`
     and `conf.secrets.repo.url = null`. The fleet's sync, bootstrap,
     secrets and delivery wiring then switch off, since each is gated on
     those URLs. This is the test Pi's state when it is out.
   - **Secrets:** sops-nix used directly. Every fleet host already imports
     it (`lib/mkHost.nix`); the fleet sets its file only when a secrets
     repository is set. An encrypted file in the lab flake
     (`sops.defaultSopsFile = ./secrets/<host>.yaml`), encrypted to the
     host's age key and the maintainer's.
   - **Deploying,** either:
     - from the maintainer's machine:
       `nixos-rebuild switch --flake .#<host> --target-host <admin>@<host> --sudo`,
       with `NIX_SSHOPTS` naming the key;
     - or on the host, from a checkout.

     The VMs then roll, as in "Zero-downtime upgrades".
   - **Updates:** `nix flake update fleet-manager` in the lab flake brings
     fleet-manager's nixpkgs and modules; then deploy, and roll. Nothing
     updates by itself.
   - **What is given up, compared with a fleet host,** while the host-side
     sync stays off (see the next point for turning it on):
     - the check of signed commits before a change is applied. The
       maintainer checks by hand instead: `git verify-commit`, with signed
       commits required on the repository;
     - automatic updates;
     - sync's rollback records;
     - delivery.
   - **The weight of that:** these are the most exposed machines. Without
     automatic updates, keeping Traefik, the IdP, k3s and the kernel
     current is the maintainer's routine: a fixed cadence (weekly), plus
     the projects' advisories.
   - **Automation without copying any logic** (asked 2026-12-08). The lab
     hosts carry fleet-manager's host-side sync, because `mkFleet` builds
     them; it is off only because the URLs are null. Pointed at the lab
     repository, it runs without the `fleetmgr` CLI:
     - **The options:**
       - `conf.fleet.repo.url` set to the lab repository, with `ref`
         `main`;
       - `conf.fleet.signing.allowedSignersFile` set to a file in the lab
         flake holding the maintainer's key: sync checks the fetched
         commit's signature before building anything;
       - `conf.fleet.autoUpdate`: a timer (04:00 by default) and
         `rollbackOnFailure`, on by default.
     - **What that brings back:**
       - automatic updates;
       - the signed-commit check;
       - the records that stop an older commit being applied;
       - a rollback to the previous generation when a new one fails.
     - **The price, for a private repository:** it is fetched over SSH with
       the host's own deploy key, which the host makes as part of its
       identity, and that needs `conf.secrets.repo.url`. So the lab would
       also have a secrets repository in the fleet's layout (its own),
       synced by the fleet's secrets sync. Its files would be kept with
       sops by hand, without `fleetmgr secrets`, and the deploy keys
       registered by hand from the host's enrollment file.
     - **The simpler alternative:** NixOS's own `system.autoUpgrade`,
       pointed at the lab repository. It pulls and switches on a timer, but
       checks no signatures and keeps no records of what it applied.
     - **CI's part: propose, never deploy.** GitHub's runners cannot reach
       the VM host, and a runner at home with SSH to it would be a standing
       key on the LAN. Instead, a scheduled workflow in the lab repository:
       1. bumps `fleet-manager` (and so nixpkgs) in the lock file;
       2. builds every lab host's system;
       3. opens a pull request.

       The maintainer reviews it and merges it with a signed commit. The
       host takes it at its next sync. CI holds no signing key, so a
       compromise of CI cannot push configuration to the host. (If the
       runner's architecture is not the host's, the build is checked on
       the host instead.)
     - **Where updates come from, in the fleet and in the lab.** nixpkgs
       reaches every host through fleet-manager's pin (`mkFleet` builds
       hosts with fleet-manager's inputs). Fleet hosts do not take the
       newest fleet-manager on their own either:
       1. `fleetmgr inventory pin` moves the inventory's pin. It checks
          that every fleet-manager commit it moves over is signed by a
          trusted key, evaluates every host, and commits `flake.lock`,
          signed.
       2. `fleetmgr inventory publish` pushes that commit.
       3. Each host's timer fetches it, checks its signature, and builds
          exactly what its lock file pins.

       The lab works the same way: moving the pin in the lab flake is a
       signed commit, and lab hosts with the sync on take it at their next
       run. The pin can be moved:
       - by hand: `nix flake update fleet-manager`, check the new
         fleet-manager commits' signatures and build the lab's hosts, then
         commit signed;
       - from CI's pull request (above);
       - or by `fleetmgr inventory pin --flake lab`, if one `fleetmgr`
         command on the lab is acceptable. It is generic over any flake
         that calls `mkFleet`, but is untested on a repository that is not
         the inventory. It needs the lab repository known to `fleetmgr`,
         with its trust.
     - **Why hosts must not take the newest fleet-manager themselves** (for
       example by overriding the input when they build):
       - sync checks the signatures of the repository it follows, not of
         fleet-manager, so a commit taken at build time would be applied
         unchecked. A stolen GitHub account would then reach the most
         exposed machines directly;
       - nothing would have built the lab's hosts against it first;
       - the machine would run a combination that no commit records, so
         `/etc/nixos`'s `HEAD` would no longer describe it.
     - **Delivery is not needed for the lab.** It exists so that a host
       needs no access to the forge. A lab host fetching its repository
       with a read-only deploy key is the forge path, which sync already
       follows. Making bundles would need `fleetmgr deliver`, the one piece
       that only the CLI does.
   - **The way back is open:** the hosts follow the fleet's format and the
     flake calls `mkFleet`, so making the lab a fleet later means setting
     the URLs and enrolling, not rewriting.
   - Decision 22 would then read: the lab's code lives in the lab flake.

For the user to choose. Nothing changes until then.

### A local OCI registry for private deployments (2026-12-08)

Decided (confirmed decision 18): bundles go only through OCI registries,
so one client path serves GHCR and the LAN. A private deployment uses a
local registry. Research of 2026-12-08:

| | Anonymous pull, scoped push | Immutable tags | Referrers (for signatures later) | nixpkgs | Notes |
|---|---|---|---|---|---|
| **Zot** v2.1.24 | yes, per repository | yes (create-only) | yes | neither package nor module | one static binary, arm64; CNCF Sandbox; frequent advisories (25 in 2026, many in optional extensions) |
| **CNCF Distribution** v3.1.3 | only with nginx in front (a GET/HEAD split) | no | no | `services.dockerRegistry`, but 3.1.1, behind two security releases | the simplest on NixOS |
| Forgejo's packages | per owner | unclear | no | module | a whole forge for a few blobs |
| Harbor | yes | yes | yes | none | 4 GB of RAM, several containers |

To the bundles, any registry is untrusted transport: age encryption, the
signed manifest and pulls by digest make it so. So the choice is about
operations:
- **Zot, suggested if an OCI registry is wanted.** It has exactly GHCR's
  shape (anonymous read, scoped create-only push), at the cost of packaging
  it (a derivation and its service, in the registry host's own definition)
  and following its advisories.
- **Distribution,** with nginx, if no packaging is wanted. Override it to
  3.1.3.

To choose when a private deployment comes. Its TLS name can live under
`int.lab.example.org` ("Two app clusters").

**Pushes to a LAN-only registry come from the LAN:** the maintainer's
machine, or a runner at home. GitHub's runners cannot reach it. The
credentials are scoped per repository: Zot's htpasswd users or mTLS, or
nginx's push password in front of Distribution.

**Tests need a local registry anyway:** NixOS VM tests cannot reach GHCR.
Distribution, already in nixpkgs, is the easy registry for the test suite,
whichever registry the private deployment uses.

**How pushes and pulls authenticate.** The API is the same on every
registry. A registry answers an unauthenticated request with `401` and a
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
| **Zot** on the LAN | anonymous (`anonymousPolicy: read` on the bundle repositories) | a runner at home, as an htpasswd user | an htpasswd user, or a client certificate (mTLS) |
| **Distribution** on the LAN | anonymous, through nginx passing only `GET` and `HEAD` | nginx's push password | the same |

- **What a pusher may do:** create and update, since each host's tag moves
  with every delivery; never delete.
- **What registry credentials guard:** availability and freshness, not the
  bundles. The content is age-encrypted and the manifest is signed. A
  stolen push credential can at worst retag a host's bundle to an older or
  junk version, which hosts catch (`delivery-behind`, then `rollback`;
  review I8).
- **Where the maintainer's credentials live:** in a credential helper (the
  desktop keyring or `pass`), not in plain text in `~/.docker/config.json`.
- **TLS:** a LAN registry still needs HTTPS, since OCI clients refuse plain
  HTTP unless told otherwise. Use a Let's Encrypt certificate for its name
  under `int`, with its own CAA allowance at that name ("Two app
  clusters").

A hint for Zot's access rules (keys to confirm against its docs at build):
```json
{
  "http": {
    "address": "::", "port": "5000",
    "tls": { "cert": "/run/credentials/zot.service/cert", "key": "/run/credentials/zot.service/key" },
    "auth": { "htpasswd": { "path": "/run/credentials/zot.service/htpasswd" } },
    "accessControl": {
      "repositories": {
        "fleet/**": {
          "anonymousPolicy": ["read"],
          "policies": [ { "users": ["deliver"], "actions": ["read", "create", "update"] } ]
        }
      }
    }
  }
}
```

**Order of work:**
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

## Security fixes from the review (2026-12-08)

An independent review of this plan (Fable, 2026-12-08; its full text, with
sources, is kept beside the local plans as `home-hosting-review.md`) found
two high and five medium issues. **The fixes below are requirements for the
build.** Where an earlier section says otherwise, this section wins, and
those sections point here.

The snippets are hints for whoever builds it. They have been written, not
run. Placeholders throughout:
- `192.0.2.1`: the router;
- `aa:bb:cc:dd:ee:ff`: the router's MAC;
- `fe80::1`: the router's link-local address;
- `br0`: the host's LAN link (`wlan0` in way B);
- `vm-*`: the VMs' LAN-side taps;
- `k3-*`: the VMs' taps on `brk3s`.

Where the code goes:
- the VM host's definition and the guests' configurations, in the private
  inventory, code included (confirmed decisions 16 and 22: nothing in
  fleetmgr, no shared modules);
- the cluster's manifests;
- one-off settings at deSEC and on the router.

### H1: one host user per VM

**The issue.** microvm.nix runs every VM's QEMU as one host user, `microvm`
in group `kvm`:
- it is hardcoded in `nixos-modules/host/default.nix` and
  `nixos-modules/microvm/interfaces.nix` (the latter with a "TODO: don't
  hardcode");
- `/var/lib/microvms` and every VM's directory are `0775 microvm:kvm`.

To the host, all the VMs are one user.

**The attack.** An attacker:
1. compromises an app on the ingress node;
2. gets root in that VM;
3. escapes into its QEMU process through a device-emulation bug (rare, but
   they exist: CVE-2020-14364, CVE-2021-3929).

As `microvm`, they can then:
- read the IdP's disk (its signing keys);
- read the k3s server's disk (the cluster CA, every Secret, the admin
  kubeconfig);
- read the VPN's private key and every VM's credential files;
- in way A, open another VM's tap and send as that VM.

High for the impact; the likelihood is low.

**The fix: copy `pi-gw`'s** into the VM host's definition, adapted. The
files are copied, not imported from fleet-manager (confirmed decision 22).
This repository already has them, with a test:
- `hosts/pi-gw/vm-users.nix`: the host side;
- `hosts/pi-gw/vms/host-user.nix`: each guest's tap set-up;
- `hosts/pi-gw/vms/names.nix`;
- the test, `tests/pi-gw/vm-users.nix`.

What it does:
- **users:** one system user and group per VM, `guest-<vm>`; each VM's
  `microvm@` and `microvm-set-booted@` units run as it;
- **state:** `/var/lib/microvms` is root's, `0755`; each VM's directory is
  its own user's, `0700`;
- **credentials:** each VM's credential files are readable by its group
  only;
- **taps:** each tap is owned by its VM's user;
- **sandbox:** each `microvm@` unit writes only its own directory, opens
  only the devices its VM uses, and has no capabilities.

```nix
# The VM host (from hosts/pi-gw/vm-users.nix): a user per VM, private state, a confined QEMU.
users.users = forEach (name: { "guest-${name}" = { isSystemUser = true; group = "guest-${name}"; }; });
users.groups = forEach (name: { "guest-${name}" = { }; });

systemd.tmpfiles.settings."10-microvm" = {
  "/var/lib/microvms".d = { user = lib.mkForce "root"; group = lib.mkForce "root"; mode = lib.mkForce "0755"; };
  "/var/lib/microvms/idp".d = { user = lib.mkForce "guest-idp"; group = lib.mkForce "guest-idp"; mode = lib.mkForce "0700"; };
  # … one per VM
};

systemd.services."microvm@idp".serviceConfig = {
  User = "guest-idp"; Group = "guest-idp";
  ProtectSystem = "strict"; ReadWritePaths = [ "/var/lib/microvms/idp" ];
  DevicePolicy = "closed"; DeviceAllow = [ "/dev/kvm rw" "/dev/net/tun rw" ];
  CapabilityBoundingSet = ""; NoNewPrivileges = true; RestrictAddressFamilies = [ "AF_UNIX" ];
  # … the rest as in pi-gw
};
```
```nix
# Each guest (from hosts/pi-gw/vms/host-user.nix), for each of its taps:
# the tap belongs to the VM's own host user.
microvm.binScripts.tap-up = lib.mkForce ''
  ip tuntap add name 'vm-idp' mode tap user 'guest-idp' vnet_hdr
  ip link set 'vm-idp' up
'';
```
The test fails if a microvm.nix update undoes an override:
```python
host.fail("runuser -u guest-a -- head -c1 /var/lib/microvms/b/var.img")
host.fail("runuser -u guest-a -- tun-attach vm-b")
```
- With this in place, the credential snippet in "The cluster's internals"
  (`group = "guest-k3s-agent1"`) is right as written: the group exists.
- Keep `tap.vhost` off on the internet-facing VMs. It is off by default in
  the pinned microvm.nix. With it on, their packets would drive
  host-kernel vhost code.

### H2: no app pods on the k3s server

**The issue.** A k3s server also runs a kubelet, and takes pods unless told
not to. Nothing in the plan stops the scheduler placing an app there.

The server VM holds what an agent does not:
- the cluster CA's private keys (`/var/lib/rancher/k3s/server/tls/`);
- every Secret in its datastore (the deSEC tokens, TLS keys, OIDC client
  secrets);
- the server and agent tokens;
- the admin kubeconfig.

A compromised agent is bounded: the Node authorizer gives a node only its
own pods' Secrets. A compromised server is the whole cluster.

**The attack.** An app pod escapes to its node, which happens to be the
server VM. The attacker:
- reads every Secret;
- runs privileged pods on every node;
- mints client certificates from the CA. These stay valid after cleanup,
  until the CA is rotated (`k3s certificate rotate-ca`).

**The fix.** Taint the server, and make Pod Security `restricted` the
default:
```nix
microvm.vms.k3s-server.config = {
  services.k3s = {
    role = "server";
    nodeTaint = [ "node-role.kubernetes.io/control-plane:NoSchedule" ];
    extraFlags = [ "--kube-apiserver-arg=admission-control-config-file=/etc/rancher/k3s/psa.yaml" ];
  };
  environment.etc."rancher/k3s/psa.yaml".text = ''
    apiVersion: apiserver.config.k8s.io/v1
    kind: AdmissionConfiguration
    plugins:
    - name: PodSecurity
      configuration:
        apiVersion: pod-security.admission.config.k8s.io/v1
        kind: PodSecurityConfiguration
        defaults: { enforce: restricted, enforce-version: latest, warn: restricted, warn-version: latest }
        exemptions: { namespaces: [ kube-system ] }
  '';
};
```
- **Check it:** `kubectl describe node k3s-server | grep Taints`.
- **What still runs on the server:** k3s's own system pods tolerate the
  taint. DaemonSets that tolerate every taint (`operator: Exists`) also
  land there, so keep those few and trusted.
- **Namespaces that need more:** one that needs more than `restricted` gets
  its own `pod-security.kubernetes.io/enforce` label, case by case.
- **`NET_RAW`:** `restricted` also drops it, which stops pods ARP-spoofing
  on a node's bridge (review L1).
- **Why not `disableAgent`:** `services.k3s.disableAgent = true` is
  stricter, but it takes the server off the pod network, and admission
  webhooks such as cert-manager's may then fail (untested). The taint is
  the choice.

### M1: the sign-in back channel goes over `brk3s` only

**What was missed.** The DMZ allows node VMs to reach the IdP only at
`10.77.0.20:443`, on `brk3s`. The earlier "Signing in" text had the back
channel resolve `idp.lab.example.org` through public DNS. That returns the
IdP's public IPv6 address, on its LAN-side interface. The packet then
leaves the node by its LAN-side interface, where VM-to-VM traffic is
dropped:
- in way A, it is VM to VM on `br0`;
- in way B, its destination is inside the LAN's /64.

So the port was allowed on one path, and the traffic took the other.
- **What breaks:** sign-ins would time out at the token exchange.
- **Why it matters for security:** the obvious repair is a LAN-side allow
  keyed on the IdP's public address. That opens a second VM-to-VM path,
  whose rule must be rewritten at every prefix change.
- **Other failures of the public path:** an IPv4-only pod cannot use an
  IPv6-only name, and a dual-stack pod's IPv6 leaves unmasqueraded
  (review L5).

```mermaid
flowchart LR
    subgraph host["VM host"]
        subgraph node["a node VM"]
            GP["Grafana pod"]
            CD["CoreDNS<br/>idp.lab.example.org → 10.77.0.20"]
        end
        BR["brk3s<br/>allowed: nodes → 10.77.0.20:443"]
        LS["LAN side<br/>VM to VM: dropped"]
        IDP["IdP VM<br/>10.77.0.20 on brk3s,<br/>its public address on the LAN side"]
    end
    GP -- "lookup" --> CD
    GP -- "back channel, 443" --> BR
    BR --> IDP
    GP -. "to the public address (the old text)" .-x LS
```

**The fix.** The CoreDNS entry, which the earlier text called optional, is
required, and `brk3s` is the only path.

The IdP VM has an interface on `brk3s`, and serves its public name there
too. It listens on all addresses, so the same certificate is served on
both.
```nix
microvm.vms.idp.config = {
  microvm.interfaces = [
    { type = "tap"; id = "vm-idp"; mac = "02:00:00:00:00:20"; }   # LAN side: its pinhole
    { type = "tap"; id = "k3-idp"; mac = "02:00:00:00:01:20"; }   # brk3s
  ];
  systemd.network.networks."20-brk3s" = {
    matchConfig.MACAddress = "02:00:00:00:01:20";
    address = [ "10.77.0.20/24" ];
  };
};
```
CoreDNS answers the name locally. k3s imports extra server blocks from the
`coredns-custom` ConfigMap. Put this file in
`/var/lib/rancher/k3s/server/manifests/` on the server, so k3s applies it:
```yaml
apiVersion: v1
kind: ConfigMap
metadata: { name: coredns-custom, namespace: kube-system }
data:
  idp.server: |
    idp.lab.example.org:53 {
      hosts {
        10.77.0.20 idp.lab.example.org
      }
    }
```
- A server block of its own avoids a second `hosts` in k3s's main block.
- `AAAA` queries for the name get an empty answer, so pods cannot take the
  public path by accident.

The nodes' own processes do not use CoreDNS. If the k3s API server signs
`kubectl` users in through the IdP, the server VM also needs:
```nix
networking.hosts."10.77.0.20" = [ "idp.lab.example.org" ];
```
The host's rules on `brk3s` keep one line for the back channel. The full
rule set per port is still to be written (review L1).
```nft
table bridge brk3s {
  set nodes { type ifname; elements = { "k3-srv", "k3-ing", "k3-ag2" } }
  chain forward {
    type filter hook forward priority 0; policy drop;
    ct state established,related accept
    iifname @nodes oifname "k3-idp" ip daddr 10.77.0.20 meta l4proto tcp tcp dport 443 accept   # the back channel
    # … the k3s ports between @nodes, ARP, and the anti-spoofing rules
  }
}
```

### M2: external-dns publishes app names as CNAMEs, with a token that cannot touch the IdP

This is how confirmed decision 13 (refined 2026-12-08) is built.

**The issue.** external-dns creates app names that are not known in
advance. So its deSEC token needs `CNAME` and `TXT` write at any subname of
`lab`: deSEC policies have no wildcards. With `TXT` write anywhere, the
token could write `_acme-challenge.idp` and get a certificate for the IdP's
name. With that certificate and a network position, an attacker
impersonates the IdP to every app's users. The earlier secrets table ("the
app names it manages") understated this.

**How external-dns publishes CNAMEs** (external-dns v0.24.0, 2026-10-23): a
target that is not an IP address is published as a `CNAME`. Each app's
IngressRoute, or Ingress, carries the annotation. The annotation prefix
changed in v0.22: the old `external-dns.alpha.kubernetes.io/` names are
ignored unless `--enable-legacy-annotation-prefix` is set.
```yaml
apiVersion: traefik.io/v1alpha1
kind: IngressRoute
metadata:
  name: grafana
  annotations:
    external-dns.kubernetes.io/target: k8s.lab.example.org
spec:
  routes:
    - match: Host(`grafana.lab.example.org`)
      # …
```
This gives `grafana.lab.example.org CNAME k8s.lab.example.org`, plus its
ownership `TXT` at `externaldns-cname.grafana.lab.example.org`.

There is no global shortcut:
- for IngressRoutes, `--default-targets` cannot apply: no annotation means
  no record;
- for Ingresses, it applies only when the Ingress has no status addresses;
- `--force-default-targets` is deprecated.

So: one annotation per app, which makes publishing a name a deliberate act.
With the Gateway API ("The ingress"), the annotation sits once on the public
Gateway instead, external-dns runs with `--source=gateway-httproute`, and
attaching an HTTPRoute to that Gateway is what publishes it.

The flags:
```
--provider=webhook
--source=traefik-proxy                      # and --source=ingress if plain Ingresses are used
--policy=sync                               # required since v0.22; with the TXT registry it deletes only what it owns
--registry=txt
--txt-owner-id=lab-k3s
--txt-prefix=externaldns-%{record_type}.    # required by the deSEC webhook below
--domain-filter=lab.example.org
--managed-record-types=CNAME                # never A or AAAA, so no internal address is ever published
--exclude-domains=k8s.lab.example.org       # each name and everything under it
--exclude-domains=idp.lab.example.org
--exclude-domains=vpn.lab.example.org
```
- **Never `--registry=noop`.** With `sync`, it deletes every record it did
  not create, the `k8s` `AAAA` included.
- **The webhook:** `desec-community/external-dns-desec-webhook-rs`, pinned
  by digest. It is at v0.1.3, under deSEC's community organisation, with
  CNAME and TXT handling tested and arm64 images.
  `michelangelomo/external-dns-desec-provider` is the other: listed in
  external-dns's README, but it says it is still under development, and it
  has open rate-limit issues.
- **TTLs:** set app TTLs at or above the domain's `minimum_ttl`. App CNAMEs
  never change, so a long TTL costs nothing. Unconfirmed: a provider
  issue's workaround (a 1 h TTL) suggests that a TTL below the minimum
  makes it rewrite on every loop, burning the 300 daily writes.
- **Placement:** run external-dns on a non-ingress agent (node affinity),
  with a NetworkPolicy that allows only the API server, DNS, and HTTPS out.
- **The flags guard against mistakes only.** A stolen token ignores them;
  the token's own policies are the control.

**The token, scoped so the deny wins.** deSEC applies exactly one policy
per record, the most specific. A policy that names a subname (any type)
beats one that names a type (any subname). The maintainer makes the token
once, with the admin token (API paths from deSEC's docs):
```sh
api=https://desec.io/api/v1; auth="Authorization: Token $ADMIN"
resp=$(curl -sf -X POST $api/auth/tokens/ -H "$auth" -H 'Content-Type: application/json' \
  -d '{"name":"external-dns","max_unused_period":"30 00:00:00"}')
id=$(jq -r .id <<<"$resp")
# The secret, jq -r .token <<<"$resp", is returned only once: straight into sops.
pol() { curl -sf -X POST "$api/auth/tokens/$id/policies/rrsets/" -H "$auth" -H 'Content-Type: application/json' -d "$1"; }
pol '{"domain":null,"subname":null,"type":null,"perm_write":false}'                # the default: deny (required first)
pol '{"domain":"lab.example.org","subname":null,"type":"CNAME","perm_write":true}'
pol '{"domain":"lab.example.org","subname":null,"type":"TXT","perm_write":true}'
for s in idp vpn k8s _acme-challenge.idp _acme-challenge.vpn _acme-challenge.k8s; do
  pol "{\"domain\":\"lab.example.org\",\"subname\":\"$s\",\"type\":null,\"perm_write\":false}"
done
```
- **Deny every type at `_acme-challenge.<name>`:** ACME's DNS-01 follows a
  CNAME placed there, so TXT alone is not enough.
- **New fixed names:** every new fixed name (not an app) needs its own pair
  of deny policies, one for the name and one for its `_acme-challenge.`
  name.
- **`perm_manage_tokens`:** never. Such a token "is able to free itself
  from its restrictions".
- **`allowed_subnets`:** does not fit. The prefix changes, and IPv4 is
  CGNAT.

**CAA is required in the `lab` zone.** Only your own ACME accounts may
issue, only by DNS-01, and no wildcards:
```sh
curl -sf -X POST $api/domains/lab.example.org/rrsets/ -H "$auth" -H 'Content-Type: application/json' -d '{
  "subname": "", "type": "CAA", "ttl": 3600, "records": [
    "0 issue \"letsencrypt.org; validationmethods=dns-01; accounturi=https://acme-v02.api.letsencrypt.org/acme/acct/<cert-manager>\"",
    "0 issue \"letsencrypt.org; validationmethods=dns-01; accounturi=https://acme-v02.api.letsencrypt.org/acme/acct/<idp-vm>\"",
    "0 issuewild \";\"" ]}'
```
- **Where to find the account URIs:**
  - cert-manager's: `kubectl get clusterissuer letsencrypt -o
    jsonpath='{.status.acme.uri}'`;
  - the IdP VM's: lego's `account.json` under `/var/lib/acme/.lego/accounts/`,
    the field `registration.uri`;
  - with GTS, the `pki.goog` equivalents.
- **Who honours it:** Let's Encrypt and GTS both honour `accounturi` and
  `validationmethods` (RFC 8657).
- **The TTL:** at or above `minimum_ttl`.

**What remains, by design.** The token can still repoint any app name to a
server of the attacker's: writing those names is its job. CAA does not stop
the certificate that follows. RFC 8659 looks CAA up "chasing aliases", so a
`CNAME` to the attacker's domain brings the attacker's own CAA. The result
is a man-in-the-middle on that app's name.

It does not reach the IdP:
- its name is denied to the token;
- a fake app cannot use an authorization code without the app's client
  secret and PKCE verifier.

To shrink what remains:
- keep the token's pod off the ingress node, with narrow egress (above);
- optionally, alert when a record under `lab` points anywhere but `k8s`.

### M3: only the router may announce the prefix

**The issue.** The prefix watcher acts on any new prefix it sees. A router
advertisement (RA) can come from any LAN device, and in way A from a VM. One
forged RA rewrites the `AAAA` records at deSEC and the router's pinholes:
- at the least, an outage;
- with a prefix that routes to the attacker, `idp.lab.example.org` resolves
  to them, and without CAA an HTTP-01 certificate follows.

networkd's `RouterAllowList=` filters on the RA's source address, which can
be forged, so it is only a second layer.

**The fix.** On the host's LAN link, accept RAs only from the router's MAC
and link-local address:
```nft
table inet raguard {
  chain input {
    type filter hook input priority -10; policy accept;
    iifname "br0" icmpv6 type nd-router-advert ether saddr != aa:bb:cc:dd:ee:ff drop
    iifname "br0" icmpv6 type nd-router-advert ip6 saddr != fe80::1 drop
  }
}
```
```nix
systemd.network.networks."40-lan".ipv6AcceptRAConfig.RouterAllowList = [ "fe80::1" ];
```
VMs never announce: no RAs, redirects or DHCP replies from a VM port. The
rules go in both the bridge's `forward` and `input` hooks, because
multicast is flooded to the other ports and also delivered to the host:
```nft
iifname "vm-*" icmpv6 type { nd-router-advert, nd-redirect } drop
iifname "vm-*" udp sport { 67, 547 } drop
```
The watcher:
- acts only on a prefix that has held for two minutes;
- updates all three names in one dynDNS call. deSEC throttles dynDNS to 2
  requests per 2 minutes per domain, and `myipv4=preserve` keeps the call
  from touching `A` records (review L7);
- has internet access, for deSEC, but no router password. It hands the
  prefix to the router updater, a separate unit that reaches only the
  router (M5).

```python
def current_prefix(dev="br0"):
    info = json.loads(subprocess.check_output(["ip", "-j", "-6", "addr", "show", "dev", dev, "scope", "global"]))
    for a in info[0]["addr_info"]:
        if a.get("dynamic") and not a.get("deprecated") and not a.get("tentative"):
            return ipaddress.IPv6Network(f"{a['local']}/64", strict=False)

seen, since, pushed = None, 0.0, load_state()
while True:
    p = current_prefix()
    if p != seen:
        seen, since = p, time.monotonic()
    elif p and p != pushed and time.monotonic() - since >= 120:
        update_desec(p)        # one call: hostname=k8s.lab.example.org,idp.lab.example.org,vpn.lab.example.org, ipv6=<p>, myipv4=preserve
        update_lan6_set(p)     # M4
        hand_to_router(p)      # writes p to /run/prefix-watcher/current, starts router-pinholes.service (M5)
        pushed = p; save_state(p)
    time.sleep(30)
```
CAA (M2) is the backstop if a forged prefix ever gets through.

### M4: UPnP off, and the router is a LAN machine to the VMs

**The issue.** The earlier text let VMs reach the router, forbidding only
its admin page. TP-Link routers ship with UPnP on. A compromised VM could
ask the router to open ports for itself:
- IPv4 port maps, for certain;
- IPv6 pinholes to its own 6443 or 10250, if the firmware offers IGDv2 or
  PCP. Whether this router does is unverified.

**The fix.**
- **On the router:** turn UPnP off on its UPnP page.
- **On the host:** VMs reach the router only for DHCP and neighbour
  discovery.
- **DNS:** VMs use a resolver that is not the router: the host's own, on
  the VMs' bridges, or a public one.
```nft
table bridge vmguard {
  set lan4 { type ipv4_addr; flags interval; elements = { 192.0.2.0/24 } }
  set lan6 { type ipv6_addr; flags interval; }               # the current /64, kept by the prefix watcher
  chain forward {
    type filter hook forward priority 0; policy accept;
    iifname "vm-*" udp sport 68 udp dport 67 accept           # DHCPv4 in way A, renewals included
    iifname "vm-*" ip daddr @lan4 drop                        # the router too: admin page, DNS, PCP
    iifname "vm-*" ip6 daddr @lan6 drop                       # the router's public address, other VMs
    iifname "vm-*" ip6 daddr fe80::/10 meta l4proto != ipv6-icmp drop
    iifname "vm-*" ip daddr 239.255.255.250 drop              # SSDP, UPnP's discovery
    iifname "vm-*" ip6 daddr { ff02::c, ff05::c } drop
  }
}
```
- The watcher's `update_lan6_set(p)` runs `nft flush set bridge vmguard
  lan6`, then `nft add element bridge vmguard lan6 { <p> }`.
- In way B, the same rules go in the host's `inet forward` chain, for
  traffic from `brvm`.

### M5: the router updater

**The issue.** Each login sends the router's admin password over TP-Link's
web protocol:
- the library fetches an RSA key from the router and encrypts the password
  with it;
- nothing proves that the router sent that key.

The attack works over plain HTTP, and over HTTPS with verification off,
which is the library's usual way with a self-signed certificate. A LAN
device answers ARP or neighbour discovery for the router's address and so
receives the login. It decrypts the password and owns the router. The
earlier periodic check made this happen on a schedule.

**The fix.** Pin the router's MAC on the host, so no LAN device can pose as
it:
```nix
systemd.network.networks."40-lan".neighbors = [
  { Address = "192.0.2.1"; LinkLayerAddress = "aa:bb:cc:dd:ee:ff"; }
  { Address = "fe80::1";   LinkLayerAddress = "aa:bb:cc:dd:ee:ff"; }
];
```
**Use HTTPS to the router, pinned to its certificate's fingerprint.** The
router's certificate (checked 2026-12-08) is self-signed, with an empty
subject and no extensions. It carries no name, so normal verification
cannot pass, whatever CA bundle is given. The pin replaces it:
- `verify_ssl=False` turns off the chain and name checks;
- urllib3's `assert_fingerprint` refuses every certificate but the router's
  own.

Tested 2026-12-08 against a local server whose certificate has the same
shape, with the pinned nixpkgs (requests 2.33.1, urllib3 2.7.0) and the
library's own `from requests import post`:
- the right pin connects;
- a wrong pin is refused;
- normal verification is refused.

Before building:
1. **Take the fingerprint once,** from the VM host after its neighbour pin
   is in place, or from a machine cabled to the router. It is not a secret;
   it goes in the host's configuration.
   ```sh
   openssl s_client -connect 192.0.2.1:443 </dev/null 2>/dev/null | openssl x509 -noout -fingerprint -sha256 -dates
   ```
2. **Check that it survives a router reboot,** and look again after a
   firmware update. If it changes, the updater refuses to log in (it fails
   closed) until it is re-pinned.
3. **Check the protocol and the key:** done 2026-12-08. TLS 1.3,
   `TLS_AES_256_GCM_SHA384`, a 2048-bit key: Python's defaults accept it.
4. **Try the working client over HTTPS with the pin,** once, by hand.

Log in only on a real change, and always log out. The library's `with
router:` form has no implementation, so call `logout()` in `finally`. The
pin applies to every connection the process makes, which is right: this
process talks only to the router.
```python
import os, ipaddress, urllib3, requests.adapters
from tplinkrouterc6u import TplinkRouterProvider

# Every HTTPS connection in this process must present the router's own certificate.
_init = requests.adapters.HTTPAdapter.init_poolmanager
def _pinned(self, *args, **kwargs):
    kwargs["assert_fingerprint"] = os.environ["ROUTER_PIN"]   # SHA-256, as openssl prints it
    return _init(self, *args, **kwargs)
requests.adapters.HTTPAdapter.init_poolmanager = _pinned
urllib3.disable_warnings(urllib3.exceptions.InsecureRequestWarning)   # verification is off; the pin checks instead

prefix = ipaddress.IPv6Network(open("/run/prefix-watcher/current").read().strip())
router = TplinkRouterProvider.get_client("https://192.0.2.1", password, verify_ssl=False)
try:
    router.authorize()
    set_pinholes(router, prefix)        # the user's working client code
finally:
    router.logout()
```
- **When it runs:** the watcher starts it only when the prefix changes
  (M3). The periodic check compares prefixes locally and never logs in
  otherwise.
- **What it reaches:** the router only.
```nix
systemd.services.router-pinholes.serviceConfig = {
  Type = "oneshot";
  DynamicUser = true;
  LoadCredential = "router-password:/run/secrets/router-password";
  Environment = [ "ROUTER_PIN=AB:CD:…" ];   # the router certificate's SHA-256 fingerprint
  IPAddressDeny = "any";
  IPAddressAllow = [ "192.0.2.1" ];
};
```

### Lower findings still open

From the review, for the build. Each has a short fix; the details are in
the review. Corrected in place already: deSEC's minimum TTL, the k3s
token's trust wording, port 10250 between nodes, the Kanidm issuer URL, the
cert-manager webhook names, the tunnel VM's egress, the "host checks stay
as they are" claim for GHCR.

**L1: write the anti-spoofing rule set down** as a table per VM port, and
test it. In the bridge family, `iifname` is the port (the tap). It must
cover:
- **the VMs' addresses:**
  - privacy addresses off in the VMs (`networking.tempAddresses =
    "disabled"`);
  - `::` sources for duplicate address detection;
  - `ff02::/16` for neighbour discovery and MLD;
  - each VM's IPv4, by DHCP reservation (way A) or static (way B);
- **inbound:** ICMPv6 echo, packet-too-big and neighbour discovery;
- **drops from VM ports:**
  - RAs and DHCP replies;
  - ARP for others' addresses (`arp saddr ip`);
  - neighbour advertisements for others' targets (`icmpv6 taddr`);
- **fragments:** non-first IPv6 fragments cannot be matched on ports. For
  the WireGuard VM, accept `ip6 nexthdr ipv6-frag` from the router's MAC,
  or use `ct state`, which reassembles;
- **transport matches:** write them as `meta l4proto tcp tcp dport 443`,
  never `ip6 nexthdr tcp`.

**L2: "VMs cannot reach the host" overstates it.** The host has addresses
on the VMs' bridges: the `kubectl` forward to `brk3s`, and way B's gateway.
The right rule is that VMs reach nothing on the host:
- the host's `input` chain accepts from VM ports only:
  - neighbour discovery and router solicitations (way B);
  - the optional resolver's port;
  - established replies;
- in way A, a bridge-family `input` rule drops frames from VM ports to the
  host's MAC.

**L3: the VPN's path to the apps:** settled by "Two app clusters". The VPN
reaches only the private cluster, over `brint`; public apps are reached by
their public names.

**L4: GHCR, if chosen.**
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

**L5: pods' IPv6 egress is not masqueraded** unless `--flannel-ipv6-masq`
is in each node's `extraFlags`. Without it, the anti-spoofing drops it
(fail-closed). Either add the flag, or keep pods IPv4-only, with IPv6 at
the ingress only.

**L6: backups of the VM volumes are backups of the keys:** the IdP's
database, the server's CA and Secrets, the VPN's key.
- Encrypt them to the maintainer's age recipient.
- Keep them off the VM host.
- Treat restoring the IdP's database as a key event: it brings old keys
  back.

**L8: in way B the old prefix stays on the VMs after a change.** radvd
stops listing a prefix, but deprecates it only at shutdown. So the VMs'
outbound traffic breaks for the old prefix's remaining lifetime. Either:
- keep the advertised preferred lifetime short (minutes); or
- have the watcher deprecate the old prefix itself.

Availability only.

**The info findings:**
- **I2:** leave the NixOS cloudflared module's `warp-routing.enabled`
  unset. cloudflared has ignored it since 2023.9.0, and the module already
  runs with `--no-autoupdate`.
- **I3:** "Risks" still speaks of k3d. Rewrite it once the k3s node VMs
  are confirmed.
- **I4:** the VM host runs no Docker, Podman or libvirt. They turn on
  forward filtering and load `br_netfilter`, which sends bridged VM frames
  through rules meant for containers. Give the host a minimal role, as
  `pi-gw` has.
- **I5:** systemd credentials protect the hand-off, not the state. The
  server writes its tokens and CA keys to its volume, and agents their
  certificates and node password. Hence H1 and L6.
- **I7:** deSEC requires DNSSEC to work. Without the `DS` record at
  Cloudflare for `lab`, deSEC may warn and then delete the domain four
  weeks later. The `DS` record is a setup step, not an option.

## Risks and caveats to keep in view

**Where each secret lives, and what it gives if stolen:**

| Secret | Lives on | Stolen, it gives |
|---|---|---|
| The router's admin password | the VM host only (the updater, as a systemd credential) | the whole router: DNS, DHCP, forwards, firmware |
| The prefix watcher's deSEC token | the VM host | dynDNS updates of the VMs' `AAAA` records |
| external-dns's deSEC token | the cluster (a Secret; its pod on a non-ingress agent) | repointing any app name in `lab`, and a certificate for it; never `k8s`, `idp`, `vpn` or CAA ("Security fixes: M2") |
| cert-manager's deSEC token | the cluster | `TXT` at the exact `_acme-challenge` names: certificates for those names |
| Certificate private keys | the cluster (Kubernetes Secrets on the server VM, encrypted at rest) | impersonating that app |
| The IdP's signing keys and database | the IdP VM only | a login to every app that trusts it |
| The tunnel credential (if a tunnel is used) | the VM that runs cloudflared | serving the tunnel's names |
| `GITHUB_TOKEN` (CI) | the delivery job, for minutes | pushing bundles (Write role: no delete) |
| A host's age identity | each fleet host, root only | that host's own bundle and secrets |
| Deploy keys | fleet hosts (kept on the test Pi; unregistered when out, if flagged) | reading the inventory or secrets repository |

None of them lives on more than one kind of machine, and none of the VMs
holds the router's password or anything of the fleet's. That holds only
with one host user per VM ("Security fixes: H1"): as microvm.nix ships,
every VM's QEMU runs as the same host user, which can read every VM's disk
and credentials.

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

- **The router's HTTPS certificate** is self-signed, with an empty subject
  and no extensions, served over TLS 1.3 (`TLS_AES_256_GCM_SHA384`) with a
  2048-bit key (checked 2026-12-08). So the router updater pins its
  fingerprint ("Security fixes: M5"). Still to check: whether the
  fingerprint survives a reboot.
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
