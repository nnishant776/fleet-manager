# Test of delivery on the host (modules/linux/fleet/delivery.nix): a host
# that takes its configuration and secrets from the store, as files the
# maintainer's tools make (tests/fleet/delivery-fixtures.nix), served by a
# static HTTPS server with a certificate of the test's CA. The host, laptop3,
# is built from tests/fleet/delivery-host. The checks:
# - without delivery it syncs from a forge (file:// repositories on its own
#   disk) as before: nothing of delivery on it;
# - turned on, its first delivery moves it on from what it took from the
#   forge, and its records stay those of conf.fleet.repo.url, so it is not a
#   move; the secrets sync takes dave's branch from the mirror;
# - a second run gets 304 and goes on with what it has; a delivery with a user
#   ahead of the floor is taken;
# - refused, each with the records and the mirrors left as they were:
#   another host's file; a file signed by a stranger and encrypted to the
#   host; a manifest for another host, id or store; a manifest whose commits
#   are not the bundle's; another host's branch and manifest relabelled as
#   this host's; a user branch below its floor, and one rewritten; a bundle
#   with an extra ref; a truncated, an oversized and a non-age file; a commit
#   with no author line; a window longer than twice the fleet's; an old file
#   whose window has ended; a manifest signed after the host's time;
# - after those, the host still asks with the ETag of the last file that
#   passed, and gets 304;
# - root takes no symlink from the download's directory, and a git
#   configuration the download leaves there (gpg.ssh.program, core.fsmonitor)
#   runs nothing;
# - the store a version behind: delivery-behind for three runs, then
#   rollback; the store down: the run fails and records nothing; the id
#   retired at the store: delivery-missing;
# - past its window, after a 304, the host is stale; a renewed file clears it;
# - a clock before the signing time of what the host has, and a clock never
#   synchronized: time.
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
    store
    t0
    day
    ;
  git = lib.getExe pkgs.git;

  # The store: GET /v1/bundles/<id> answers with /srv/store/<id>/file, its
  # ETag the SHA-256 of the file and X-Fleet-Seq from /srv/store/<id>/seq,
  # 304 to a matching If-None-Match, 404 for anything else. Each request is
  # noted in /srv/store/requests with the If-None-Match it came with.
  server = pkgs.writeText "store.py" ''
    import hashlib, http.server, os, ssl, sys

    ROOT = "/srv/store"

    class Store(http.server.BaseHTTPRequestHandler):
        def do_GET(self):
            parts = self.path.split("/")
            if len(parts) != 4 or parts[:3] != ["", "v1", "bundles"]:
                return self.refuse()
            asked = self.headers.get("If-None-Match")
            with open(os.path.join(ROOT, "requests"), "a") as log:
                log.write("%s %s\n" % (parts[3], asked or "-"))
            path = os.path.join(ROOT, parts[3], "file")
            if not os.path.isfile(path):
                return self.refuse()
            with open(path, "rb") as f:
                data = f.read()
            etag = '"%s"' % hashlib.sha256(data).hexdigest()
            if asked == etag:
                self.send_response(304)
                self.send_header("ETag", etag)
                self.end_headers()
                return
            seq = "1"
            if os.path.exists(os.path.join(ROOT, parts[3], "seq")):
                seq = open(os.path.join(ROOT, parts[3], "seq")).read().strip()
            self.send_response(200)
            self.send_header("ETag", etag)
            self.send_header("X-Fleet-Seq", seq)
            self.send_header("Content-Type", "application/octet-stream")
            self.send_header("Content-Length", str(len(data)))
            self.send_header("Cache-Control", "no-store")
            self.end_headers()
            self.wfile.write(data)

        def refuse(self):
            body = b'{"error":"not found"}'
            self.send_response(404)
            self.send_header("Content-Length", str(len(body)))
            self.end_headers()
            self.wfile.write(body)

    context = ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER)
    context.load_cert_chain(sys.argv[1], sys.argv[2])
    httpd = http.server.ThreadingHTTPServer(("", 443), Store)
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

  nodes.store = { pkgs, ... }: {
    networking.firewall.allowedTCPPorts = [ 443 ];
    systemd.tmpfiles.rules = [ "d /srv/store 0755 root root -" ];
    systemd.services.store = {
      description = "A static store for the delivery test";
      wantedBy = [ "multi-user.target" ];
      serviceConfig.ExecStart = "${pkgs.python3}/bin/python3 ${server} ${fx}/store.crt ${fx}/store.key";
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
        networking.hosts.${nodes.store.networking.primaryIPAddress} = [ "store.example.org" ];
        environment.systemPackages = [ pkgs.git ];

        # Delivery on: one file at most a MiB, and a short wait for the clock,
        # so that a host whose clock never synchronizes says so quickly.
        specialisation.delivery.configuration = {
          conf.fleet.delivery = {
            url = store;
            inherit id;
            maxBytes = 1048576;
          };
          systemd.services.systemd-time-wait-sync.serviceConfig.TimeoutStartSec = lib.mkForce "5s";
        };
      }
    ];
  };

  testScript = ''
    import hashlib

    ID = "${id}"
    T0 = ${toString t0}
    DAY = ${toString day}
    commits = dict(line.split("=") for line in open("${fx}/commits").read().split())
    C1, C2, C3 = commits["C1"], commits["C2"], commits["C3"]
    S1, S2, S3 = commits["S1"], commits["S2"], commits["S3"]
    U1, U2, U3 = commits["U1"], commits["U2"], commits["U3"]

    def etag(name):
        return '"%s"' % hashlib.sha256(open(f"${fx}/files/{name}.age", "rb").read()).hexdigest()

    def serve(name, seq=1):
        store.succeed(
            f"install -D -m 0644 ${fx}/files/{name}.age /srv/store/{ID}/file",
            f"echo {seq} > /srv/store/{ID}/seq",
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

    def asked():
        return store.succeed("tail -n 1 /srv/store/requests").strip().split(" ", 1)[1]

    def journal(unit):
        return laptop3.succeed(f"journalctl -u {unit} -o cat")

    def logs():
        return journal("config-auto-update") + journal("fleetmgr-delivery-fetch")

    start_all()
    store.wait_for_unit("store.service")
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
        # The first request named no file.
        assert asked() == "-", asked()

    with subtest("a second run gets 304 and goes on with what it has"):
        assert sync() == 0, logs()
        assert asked() == etag("good"), asked()
        assert "the store has nothing newer" in journal("config-auto-update")
        assert records() == (C2, S2, U2), records()

    clock(T0 + 2 * DAY)

    with subtest("a delivery with dave ahead of his floor is taken"):
        serve("ahead", seq=2)
        assert sync() == 0, logs()
        assert records() == (C3, S3, U3), records()
        assert last("seq") == "2", last("seq")

    taken = records()
    held = mirrors()

    def refused(name, kind, why=""):
        with subtest(f"refused: {name}"):
            serve(name, seq=9)
            assert sync() != 0
            assert field("kind") == kind, (name, field("kind"), field("message"))
            assert why in field("message"), (name, field("message"))
            assert field("delivery_format") == "1", field("delivery_format")
            assert records() == taken, (name, records())
            assert mirrors() == held, (name, mirrors())
            assert last("etag") == etag("ahead"), (name, last("etag"))

    refused("other-host", "delivery-refused", "does not decrypt with this machine's bundle key")
    # Sealed to the host's age.key: stage one holds only the bundle key.
    refused("to-age-key", "delivery-refused", "does not decrypt with this machine's bundle key")
    refused("stranger", "delivery-refused", "not signed by a trusted key")
    refused("wrong-host", "delivery-refused", "its manifest is for another host")
    refused("wrong-id", "delivery-refused", "its manifest is for another id")
    refused("wrong-store", "delivery-refused", "its manifest names another store")
    refused("not-its-refs", "delivery-refused", "another configuration commit than its bundle holds")
    refused("relabelled", "delivery-refused", "the tag of another host")
    refused("below-floor", "delivery-refused", "the branch of dave is older than the commit its manifest sets as its floor")
    refused("rewritten", "delivery-refused", "the branch of dave is older than the commit its manifest sets as its floor")
    refused("extra-ref", "delivery-refused", "does not hold exactly the branches of a delivery")
    refused("truncated", "delivery-refused", "does not decrypt with this machine's bundle key, or it is damaged")
    refused("oversized", "delivery-refused", "larger than this machine takes")
    refused("not-age", "delivery-refused", "not encrypted with age")
    refused("no-author", "delivery-refused", "git's checks of the objects")
    refused("long-window", "delivery-refused", "longer than twice the fleet's")
    refused("expired", "delivery-refused", "window ended")
    refused("future", "time")

    with subtest("the host still asks with the ETag of the last file that passed"):
        serve("ahead", seq=2)
        assert sync() == 0, logs()
        assert asked() == etag("ahead"), asked()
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

    with subtest("the store a version behind: delivery-behind for three runs, then rollback"):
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

    with subtest("the store down: the run fails and records nothing"):
        store.succeed("systemctl stop store.service")
        assert sync() != 0
        laptop3.fail("test -e /var/lib/fleet-sync/status")
        assert records() == taken
        assert "the store could not be reached" in journal("config-auto-update")
        store.succeed("systemctl start store.service")
        store.wait_for_open_port(443)

    with subtest("the id retired at the store: delivery-missing"):
        store.succeed(f"rm /srv/store/{ID}/file")
        assert sync() != 0
        assert field("kind") == "delivery-missing", field("kind")
        assert records() == taken

    with subtest("past its window, after a 304, the host is stale"):
        serve("again", seq=3)
        clock(T0 + 16 * DAY)
        assert sync() != 0
        assert asked() == etag("again"), asked()
        assert field("kind") == "stale", field("kind")
        assert records() == taken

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
  '';
}
