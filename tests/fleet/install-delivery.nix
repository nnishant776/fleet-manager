# Installing a host that takes its configuration from a registry, end to end, as
# tests/fleet/install.nix installs one from the forge, with the same keys,
# fleet-manager and secrets repository. The forge also runs a real OCI
# registry, Distribution (services.dockerRegistry), open to all, with TLS for
# acme.test from nixpkgs' test certificate; the registry is a repository there,
# and fleetmgr host deliver uploads to it with no credential. The checks:
# - host new, part 1, in an inventory whose lib.mkFleet sets deliveryUrl and
#   with no --delivery, writes desk1's conf.nix, with its id alone (it takes
#   the fleet's registry), and default.nix, the files the Go tests keep in
#   tools/fleetmgr/flows/testdata/install-delivery, publishes them, and prints
#   the install line, which also
#   names the registry, the id, and the SHA-256 of fleet/allowed_signers;
# - os-install, given that line, makes desk1's identity in memory and waits
#   for its file at the registry, with no deploy keys; host new, part 2, enrolls
#   desk1, registers none, and runs fleetmgr host deliver; os-install then takes
#   the file, checks it
#   against the line, installs from it, and seeds every record and the
#   mirrors on the new disk;
# - desk1 boots, and its first-boot clone takes its delivery as a sync does:
#   /etc/nixos is the checkout of its mirror at the installed commit, the
#   records are those of the installed commits, and the delivery's record
#   that of the file the registry serves;
# - support and alice log in; fleetmgr host check finds desk1 well, with its
#   manifest, the registry's version and the one desk1 accepted; its sync finds
#   nothing to do;
# - a secret stored for desk1 is delivered again by fleetmgr host secret, and
#   desk1 takes it at its next sync.
# Run it with `nix build .#checks.x86_64-linux.fleet-install-delivery`.
#
# With fromFile, fleet-install-delivery-file, os-install takes desk1's file
# from a path instead, --delivery-file, as from a USB stick:
# - while it waits, a file there that is not a delivery is refused;
# - after host new, the maintainer writes desk1's file with fleetmgr host
#   deliver --protocol file, and it is copied to that path;
# - os-install takes it, checks it as a download, and seeds the records with
#   the file's own digest, no version, and source=local;
# - desk1 boots with the registry down, and its first boot goes on with the
#   delivery the installer took;
# - with the registry back, its sync takes the registry's file, the same
#   manifest encrypted anew, and the rest is as above.
{
  pkgs,
  self,
  inputs,
  fromFile ? false,
}:
let
  lib = pkgs.lib;
  system = pkgs.stdenv.hostPlatform.system;
  fleetmgr = self.packages.${system}.fleetmgr;
  # What of this flake the installer evaluates fleet-manager from.
  flakeSource = import ../lib/flake-source.nix { inherit lib; };
  snakeOil = import "${pkgs.path}/nixos/tests/ssh-keys.nix" pkgs;
  # nixpkgs' test CA, and its certificate for acme.test, the registry's name.
  acme = "${pkgs.path}/nixos/tests/common/acme/server";

  # The keys, fleet-manager's stand-in and the secrets repository are the
  # install test's own.
  base = (import ./install.nix { inherit pkgs self inputs; }).fixtures;

  inventoryUrl = "ssh://git@forge/var/lib/forge/inventory.git";
  secretsUrl = "ssh://git@forge/var/lib/forge/secrets.git";
  upstream = "https://github.com/nnishant776/fleet-manager";
  # The registry: a repository at the test registry, where desk1's file is tagged
  # with its id.
  repository = "example-org/fleet-delivery";
  registryUrl = "oci://acme.test/${repository}";
  id = "0123456789abcdef0123456789abcdef";
  passphrase = "desk1 disk passphrase";
  commitTime = 1767225600;
  addresses = {
    desk1 = "192.168.1.1";
    desk1v6 = "2001:db8:1::1";
    forge = "192.168.1.2";
  };

  golden = ../../tools/fleetmgr/flows/testdata/install-delivery;
  vmArgs = {
    forge = addresses.forge;
    address = addresses.desk1;
    address6 = addresses.desk1v6;
  };
  vmModule = import ./install-delivery-vm.nix vmArgs;

  # desk1 as the installer evaluates it, at a revision of its own.
  placeholderRev = "0123456789abcdef0123456789abcdef01234567";
  desk1 =
    (self.lib.mkFleet {
      self = {
        outPath = golden;
        rev = placeholderRev;
        shortRev = builtins.substring 0 7 placeholderRev;
      };
      hosts = golden + "/config/hosts";
      hostBranches = true;
      deliveryUrl = registryUrl;
    }).nixosConfigurations.desk1.extendModules
      { modules = [ vmModule ]; };
  diskoScript =
    (desk1.extendModules {
      modules = [
        {
          disko.devices.disk.main.device = lib.mkForce "/dev/vda";
          disko.devices.disk.main.content.partitions.main.content.passwordFile =
            lib.mkForce "/run/os-install-passphrase.placeholder";
        }
      ];
    }).config.system.build.diskoScript;
  inputsOf = drv: pkgs.writeText "inputs-of-${drv.name}" (builtins.toJSON drv.drvAttrs);
  installerStore = [
    desk1.config.system.build.toplevel
    (inputsOf desk1.config.system.build.toplevel)
    (inputsOf desk1.config.environment.etc."systemd/system".source)
    diskoScript
    (inputsOf diskoScript)
    pkgs.stdenvNoCC
    pkgs.shellcheck-minimal
    pkgs.makeBinaryWrapper
  ]
  ++ lib.concatMap (u: [
    (inputsOf u.home.activationPackage)
    (inputsOf u.home-files)
  ]) (lib.attrValues desk1.config.home-manager.users)
  ++ [ "${flakeSource}" ]
  ++ map (i: "${i}") (
    with inputs;
    [
      nixpkgs
      home-manager
      disko
      sops-nix
      dms
    ]
  );

  # The inventory pins fleet-manager at the stand-in's commit, as the install
  # test's does.
  ownLock = builtins.fromJSON (builtins.readFile ../../flake.lock);
  underFleetManager =
    node:
    node
    // lib.optionalAttrs (node ? inputs) {
      inputs = lib.mapAttrs (_: i: if builtins.isList i then [ "fleet-manager" ] ++ i else i) node.inputs;
    };
  inventoryLock = pkgs.writeText "flake.lock" (
    builtins.toJSON {
      version = 7;
      root = "root";
      nodes = lib.mapAttrs (_: underFleetManager) (removeAttrs ownLock.nodes [ ownLock.root ]) // {
        root.inputs.fleet-manager = "fleet-manager";
        fleet-manager = underFleetManager {
          inputs = ownLock.nodes.${ownLock.root}.inputs;
          locked = {
            type = "git";
            url = upstream;
            rev = "@rev@";
            revCount = 1;
            lastModified = commitTime;
            narHash = "@narHash@";
          };
          original = {
            type = "git";
            url = upstream;
          };
        };
      };
    }
  );
  inventoryFlake = pkgs.writeText "flake.nix" ''
    {
      inputs.fleet-manager.url = "git+${upstream}";
      outputs = { self, fleet-manager }:
        let
          fleet = fleet-manager.lib.mkFleet {
            inherit self;
            hosts = ./config/hosts;
            hostBranches = true;
            shared = [ "config/vm.nix" "config/install-vm.nix" ];
            deliveryUrl = "${registryUrl}";
          };
          vm = import ./config/vm.nix {
            forge = "${addresses.forge}"; address = "${addresses.desk1}"; address6 = "${addresses.desk1v6}";
          };
        in fleet // {
          nixosConfigurations = builtins.mapAttrs (_: c: c.extendModules { modules = [ vm ]; }) fleet.nixosConfigurations;
        };
    }
  '';

  # The inventory, with no host yet, beside the install test's repositories.
  fixtures =
    pkgs.runCommand "fleet-install-delivery-fixtures"
      {
        nativeBuildInputs = with pkgs; [
          git
          openssh
          # nix-hash, for the hash of the fleet-manager the inventory pins.
          nix
        ];
      }
      ''
        export HOME=$TMPDIR/home GIT_AUTHOR_DATE="@${toString commitTime} +0000" GIT_COMMITTER_DATE="@${toString commitTime} +0000"
        mkdir -p $HOME $out
        cp -r ${base}/. $out/
        chmod -R u+w $out
        rm -rf $out/inventory.git
        install -m 600 ${snakeOil.snakeOilEd25519PrivateKey} $TMPDIR/signing
        rev=$(git -C $out/fleet-manager.git rev-parse HEAD)
        mkdir $TMPDIR/inv && cd $TMPDIR/inv
        mkdir fleet config && cp ${golden}/fleet/allowed_signers fleet/
        cp ${./install-delivery-vm.nix} config/vm.nix
        cp ${./install-vm.nix} config/install-vm.nix
        cp ${inventoryFlake} flake.nix
        sed -e "s/@rev@/$rev/" -e "s|@narHash@|$(nix-hash --type sha256 --sri ${flakeSource})|" ${inventoryLock} > flake.lock
        git init -q -b main
        git add -A
        git -c gpg.format=ssh -c user.signingKey=$TMPDIR/signing -c commit.gpgSign=true \
          -c user.name=maintainer -c user.email=maintainer@test commit -q -m "inventory"
        git init -q --bare -b main $out/inventory.git
        git push -q $out/inventory.git main
      '';

  # What fleetmgr asks of the inventory's flake, answered from its files, as
  # in the install test; and the hosts' registries.
  stubNix = pkgs.writeShellScript "nix" ''
    hosts=$INV/config/hosts
    field() { grep -h "$1" "$hosts/$2"/*.nix | head -1 | sed 's/.*= \(".*"\);.*/\1/'; }
    each() {
      sep=""; printf '{'
      for d in "$hosts"/*/default.nix; do
        [ -e "$d" ] || continue
        h=$(basename "$(dirname "$d")")
        printf '%s"%s":%s' "$sep" "$h" "$("$@" "$h")"; sep=,
      done
      printf '}\n'
    }
    accounts() { printf '['; grep -ho 'users\.accounts\.[a-z0-9-]*' "$hosts/$1"/*.nix | sed 's/.*\.\(.*\)/"\1"/' | paste -sd, | tr -d '\n'; printf ']'; }
    stored() {
      if grep -q 'delivery = {' "$hosts/$1"/*.nix; then
        # A host that sets its id alone takes the fleet's registry.
        url=$(field '        url = ' "$1")
        printf '{"url":%s,"id":%s,"windowDays":14,"secretsUrl":%s}' "''${url:-\"${registryUrl}\"}" "$(field '        id = ' "$1")" "$(field secrets.repo.url "$1")"
      else
        printf null
      fi
    }
    drv() { printf '"/nix/store/%s.drv"' "$1"; }
    all="$*"; h=''${all#*nixosConfigurations.}; h=''${h%%.*}
    case "$all" in
      # host secret looks up the secret: a module declares it, as a module
      # that reads a secret does, so the inventory is left as it is.
      *"flake metadata --json"*) echo '{"path":"/nix/store/00000000000000000000000000000000-source"}' ;;
      *".options --apply"*sops*secrets*)
        echo '[{"exists":true,"rest":["note"],"type":"attrsOf","entry":true,"prio":100,"defined":true,"files":["/nix/store/11111111111111111111111111111111-source/modules/secrets.nix"]}]' ;;
      *"conf.fleet.delivery"*) each stored ;;
      *"#fleetLayout"*) echo '{"hostBranches":true,"hosts":"config/hosts","users":null,"shared":["config/vm.nix","config/install-vm.nix"],"deliveryUrl":"${registryUrl}"}' ;;
      *"c.config.conf.fleet.repo.url) cs"*) each field repo.url ;;
      *"c.config.conf.secrets.repo.url) cs"*) each field secrets.repo.url ;;
      *"c.config.conf.host.timezone) cs"*) each field timezone ;;
      *"c.config.conf.host.locale) cs"*) each field locale ;;
      *"config.conf.fleet.personal.enable else null"*) echo null ;;
      *"system.nixos.release"*) echo 26.05 ;;
      *darwinConfigurations*) echo '{}' ;;
      *"attrNames c.config.conf.users.accounts"*) each accounts ;;
      *"toplevel.drvPath) cs"*) each drv ;;
      *"path:"*"toplevel.drvPath"*) echo /nix/store/branch.drv ;;
      "eval --raw "*".config.conf.fleet.repo.url"*) field repo.url "$h" | tr -d '"\n' ;;
      "eval --raw "*".config.conf.fleet.repo.ref"*) printf 'host/%s' "$h" ;;
      *".config.conf.fleet.repo.url"*) field repo.url "$h" ;;
      *".config.conf.fleet.repo.ref"*) echo "\"host/$h\"" ;;
      *"allowedSignersFile"*) cat "$INV/fleet/allowed_signers" ;;
      *".config.conf.secrets.repo.url"*) field secrets.repo.url "$h" ;;
      *".config.conf.users.accounts"*) accounts "$h"; echo ;;
      *) echo "stub nix: not expected: $*" >&2; exit 1 ;;
    esac
  '';

  # The maintainer's machine, as in the install test; the signing key's
  # public half beside it.
  maintainer = pkgs.writeShellScript "maintainer-setup" ''
    set -eu
    cd /home/git
    mkdir -p bin .ssh .local/state/fleet
    install -m 600 ${snakeOil.snakeOilEd25519PrivateKey} signing
    ssh-keygen -y -f signing > signing.pub
    install -m 600 ${fixtures}/recovery.key recovery.key
    install -m 644 ${fixtures}/recovery.pub .local/state/fleet/recovery.pub
    install -m 644 ${fixtures}/support.pub ${fixtures}/alice.pub .
    install -m 600 ${fixtures}/alice alice
    install -m 600 ${fixtures}/support .ssh/id_ed25519
    cat ${fixtures}/support.pub >> .ssh/authorized_keys
    chmod 600 .ssh/authorized_keys
    ssh-keyscan -t ed25519 forge > .ssh/known_hosts 2>/dev/null
    install -m 755 ${stubNix} bin/nix
    printf '#!/bin/sh\n{ cat; echo; } >> /home/git/.ssh/authorized_keys\n' > bin/register
    chmod 755 bin/register
    git config --global user.name maintainer
    git config --global user.email maintainer@test
    git config --global gpg.format ssh
    git config --global user.signingKey /home/git/signing
    git config --global commit.gpgSign true
    git config --global init.defaultBranch main
    git config --global gpg.ssh.allowedSignersFile ${golden}/fleet/allowed_signers

    git clone -q file:///var/lib/forge/fleet-manager.git fm
    git -C fm remote set-url origin ${upstream}
    git -C fm update-ref refs/remotes/origin/main HEAD
    fleetmgr trust signers --flake fm --yes
    git config --global url.file:///var/lib/forge/fleet-manager.git.insteadOf ${upstream}
    trusted=.local/state/fleet/repos/github.com/nnishant776/fleet-manager/trusted
    mkdir -p $trusted
    git -C fm rev-parse HEAD > $trusted/main
    chmod 600 $trusted/main

    git clone -q ${inventoryUrl} inv
    fleetmgr trust signers --flake inv --yes
    git clone -q file:///var/lib/forge/secrets.git secrets
  '';

  # fleetmgr with the stub, the recovery identity, and the inventory, as the
  # maintainer runs it. No registry credential: the registry is open, so
  # deliver uploads to it with none, as to a LAN registry.
  asMaintainer = pkgs.writeShellScript "as-maintainer" ''
    cd /home/git
    unset FLEETMGR_REGISTRY_USERNAME FLEETMGR_REGISTRY_PASSWORD GITHUB_ACTOR GITHUB_TOKEN
    export PATH=/home/git/bin:$PATH INV=/home/git/inv SOPS_AGE_KEY_FILE=/home/git/recovery.key
    exec timeout 600 "$@"
  '';
  hostNew = pkgs.writeShellScript "host-new" ''
    exec ${asMaintainer} fleetmgr host new desk1 --flake /home/git/inv --repo /home/git/secrets --yes \
      --platform x86_64-linux --role minimal --machine-type vm --boot uefi --disk /dev/nvme0n1 \
      --network networkd --timezone Europe/Berlin --locale en_US.UTF-8 --state-version 26.05 \
      --account 'alice:Alice Liddell:admin' --no-password alice --keys alice=/home/git/alice.pub \
      --secrets-address ${secretsUrl} --register-with /home/git/bin/register \
      --delivery-id ${id} "$@"
  '';

  osInstall = import ../../lib/apps/os-install.nix {
    inherit pkgs;
    self = {
      outPath = "${flakeSource}";
      rev = (import ../lib/revision.nix).conf.fleet.revision;
    };
  };
  # os-install on a terminal, as in the install test, with the line's flags.
  runOsInstall = pkgs.writeShellScript "run-os-install" ''
    touch /tmp/os-install.in
    tail -f /tmp/os-install.in | script -qfec \
      "os-install -H desk1 -d /dev/vda --flake '$1' --yes --enroll-out /tmp/desk1.enroll $2; echo \$? > /tmp/os-install.rc" \
      /tmp/os-install.log
  '';
in
pkgs.testers.runNixOSTest {
  name = if fromFile then "fleet-install-delivery-file" else "fleet-install-delivery";

  passthru = { inherit fixtures desk1; };

  nodes.forge = {
    services.openssh.enable = true;
    services.openssh.settings = {
      PasswordAuthentication = false;
      KbdInteractiveAuthentication = false;
    };
    users.users.git.isNormalUser = true;
    environment.systemPackages = [
      pkgs.git
      pkgs.curl
      fleetmgr
    ];
    systemd.services.forge-repos = {
      description = "Serve the fixture repositories";
      wantedBy = [ "multi-user.target" ];
      before = [ "sshd.service" ];
      requiredBy = [ "sshd.service" ];
      serviceConfig.Type = "oneshot";
      script = ''
        mkdir -p /var/lib/forge
        cp -r --no-preserve=mode ${fixtures}/fleet-manager.git ${fixtures}/inventory.git ${fixtures}/secrets.git /var/lib/forge/
        chown -R git:users /var/lib/forge
      '';
    };

    # The registry, as a LAN registry runs: Distribution, with its own
    # storage, so it sends no blob on to another host; TLS for acme.test; no
    # authentication, so anyone reads and anyone pushes.
    services.dockerRegistry = {
      enable = true;
      listenAddress = "0.0.0.0";
      port = 443;
      extraConfig.http.tls = {
        certificate = "${acme}/acme.test.cert.pem";
        key = "${acme}/acme.test.key.pem";
      };
    };
    networking.firewall.allowedTCPPorts = [ 443 ];
    networking.hosts.${addresses.forge} = [ "acme.test" ];
    security.pki.certificateFiles = [ "${acme}/ca.cert.pem" ];
  };

  nodes.installer = {
    virtualisation.diskImage = "./target.qcow2";
    virtualisation.diskSize = 24 * 1024;
    virtualisation.emptyDiskImages = [ 1024 ];
    virtualisation.rootDevice = "/dev/vdb";
    virtualisation.fileSystems."/".autoFormat = true;
    virtualisation.memorySize = 4096;
    virtualisation.cores = 4;
    virtualisation.additionalPaths = installerStore;
    environment.systemPackages = [
      osInstall
      pkgs.git
      pkgs.cryptsetup
    ];
    networking.hosts.${addresses.forge} = [ "acme.test" ];
    security.pki.certificateFiles = [ "${acme}/ca.cert.pem" ];
    nix.settings = {
      substituters = lib.mkForce [ ];
      hashed-mirrors = null;
      connect-timeout = 1;
      always-allow-substitutes = true;
    };
  };

  nodes.desk1 = {
    virtualisation.diskImage = "./target.qcow2";
    virtualisation.useBootLoader = true;
    virtualisation.useEFIBoot = true;
    virtualisation.useDefaultFilesystems = false;
    virtualisation.efi.keepVariables = false;
    virtualisation.memorySize = 2048;
    virtualisation.fileSystems."/" = {
      device = "/dev/disk/by-label/this-is-not-real-and-will-never-be-used";
      fsType = "ext4";
    };
  };

  testScript = { nodes, ... }: ''
    import base64
    import hashlib
    import json
    import re

    # With --delivery-file: where the installer takes desk1's file from.
    from_file = ${if fromFile then "True" else "False"}
    stick = "/tmp/stick/${id}.age"

    for name, want, got in [("desk1", "${addresses.desk1}", "${nodes.desk1.networking.primaryIPAddress}"),
                            ("desk1", "${addresses.desk1v6}", "${nodes.desk1.networking.primaryIPv6Address}"),
                            ("forge", "${addresses.forge}", "${nodes.forge.networking.primaryIPAddress}")]:
        assert got == want, f"the test network gives {name} {got}, not {want}"

    def maintainer(command):
        status, out = forge.execute(f"su git -c '${asMaintainer} {command}' 2>&1")
        print(out)
        return status, out

    def host_new(args=""):
        status, out = forge.execute(f"su git -c '${hostNew} {args}' 2>&1")
        print(out)
        return status, out

    def os_install_shows(text, timeout):
        try:
            installer.wait_until_succeeds(f"grep -qF '{text}' /tmp/os-install.log || test -e /tmp/os-install.rc", timeout=timeout)
            installer.succeed(f"grep -qF '{text}' /tmp/os-install.log")
        except Exception:
            print(installer.execute("cat /tmp/os-install.log; systemctl status os-install; journalctl -u os-install")[1])
            raise

    def git(path, *args):
        return forge.succeed(f"su git -c 'git -C {path} {' '.join(args)}'").strip()

    def stored():
        # The registry's newest version for desk1, from the manifest tagged
        # with its id: the ETag a host records, the SHA-256 of the file (its
        # layer's digest), and the sequence number.
        manifest = json.loads(forge.succeed(
            "curl -sf -H 'Accept: application/vnd.oci.image.manifest.v1+json'"
            " https://acme.test/v2/${repository}/manifests/${id}"
        ))
        assert len(manifest["layers"]) == 1, manifest
        assert manifest.get("artifactType") == "application/vnd.fleetmgr.delivery.v1", manifest
        # Nothing but these: no label that links the package to the inventory.
        assert set(manifest.get("annotations", {})) == {
            "dev.fleetmgr.content-id", "dev.fleetmgr.manifest-time", "dev.fleetmgr.seq"}, manifest
        digest = re.fullmatch(r"sha256:([0-9a-f]{64})", manifest["layers"][0]["digest"])
        seq = manifest.get("annotations", {}).get("dev.fleetmgr.seq", "")
        assert digest and re.fullmatch(r"\d+", seq), manifest
        return '"%s"' % digest.group(1), seq

    forge.start()
    installer.start()
    forge.wait_for_unit("sshd.service")
    forge.wait_for_unit("docker-registry.service")
    forge.wait_for_open_port(443)
    forge.succeed("su git -c ${maintainer}")

    with subtest("host new writes desk1's folder with its id at the fleet's registry, and the line names the registry"):
        status, out = host_new()
        assert status != 0 and "--from" in out, "part 2 went on with no enrollment file"
        status, diff = forge.execute("diff -r ${golden}/config/hosts/desk1 /home/git/inv/config/hosts/desk1")
        assert status == 0, ("host new wrote other files than tools/fleetmgr/flows/testdata/install-delivery holds: run"
                             " TestTheDeliveryInstallTestHostIsTheGoldenOne with FLEETMGR_UPDATE_GOLDEN=1, and commit them\n" + diff)
        published = git("/var/lib/forge/inventory.git", "rev-parse", "host/desk1")
        m = re.search(r"FLAKE='([^']+)' sh /tmp/bootstrap desk1( --delivery \S+ --delivery-id \S+ --signers-sha256 \S+)\n", out)
        assert m, "no line naming the registry"
        flake, flags = m.group(1), m.group(2)
        assert flake == f"git+${inventoryUrl}?ref=host/desk1&rev={published}", flake
        signers = hashlib.sha256(open("${golden}/fleet/allowed_signers", "rb").read()).hexdigest()
        assert flags == f" --delivery ${registryUrl} --delivery-id ${id} --signers-sha256 {signers}", flags

    with subtest("os-install makes desk1's identity and waits for its file at the registry"):
        installer.wait_for_unit("multi-user.target")
        given = flags + (f" --delivery-file {stick}" if from_file else "")
        installer.succeed(f"systemd-run --unit os-install --setenv=PATH=/run/current-system/sw/bin ${runOsInstall} '{flake}' '{given}'")
        os_install_shows("press Enter to try again", 300)
        if from_file:
            installer.succeed(f"grep -qF 'there is no file at {stick} yet' /tmp/os-install.log")
            # A file there that is not a delivery is refused, and it waits on.
            installer.succeed(f"mkdir -p /tmp/stick && echo 'not a delivery' > {stick}", "echo >> /tmp/os-install.in")
            os_install_shows(f"the file at {stick} was refused (not-age)", 120)
            installer.succeed(f"rm {stick}")
        else:
            installer.succeed("grep -qF 'the registry has no file for desk1 yet' /tmp/os-install.log")
        enrollment = installer.succeed("cat /tmp/desk1.enroll")
        # desk1 takes deliveries, so its identity has no deploy keys.
        assert "deploy_pubkey" not in enrollment, enrollment
        # The hash the installer's screen shows, as the maintainer reads it off.
        shown = installer.succeed("grep -o '^sha256: .*' /tmp/os-install.log | head -n 1 | tr -d '\\r'").strip()
        assert shown.startswith("sha256: ") and shown.count(" ") == 16, shown
        shown = shown[len("sha256: "):]
        shown_hex = shown.replace(" ", "")
        assert shown.replace(" ", "") == hashlib.sha256(enrollment.encode()).hexdigest(), "the screen shows another hash than the file's: " + shown

    with subtest("host new enrolls desk1, registers no key, and delivers it"):
        copied = base64.b64encode(enrollment.encode()).decode()
        forge.succeed(f"echo {copied} | base64 -d > /home/git/desk1.enroll")
        registered = forge.succeed("cat /home/git/.ssh/authorized_keys")
        status, out = host_new(f"--from /home/git/desk1.enroll --enroll-sha256 {shown_hex} --support-keys /home/git/support.pub")
        assert status == 0, "part 2 failed"
        assert forge.succeed("cat /home/git/.ssh/authorized_keys") == registered, "part 2 registered a key for desk1"
        assert "it has no deploy key: it takes its secrets from its deliveries" in out, "part 2 did not skip the deploy key"
        assert re.search(r"desk1: delivered 1 \d+", out), "part 2 did not deliver desk1"
        etag, seq = stored()
        assert seq == "1", seq
        manifest = git("/var/lib/forge/inventory.git", "cat-file", "tag", "delivery/desk1")
        assert f"config: {published}" in manifest and "store: ${registryUrl}" in manifest and "id: ${id}" in manifest, manifest
        secrets = git("/var/lib/forge/secrets.git", "rev-parse", "host/desk1")

    if from_file:
        with subtest("host deliver --protocol file writes desk1's file, which goes to the installer"):
            forge.succeed("su git -c 'mkdir -p /home/git/out'")
            status, out = maintainer("fleetmgr host deliver desk1 --protocol file --out /home/git/out --flake /home/git/inv --repo /home/git/secrets --yes")
            assert status == 0 and re.search(r"desk1: written /home/git/out/${id}\.age \d+", out), "host deliver did not write desk1's file"
            assert stored() == (etag, seq), "host deliver --protocol file changed the registry"
            forge.copy_from_machine("/home/git/out/${id}.age", "stick")
            installer.copy_from_host(str(forge.out_dir / "stick" / "${id}.age"), stick)
            file_etag = '"%s"' % installer.succeed(f"sha256sum {stick}").split()[0]
            assert file_etag != etag, "the file is the registry's, byte for byte"

    with subtest("os-install takes desk1's file, checks it, installs from it, and seeds the records"):
        installer.succeed("echo >> /tmp/os-install.in")
        os_install_shows("Passphrase for the encrypted disks", 900)
        installer.succeed("echo '${passphrase}' >> /tmp/os-install.in")
        os_install_shows("Repeat the passphrase", 60)
        installer.succeed("echo '${passphrase}' >> /tmp/os-install.in")
        os_install_shows("Installed desk1.", 2400)
        installer.wait_until_succeeds("test -e /tmp/os-install.rc", timeout=60)
        installed = installer.succeed("cat /tmp/os-install.log")
        print(installed)
        assert installer.succeed("cat /tmp/os-install.rc").strip() == "0", "os-install failed"
        took = ([f"took desk1's file from {stick}, signed", "the records of what it took from the file"] if from_file else
                ["took desk1's file from ${registryUrl}, version 1", "the records of what it took from the registry"])
        for want in took + [f": {published}", "secrets in place, ", "Installed desk1."]:
            assert want in installed, f"os-install's output lacks {want!r}"
        assert "fetched ssh://" not in installed, "os-install fetched from the forge"
        for path, want in [("/mnt/var/lib/fleet-sync/accepted", published),
                           ("/mnt/var/lib/fleet-sync/accepted.url", "${inventoryUrl}"),
                           ("/mnt/var/lib/fleet/accepted/host", secrets),
                           ("/mnt/var/lib/fleet/accepted/user-alice", None)]:
            if want is None:
                installer.fail(f"test -e {path}")
            else:
                got = installer.succeed(f"cat {path}").strip()
                assert got == want, f"{path}: {got}, not {want}"
        last = installer.succeed("cat /mnt/var/lib/fleet-sync/delivery/last")
        if from_file:
            assert f"etag={file_etag}\nseq=\n" in last and "format=1\nsource=local\n" in last, last
        else:
            assert f"etag={etag}\nseq=1\n" in last and "format=1\nsource=registry\n" in last, last
        refs = installer.succeed("git --git-dir=/mnt/var/lib/fleet-sync/delivery/config.git for-each-ref --format='%(refname) %(objectname)'"
                                 " && git --git-dir=/mnt/var/lib/fleet-sync/delivery/secrets.git for-each-ref --format='%(refname) %(objectname)'")
        assert refs.split("\n")[:2] == [f"refs/heads/host/desk1 {published}", f"refs/heads/host/desk1 {secrets}"], refs
        installer.succeed("umount -R /mnt", "vgchange -an main", "cryptsetup close crypt-main", "sync")
        installer.shutdown()

    with subtest("desk1 boots from its disk, with the passphrase"):
        if from_file:
            # The registry is down for the first boot.
            forge.succeed("systemctl stop docker-registry.service")
        desk1.state_dir = installer.state_dir
        desk1.start()
        desk1.wait_for_console_text("passphrase for")
        desk1.send_console("${passphrase}\n")
        desk1.wait_for_unit("multi-user.target")

    with subtest("its first boot takes its delivery as a sync does, and checks out the installed commit"):
        desk1.wait_until_succeeds("test -d /etc/nixos/.git", timeout=600)
        boot = desk1.succeed("journalctl -u fleetmgr-bootstrap -o cat")
        print(boot)
        if from_file:
            # It goes on with the file the installer took, as a sync keeps what it has.
            assert "the registry could not be reached; going on with the delivery the installer took" in boot, "the first boot waited for the registry"
            assert "source=local\n" in desk1.succeed("cat /var/lib/fleet-sync/delivery/last")
        else:
            assert "the registry has nothing newer than the delivery this machine has" in boot, "the first boot did not ask the registry"
        assert desk1.succeed("git -C /etc/nixos rev-parse HEAD").strip() == published
        assert desk1.succeed("git -C /etc/nixos remote get-url origin").strip() == "file:///var/lib/fleet-sync/delivery/config.git"
        assert desk1.succeed("cat /etc/org/revision").strip() == published
        assert desk1.succeed("cat /var/lib/fleet-sync/accepted").strip() == published
        assert desk1.succeed("cat /var/lib/fleet-sync/accepted.url").strip() == "${inventoryUrl}"
        assert desk1.succeed("cat /var/lib/fleet/accepted/host").strip() == secrets
        assert f"etag={file_etag if from_file else etag}\n" in desk1.succeed("cat /var/lib/fleet-sync/delivery/last")

    with subtest("its secrets are in place, each account's its own"):
        # From its deliveries alone: it has no deploy keys.
        desk1.succeed("test ! -e /var/lib/fleet/secrets_deploy_key -a ! -e /var/lib/fleet/config_deploy_key")
        for user in ["alice", "support"]:
            got = desk1.succeed(f"stat -c '%U %a' /run/secrets/users/{user}/authorized_keys").strip()
            assert got == f"{user} 400", f"{user}'s login keys: {got}"

    with subtest("support and alice log in with their keys"):
        forge.succeed("su git -c 'ssh-keyscan -t ed25519 desk1 >> /home/git/.ssh/known_hosts'")
        forge.succeed("su git -c 'ssh -o BatchMode=yes support@desk1 sudo -n true'")
        forge.succeed("su git -c 'ssh -o BatchMode=yes -o IdentitiesOnly=yes -i /home/git/alice alice@desk1 true'")

    with subtest("its sync finds it running its configuration, with nothing new at the registry"):
        system = desk1.succeed("readlink -f /run/current-system").strip()
        if from_file:
            # The registry is back. Its file holds the same manifest, encrypted
            # anew: as new as what the installer took, so the sync takes it.
            forge.succeed("systemctl start docker-registry.service")
            forge.wait_for_open_port(443)
            desk1.succeed("systemctl start config-auto-update.service")
            synced = desk1.succeed("journalctl -u config-auto-update.service -o cat")
            assert re.search(rf"took the delivery signed [^,]+, version 1: configuration {published}", synced), "the sync did not take the registry's file"
            last = desk1.succeed("cat /var/lib/fleet-sync/delivery/last")
            assert f"etag={etag}\nseq=1\n" in last and "source=registry\n" in last, last
        desk1.succeed("systemctl start config-auto-update.service", "systemctl start config-auto-update.service")
        desk1.succeed(f"journalctl -u config-auto-update.service | grep -F 'already running the configuration at {published}'")
        assert desk1.succeed("readlink -f /run/current-system").strip() == system
        desk1.fail("test -e /var/lib/fleet-sync/status")

    with subtest("fleetmgr host check finds desk1 well, with its delivery"):
        state = desk1.succeed("systemctl is-system-running --wait || true").strip()
        assert state == "running", f"desk1 is {state}: " + desk1.succeed("systemctl --failed --no-legend --plain")
        status, out = maintainer("fleetmgr host check desk1 --flake /home/git/inv")
        assert status == 0, "host check failed"
        for want in [f"running revision: {published[:12]}, the same as its checkout", "checkout: no local changes",
                     f"secrets snapshot: commit {secrets[:12]}",
                     "decrypted secrets: users/alice/authorized_keys, users/support/authorized_keys",
                     "system state: running, no failed units",
                     "its manifest, signed ", "the registry's newest version is 1,", "desk1 accepted the newest version, good until "]:
            assert want in out, f"host check lacks {want!r}"

    with subtest("a change delivered again reaches desk1 at its next sync"):
        status, out = forge.execute("printf hunter2 | su git -c '${asMaintainer} fleetmgr host secret desk1 note --value-stdin"
                                    " --repo /home/git/secrets --inventory /home/git/inv --yes' 2>&1")
        print(out)
        assert status == 0 and re.search(r"desk1: delivered 2 \d+", out), "host secret did not deliver desk1 again"
        assert "sops.secrets.note is declared already: outside config/hosts/desk1" in out, "host secret did not find the declaration"
        assert git("/home/git/inv", "status", "--porcelain") == "", "host secret changed the inventory checkout"
        assert git("/home/git/inv", "rev-parse", "HEAD") == git("/home/git/inv", "rev-parse", "origin/main")
        changed = git("/var/lib/forge/secrets.git", "rev-parse", "host/desk1")
        assert changed != secrets
        etag2, seq2 = stored()
        assert seq2 == "2" and etag2 != etag, (etag2, seq2)
        desk1.succeed("systemctl start config-auto-update.service")
        assert desk1.succeed("cat /var/lib/fleet/accepted/host").strip() == changed
        last = desk1.succeed("cat /var/lib/fleet-sync/delivery/last")
        assert f"etag={etag2}\nseq=2\n" in last, last
        assert desk1.succeed("git --git-dir=/var/lib/fleet-sync/delivery/secrets.git rev-parse host/desk1").strip() == changed
        desk1.fail("test -e /var/lib/fleet-sync/status")
  '';
}
