# Installing a host, end to end: desk1 is set up in a private inventory by
# `fleetmgr host new`, installed from the installer with os-install, boots
# from its encrypted disk, and comes up as a fleet host. The forge node serves
# the inventory and the secrets over SSH and plays the maintainer's machine;
# the installer node stands in for the NixOS installer, with the target disk;
# desk1 is that disk booted. The checks:
# - host new, part 1, writes desk1's conf.nix and default.nix, the same files
#   the Go tests keep in tools/fleetmgr/flows/testdata/install, commits and
#   publishes them,
#   and prints the install line, whose FLAKE names host/desk1 at its commit;
# - os-install, run on a terminal with that FLAKE, makes desk1's identity in
#   memory, shows the enrollment file and waits; host new, part 2, takes the
#   file, enrolls desk1 in the secrets repository with support's and alice's
#   keys, and registers its two keys; os-install then fetches the inventory
#   with desk1's own key, lays out and encrypts the disk with the passphrase
#   typed twice, installs, and fetches desk1's secrets;
# - desk1 boots from the disk, the passphrase typed at the initrd's prompt;
#   its first-boot clone makes /etc/nixos the checkout of host/desk1 at the
#   installed commit, which is the revision it runs and the first commit its
#   sync accepted; alice's and support's login keys are in /run/secrets, each
#   the account's own, 0400; support logs in with its key and has sudo, alice
#   with hers; fleetmgr host check finds desk1 well, and its sync, with
#   nothing to fetch but from the forge, finds it running its configuration.
# The VMs have no network beyond the test's, so the installer holds what the
# install builds from: desk1's system, built here from the same files but at
# another revision, and what the parts that record the revision, and the disk
# layout script, are built with; nix takes the inventory's locked inputs from
# the store. The forge answers fleetmgr's questions to nix with a stub, as the
# adopt test does: the installer evaluates for real.
# Run it with `nix build .#checks.x86_64-linux.fleet-install`.
{
  pkgs,
  self,
  inputs,
}:
let
  lib = pkgs.lib;
  system = pkgs.stdenv.hostPlatform.system;
  fleetmgr = self.packages.${system}.fleetmgr;
  # What of this flake the installer evaluates fleet-manager from.
  flakeSource = import ../lib/flake-source.nix { inherit lib; };
  # nixpkgs' test keys: the maintainer signs with the ed25519 one, whose
  # public half fleet/allowed_signers lists, so that the file, part of desk1's
  # system, is the same here as on the installer.
  snakeOil = import "${pkgs.path}/nixos/tests/ssh-keys.nix" pkgs;

  inventoryUrl = "ssh://git@forge/var/lib/forge/inventory.git";
  secretsUrl = "ssh://git@forge/var/lib/forge/secrets.git";
  upstream = "https://github.com/nnishant776/fleet-manager";
  passphrase = "desk1 disk passphrase";
  # The commits the fixtures make, at a fixed time, so that they are the
  # same on every build.
  commitTime = 1767225600;

  # The test network numbers the nodes in the order of their names; the
  # test script checks these.
  addresses = {
    desk1 = "192.168.1.1";
    desk1v6 = "2001:db8:1::1";
    forge = "192.168.1.2";
  };

  # desk1's folder as host new writes it, in an inventory's layout beside
  # fleet/allowed_signers.
  golden = ../../tools/fleetmgr/flows/testdata/install;
  vmModule = import ./install-vm.nix {
    forge = addresses.forge;
    address = addresses.desk1;
    address6 = addresses.desk1v6;
  };

  # desk1 as the installer evaluates it, at a revision of its own: the
  # installer's will be the published commit.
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
      shared = [ "config/vm.nix" ];
    }).nixosConfigurations.desk1.extendModules
      { modules = [ vmModule ]; };
  # Its disk layout script as os-install makes it, for some device and
  # passphrase file.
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

  # A file whose references are what a derivation is built from.
  inputsOf = drv: pkgs.writeText "inputs-of-${drv.name}" (builtins.toJSON drv.drvAttrs);

  # What the installer needs in its store to install desk1 with nothing to
  # download. A revision changes the first-boot clone, /etc/org/revision and
  # the Home Manager generations, and with them the units, /etc and the
  # system; os-install's device and passphrase file change the disk layout
  # script. Those are built on the installer, from what the files below
  # refer to; the rest is in desk1's system already.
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
  # The inventory's inputs, which nix takes from the store by their hash:
  # fleet-manager, and those of its inputs a host's evaluation reads.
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

  # The inventory pins fleet-manager at the stand-in repository's commit,
  # which install prep checks, by the hash of the fleet-manager under test
  # (tests/lib/flake-source.nix, hashed by the fixtures), which is what nix
  # uses; fleet-manager's own inputs are this repository's,
  # with their follows made relative to the inventory's root.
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
            shared = [ "config/vm.nix" ];
          };
          # The test's own: its one host, desk1, runs as a node of the test.
          vm = import ./config/vm.nix {
            forge = "${addresses.forge}"; address = "${addresses.desk1}"; address6 = "${addresses.desk1v6}";
          };
        in fleet // {
          nixosConfigurations = builtins.mapAttrs (_: c: c.extendModules { modules = [ vm ]; }) fleet.nixosConfigurations;
        };
    }
  '';

  # The repositories and keys, made once at build time.
  fixtures =
    pkgs.runCommand "fleet-install-fixtures"
      {
        nativeBuildInputs = with pkgs; [
          git
          openssh
          # nix-hash, for the hash of the fleet-manager the inventory pins.
          nix
          age
          gnused
        ];
      }
      ''
        export HOME=$TMPDIR/home GIT_AUTHOR_DATE="@${toString commitTime} +0000" GIT_COMMITTER_DATE="@${toString commitTime} +0000"
        mkdir -p $HOME $out
        for key in support alice; do
          ssh-keygen -q -t ed25519 -N "" -C "$key@test" -f $out/$key
        done
        age-keygen -pq=false -o $out/recovery.key 2>/dev/null
        age-keygen -y $out/recovery.key > $out/recovery.pub
        install -m 600 ${snakeOil.snakeOilEd25519PrivateKey} $TMPDIR/signing
        if [ "$(ssh-keygen -y -f $TMPDIR/signing | cut -d' ' -f2)" != "$(cut -d' ' -f4 ${golden}/fleet/allowed_signers)" ]; then
          echo "${golden}/fleet/allowed_signers does not list the snake-oil key the maintainer signs with"
          exit 1
        fi
        signed() {
          git -c gpg.format=ssh -c user.signingKey=$TMPDIR/signing -c commit.gpgSign=true \
            -c user.name=maintainer -c user.email=maintainer@test "$@"
        }
        commit() { # commit REPO MESSAGE: commit what is in the current directory and push it to REPO's main
          git init -q -b main
          git add -A
          signed commit -q -m "$2"
          git init -q --bare -b main $out/$1.git
          git push -q $out/$1.git main
        }

        # A stand-in for fleet-manager's repository: the signed commit the
        # inventory pins, with fleet-manager's bootstrap, which install prep reads.
        mkdir $TMPDIR/fm && cd $TMPDIR/fm
        mkdir fleet && cp ${golden}/fleet/allowed_signers fleet/
        cp ${../../bootstrap} bootstrap
        commit fleet-manager "fleet-manager"
        rev=$(git rev-parse HEAD)

        # The inventory, with no host yet.
        mkdir $TMPDIR/inv && cd $TMPDIR/inv
        mkdir fleet config && cp ${golden}/fleet/allowed_signers fleet/
        cp ${./install-vm.nix} config/vm.nix
        cp ${inventoryFlake} flake.nix
        sed -e "s/@rev@/$rev/" -e "s|@narHash@|$(nix-hash --type sha256 --sri ${flakeSource})|" ${inventoryLock} > flake.lock
        commit inventory "inventory"

        # The secrets repository, as fleetmgr-secrets starts it.
        mkdir $TMPDIR/secrets && cd $TMPDIR/secrets
        echo "# Secrets" > README.md
        printf '*.enroll\n' > .gitignore
        commit secrets "fleetmgr-secrets, empty"
      '';

  # What fleetmgr asks of the inventory's flake, answered from its files.
  stubNix = pkgs.writeShellScript "nix" ''
    hosts=$INV/config/hosts
    # field PATTERN HOST: the value on the first line of the host's files that has PATTERN
    field() { grep -h "$1" "$hosts/$2"/*.nix | head -1 | sed 's/.*= \(".*"\);.*/\1/'; }
    # each COMMAND: {"<host>": <what COMMAND HOST prints>} for every host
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
    drv() { printf '"/nix/store/%s.drv"' "$1"; }
    # The host an attribute path names: nixosConfigurations.<host>.config…
    all="$*"; h=''${all#*nixosConfigurations.}; h=''${h%%.*}
    case "$all" in
      *"#fleetLayout"*) echo '{"hostBranches":true,"hosts":"config/hosts","users":null,"shared":["config/vm.nix"]}' ;;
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

  # The maintainer's machine, as fleetmgr setup leaves it: keys, a signing
  # identity, the recovery recipient, fleet-manager's and the inventory's
  # signers trusted, and checkouts of the inventory and the secrets.
  # fleet-manager's address leads to the stand-in repository.
  maintainer = pkgs.writeShellScript "maintainer-setup" ''
    set -eu
    cd /home/git
    mkdir -p bin .ssh .local/state/fleet
    install -m 600 ${snakeOil.snakeOilEd25519PrivateKey} signing
    install -m 600 ${fixtures}/recovery.key recovery.key
    install -m 644 ${fixtures}/recovery.pub .local/state/fleet/recovery.pub
    install -m 644 ${fixtures}/support.pub ${fixtures}/alice.pub .
    install -m 600 ${fixtures}/alice alice
    # The maintainer logs in with support's key, to the hosts and to the forge.
    install -m 600 ${fixtures}/support .ssh/id_ed25519
    cat ${fixtures}/support.pub >> .ssh/authorized_keys
    chmod 600 .ssh/authorized_keys
    ssh-keyscan -t ed25519 forge > .ssh/known_hosts 2>/dev/null
    install -m 755 ${stubNix} bin/nix
    # Each key on stdin, with no newline after it, as host new gives them.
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

  # host new for desk1, every answer a flag, as the Go test that writes the
  # golden copy has them; more flags may follow.
  hostNew = pkgs.writeShellScript "host-new" ''
    cd /home/git
    export PATH=/home/git/bin:$PATH INV=/home/git/inv SOPS_AGE_KEY_FILE=/home/git/recovery.key
    exec timeout 600 fleetmgr host new desk1 --flake /home/git/inv --repo /home/git/secrets --yes \
      --platform x86_64-linux --role minimal --machine-type vm --boot uefi --disk /dev/nvme0n1 \
      --network networkd --timezone Europe/Berlin --locale en_US.UTF-8 --state-version 26.05 \
      --account 'alice:Alice Liddell:admin' --no-password alice --keys alice=/home/git/alice.pub \
      --secrets-address ${secretsUrl} --register-with /home/git/bin/register --forge "$@"
  '';

  osInstall = import ../../lib/apps/os-install.nix {
    inherit pkgs;
    self = {
      outPath = "${flakeSource}";
      rev = (import ../lib/revision.nix).conf.fleet.revision;
    };
  };
  # os-install as a person runs it, on a terminal: script's, whose input is
  # what the test appends to /tmp/os-install.in. FLAKE is the install line's.
  runOsInstall = pkgs.writeShellScript "run-os-install" ''
    touch /tmp/os-install.in
    tail -f /tmp/os-install.in | script -qfec \
      "os-install -H desk1 -d /dev/vda --flake '$1' --yes --enroll-out /tmp/desk1.enroll; echo \$? > /tmp/os-install.rc" \
      /tmp/os-install.log
  '';
in
pkgs.testers.runNixOSTest {
  name = "fleet-install";

  passthru = { inherit fixtures desk1; };

  nodes.forge = {
    services.openssh.enable = true;
    # Keys only, as on GitHub: a key the forge does not know yet is refused
    # at once, and os-install, on a terminal, is not asked for a password.
    services.openssh.settings = {
      PasswordAuthentication = false;
      KbdInteractiveAuthentication = false;
    };
    users.users.git.isNormalUser = true;
    environment.systemPackages = [
      pkgs.git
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
  };

  nodes.installer = {
    # As in nixpkgs' installer tests: the target disk is vda, the installer's
    # own root a small empty disk.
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
    nix.settings = {
      substituters = lib.mkForce [ ];
      hashed-mirrors = null;
      connect-timeout = 1;
      # The system's small files (units, /etc entries) are built where they
      # are needed, never fetched; a real installer builds them with tools it
      # downloads. This one takes them from its own store, which has them.
      always-allow-substitutes = true;
    };
  };

  # The target disk, booted.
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
    import re

    for name, want, got in [("desk1", "${addresses.desk1}", "${nodes.desk1.networking.primaryIPAddress}"),
                            ("desk1", "${addresses.desk1v6}", "${nodes.desk1.networking.primaryIPv6Address}"),
                            ("forge", "${addresses.forge}", "${nodes.forge.networking.primaryIPAddress}")]:
        assert got == want, f"the test network gives {name} {got}, not {want}"

    def host_new(args=""):
        status, out = forge.execute(f"su git -c '${hostNew} {args}' 2>&1")
        print(out)
        return status, out

    def os_install_shows(text, timeout):
        # os-install's terminal, as its log has it, and the unit, when it does not.
        try:
            installer.wait_until_succeeds(f"grep -qF '{text}' /tmp/os-install.log || test -e /tmp/os-install.rc", timeout=timeout)
            installer.succeed(f"grep -qF '{text}' /tmp/os-install.log")
        except Exception:
            print(installer.execute("cat /tmp/os-install.log; systemctl status os-install; journalctl -u os-install")[1])
            raise

    forge.start()
    installer.start()
    forge.wait_for_unit("sshd.service")
    forge.succeed("su git -c ${maintainer}")

    with subtest("host new writes desk1's folder, publishes it and prints the install line"):
        status, out = host_new()
        assert status != 0 and "--from" in out, "part 2 went on with no enrollment file"
        # The installer holds the system built from the golden copy.
        status, diff = forge.execute("diff -r ${golden}/config/hosts/desk1 /home/git/inv/config/hosts/desk1")
        assert status == 0, ("host new wrote other files than tools/fleetmgr/flows/testdata/install holds: run"
                             " TestTheInstallTestHostIsTheGoldenOne with FLEETMGR_UPDATE_GOLDEN=1, and commit them\n" + diff)
        published = forge.succeed("su git -c 'git -C /var/lib/forge/inventory.git rev-parse host/desk1'").strip()
        m = re.search(r"FLAKE='([^']+)'", out)
        assert m, "no FLAKE in the install line"
        flake = m.group(1)
        assert flake == f"git+${inventoryUrl}?ref=host/desk1&rev={published}", flake

    with subtest("os-install makes desk1's identity and waits for its keys"):
        installer.wait_for_unit("multi-user.target")
        installer.succeed(f"systemd-run --unit os-install --setenv=PATH=/run/current-system/sw/bin ${runOsInstall} '{flake}'")
        os_install_shows("press Enter to try again", 300)
        enrollment = installer.succeed("cat /tmp/desk1.enroll")
        # The hash the installer's screen shows, as the maintainer reads it off.
        shown = installer.succeed("grep -o '^sha256: .*' /tmp/os-install.log | head -n 1 | tr -d '\\r'").strip()
        assert shown.startswith("sha256: ") and shown.count(" ") == 16, shown
        shown = shown[len("sha256: "):]
        shown_hex = shown.replace(" ", "")
        assert shown.replace(" ", "") == hashlib.sha256(enrollment.encode()).hexdigest(), "the screen shows another hash than the file's: " + shown

    with subtest("host new enrolls desk1 from its enrollment file"):
        copied = base64.b64encode(enrollment.encode()).decode()
        forge.succeed(f"echo {copied} | base64 -d > /home/git/desk1.enroll")
        status, out = host_new(f"--from /home/git/desk1.enroll --enroll-sha256 {shown_hex} --support-keys /home/git/support.pub")
        assert status == 0, "part 2 failed"
        files = forge.succeed("su git -c 'git -C /var/lib/forge/secrets.git ls-tree -r --name-only host/desk1'").split()
        for f in ["hosts/desk1.yaml", "users/support/desk1.yaml", "users/alice/desk1.yaml"]:
            assert f in files, f"host/desk1 of the secrets lacks {f}: {files}"

    with subtest("os-install fetches the inventory with desk1's key, encrypts the disk and installs"):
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
        for want in [f"fetched ${inventoryUrl} at {published[:7]}", "os-install: secrets in place", "Installed desk1."]:
            assert want in installed, f"os-install's output lacks {want!r}"
        installer.succeed("umount -R /mnt", "vgchange -an main", "cryptsetup close crypt-main", "sync")
        installer.shutdown()

    with subtest("desk1 boots from its disk, with the passphrase"):
        desk1.state_dir = installer.state_dir
        desk1.start()
        desk1.wait_for_console_text("passphrase for")
        desk1.send_console("${passphrase}\n")
        desk1.wait_for_unit("multi-user.target")

    with subtest("its first boot makes /etc/nixos the checkout of the commit it was installed from"):
        desk1.wait_until_succeeds("test -d /etc/nixos/.git", timeout=600)
        assert desk1.succeed("git -C /etc/nixos rev-parse HEAD").strip() == published
        assert desk1.succeed("git -C /etc/nixos remote get-url origin").strip() == "${inventoryUrl}"
        desk1.succeed("git -C /etc/nixos rev-parse -q --verify refs/remotes/origin/host/desk1")
        assert desk1.succeed("cat /etc/org/revision").strip() == published
        assert desk1.succeed("cat /var/lib/fleet-sync/accepted").strip() == published

    with subtest("its secrets are in place, each account's its own"):
        for user in ["alice", "support"]:
            got = desk1.succeed(f"stat -c '%U %a' /run/secrets/users/{user}/authorized_keys").strip()
            assert got == f"{user} 400", f"{user}'s login keys: {got}"

    with subtest("support and alice log in with their keys"):
        forge.succeed("su git -c 'ssh-keyscan -t ed25519 desk1 >> /home/git/.ssh/known_hosts'")
        forge.succeed("su git -c 'ssh -o BatchMode=yes support@desk1 sudo -n true'")
        forge.succeed("su git -c 'ssh -o BatchMode=yes -o IdentitiesOnly=yes -i /home/git/alice alice@desk1 true'")

    with subtest("fleetmgr host check finds desk1 well"):
        state = desk1.succeed("systemctl is-system-running --wait || true").strip()
        assert state == "running", f"desk1 is {state}: " + desk1.succeed("systemctl --failed --no-legend --plain")
        out = forge.succeed("cd /home/git && su git -c 'PATH=/home/git/bin:$PATH INV=/home/git/inv fleetmgr host check desk1 --flake /home/git/inv' 2>&1")
        print(out)
        secrets = forge.succeed("su git -c 'git -C /var/lib/forge/secrets.git rev-parse host/desk1'").strip()
        for want in [f"running revision: {published[:12]}, the same as its checkout", "checkout: no local changes",
                     f"secrets snapshot: commit {secrets[:12]}",
                     "decrypted secrets: users/alice/authorized_keys, users/support/authorized_keys",
                     "system state: running, no failed units"]:
            assert want in out, f"host check lacks {want!r}"

    with subtest("its sync finds it running its configuration, with nothing to fetch from outside"):
        system = desk1.succeed("readlink -f /run/current-system").strip()
        # The first run also records the secrets the system runs with, those
        # the install fetched, by activating it again; the second has
        # nothing to do.
        desk1.succeed("systemctl start config-auto-update.service", "systemctl start config-auto-update.service")
        desk1.succeed(f"journalctl -u config-auto-update.service | grep -F 'already running the configuration at {published}'")
        assert desk1.succeed("readlink -f /run/current-system").strip() == system
  '';
}
