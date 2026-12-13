# fleetmgr-store in VMs: the store machine runs services.fleetmgr-store, with
# socat standing in for cloudflared (the only thing in the socket's group,
# forwarding the test network's port 8080 to the socket); the client sends the
# maintainer's signed requests (ssh-keygen) and CI's tokens, which it mints
# itself, as a stand-in for GitHub's issuer whose discovery document and keys
# it serves over HTTPS (store-issuer.py), with a certificate the store
# trusts. The checks, each the plan's (part 2):
# - a good upload by each identity, the maintainer, CI's token, and a ci key:
#   201, then 204 for the same content;
# - tokens for another repository, owner, workflow, ref, event, audience or
#   environment, expired, used twice, alg none and HS256: 401;
# - a store with no environment pinned (a second instance, run from the same
#   configuration with the pin removed) refuses a token that has one and takes
#   one that has none;
# - signed requests replayed, with a stale time, a time before the service
#   started, another hostname or path, or in the git namespace: 401; a body
#   that is not its hash: 422;
# - a body too large (413), not age (422), or CI's for an id that does not
#   exist (403); CI creating, retiring or reviving (403);
# - a manifest older than the newest version's: 409;
# - the room and CI's version and byte limits: 507;
# - DELETE and other methods (405), paths outside the patterns, ids of the
#   wrong form, .. and encoded slashes (404);
# - reads: the newest version with its ETag and 304, and the same 404 for
#   unknown, retired and empty ids; retire then revive;
# - the rate of failed identities from one address: 429;
# - POST /v1/check, by the maintainer and by CI;
# - the log holds identities, not tokens or signatures;
# - the issuer's keys kept on disk across a restart with the issuer down;
# - the prune keeps the newest versions, root's copy keeps them all;
# - files the store user's, 0750 and 0640; the socket root's and
#   cloudflared's, 0660, and no port open;
# - the service's sandbox, run with its own settings: it writes nothing but
#   the store (a directory of its own elsewhere included), its /tmp is its
#   own, it has no capabilities, sees no other process, and opens no netlink
#   socket.
# Run it with `nix build .#checks.x86_64-linux.fleet-store`.
{ pkgs }:
let
  keys = import (pkgs.path + "/nixos/tests/ssh-keys.nix") pkgs;
  dataDir = "/var/lib/fleetmgr-store";

  # The issuer's certificate and CA, its token key, and CI's SSH key.
  pki =
    pkgs.runCommand "fleet-store-test-pki"
      {
        nativeBuildInputs = [
          pkgs.openssl
          pkgs.openssh
        ];
      }
      ''
        mkdir $out
        cd $out
        openssl req -x509 -newkey rsa:2048 -nodes -keyout ca.key -out ca.crt -days 3650 -subj /CN=test-ca 2>/dev/null
        openssl req -newkey rsa:2048 -nodes -keyout issuer.key -out issuer.csr -subj /CN=client 2>/dev/null
        printf 'subjectAltName=DNS:client\n' > ext
        openssl x509 -req -in issuer.csr -CA ca.crt -CAkey ca.key -CAcreateserial -out issuer.crt -days 3650 -extfile ext 2>/dev/null
        openssl genrsa -out jwt.key 2048 2>/dev/null
        openssl rsa -in jwt.key -noout -modulus | cut -d= -f2 > jwt.modulus
        ssh-keygen -q -t ed25519 -N "" -C ci -f ci
      '';

  client-tool = pkgs.writeShellApplication {
    name = "store-client";
    runtimeInputs = [
      pkgs.python3
      pkgs.openssh
      pkgs.openssl
    ];
    text = ''exec python3 ${./store-client.py} "$@"'';
  };

  # Run with the service's own settings: what may it write, and what else?
  probe = pkgs.writeShellScript "store-probe" ''
    bad=0
    for p in /var/lib/store-elsewhere/probe /var/lib/probe /etc/probe /var/backup/fleetmgr-store/probe \
             /root/probe /home/probe /run/probe /var/log/probe /nix/store/probe; do
      if touch "$p" 2>/dev/null; then echo "wrote $p"; bad=1; else echo "refused $p"; fi
    done
    if touch ${dataDir}/.probe && rm ${dataDir}/.probe; then echo "wrote the store"; else echo "could not write the store"; bad=1; fi
    touch /tmp/probe-private /var/tmp/probe-private || { echo "no /tmp of its own"; bad=1; }
    [ "$(id -un)" = fleetmgr-store ] || { echo "runs as $(id -un)"; bad=1; }
    if grep -E '^Cap(Eff|Prm|Bnd):' /proc/self/status | grep -qv '0000000000000000'; then echo "has capabilities"; bad=1; fi
    if [ -e /proc/1/cmdline ]; then echo "sees other processes"; bad=1; fi
    if ${pkgs.iproute2}/bin/ip link >/dev/null 2>&1; then echo "opened a netlink socket"; bad=1; fi
    exit $bad
  '';
