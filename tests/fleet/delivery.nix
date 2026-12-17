# Test of delivery on the host (modules/linux/fleet/delivery.nix): a host
# that takes its configuration and secrets from an OCI registry, as files the
# maintainer's tools make (tests/fleet/delivery-fixtures.nix), served by a
# stand-in for a registry, with a certificate of the test's CA: a Bearer
# challenge and a token service, manifests by tag, and blobs sent on with a
# 307 to another host, which notes whether a token came with them. The host,
# laptop3, is built from tests/fleet/delivery-host. The checks:
# - without delivery it syncs from a forge (file:// repositories on its own
#   disk) as before: nothing of delivery on it;
# - turned on, its first delivery moves it on from what it took from the
#   forge, and its records stay those of conf.fleet.repo.url, so it is not a
#   move; the secrets sync takes dave's branch from the mirror; its token
#   reads the repository and nothing else, and the blob host never gets it;
# - a second run finds the digest it has and fetches nothing; a delivery with
#   a user ahead of the floor is taken, straight from the registry;
# - the freshness record never moves back: a file signed before what the host
#   has is taken only for commits that follow the records', and the record
#   keeps the later window; such a file with nothing newer, and an old file
#   whose window has ended while the host's is good, are nothing newer, with
#   no notice;
# - refused, each with the records and the mirrors left as they were:
#   another host's file; a file signed by a stranger and encrypted to the
#   host; a manifest for another host, id or registry; a manifest whose commits
#   are not the bundle's; another host's branch and manifest relabelled as
#   this host's; a user branch below its floor, and one rewritten; a bundle
#   with an extra ref; a truncated, an oversized and a non-age file; a commit
#   with no author line; a window longer than twice the fleet's; a manifest
#   signed after the host's time; the registry's manifest over 64 KiB (with
#   and without a length), with two layers, a layer of another type, of
#   another artifact type; a file longer or shorter than the manifest says,
#   or another file; a redirect to http://, to a host not listed, a second
#   one; a token service elsewhere, or over http://; a bundle not padded,
#   with another line, a length past the end, padding that is not zeros;
# - after those, the host still finds the digest of the last file that
#   passed, and fetches nothing;
# - root takes no symlink from the download's directory, and a git
#   configuration the download leaves there (gpg.ssh.program, core.fsmonitor)
#   runs nothing;
# - the registry a version behind: delivery-behind for three runs, then
#   rollback; the registry down: the run fails and records nothing; the tag
#   gone: delivery-missing;
# - past its window, with nothing newer, the host is stale, and a file signed
#   before what it has does not renew its window; a renewed file clears it;
# - a clock before the signing time of what the host has, and a clock never
#   synchronized: time;
# - the inbox: a file put there as root is taken with the registry down, by a
#   unit with no network, and the same file again is nothing newer; the
#   registry's file, signed before it, then keeps its window; a file of
#   another id, a damaged one, one whose window has ended, one with older
#   commits, and a link are refused with no notice, and removed.
# Run it with `nix build .#checks.x86_64-linux.fleet-delivery`.
{ pkgs, inputs }:
let
  lib = pkgs.lib;
  mkHost = import ../lib/mkHost.nix { inherit inputs; };
  hostNode = mkHost.modulesFor {
    hostName = "laptop3";
    hostDir = ./delivery-host;
  };
  fixtures = import ./delivery-fixtures.nix { inherit pkgs; };
  fx = fixtures.files;
  inherit (fixtures)
    id
    registry
    blobs
    repository
    registryUrl
    t0
    day
    ;
  git = lib.getExe pkgs.git;

  # The registry, on both its names. On its own name: a token at /token for
  # anyone; every other request without that token gets a 401 with a Bearer
  # challenge, whose realm is /srv/registry/realm when it is there.
  # Manifests by tag from /srv/registry/manifests/<tag>, sent without a
  # length when /srv/registry/manifest-length says no; blobs by digest from
  # /srv/registry/blobs/<hex>, sent on as /srv/registry/blobs-mode says:
  # redirect (to the blob host, the default), http (to it over http://),
  # elsewhere (to another host), twice (to the blob host, which sends it on
  # again), direct (no redirect). On the blob host's name: the blobs. Every
  # request is noted in /srv/registry/requests: the name it came to, its
  # path, its query, and whether it had an Authorization header.
  server = pkgs.writeText "registry.py" ''
    import http.server, json, os, re, secrets, ssl, sys, urllib.parse

    ROOT = "/srv/registry"
    REGISTRY = "${registry}"
    BLOBS = "${blobs}"
    REPO = "${repository}"
    TOKEN = secrets.token_urlsafe(32)

    def setting(name, default):
        try:
            with open(os.path.join(ROOT, name)) as f:
                return f.read().strip() or default
        except FileNotFoundError:
            return default

    class Registry(http.server.BaseHTTPRequestHandler):
        def do_GET(self):
            host = (self.headers.get("Host") or "").split(":")[0]
            url = urllib.parse.urlsplit(self.path)
            auth = self.headers.get("Authorization")
            with open(os.path.join(ROOT, "requests"), "a") as log:
                log.write("%s %s %s %s\n" % (host, url.path, url.query or "-", "authorization" if auth else "-"))
            if host == BLOBS:
                return self.blobs(url.path)
            if host != REGISTRY:
                return self.answer(404)
            if url.path == "/token":
                return self.answer(200, json.dumps({"token": TOKEN, "expires_in": 300}).encode(), "application/json")
            if auth != "Bearer " + TOKEN:
                realm = setting("realm", "https://%s/token" % REGISTRY)
                challenge = 'Bearer realm="%s",service="%s",scope="repository:%s:pull"' % (realm, REGISTRY, REPO)
                return self.answer(401, b'{"errors":[{"code":"UNAUTHORIZED"}]}', "application/json",
                                   {"WWW-Authenticate": challenge})
            m = re.fullmatch("/v2/%s/(manifests|blobs)/([^/]+)" % re.escape(REPO), url.path)
            if m and m.group(1) == "manifests" and re.fullmatch("[0-9a-f]{32}", m.group(2)):
                path = os.path.join(ROOT, "manifests", m.group(2))
                if os.path.isfile(path):
                    with open(path, "rb") as f:
                        data = f.read()
                    return self.answer(200, data, "application/vnd.oci.image.manifest.v1+json",
                                       length=setting("manifest-length", "yes") == "yes")
            if m and m.group(1) == "blobs" and re.fullmatch("sha256:[0-9a-f]{64}", m.group(2)):
                sha = m.group(2)[len("sha256:"):]
                if os.path.isfile(os.path.join(ROOT, "blobs", sha)):
                    to = {
                        "redirect": "https://%s/blobs/%s?expires=1" % (BLOBS, sha),
                        "http": "http://%s/blobs/%s" % (BLOBS, sha),
                        "elsewhere": "https://elsewhere.example.org/blobs/%s" % sha,
                        "twice": "https://%s/again/%s" % (BLOBS, sha),
                    }.get(setting("blobs-mode", "redirect"))
                    if to is None:
                        return self.file(sha)
                    return self.answer(307, headers={"Location": to})
            return self.answer(404, b'{"errors":[{"code":"NOT_FOUND"}]}', "application/json")

        def blobs(self, path):
            m = re.fullmatch("/(blobs|again)/([0-9a-f]{64})", path)
            if m and m.group(1) == "again":
                return self.answer(307, headers={"Location": "https://%s/blobs/%s" % (BLOBS, m.group(2))})
            if m and os.path.isfile(os.path.join(ROOT, "blobs", m.group(2))):
                return self.file(m.group(2))
            return self.answer(404)

        def file(self, sha):
            with open(os.path.join(ROOT, "blobs", sha), "rb") as f:
                return self.answer(200, f.read(), "application/octet-stream")

        def answer(self, code, body=b"", kind=None, headers={}, length=True):
            self.send_response(code)
            if kind:
                self.send_header("Content-Type", kind)
            for name, value in headers.items():
                self.send_header(name, value)
            if length:
                self.send_header("Content-Length", str(len(body)))
            self.end_headers()
            self.wfile.write(body)

    context = ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER)
    context.load_cert_chain(sys.argv[1], sys.argv[2])
    httpd = http.server.ThreadingHTTPServer(("", 443), Registry)
    httpd.socket = context.wrap_socket(httpd.socket, server_side=True)
    httpd.serve_forever()
  '';

  # Run after the download, in its sandbox, as a download taken over would:
  # a git configuration that runs a program, in its directory and in .git
  # there; or its bundle swapped for a link to a file of root's.
  c = "${pkgs.coreutils}/bin";
  pwn = pkgs.writeShellScript "pwn" ''
    ${c}/touch /var/lib/delivery-pwned
  '';
  plant = pkgs.writeShellScript "plant" ''
    for r in "$STATE_DIRECTORY" "$STATE_DIRECTORY/.git"; do
      ${c}/mkdir -p "$r/objects" "$r/refs"
      echo 'ref: refs/heads/main' > "$r/HEAD"
      printf '[core]\n\trepositoryformatversion = 0\n\tfsmonitor = %s\n\thooksPath = %s\n[gpg "ssh"]\n\tprogram = %s\n' \
        ${pwn} /var/lib/delivery-hooks ${pwn} > "$r/config"
    done
  '';
  swap = pkgs.writeShellScript "swap" ''
    ${c}/rm -f "$STATE_DIRECTORY/bundle"
    ${c}/ln -s /etc/shadow "$STATE_DIRECTORY/bundle"
  '';