in
pkgs.testers.runNixOSTest {
  name = "fleet-store";

  nodes.store = { config, pkgs, ... }: {
    imports = [ ../../modules/linux/fleet/store.nix ];
    services.fleetmgr-store = {
      enable = true;
      hostname = "store.example.org";
      # The inventory's signers, which bind the key to git; the module
      # rebinds it to fleet-store.
      allowedSignersFile = pkgs.writeText "allowed_signers" ''
        # Keys whose signatures the fleet accepts on commits.
        maint@example.org namespaces="git" ${keys.snakeOilEd25519PublicKey}
      '';
      ciKeys.ci = builtins.readFile "${pki}/ci.pub";
      oidc = {
        enable = true;
        issuer = "https://client:8443";
        repositoryId = "1001";
        repositoryOwnerId = "2002";
        workflowRef = "example-org/inventory/.github/workflows/deliver.yml@refs/heads/main";
        # The tokens below say environment: delivery; the module's default is
        # no environment, so the pin is set here.
        environment = "delivery";
      };
      limits = {
        maxBodyBytes = 1048576;
        minFreeBytes = 268435456;
        ciMaxVersions = 4;
        ciMaxBytes = 65536;
        perMinute = 1000;
      };
      pruneKeep = 3;
      backup.copyTo = "/var/backup/fleetmgr-store";
    };
    security.pki.certificateFiles = [ "${pki}/ca.crt" ];

    # cloudflared's stand-in: in the socket's group, as cloudflared's unit is.
    systemd.services.cloudflared-standin = {
      wantedBy = [ "multi-user.target" ];
      after = [ "fleetmgr-store.socket" ];
      serviceConfig = {
        DynamicUser = true;
        SupplementaryGroups = [ "cloudflared" ];
        ExecStart = "${pkgs.socat}/bin/socat TCP-LISTEN:8080,fork,reuseaddr UNIX-CONNECT:/run/fleetmgr-store/store.sock";
      };
    };
    networking.firewall.allowedTCPPorts = [
      8080
      8081
    ];

    # A directory the store's user owns outside the store, which only the
    # sandbox keeps it from writing.
    systemd.tmpfiles.rules = [ "d /var/lib/store-elsewhere 0750 fleetmgr-store fleetmgr-store -" ];
    systemd.services.store-probe.serviceConfig =
      config.systemd.services.fleetmgr-store.serviceConfig
      // {
        Type = "oneshot";
        ExecStart = probe;
        Restart = "no";
      };
    environment.systemPackages = [
      pkgs.curl
      pkgs.jq
    ];
  };

  nodes.client = { pkgs, ... }: {
    environment.systemPackages = [
      client-tool
      pkgs.curl
      pkgs.jq
    ];
    environment.etc."store-test/maint" = {
      source = keys.snakeOilEd25519PrivateKey;
      mode = "0600";
    };
    environment.etc."store-test/ci" = {
      source = "${pki}/ci";
      mode = "0600";
    };
    environment.etc."store-test/jwt.key".source = "${pki}/jwt.key";
    systemd.services.issuer = {
      wantedBy = [ "multi-user.target" ];
      serviceConfig.ExecStart = "${pkgs.python3}/bin/python3 ${./store-issuer.py} ${pki}/issuer.crt ${pki}/issuer.key ${pki}/jwt.modulus 8443";
    };
    networking.firewall.allowedTCPPorts = [ 8443 ];
  };

  testScript = ''
    import json

    A, B, C, D, E, F, G = ("%x" % n * 32 for n in (10, 11, 12, 13, 14, 15, 1))
    UNKNOWN = "0" * 32
    T0, OLDER = "2026-12-01T00:00:00Z", "2026-11-30T00:00:00Z"
    MAINT = "--key /etc/store-test/maint --principal maint@example.org"
    CI_KEY = "--key /etc/store-test/ci --principal ci"
    addresses = iter(f"192.0.2.{n}" for n in range(1, 255))

    def cid(n):
        return "%064x" % n

    def send(identity, method, path, file="", extra="", ip=None):
        ip = ip or next(addresses)
        out = client.succeed(f"store-client request {identity} --ip {ip} {extra} {method} {path} {file}").strip()
        return out

    def status(out):
        return [int(line.split()[0]) for line in out.splitlines()]

    def expect(out, *codes):
        assert status(out) == list(codes), f"{out!r}, want {codes}"
        return out

    def put(identity, id, file, content, manifest=T0, extra="", ip=None):
        return send(identity, "PUT", f"/v1/upload/{id}", file, f"--content-id {cid(content)} --manifest-time {manifest} {extra}", ip)

    def token(args=""):
        client.succeed(f"store-client token {args} > /tmp/token")
        return "--token /tmp/token"

    def bundle(name, size=2000):
        client.succeed(f"(printf 'age-encryption.org/v1\\n'; head -c {size} /dev/urandom) > /tmp/{name}")
        return f"/tmp/{name}"

    def curl(args):
        return int(client.succeed(f"curl -s -o /dev/null -w '%{{http_code}}' {args}"))

    start_all()
    store.wait_for_unit("fleetmgr-store.service")
    store.wait_for_unit("cloudflared-standin.service")
    store.wait_for_open_port(8080)
    client.wait_for_unit("issuer.service")
    client.wait_for_open_port(8443)

    with subtest("the socket is root's and cloudflared's alone, and no port is open"):
        store.succeed("[ \"$(stat -c '%U %G %a' /run/fleetmgr-store/store.sock)\" = 'root cloudflared 660' ]")
        store.fail("runuser -u nobody -- curl -s --unix-socket /run/fleetmgr-store/store.sock http://x/v1/bundles/" + UNKNOWN)
        store.fail("ss -tlnpH | grep fleetmgr-store")

    with subtest("a good upload by each identity: 201, then 204 for the same content"):
        expect(put(MAINT, A, bundle("a1"), 1), 201)
        expect(put(MAINT, A, bundle("a1-again"), 1), 204)
        expect(put(token(), A, bundle("a2"), 2), 201)
        expect(put(token(), A, bundle("a2-again"), 2), 204)
        out = expect(put(CI_KEY, A, bundle("a3"), 3), 201)
        assert '"seq":3' in out, out

    with subtest("reads: the newest version, its ETag, 304; Range is ignored"):
        sha = client.succeed("sha256sum /tmp/a3 | cut -d' ' -f1").strip()
        headers = client.succeed(f"curl -s -D - -o /tmp/got http://store:8080/v1/bundles/{A}").lower()
        for h in [f'etag: "{sha}"', "x-fleet-seq: 3", "cache-control: no-store", "content-type: application/octet-stream",
                  "x-content-type-options: nosniff", "accept-ranges: none", "content-length: 2022"]:
            assert h in headers, f"{h} not in {headers}"
        client.succeed("cmp /tmp/got /tmp/a3")
        assert curl(f"-H 'If-None-Match: \"{sha}\"' http://store:8080/v1/bundles/{A}") == 304
        assert curl(f"-r 0-9 http://store:8080/v1/bundles/{A}") == 200
        client.succeed(f"curl -s -r 0-9 -o /tmp/ranged http://store:8080/v1/bundles/{A}")
        client.succeed("cmp /tmp/ranged /tmp/a3")
        assert curl(f"-I http://store:8080/v1/bundles/{A}") == 200
        assert client.succeed(f"curl -s http://store:8080/v1/bundles/{UNKNOWN}").strip() == '{"error":"not found"}'

    with subtest("tokens refused: another repository, owner, workflow, ref, event, audience, environment"):
        expect(put(MAINT, F, bundle("f1"), 100), 201)
        for change in ["--set repository_id=1003", "--set repository_owner_id=2003",
                       "--set job_workflow_ref=example-org/inventory/.github/workflows/other.yml@refs/heads/main",
                       "--set workflow_ref=example-org/inventory/.github/workflows/other.yml@refs/heads/main",
                       "--set ref=refs/heads/dev", "--set ref_type=tag", "--set event_name=push",
                       "--set event_name=pull_request_target", "--set aud=fleet-store:other.example.org",
                       "--set environment=production", "--del environment", "--set runner_environment=self-hosted",
                       "--set iss=https://token.actions.githubusercontent.com",
                       "--exp-in -60", "--alg none", "--alg HS256"]:
            out = put(token(change), F, bundle("f-bad"), 101)
            assert status(out) == [401], f"{change}: {out}"

    with subtest("a token used twice is refused the second time"):
        t = token()
        expect(put(t, F, bundle("f2"), 102), 201)
        expect(put(t, F, bundle("f3"), 103), 401)

    with subtest("a store with no environment pinned refuses a token that has one, and takes one that has none"):
        # A second instance on port 8081, with the first one's configuration
        # but the pin removed and a store of its own.
        exe = store.succeed("systemctl cat fleetmgr-store.service | sed -n 's/^ExecStart=//p'").split()
        store.succeed(f"jq 'del(.oidc.environment) | .data_dir = \"/var/lib/store-unpinned\" | .listen = \"0.0.0.0:8081\"' {exe[2]} > /tmp/unpinned.json")
        store.succeed("install -d -o fleetmgr-store -g fleetmgr-store -m 0750 /var/lib/store-unpinned")
        store.succeed(f"systemd-run --unit=store-unpinned --uid=fleetmgr-store {exe[0]} -config /tmp/unpinned.json")
        store.wait_for_open_port(8081)
        store.succeed("sleep 1.2")
        expect(put(MAINT, A, bundle("u1"), 1, extra="--port 8081"), 201)
        expect(put(token(), A, bundle("u2"), 2, extra="--port 8081"), 401)
        expect(put(token("--del environment"), A, bundle("u3"), 3, extra="--port 8081"), 201)
        store.succeed("systemctl stop store-unpinned.service")

    with subtest("signed requests refused: replayed, stale, another hostname or path, git's namespace, a body not its hash"):
        expect(put(MAINT, A, bundle("a4"), 4, extra="--replay"), 201, 401)
        expect(put(MAINT, A, bundle("a5"), 5, extra="--time-offset -400"), 401)
        expect(put(MAINT, A, bundle("a5"), 5, extra="--time-offset 400"), 401)
        expect(put(MAINT, A, bundle("a5"), 5, extra="--hostname test-store.example.org"), 401)
        expect(put(MAINT, A, bundle("a5"), 5, extra=f"--sign-path /v1/upload/{B}"), 401)
        expect(put(MAINT, A, bundle("a5"), 5, extra="--namespace git"), 401)
        expect(put(MAINT, A, bundle("a5"), 5, extra="--principal ci"), 401)
        other = client.succeed("sha256sum /tmp/a4 | cut -d' ' -f1").strip()
        expect(put(MAINT, A, bundle("a5"), 5, extra=f"--declared-sha {other}"), 422)
        expect(send(MAINT, "POST", f"/v1/retire/{A}", extra="--time-offset -400"), 401)

    with subtest("a request signed before the service started is refused"):
        before = store.succeed("date -u +%Y-%m-%dT%H:%M:%SZ").strip()
        store.succeed("sleep 1.2; systemctl restart fleetmgr-store.service")
        store.wait_for_unit("fleetmgr-store.service")
        expect(put(MAINT, A, bundle("a5"), 5, extra=f"--time {before}"), 401)
        store.succeed("sleep 1.2")
        now = store.succeed("date -u +%Y-%m-%dT%H:%M:%SZ").strip()
        expect(put(MAINT, A, bundle("a5"), 5, extra=f"--time {now}"), 201)

    with subtest("bodies: too large 413, not age 422; CI on an id that does not exist 403"):
        client.succeed("(printf 'age-encryption.org/v1\\n'; head -c 1048576 /dev/urandom) > /tmp/big")
        expect(put(MAINT, A, "/tmp/big", 6), 413)
        client.succeed("head -c 2000 /dev/urandom > /tmp/not-age")
        expect(put(MAINT, A, "/tmp/not-age", 6), 422)
        expect(put(token(), D, bundle("d1"), 1), 403)
        expect(put(CI_KEY, D, bundle("d1"), 1), 403)
        store.fail(f"test -e ${dataDir}/{D}")

    with subtest("CI may not retire or revive"):
        for action in ["retire", "revive"]:
            expect(send(token(), "POST", f"/v1/{action}/{A}"), 403)
            expect(send(CI_KEY, "POST", f"/v1/{action}/{A}"), 403)
        store.fail(f"test -e ${dataDir}/{A}/retired")

    with subtest("an upload whose manifest is older than the newest version's: 409"):
        expect(put(token(), F, bundle("f-old"), 107, manifest=OLDER), 409)
        expect(put(MAINT, A, bundle("a-old"), 7, manifest=OLDER), 409)

    with subtest("CI's version and byte limits: 507"):
        expect(put(MAINT, B, bundle("b1"), 1), 201)
        for n in (2, 3, 4):
            expect(put(token(), B, bundle(f"b{n}"), n), 201)
        expect(put(token(), B, bundle("b5"), 5), 507)
        expect(put(MAINT, B, bundle("b5"), 5), 201)
        expect(put(MAINT, C, bundle("c1", 61440), 1), 201)
        expect(put(token(), C, bundle("c2", 8192), 2), 507)

    with subtest("the room on the store's filesystem: 507"):
        avail = int(store.succeed("df --output=avail -B1 ${dataDir} | tail -1"))
        store.succeed(f"fallocate -l {avail - 100 * 1024 * 1024} /var/lib/filler")
        expect(put(MAINT, G, bundle("g1"), 1), 507)
        store.succeed("rm /var/lib/filler")
        expect(put(MAINT, G, bundle("g1"), 1), 201)

    with subtest("methods and paths outside the API: 405 and 404"):
        for method, path, code in [("DELETE", f"/v1/bundles/{A}", 405), ("PATCH", f"/v1/bundles/{A}", 405),
                                   ("PUT", f"/v1/bundles/{A}", 405), ("POST", f"/v1/bundles/{A}", 405),
                                   ("GET", f"/v1/upload/{A}", 405), ("DELETE", f"/v1/upload/{A}", 405),
                                   ("GET", "/v1/check", 405), ("GET", f"/v1/retire/{A}", 405),
                                   ("GET", "/", 404), ("GET", "/v1/bundles", 404), ("GET", f"/v1/bundles/{A}/", 404),
                                   ("GET", "/v1/bundles/" + A.upper(), 404), ("GET", f"/v1/bundles/{A[:31]}", 404),
                                   ("GET", f"/v1/bundles/{A}?x=1", 404), ("PUT", "/v1/upload/not-an-id", 404),
                                   ("GET", f"/v1/bundles/../upload/{A}", 404), ("GET", f"/v1/bundles/{A}/../{A}", 404),
                                   ("GET", "/v1/bundles/..%2F..%2Fetc%2Fpasswd", 404), ("GET", f"/v1/bundles%2F{A}", 404),
                                   ("GET", f"//v1/bundles/{A}", 404), ("GET", "/v1/bundles/%2e%2e", 404)]:
            got = curl(f"--path-as-is -X {method} 'http://store:8080{path}'")
            assert got == code, f"{method} {path}: {got}, want {code}"
        assert client.succeed(f"curl -s -X DELETE http://store:8080/v1/bundles/{A}").strip() == '{"error":"method not allowed"}'

    with subtest("unknown, empty and retired ids get the same 404; retire then revive"):
        # A maintainer's upload refused after its id's folder was made
        # leaves the id empty.
        expect(put(MAINT, E, "/tmp/not-age", 1), 422)
        store.succeed(f"test -d ${dataDir}/{E}")
        expect(send(MAINT, "POST", f"/v1/retire/{A}"), 204)
        expect(send(MAINT, "POST", f"/v1/retire/{A}"), 204)
        bodies = {client.succeed(f"curl -s -w ' %{{http_code}}' http://store:8080/v1/bundles/{x}") for x in (UNKNOWN, E, A)}
        assert bodies == {'{"error":"not found"}\n 404'}, bodies
        expect(put(MAINT, A, bundle("a8"), 8), 403)
        expect(put(token(), A, bundle("a8"), 8), 403)
        expect(send(MAINT, "POST", f"/v1/revive/{A}"), 204)
        expect(send(MAINT, "POST", f"/v1/revive/{A}"), 204)
        assert curl(f"http://store:8080/v1/bundles/{A}") == 200

    with subtest("POST /v1/check, by the maintainer and by CI"):
        newest = json.loads(store.succeed(f"cat $(ls ${dataDir}/{A}/*.meta | sort | tail -1)"))["content_id"]
        items = json.dumps({"items": [{"id": A, "content_id": newest}, {"id": B, "content_id": cid(99)},
                                      {"id": UNKNOWN, "content_id": cid(1)}]})
        client.succeed(f"echo '{items}' > /tmp/check.json")
        want = json.dumps({"changed": [B], "unknown": [UNKNOWN]}, separators=(",", ":"))
        for identity in (MAINT, token()):
            out = expect(send(identity, "POST", "/v1/check", "/tmp/check.json"), 200)
            assert out == f"200 {want}", out

    with subtest("failed identities from one address: refused before any check, then 429"):
        for _ in range(10):
            expect(put(MAINT, A, bundle("a9"), 9, extra="--principal ci", ip="198.51.100.7"), 401)
        expect(send(MAINT, "POST", f"/v1/revive/{A}", ip="198.51.100.7"), 429)
        expect(send(MAINT, "POST", f"/v1/revive/{A}", ip="198.51.100.8"), 204)

    with subtest("the log names identities, never a token or a signature"):
        client.succeed("store-client token > /tmp/logged-token")
        expect(put("--token /tmp/logged-token", F, bundle("f5"), 105), 201)
        expect(put(MAINT, A, bundle("a11"), 11, extra="--save-signature /tmp/logged-signature"), 201)
        tok = client.succeed("cat /tmp/logged-token").strip()
        sig = client.succeed("cat /tmp/logged-signature").strip()
        journal = store.succeed("journalctl -u fleetmgr-store.service -o cat")
        for secret in (tok, tok.split(".")[1], tok.split(".")[2], sig[10:80]):
            assert secret not in journal, "the log holds a secret"
        for field in ("principal=maint@example.org", "key=SHA256:", "repository_id=1001", "run_id=77", "run_attempt=1",
                      "jti=", "job_workflow_ref=example-org/inventory/.github/workflows/deliver.yml@refs/heads/main",
                      "content_id=", "seq=", "bytes=", "status=401", "status=409", "status=507"):
            assert field in journal, f"the log lacks {field}"

    with subtest("the issuer's keys are kept on disk: a restart with the issuer down still takes a token"):
        store.succeed("[ \"$(stat -c '%U %a' ${dataDir}/.oidc/jwks.json)\" = 'fleetmgr-store 640' ]")
        client.systemctl("stop issuer.service")
        store.succeed("systemctl restart fleetmgr-store.service")
        store.wait_for_unit("fleetmgr-store.service")
        expect(put(token(), F, bundle("f4"), 104), 201)
        client.systemctl("start issuer.service")

    with subtest("the prune keeps each id's newest versions; root's copy keeps them all"):
        store.succeed("systemctl start fleetmgr-store-backup.service")
        before = store.succeed(f"ls ${dataDir}/{A} | grep -c 'age$'").strip()
        store.succeed("systemctl start fleetmgr-store-prune.service")
        assert store.succeed(f"ls ${dataDir}/{A} | grep -c 'age$'").strip() == "3"
        assert store.succeed(f"ls ${dataDir}/{A} | grep -c 'meta$'").strip() == "3"
        assert store.succeed(f"ls /var/backup/fleetmgr-store/{A} | grep -c 'age$'").strip() == before
        store.succeed("[ \"$(stat -c '%U %a' /var/backup/fleetmgr-store)\" = 'root 700' ]")
        assert store.succeed("find /var/backup/fleetmgr-store ! -user root -print") == ""
        assert curl(f"http://store:8080/v1/bundles/{A}") == 200

    with subtest("the store's files: its user's, directories 0750, files 0640"):
        store.succeed("[ \"$(stat -c '%U %G %a' ${dataDir})\" = 'fleetmgr-store fleetmgr-store 750' ]")
        assert store.succeed("find ${dataDir} -mindepth 1 \\( -type d ! -perm 0750 -o -type f ! -perm 0640 -o ! -user fleetmgr-store \\) -print") == ""

    with subtest("the service's sandbox: nothing written outside the store"):
        rc = store.execute("systemctl start store-probe.service")[0]
        print(store.succeed("journalctl -u store-probe.service -o cat"))
        assert rc == 0, "the probe wrote, or saw, what it should not"
        store.fail("test -e /var/lib/store-elsewhere/probe")
        store.fail("test -e /tmp/probe-private || test -e /var/tmp/probe-private")
  '';
}