in
pkgs.testers.runNixOSTest {
  name = "fleet-delivery";

  node.specialArgs = hostNode.specialArgs;
  node.pkgsReadOnly = false;
  # The test network has a fixed address and no DHCP; NetworkManager, which
  # fleet hosts run, would otherwise take the interface down after a while.
  defaults.networking.networkmanager.unmanaged = [ "eth1" ];

  nodes.registry = { pkgs, ... }: {
    networking.firewall.allowedTCPPorts = [ 443 ];
    systemd.tmpfiles.rules = [ "d /srv/registry 0755 root root -" ];
    systemd.services.registry = {
      description = "A stand-in for an OCI registry for the delivery test";
      wantedBy = [ "multi-user.target" ];
      serviceConfig.ExecStart = "${pkgs.python3}/bin/python3 ${server} ${fx}/registry.crt ${fx}/registry.key";
    };
  };

  nodes.laptop3 = { nodes, ... }: {
    imports = hostNode.modules ++ [
      {
        boot.loader.systemd-boot.enable = lib.mkForce false;
        boot.loader.grub.enable = lib.mkForce false;
        # The test switches to the specialisation, and the syncs switch to the
        # stand-in system.
        system.switch.enable = true;

        # A forge on its own disk; the test makes the repositories, the
        # identity and the checkout, and runs the sync itself.
        conf.fleet = {
          repo.url = "file:///srv/inventory.git";
          repo.ref = "host/laptop3";
          signing.allowedSignersFile = "${fx}/allowed_signers";
          support.enable = false;
        };
        conf.secrets.repo.url = "file:///srv/secrets.git";
        systemd.services.fleetmgr-bootstrap.enable = false;
        systemd.timers.config-auto-update.enable = false;

        # The test moves the clock forward by weeks; timers that catch up on
        # missed runs must not collect the store paths the test still needs.
        nix.gc.automatic = lib.mkForce false;
        nix.optimise.automatic = lib.mkForce false;

        security.pki.certificateFiles = [ "${fx}/ca.crt" ];
        networking.hosts.${nodes.registry.networking.primaryIPAddress} = [
          registry
          blobs
        ];
        environment.systemPackages = [ pkgs.git ];

        # Delivery on: one file at most a MiB, its blobs sent on to the blob
        # host, and a short wait for the clock, so that a host whose clock
        # never synchronizes says so quickly.
        specialisation.delivery.configuration = {
          conf.fleet.delivery = {
            url = registryUrl;
            inherit id;
            maxBytes = 1048576;
            blobHosts = [ blobs ];
          };
          systemd.services.systemd-time-wait-sync.serviceConfig.TimeoutStartSec = lib.mkForce "5s";
        };
      }
    ];
  };

  testScript = ''
    import hashlib
    import json
    import os
    import tempfile
    import urllib.parse

    ID = "${id}"
    REPO = "${repository}"
    T0 = ${toString t0}
    DAY = ${toString day}
    commits = dict(line.split("=") for line in open("${fx}/commits").read().split())
    C1, C2, C3 = commits["C1"], commits["C2"], commits["C3"]
    S1, S2, S3 = commits["S1"], commits["S2"], commits["S3"]
    U1, U2, U3 = commits["U1"], commits["U2"], commits["U3"]
    scratch = tempfile.mkdtemp()

    def age(name):
        with open(f"${fx}/files/{name}.age", "rb") as f:
            return f.read()

    def etag(name):
        return '"%s"' % hashlib.sha256(age(name)).hexdigest()

    # serve NAME: the registry's manifest for the host's id names the file
    # NAME, which its blob holds, as fleetmgr host deliver uploads it. Each other
    # argument changes one thing: the blob's content (another file's), the
    # size the layer gives (by so many bytes), the number of layers, the
    # layer's type, the artifact type, an annotation of so many bytes, the
    # manifest's length left out, how the blob is sent on, the token's realm.
    def serve(name, seq=1, blob=None, size=0, layers=1, layer_type="application/vnd.fleetmgr.delivery.v1.age",
              artifact="application/vnd.fleetmgr.delivery.v1", filler=0, length=True, mode="redirect", realm="default"):
        data = age(name)
        sha = hashlib.sha256(data).hexdigest()
        layer = {"mediaType": layer_type, "digest": "sha256:" + sha, "size": len(data) + size}
        manifest = {
            "schemaVersion": 2,
            "mediaType": "application/vnd.oci.image.manifest.v1+json",
            "artifactType": artifact,
            "config": {
                "mediaType": "application/vnd.oci.empty.v1+json",
                "digest": "sha256:44136fa355b3678a1146ad16f7e8649e94fb4fc21fe77e8310c060f61caaff8a",
                "size": 2,
                "data": "e30=",
            },
            "layers": [layer] * layers,
            "annotations": {
                "dev.fleetmgr.content-id": hashlib.sha256(name.encode()).hexdigest(),
                "dev.fleetmgr.manifest-time": "2027-03-01T00:00:00Z",
                "dev.fleetmgr.seq": str(seq),
            },
        }
        if filler:
            manifest["annotations"]["org.example.filler"] = "x" * filler
        local = os.path.join(scratch, "manifest")
        with open(local, "w") as f:
            json.dump(manifest, f)
        registry.copy_from_host(local, f"/srv/registry/manifests/{ID}")
        registry.succeed(
            f"install -D -m 0644 ${fx}/files/{blob or name}.age /srv/registry/blobs/{sha}",
            f"echo {mode} > /srv/registry/blobs-mode",
            f"echo {'yes' if length else 'no'} > /srv/registry/manifest-length",
            f"echo {realm} > /srv/registry/realm" if realm != "default" else "rm -f /srv/registry/realm",
        )

    def clock(seconds):
        laptop3.succeed(f"date -u -s @{seconds}")
        now = int(laptop3.succeed("date +%s"))
        assert abs(now - seconds) < 60, (now, seconds)

    def sync():
        # Runs follow each other faster than systemd's start limit allows.
        laptop3.execute("systemctl reset-failed config-auto-update.service")
        return laptop3.execute("systemctl start config-auto-update.service")[0]

    def field(name):
        return laptop3.execute(f"sed -n 's/^{name}=//p' /var/lib/fleet-sync/status")[1].strip()

    def records():
        return (
            laptop3.succeed("cat /var/lib/fleet-sync/accepted").strip(),
            laptop3.succeed("cat /var/lib/fleet/accepted/host").strip(),
            laptop3.succeed("cat /var/lib/fleet/accepted/user-dave").strip(),
        )

    def mirrors():
        return laptop3.succeed(
            "${git} --git-dir=/var/lib/fleet-sync/delivery/config.git for-each-ref --format='%(refname) %(objectname)'"
            " && ${git} --git-dir=/var/lib/fleet-sync/delivery/secrets.git for-each-ref --format='%(refname) %(objectname)'"
        ).split("\n")

    def last(name):
        return laptop3.succeed(f"sed -n 's/^{name}=//p' /var/lib/fleet-sync/delivery/last").strip()

    # The requests the registry noted: [name, path, query, authorization].
    def requests():
        return [line.split(" ") for line in registry.succeed("cat /srv/registry/requests").splitlines()]

    # How many times the host asked the registry for a blob.
    def fetches():
        return len([r for r in requests() if r[0] == "${registry}" and "/blobs/" in r[1]])

    def journal(unit):
        return laptop3.succeed(f"journalctl -u {unit} -o cat")

    def logs():
        return journal("config-auto-update") + journal("fleetmgr-delivery-fetch")

    start_all()
    registry.wait_for_unit("registry.service")
    laptop3.wait_for_unit("multi-user.target")
    # The kernel sets the clock from the RTC when its driver comes up, which
    # can be after multi-user.target; only then is the test's clock kept.
    laptop3.wait_until_succeeds("dmesg | grep -q 'rtc_cmos.*setting system clock'")
    clock(T0 + 3600)

    with subtest("without delivery, the host syncs from the forge as before"):
        laptop3.fail("systemctl cat fleetmgr-delivery-fetch.service")
        after = laptop3.succeed("systemctl show -p After,Wants --value config-auto-update.service")
        assert "time-sync" not in after, after
        laptop3.succeed(
            "cp -r ${fx}/inventory.git ${fx}/secrets.git /srv/",
            "chmod -R u+w /srv/inventory.git /srv/secrets.git",
            "fleetmgr-secrets-sync init --state /var/lib/fleet --host laptop3 --from-identity ${fx}/identity.yaml",
            "${git} clone -q -b host/laptop3 file:///srv/inventory.git /etc/nixos",
        )
        assert sync() == 0, logs()
        assert records() == (C1, S1, U1), records()
        laptop3.fail("test -e /var/lib/fleet-sync/status")
        laptop3.fail("test -e /var/lib/fleet-sync/delivery")
        out = laptop3.succeed("${git} -C /etc/nixos remote get-url origin").strip()
        assert out == "file:///srv/inventory.git", out

    with subtest("turned on, the first delivery moves the host on and is not a move"):
        laptop3.succeed(
            "mkdir -p /run/systemd/timesync && touch /run/systemd/timesync/synchronized",
            "ln -sfn $(readlink -f /run/booted-system) /run/current-system",
            "/run/booted-system/specialisation/delivery/bin/switch-to-configuration test",
        )
        after = laptop3.succeed("systemctl show -p After --value config-auto-update.service")
        assert "time-sync.target" in after and "systemd-time-wait-sync.service" in after, after
        serve("good", seq=1)
        assert sync() == 0, logs()
        assert records() == (C2, S2, U2), records()
        laptop3.fail("test -e /var/lib/fleet-sync/status")
        assert laptop3.succeed("cat /var/lib/fleet-sync/accepted.url").strip() == "file:///srv/inventory.git"
        out = laptop3.succeed("${git} -C /etc/nixos remote get-url origin").strip()
        assert out == "file:///var/lib/fleet-sync/delivery/config.git", out
        assert mirrors() == [
            f"refs/heads/host/laptop3 {C2}", f"refs/heads/host/laptop3 {S2}", f"refs/heads/user/dave {U2}", ""
        ], mirrors()
        assert last("etag") == etag("good"), last("etag")
        assert last("seq") == "1" and last("format") == "1", last("seq")
        assert last("not_after") == "2027-03-15T00:00:00Z", last("not_after")
        assert last("tagger_date") == "2027-03-01T00:00:00Z", last("tagger_date")
        laptop3.succeed(f"grep -qx 'user dave {U2}' /var/lib/fleet/secrets/manifest")
        laptop3.fail("test -e /var/lib/fleet-sync/user-problems")
        laptop3.succeed("test \"$(stat -c '%U %a' /var/lib/fleet-sync/delivery)\" = 'root 700'")
        # The token came from the registry's own token service, for reading
        # the repository; the blob came from the blob host, with no token.
        tokens = [urllib.parse.parse_qs(r[2]) for r in requests() if r[1] == "/token"]
        assert tokens == [{"scope": [f"repository:{REPO}:pull"], "service": ["${registry}"]}], tokens
        sent = [r for r in requests() if r[0] == "${blobs}"]
        assert len(sent) == 1 and sent[0][3] == "-", sent

    with subtest("a second run finds the digest it has and fetches nothing"):
        before = fetches()
        assert sync() == 0, logs()
        assert fetches() == before, requests()
        assert "the registry has nothing newer" in journal("config-auto-update")
        assert records() == (C2, S2, U2), records()

    with subtest("a file signed before what the host has, with dave ahead: his commits, and the window kept"):
        serve("older-ahead", seq=6)
        assert sync() == 0, logs()
        assert records() == (C2, S2, U3), records()
        laptop3.fail("test -e /var/lib/fleet-sync/status")
        assert "for its newer commits of the secrets of dave" in journal("config-auto-update")
        assert last("etag") == etag("older-ahead") and last("seq") == "6", (last("etag"), last("seq"))
        assert last("tagger_date") == "2027-03-01T00:00:00Z", last("tagger_date")
        assert last("not_after") == "2027-03-15T00:00:00Z", last("not_after")

    clock(T0 + 2 * DAY)

    with subtest("a delivery with dave ahead of his floor is taken, straight from the registry"):
        before = len([r for r in requests() if r[0] == "${blobs}"])
        serve("ahead", seq=2, mode="direct")
        assert sync() == 0, logs()
        assert records() == (C3, S3, U3), records()
        assert last("seq") == "2", last("seq")
        assert len([r for r in requests() if r[0] == "${blobs}"]) == before

    taken = records()
    held = mirrors()

    with subtest("a file signed before what the host has, with nothing newer: nothing taken, and no notice"):
        serve("older-same", seq=8)
        assert sync() == 0, logs()
        assert "holds nothing newer" in journal("config-auto-update")
        assert records() == taken, records()
        assert mirrors() == held, mirrors()
        assert last("etag") == etag("ahead"), last("etag")
        assert last("tagger_date") == "2027-03-02T00:00:00Z", last("tagger_date")
        assert last("not_after") == "2027-03-16T00:00:00Z", last("not_after")
        laptop3.fail("test -e /var/lib/fleet-sync/status")

    # refused CASE KIND [WHY]: the file NAME (CASE when not given), served
    # with serve's changes, is refused; the blob is fetched or not.
    def refused(case, kind, why="", name=None, fetched=True, **change):
        with subtest(f"refused: {case}"):
            before = fetches()
            serve(name or case, seq=9, **change)
            assert sync() != 0
            assert field("kind") == kind, (case, field("kind"), field("message"))
            assert why in field("message"), (case, field("message"))
            assert field("delivery_format") == "1", field("delivery_format")
            assert records() == taken, (case, records())
            assert mirrors() == held, (case, mirrors())
            assert last("etag") == etag("ahead"), (case, last("etag"))
            assert (fetches() > before) == fetched, (case, fetched, requests()[-4:])

    refused("other-host", "delivery-refused", "does not decrypt with this machine's bundle key")
    # Sealed to the host's age.key: stage one holds only the bundle key.
    refused("to-age-key", "delivery-refused", "does not decrypt with this machine's bundle key")
    refused("stranger", "delivery-refused", "not signed by a trusted key")
    refused("wrong-host", "delivery-refused", "its manifest is for another host")
    refused("wrong-id", "delivery-refused", "its manifest is for another id")
    refused("wrong-registry", "delivery-refused", "its manifest names another registry")
    refused("not-its-refs", "delivery-refused", "another configuration commit than its bundle holds")
    refused("relabelled", "delivery-refused", "the tag of another host")
    refused("below-floor", "delivery-refused", "the branch of dave is older than the commit its manifest sets as its floor")
    refused("rewritten", "delivery-refused", "the branch of dave is older than the commit its manifest sets as its floor")
    refused("extra-ref", "delivery-refused", "does not hold exactly the branches of a delivery")
    refused("truncated", "delivery-refused", "does not decrypt with this machine's bundle key, or it is damaged")
    refused("oversized", "delivery-refused", "larger than this machine takes", fetched=False)
    refused("not-age", "delivery-refused", "not encrypted with age")
    refused("no-author", "delivery-refused", "git's checks of the objects")
    refused("long-window", "delivery-refused", "longer than twice the fleet's")
    refused("future", "time")

    with subtest("an old file whose window has ended, while the host's is good: nothing taken, and no notice"):
        serve("expired", seq=9)
        assert sync() == 0, logs()
        assert "past its window" in journal("config-auto-update")
        assert records() == taken, records()
        assert mirrors() == held, mirrors()
        assert last("etag") == etag("ahead"), last("etag")
        laptop3.fail("test -e /var/lib/fleet-sync/status")

    # The registry's part: its manifest, the file it sends, where it sends it
    # on to, and where it sends the host for a token. "again" is a good file
    # the host has not taken.
    manifest = "the registry's manifest for this machine is not that of a delivery"
    refused("a manifest over 64 KiB", "delivery-refused", manifest, name="again", filler=70000, fetched=False)
    refused("a manifest over 64 KiB, of no given length", "delivery-refused", manifest,
            name="again", filler=70000, length=False, fetched=False)
    refused("a manifest with two layers", "delivery-refused", manifest, name="again", layers=2, fetched=False)
    refused("a layer of another type", "delivery-refused", manifest,
            name="again", layer_type="application/octet-stream", fetched=False)
    refused("another artifact type", "delivery-refused", manifest,
            name="again", artifact="application/vnd.example.other", fetched=False)
    blob = "the file the registry sent is not the one its manifest names"
    refused("a file longer than its manifest says", "delivery-refused", blob, name="again", size=-1)
    refused("a file shorter than its manifest says", "delivery-refused", blob, name="again", size=1)
    refused("a file that is not the one its manifest names", "delivery-refused", blob, name="again", blob="renewed")
    redirect = "the registry sent the file on to an address this machine does not take it from"
    refused("a redirect to http://", "delivery-refused", redirect, name="again", mode="http")
    refused("a redirect to a host not listed", "delivery-refused", redirect, name="again", mode="elsewhere")
    refused("a second redirect", "delivery-refused", redirect, name="again", mode="twice")
    token = "the registry asks for a token elsewhere than from itself"
    refused("a token service on another host", "delivery-refused", token,
            name="again", realm="https://elsewhere.example.org/token", fetched=False)
    refused("a token service over http://", "delivery-refused", token,
            name="again", realm="http://${registry}/token", fetched=False)
    padding = "the file does not hold a bundle padded as a delivery's is"
    refused("unpadded", "delivery-refused", padding)
    refused("bad-line", "delivery-refused", padding)
    refused("past-end", "delivery-refused", padding)
    refused("nonzero", "delivery-refused", padding)

    with subtest("the blob host never got a token"):
        sent = [r for r in requests() if r[0] == "${blobs}"]
        assert sent and all(r[3] == "-" for r in sent), sent

    with subtest("the host still finds the digest of the last file that passed, and fetches nothing"):
        serve("ahead", seq=2)
        before = fetches()
        assert sync() == 0, logs()
        assert fetches() == before, requests()[-4:]
        laptop3.fail("test -e /var/lib/fleet-sync/status")

    dropin = "/run/systemd/system/fleetmgr-delivery-fetch.service.d"

    def after_download(script):
        laptop3.succeed(
            f"mkdir -p {dropin}",
            f"printf '[Service]\\nExecStartPost=%s\\n' {script} > {dropin}/test.conf",
            "systemctl daemon-reload",
        )

    def plain_download():
        laptop3.succeed(f"rm -rf {dropin}", "systemctl daemon-reload")

    with subtest("root takes no link from the download's directory"):
        after_download("${swap}")
        serve("again", seq=3)
        assert sync() != 0
        assert field("kind") == "delivery-refused", field("kind")
        assert "root can take" in field("message"), field("message")
        assert records() == taken and mirrors() == held
        plain_download()

    with subtest("a git configuration the download leaves runs nothing"):
        after_download("${plant}")
        assert sync() == 0, logs()
        laptop3.succeed("test -e /var/lib/private/fleetmgr-delivery/config")
        laptop3.fail("test -e /var/lib/delivery-pwned")
        assert last("etag") == etag("again"), last("etag")
        plain_download()

    with subtest("the registry a version behind: delivery-behind for three runs, then rollback"):
        serve("good", seq=4)
        for run in range(3):
            assert sync() != 0
            assert field("kind") == "delivery-behind", (run, field("kind"))
            assert "the configuration, this machine's secrets, the secrets of dave" in field("message"), field("message")
        assert sync() != 0
        assert field("kind") == "rollback", field("kind")
        assert records() == taken and mirrors() == held
        serve("again", seq=3)
        assert sync() == 0, logs()
        laptop3.fail("test -e /var/lib/fleet-sync/delivery/behind")

    with subtest("the registry down: the run fails and records nothing"):
        registry.succeed("systemctl stop registry.service")
        assert sync() != 0
        laptop3.fail("test -e /var/lib/fleet-sync/status")
        assert records() == taken
        assert "the registry could not be reached" in journal("config-auto-update")
        registry.succeed("systemctl start registry.service")
        registry.wait_for_open_port(443)

    with subtest("the tag gone from the registry: delivery-missing"):
        registry.succeed(f"rm /srv/registry/manifests/{ID}")
        assert sync() != 0
        assert field("kind") == "delivery-missing", field("kind")
        assert records() == taken

    with subtest("past its window, with nothing newer, the host is stale"):
        serve("again", seq=3)
        clock(T0 + 16 * DAY)
        before = fetches()
        assert sync() != 0
        assert fetches() == before, requests()[-4:]
        assert field("kind") == "stale", field("kind")
        assert records() == taken

    with subtest("a file signed before what the host has does not renew its window"):
        serve("older-longer", seq=7)
        assert sync() != 0
        assert field("kind") == "stale", field("kind")
        assert "does not renew its window" in journal("config-auto-update")
        assert records() == taken
        assert last("etag") == etag("again"), last("etag")

    with subtest("a renewed file clears it"):
        clock(T0 + 20 * DAY + 3600)
        serve("renewed", seq=5)
        assert sync() == 0, logs()
        laptop3.fail("test -e /var/lib/fleet-sync/status")
        assert last("not_after") == "2027-04-04T00:00:00Z", last("not_after")

    with subtest("a clock before the signing time of what the host has: time"):
        clock(T0 + 19 * DAY)
        assert sync() != 0
        assert field("kind") == "time", field("kind")
        clock(T0 + 20 * DAY + 7200)
        assert sync() == 0, logs()

    with subtest("a clock never synchronized: time"):
        laptop3.succeed(
            "systemctl stop systemd-time-wait-sync.service",
            "rm /run/systemd/timesync/synchronized",
        )
        assert sync() != 0
        assert field("kind") == "time", field("kind")
        laptop3.succeed("systemctl is-failed systemd-time-wait-sync.service")
        laptop3.succeed("touch /run/systemd/timesync/synchronized")
        assert sync() == 0, logs()
        laptop3.fail("test -e /var/lib/fleet-sync/status")

    # The inbox: a file fleetmgr puts there over SSH, as root, when the
    # registry fails. The host has "renewed", signed at T0 + 20 days; the clock
    # moves on a day, past the files signed after it.
    clock(T0 + 21 * DAY)
    INBOX = "/var/lib/fleet-sync/delivery/inbox"

    def inbox(name):
        laptop3.succeed(f"install -m 0600 ${fx}/files/{name}.age {INBOX}/{ID}.age")

    with subtest("the inbox is root's, and the unit that reads it has no network"):
        laptop3.succeed(f"test \"$(stat -c '%U %a' {INBOX})\" = 'root 700'")

        def unit(prop):
            return laptop3.succeed(f"systemctl show -p {prop} --value fleetmgr-delivery-file.service").strip()

        assert unit("PrivateNetwork") == "yes", unit("PrivateNetwork")
        assert unit("User") == "fleetmgr-delivery-fetch", unit("User")
        assert unit("DynamicUser") == "yes", unit("DynamicUser")

    with subtest("a delivery through the inbox, with the registry down"):
        registry.succeed("systemctl stop registry.service")
        inbox("inbox-renewal")
        assert sync() == 0, logs()
        assert records() == taken, records()
        laptop3.fail(f"test -e {INBOX}/{ID}.age")
        laptop3.fail("test -e /var/lib/fleet-sync/status")
        assert last("etag") == etag("inbox-renewal"), last("etag")
        assert last("source") == "local" and last("seq") == "", (last("source"), last("seq"))
        assert last("tagger_date") == "2027-03-21T12:00:00Z", last("tagger_date")
        assert last("not_after") == "2027-04-04T12:00:00Z", last("not_after")
        assert "taking the file in the inbox instead of asking the registry" in journal("config-auto-update")
        assert ", from the inbox:" in journal("config-auto-update")
        assert "from its inbox" in journal("fleetmgr-delivery-file")

    with subtest("the same file again is the one the host took last"):
        inbox("inbox-renewal")
        assert sync() == 0, logs()
        assert "the file in the inbox is the one this machine took last" in journal("config-auto-update")
        laptop3.fail(f"test -e {INBOX}/{ID}.age")

    with subtest("the registry back, a version behind the inbox's: nothing newer, and the window kept"):
        registry.succeed("systemctl start registry.service")
        registry.wait_for_open_port(443)
        serve("renewed", seq=5)
        assert sync() == 0, logs()
        laptop3.fail("test -e /var/lib/fleet-sync/status")
        assert "the registry's file was signed 2027-03-21T00:00:00Z" in journal("config-auto-update")
        assert last("etag") == etag("inbox-renewal") and last("source") == "local", (last("etag"), last("source"))
        assert last("not_after") == "2027-04-04T12:00:00Z", last("not_after")

    # inbox_refused CASE NAME WHY: the file NAME, put in the inbox, is refused
    # with no notice, the records as they were, and the file gone.
    def inbox_refused(case, name, why):
        with subtest(f"refused through the inbox: {case}"):
            inbox(name)
            assert sync() != 0
            laptop3.fail("test -e /var/lib/fleet-sync/status")
            laptop3.fail(f"test -e {INBOX}/{ID}.age")
            assert records() == taken, (case, records())
            assert mirrors() == held, (case, mirrors())
            assert last("etag") == etag("inbox-renewal"), (case, last("etag"))
            assert f"the file in the inbox was refused ({why}" in journal("config-auto-update"), (case, why)

    inbox_refused("another host's id", "wrong-id", "its manifest is for another id")
    inbox_refused("damaged bytes", "truncated", "the file does not decrypt with this machine's bundle key, or it is damaged")
    inbox_refused("an ended window", "expired", "its manifest's window ended at")
    inbox_refused("older commits", "inbox-older",
                  "it holds older commits than this machine has, of the configuration, this machine's secrets, the secrets of dave")

    with subtest("refused through the inbox: a link"):
        laptop3.succeed(f"ln -s ${fx}/files/inbox-renewal.age {INBOX}/{ID}.age")
        assert sync() != 0
        laptop3.fail(f"test -e {INBOX}/{ID}.age || test -L {INBOX}/{ID}.age")
        assert "the file in the inbox was refused (it is not a file root put there" in journal("config-auto-update")
        laptop3.fail("test -e /var/lib/fleet-sync/status")

    with subtest("after those, the registry's file again: nothing newer"):
        assert sync() == 0, logs()
        assert last("etag") == etag("inbox-renewal"), last("etag")
  '';
}
