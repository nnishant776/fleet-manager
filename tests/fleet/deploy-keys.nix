# Test of the end of `fleetmgr host enroll --delivery` on a host that fetched
# from the forge with its deploy keys: the proof that it takes its deliveries,
# and the removal of its keys. A `forge` node serves the inventory and the
# secrets repository over SSH, with the host's two deploy keys in its
# authorized_keys; runs a registry (Distribution, open to all, TLS for
# acme.test); and plays the maintainer's machine, with a stub for nix that
# answers from the inventory's files. `laptop3` is enrolled already, with its
# keys, and built from tests/fleet/deploy-keys-host. The checks:
# - with the registry out of laptop3's reach, host enroll --delivery writes
#   its registry into the inventory, delivers it, and syncs it, which takes
#   the configuration with the registry from the forge; the proof then syncs
#   it once more, finds it has taken no delivery, and stops: the keys stay,
#   on laptop3 and on the forge, and its record is unchanged;
# - with the registry in reach, a second run proves the delivery, removes
#   both keys on the forge (--deregister-with) and on laptop3, updates its
#   record in a commit of its own, pushes it, and delivers laptop3 again;
# - laptop3 takes that delivery at its next sync, with no keys; host check
#   finds it well, with no note of keys; a third run has nothing to remove;
# - host enroll --delivery naming another repository of the registry moves it
#   there, with its id, logging in as support with the .pub of a key the
#   maintainer's agent holds: delivery.nix gets the new url, host deliver sends the
#   change to the old registry, laptop3 is synced until it runs it, host
#   deliver --moved signs its manifest for the new one, and laptop3 takes its
#   delivery from there;
# - host enroll --forge, the last resort, moves it back: init makes new keys,
#   the record names them ("its deploy keys added"), both are registered,
#   delivery.nix goes from the inventory, host deliver sends the last
#   delivery, and laptop3 is synced until it fetches from the forge; its next
#   sync then takes the forge's tip with its new keys.
# The VM cannot evaluate a real configuration, so the inventory is a stand-in
# flake: its system activates the real one, and, once the host's folder has
# delivery.nix, the real one's `delivery` specialisation, which takes the
# registry, or its `delivery2` specialisation once delivery.nix names the
# second repository. Each writes the revision host check compares with the
# checkout.
# Run it with `nix build .#checks.x86_64-linux.fleet-deploy-keys`.
{
  pkgs,
  inputs,
  self,
}:
let
  lib = pkgs.lib;
  mkHost = import ../lib/mkHost.nix { inherit inputs; };
  hostNode = mkHost.modulesFor {
    hostName = "laptop3";
    hostDir = ./deploy-keys-host;
  };
  fleetmgr = self.packages.${pkgs.stdenv.hostPlatform.system}.fleetmgr;
  # nixpkgs' test CA, and its certificate for acme.test, the registry's name.
  acme = "${pkgs.path}/nixos/tests/common/acme/server";
  repository = "example-org/fleet-delivery";
  registryUrl = "oci://acme.test/${repository}";
  # The registry laptop3 moves to: another repository of the same registry.
  registryUrl2 = "oci://acme.test/example-org/fleet-delivery2";
  id = "0123456789abcdef0123456789abcdef";
  inventoryUrl = "ssh://git@forge/var/lib/forge/inventory.git";
  secretsUrl = "ssh://git@forge/var/lib/forge/secrets.git";

  fixtures =
    pkgs.runCommand "fleet-deploy-keys-fixtures"
      {
        nativeBuildInputs = with pkgs; [
          age
          openssh
          git
          sops
        ];
      }
      ''
        export HOME="$TMPDIR/home"
        mkdir -p "$HOME" "$out"
        # Classic recovery and host keys, which sops takes here; the bundle
        # key is post-quantum, as fleetmgr requires.
        age-keygen -pq=false -o "$out/recovery.key" 2>/dev/null
        age-keygen -y "$out/recovery.key" > "$out/recovery.pub"
        age-keygen -pq=false -o "$out/host.key" 2>/dev/null
        age-keygen -y "$out/host.key" > "$out/host.pub"
        age-keygen -pq -o "$out/bundle.key" 2>/dev/null
        age-keygen -y "$out/bundle.key" > "$out/bundle.pub"
        for key in signing support admin secrets_deploy config_deploy; do
          ssh-keygen -q -t ed25519 -N "" -C "$key@test" -f "$out/$key"
        done
        echo "maintainer@test namespaces=\"git\" $(cut -d' ' -f1,2 "$out/signing.pub")" > "$out/allowed_signers"

        # laptop3's identity, as init --from-identity reads it.
        {
          echo "version: 1"
          echo "host: laptop3"
          echo "age_key: |"
          sed 's/^/  /' "$out/host.key"
          echo "bundle_key: |"
          sed 's/^/  /' "$out/bundle.key"
          echo "secrets_deploy_key: |"
          sed 's/^/  /' "$out/secrets_deploy"
          echo "config_deploy_key: |"
          sed 's/^/  /' "$out/config_deploy"
        } > "$out/identity.yaml"

        signed_git() {
          git -c gpg.format=ssh -c "user.signingkey=$out/signing" -c commit.gpgsign=true \
            -c user.name=maintainer -c user.email=maintainer@test "$@"
        }

        # The secrets repository with laptop3 enrolled: its own file, support's
        # and admin's, encrypted to it and the recovery key, and the record,
        # with the deploy keys as init writes them.
        git init -q --bare -b main "$out/secrets.git"
        git init -q -b main "$TMPDIR/secrets"
        (
          cd "$TMPDIR/secrets"
          echo "# Secrets" > README.md
          printf '*.enroll\n' > .gitignore
          git add -A
          signed_git commit -q -m "fleetmgr-secrets, empty"
          git push -q "$out/secrets.git" main
          git switch -q --orphan host/laptop3
          mkdir -p hosts users/support users/admin
          echo 'note: from the forge' > hosts/laptop3.yaml
          { echo "authorized_keys: |"; sed 's/^/  /' "$out/support.pub"; } > users/support/laptop3.yaml
          {
            echo "authorized_keys: |"; sed 's/^/  /' "$out/admin.pub"
            echo "sudo_keys: |"; sed 's/^/  /' "$out/admin.pub"
          } > users/admin/laptop3.yaml
          for f in hosts/laptop3.yaml users/*/laptop3.yaml; do
            sops --encrypt --in-place --age "$(cat "$out/host.pub"),$(cat "$out/recovery.pub")" "$f"
          done
          {
            echo "version: 1"
            echo "host: laptop3"
            echo "created: 2026-12-01T00:00:00Z"
            echo "age_recipient: $(cat "$out/host.pub")"
            echo "bundle_recipient: $(cat "$out/bundle.pub")"
            echo "secrets_deploy_pubkey: $(ssh-keygen -y -f "$out/secrets_deploy")"
            echo "config_deploy_pubkey: $(ssh-keygen -y -f "$out/config_deploy")"
          } > enroll
          git add -A
          signed_git commit -q -m "host-enroll: laptop3"
          git push -q "$out/secrets.git" host/laptop3
        )
      '';

  # The lock file of a flake with no inputs, so that nix writes none.
  flakeLock = pkgs.writeText "flake.lock" ''{"nodes":{"root":{}},"root":"root","version":7}'';

  # laptop3's configuration as its sync reads it: a system the sync builds, a
  # directory the test fills with the real system's files, or, once
  # delivery.nix is there, with the `delivery` specialisation's, or the
  # `delivery2` one's when delivery.nix names the second registry.
  standInFlake = pkgs.writeText "flake.nix" ''
    {
      outputs = _: let
        delivery = ./hosts/laptop3/delivery.nix;
        names = url: builtins.length (builtins.split url (builtins.readFile delivery)) > 1;
      in {
        nixosConfigurations.laptop3.config = {
          system.build = rec {
            toplevel =
              if !builtins.pathExists delivery then ./system
              else if names "${registryUrl2}" then ./system-delivery2
              else ./system-delivery;
            nixos-rebuild = toplevel;
          };
          sops.secrets = { };
        };
      };
    }
  '';
  # A stand-in system's activation: it writes the revision host check reads,
  # activates the real system, or its specialisation (whose path the test puts
  # in /srv/real-system), which decrypts the secrets, and then points
  # /run/current-system at itself, so the next sync finds it running.
  standInSwitch =
    name: real:
    pkgs.writeScript "switch-to-configuration-${name}" ''
      #!/bin/sh
      c=${pkgs.coreutils}/bin
      here=$("$c/dirname" "$("$c/dirname" "$("$c/readlink" -f "$0")")")
      case "$1" in test|switch) ;; *) exit 0 ;; esac
      ${pkgs.git}/bin/git -c safe.directory=/etc/nixos -C /etc/nixos rev-parse HEAD > /var/lib/test-revision
      "$("$c/cat" /srv/real-system)${real}/bin/switch-to-configuration" test || exit
      "$c/ln" -sfn "$here" /run/current-system
    '';

  # laptop3's definition, as the stub below reads it.
  definition = pkgs.writeText "default.nix" ''
    { ... }:
    {
      conf.fleet.repo.url = "${inventoryUrl}";
      conf.secrets.repo.url = "${secretsUrl}";
    }
  '';

  # What fleetmgr asks of the inventory's flake, answered from its files, as
  # in the install tests; and laptop3's registry, from delivery.nix.
  stubNix = pkgs.writeShellScript "nix" ''
    hosts=$INV/hosts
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
    accounts() { printf '["admin"]'; }
    registry() { sed -n 's/^ *url = "\(.*\)";/\1/p' "$hosts/$1/delivery.nix" 2>/dev/null; }
    stored() {
      if [ -e "$hosts/$1/delivery.nix" ]; then
        printf '{"url":"%s","id":%s,"windowDays":14,"secretsUrl":%s}' "$(registry "$1")" \
          "$(sed -n 's/^ *id = \(".*"\);/\1/p' "$hosts/$1/delivery.nix")" "$(field secrets.repo.url "$1")"
      else
        printf null
      fi
    }
    drv() { printf '"/nix/store/%s.drv"' "$1"; }
    all="$*"; h=''${all#*nixosConfigurations.}; h=''${h%%.*}
    case "$all" in
      "eval --raw "*".config.conf.fleet.delivery.url"*)
        u=$(registry "$h"); [ -n "$u" ] || { echo "error: the option conf.fleet.delivery.url is null" >&2; exit 1; }; printf %s "$u" ;;
      *"conf.fleet.delivery"*) each stored ;;
      *"#fleetLayout"*) echo '{"hostBranches":true,"hosts":"hosts","users":null,"shared":["system","system-delivery","system-delivery2"]}' ;;
      *"c.config.conf.fleet.repo.url) cs"*) each field repo.url ;;
      *"c.config.conf.secrets.repo.url) cs"*) each field secrets.repo.url ;;
      *"config.conf.fleet.personal.enable else null"*) echo null ;;
      *"system.nixos.release"*) echo 26.05 ;;
      *darwinConfigurations*) echo '{}' ;;
      *"attrNames c.config.conf.users.accounts"*) each accounts ;;
      *"toplevel.drvPath) cs"*) each drv ;;
      *"path:"*"toplevel.drvPath"*) echo /nix/store/branch.drv ;;
      "eval --raw "*".config.conf.secrets.statePath"*) printf /var/lib/fleet ;;
      "eval --raw "*".config.conf.fleet.repo.url"*) field repo.url "$h" | tr -d '"\n' ;;
      "eval --raw "*".config.conf.fleet.repo.ref"*) printf 'host/%s' "$h" ;;
      *".config.conf.fleet.repo.url"*) field repo.url "$h" ;;
      *".config.conf.fleet.repo.ref"*) echo "\"host/$h\"" ;;
      *"allowedSignersFile"*) cat "$INV/fleet/allowed_signers" ;;
      *".config.conf.secrets.repo.url"*) field secrets.repo.url "$h" ;;
      *".config.conf.users.accounts"*) accounts "$h"; echo ;;
      *".config.sops.secrets"*) echo '{}' ;;
      *) echo "stub nix: not expected: $*" >&2; exit 1 ;;
    esac
  '';

  # How the forge registers a deploy key and deletes it: the key on stdin, as
  # a line of git's authorized_keys.
  register = pkgs.writeShellScript "register" ''
    k=$(cut -d' ' -f1,2)
    grep -qxF "$k" /home/git/.ssh/authorized_keys || echo "$k" >> /home/git/.ssh/authorized_keys
  '';
  deregister = pkgs.writeShellScript "deregister" ''
    k=$(cut -d' ' -f1,2)
    { grep -vxF "$k" /home/git/.ssh/authorized_keys || true; } > /home/git/.ssh/authorized_keys.new
    cat /home/git/.ssh/authorized_keys.new > /home/git/.ssh/authorized_keys
    rm /home/git/.ssh/authorized_keys.new
  '';

  # The maintainer's machine: keys, the recovery recipient as fleetmgr setup
  # caches it, laptop3's host key known, a signing clone of the secrets, and
  # a clone of the inventory whose keys are trusted.
  maintainer = pkgs.writeShellScript "maintainer-setup" ''
    set -eu
    cd /home/git
    mkdir -p bin .local/state/fleet
    install -m 600 ${fixtures}/recovery.key ${fixtures}/signing ${fixtures}/admin .
    install -m 644 ${fixtures}/recovery.pub .local/state/fleet/recovery.pub
    install -m 600 ${fixtures}/support .ssh/id_ed25519
    install -m 644 ${fixtures}/support.pub support.pub
    ssh-keyscan -t ed25519 laptop3 >> .ssh/known_hosts 2>/dev/null
    install -m 755 ${stubNix} bin/nix
    install -m 755 ${register} bin/register
    install -m 755 ${deregister} bin/deregister
    git config --global user.name maintainer
    git config --global user.email maintainer@test
    git config --global gpg.format ssh
    git config --global user.signingKey /home/git/signing
    git config --global commit.gpgSign true
    git config --global init.defaultBranch main
    git config --global gpg.ssh.allowedSignersFile ${fixtures}/allowed_signers
    git clone -q file:///var/lib/forge/secrets.git w
    git clone -q file:///var/lib/forge/inventory.git inv
    fleetmgr trust signers --flake inv --yes
  '';

  # fleetmgr as the maintainer runs it, with the stub, the recovery identity,
  # and no registry credential: the registry is open.
  asMaintainer = pkgs.writeShellScript "as-maintainer" ''
    cd /home/git
    unset FLEETMGR_REGISTRY_USERNAME FLEETMGR_REGISTRY_PASSWORD GITHUB_ACTOR GITHUB_TOKEN
    export PATH=/home/git/bin:$PATH INV=/home/git/inv SOPS_AGE_KEY_FILE=/home/git/recovery.key
    exec timeout 900 "$@"
  '';
  enroll = pkgs.writeShellScript "enroll" ''
    exec ${asMaintainer} fleetmgr host enroll laptop3 --flake /home/git/inv --repo /home/git/w --recovery "" \
      --key /home/git/admin --register-with /home/git/bin/register --deregister-with /home/git/bin/deregister \
      --delivery ${registryUrl} --delivery-id ${id} --yes
  '';
  # The move to the second registry, with laptop3's id. It logs in as
  # support, with the .pub of a key the maintainer's agent holds, as for a
  # key on a security key: no agent of fleetmgr's own, nothing forwarded.
  moveEnroll = pkgs.writeShellScript "move-enroll" ''
    exec ${asMaintainer} ssh-agent sh -c 'ssh-add -q /home/git/.ssh/id_ed25519 && exec "$@"' sh \
      fleetmgr host enroll laptop3 --flake /home/git/inv --repo /home/git/w --recovery "" \
      --admin support --key /home/git/support.pub --register-with /home/git/bin/register --deregister-with /home/git/bin/deregister \
      --delivery ${registryUrl2} --delivery-id ${id} --yes
  '';
  # The last resort: back to the forge, with deploy keys made and registered.
  forgeEnroll = pkgs.writeShellScript "forge-enroll" ''
    exec ${asMaintainer} fleetmgr host enroll laptop3 --flake /home/git/inv --repo /home/git/w --recovery "" \
      --key /home/git/admin --register-with /home/git/bin/register --deregister-with /home/git/bin/deregister \
      --forge --yes
  '';
in
pkgs.testers.runNixOSTest {
  name = "fleet-deploy-keys";

  node.specialArgs = hostNode.specialArgs;
  node.pkgsReadOnly = false;
  # The test network has a fixed address and no DHCP; NetworkManager, which
  # fleet hosts run, would otherwise try DHCP on it and take it down.
  defaults.networking.networkmanager.unmanaged = [ "eth1" ];

  nodes.forge = { config, ... }: {
    services.openssh.enable = true;
    users.users.git.isNormalUser = true;
    environment.systemPackages = [
      pkgs.git
      fleetmgr
    ];
    systemd.services.forge-repos = {
      description = "Serve the fixture secrets repository and an empty inventory, with laptop3's deploy keys registered";
      wantedBy = [ "multi-user.target" ];
      before = [ "sshd.service" ];
      requiredBy = [ "sshd.service" ];
      serviceConfig.Type = "oneshot";
      script = ''
        mkdir -p /var/lib/forge /home/git/.ssh
        cp -r --no-preserve=mode ${fixtures}/secrets.git /var/lib/forge/
        git init -q --bare -b main /var/lib/forge/inventory.git
        cut -d' ' -f1,2 ${fixtures}/secrets_deploy.pub ${fixtures}/config_deploy.pub > /home/git/.ssh/authorized_keys
        chmod 700 /home/git/.ssh
        chmod 600 /home/git/.ssh/authorized_keys
        chown -R git:users /var/lib/forge /home/git/.ssh
      '';
      path = [ pkgs.git ];
    };

    # The registry, as a LAN registry runs: Distribution, TLS for acme.test,
    # no authentication, so anyone reads and anyone pushes.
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
    networking.hosts.${config.networking.primaryIPAddress} = [ "acme.test" ];
    security.pki.certificateFiles = [ "${acme}/ca.cert.pem" ];
  };

  nodes.laptop3 = { config, nodes, ... }: {
    imports = hostNode.modules ++ [
      {
        boot.loader.systemd-boot.enable = lib.mkForce false;
        boot.loader.grub.enable = lib.mkForce false;
        # The sync activates the system, which tests leave out by default.
        system.switch.enable = true;

        conf.fleet = {
          repo.url = inventoryUrl;
          repo.ref = "host/laptop3";
          signing.allowedSignersFile = "${fixtures}/allowed_signers";
          support.keysFromSecrets = true;
          # The test starts every sync.
          autoUpdate.dates = null;
        };
        conf.secrets.repo.url = secretsUrl;
        # The test makes the checkout itself.
        systemd.services.fleetmgr-bootstrap.enable = false;
        # The revision of the stand-in configuration, which its activation
        # writes: host check compares it with the checkout.
        environment.etc."org/revision".source = lib.mkForce "/var/lib/test-revision";
        environment.systemPackages = [ pkgs.git ];

        # The registry's name and certificate, and a clock that counts as
        # synchronized, which a host that takes deliveries waits for: the
        # test network has no time server.
        networking.hosts.${nodes.forge.networking.primaryIPAddress} = [ "acme.test" ];
        security.pki.certificateFiles = [ "${acme}/ca.cert.pem" ];
        systemd.services.systemd-time-wait-sync.serviceConfig.ExecStart = [
          ""
          "${pkgs.coreutils}/bin/true"
        ];

        # What the stand-in system switches to once the host's folder has
        # delivery.nix, as host enroll --delivery writes it.
        specialisation.delivery.configuration.conf.fleet.delivery = {
          url = registryUrl;
          inherit id;
        };
        # And once host enroll --delivery has moved it to the second one.
        specialisation.delivery2.configuration.conf.fleet.delivery = {
          url = registryUrl2;
          inherit id;
        };

        # Stands in for os-install's identity step: laptop3's identity, with
        # its deploy keys.
        systemd.services.deploy-keys-test-seed = {
          description = "Install the fixture identity into the state directory";
          wantedBy = [ "multi-user.target" ];
          unitConfig.ConditionPathExists = "!/var/lib/fleet/age.key";
          serviceConfig.Type = "oneshot";
          script = ''
            ${
              lib.getExe
                (import ../../lib/secrets-sync.nix {
                  inherit pkgs;
                  nix = config.nix.package;
                }).sync
            } init --state /var/lib/fleet --host laptop3 --from-identity ${fixtures}/identity.yaml
          '';
        };
      }
    ];
  };

  testScript =
    { nodes, ... }:
    ''
      def flat(text):
          return " ".join(text.split())

      start_all()
      forge.wait_for_unit("sshd.service")
      forge.wait_for_unit("docker-registry.service")
      laptop3.wait_for_unit("multi-user.target")
      laptop3.wait_for_unit("sshd.service")
      laptop3.wait_until_succeeds("test -f /var/lib/fleet/age.key")
      real = laptop3.succeed("readlink -f /run/current-system").strip()
      laptop3.succeed(f"echo {real} > /srv/real-system")

      with subtest("setup: the inventory, with the stand-in at host/laptop3, and the maintainer's machine"):
          # Both stand-in systems hold the real systems' files, so that what
          # reads /run/current-system finds the real one's.
          forge.succeed(
              "mkdir -p /tmp/inv/system/bin /tmp/inv/system-delivery/bin /tmp/inv/system-delivery2/bin /tmp/inv/hosts/laptop3 /tmp/inv/fleet",
              "cp ${standInFlake} /tmp/inv/flake.nix",
              "cp ${flakeLock} /tmp/inv/flake.lock",
              "cp ${definition} /tmp/inv/hosts/laptop3/default.nix",
              "cp ${fixtures}/allowed_signers /tmp/inv/fleet/allowed_signers",
              f"for f in {real}/*; do [ \"''${{f##*/}}\" = bin ] || ln -s \"$f\" /tmp/inv/system/; done",
              f"for f in {real}/specialisation/delivery/*; do [ \"''${{f##*/}}\" = bin ] || ln -s \"$f\" /tmp/inv/system-delivery/; done",
              f"for f in {real}/specialisation/delivery2/*; do [ \"''${{f##*/}}\" = bin ] || ln -s \"$f\" /tmp/inv/system-delivery2/; done",
              "install -m 0755 ${standInSwitch "forge" ""} /tmp/inv/system/bin/switch-to-configuration",
              "install -m 0755 ${standInSwitch "delivery" "/specialisation/delivery"} /tmp/inv/system-delivery/bin/switch-to-configuration",
              "install -m 0755 ${standInSwitch "delivery2" "/specialisation/delivery2"} /tmp/inv/system-delivery2/bin/switch-to-configuration",
              "install -m 600 ${fixtures}/signing /root/signing",
              "cd /tmp/inv && git init -q -b main && git add -A"
              " && git -c gpg.format=ssh -c user.signingkey=/root/signing -c commit.gpgsign=true"
              " -c user.name=maintainer -c user.email=maintainer@test commit -q -m stand-in",
              # git owns the bare repository; root's push would trip safe.directory.
              "chown -R git:users /tmp/inv /var/lib/forge",
              "su git -c 'git -C /tmp/inv push -q /var/lib/forge/inventory.git main main:host/laptop3'",
          )
          forge.succeed("su git -c ${maintainer}")

      def sync():
          # Runs follow each other faster than systemd's start limit allows.
          laptop3.execute("systemctl reset-failed config-auto-update.service")
          status, _ = laptop3.execute("systemctl start config-auto-update.service")
          log = laptop3.succeed("journalctl -u config-auto-update -n 80 --no-pager -o cat")
          return status, log

      def run_enroll():
          status, out = forge.execute("su git -c ${enroll} 2>&1")
          print(out)
          # What laptop3's syncs said, for a run that failed.
          print(laptop3.execute("journalctl -u config-auto-update -n 120 --no-pager -o cat")[1])
          return status, flat(out)

      def registered():
          ak = forge.succeed("cat /home/git/.ssh/authorized_keys")
          return [k for k in ["secrets_deploy", "config_deploy"]
                  if forge.succeed(f"cut -d' ' -f1,2 ${fixtures}/{k}.pub").strip() in ak]

      def key_files():
          return laptop3.succeed("cd /var/lib/fleet && ls -1 | grep deploy_key || true").split()

      def record():
          return forge.succeed("su git -c 'git -C /var/lib/forge/secrets.git show host/laptop3:enroll'")

      def last(name):
          return laptop3.succeed(f"sed -n 's/^{name}=//p' /var/lib/fleet-sync/delivery/last").strip()

      def origin():
          return laptop3.succeed("git -c safe.directory=/etc/nixos -C /etc/nixos remote get-url origin").strip()

      with subtest("laptop3 fetches from the forge with its deploy keys"):
          laptop3.succeed(
              "GIT_SSH_COMMAND='ssh -i /var/lib/fleet/config_deploy_key -o IdentitiesOnly=yes"
              " -o UserKnownHostsFile=/var/lib/fleet/known_hosts -o StrictHostKeyChecking=accept-new'"
              " git clone -q -b host/laptop3 ${inventoryUrl} /tmp/checkout",
              "rm -rf /etc/nixos && mv /tmp/checkout /etc/nixos",
          )
          status, log = sync()
          assert status == 0, f"the sync failed:\n{log}"
          laptop3.succeed("test -s /run/secrets/users/support/authorized_keys")
          assert key_files() == ["config_deploy_key", "config_deploy_key.pub", "secrets_deploy_key", "secrets_deploy_key.pub"], key_files()
          assert registered() == ["secrets_deploy", "config_deploy"], registered()
          forge.succeed("su git -c 'ssh -o BatchMode=yes support@laptop3 sudo -n true'")

      with subtest("with the registry out of reach, the proof stops, and the keys stay"):
          # The forge turns laptop3's requests to the registry away; its own
          # pushes, from its own address, still go.
          forge.succeed("iptables -I INPUT 1 -s ${nodes.laptop3.networking.primaryIPAddress} -p tcp --dport 443 -j REJECT")
          before = record()
          status, out = run_enroll()
          assert status != 0, "the run went on, although laptop3 took no delivery"
          for want in ["committed: feat(hosts): laptop3 takes its configuration from its registry",
                       "Deliver laptop3 through its registry", "not yet: /etc/nixos fetches from ${inventoryUrl}",
                       "laptop3 still has deploy keys",
                       "the deploy keys stay until laptop3 has taken a delivery: run fleetmgr host enroll laptop3 again"]:
              assert want in out, f"output lacks {want!r}"
          # It runs the configuration with the registry, taken from the forge.
          laptop3.succeed("systemctl cat fleetmgr-delivery-fetch.service")
          assert origin() == "${inventoryUrl}", origin()
          assert key_files() == ["config_deploy_key", "config_deploy_key.pub", "secrets_deploy_key", "secrets_deploy_key.pub"], key_files()
          assert registered() == ["secrets_deploy", "config_deploy"], registered()
          assert record() == before, "the record changed"

      with subtest("with the registry in reach, a second run proves the delivery and removes the keys"):
          forge.succeed("iptables -D INPUT -s ${nodes.laptop3.networking.primaryIPAddress} -p tcp --dport 443 -j REJECT")
          status, out = run_enroll()
          assert status == 0, f"fleetmgr host enroll exited {status}"
          for want in ["laptop3 fetches from its delivery mirror, took the delivery delivery/laptop3 names",
                       "deleted it from the secrets repository", "deleted it from the configuration repository",
                       "deleted the key files on laptop3", "its enrollment file names no deploy keys",
                       "committed: host-enroll: laptop3, its deploy keys removed"]:
              assert want in out, f"output lacks {want!r}"
          assert origin() == "file:///var/lib/fleet-sync/delivery/config.git", origin()
          assert key_files() == [], key_files()
          assert registered() == [], registered()
          rec = record()
          assert "deploy_pubkey" not in rec and "bundle_recipient" in rec, rec
          subject = forge.succeed("su git -c 'git -C /var/lib/forge/secrets.git log -1 --format=%s host/laptop3'").strip()
          assert subject == "host-enroll: laptop3, its deploy keys removed", subject
          forge.succeed(
              "su git -c 'git -C /var/lib/forge/secrets.git -c gpg.ssh.allowedSignersFile=${fixtures}/allowed_signers"
              " verify-commit host/laptop3'"
          )
          laptop3.fail("grep -q deploy_pubkey /var/lib/fleet/laptop3.enroll")

      with subtest("laptop3 takes the delivery made after the removal, with no keys"):
          taken = last("tagger_date")
          status, log = sync()
          assert status == 0, f"the sync failed:\n{log}"
          assert last("tagger_date") > taken, (last("tagger_date"), taken)
          secrets = forge.succeed("su git -c 'git -C /var/lib/forge/secrets.git rev-parse host/laptop3'").strip()
          assert laptop3.succeed("cat /var/lib/fleet/accepted/host").strip() == secrets
          laptop3.fail("test -e /var/lib/fleet-sync/status")
          forge.succeed("su git -c 'ssh -o BatchMode=yes support@laptop3 sudo -n true'")
          status, out = forge.execute("su git -c '${asMaintainer} fleetmgr host check laptop3 --flake /home/git/inv' 2>&1")
          print(out)
          assert status == 0, f"host check exited {status}"
          assert "laptop3 still has deploy keys (" not in flat(out), "host check notes deploy keys left"

      with subtest("a third run has no keys to remove"):
          status, out = run_enroll()
          assert status == 0, f"fleetmgr host enroll exited {status}"
          assert "it has no deploy keys" in out, "the removal was not skipped"
          assert "delivery/laptop3 names ${registryUrl}, the registry its definition names: it is not moving" in out, out

      def manifest_store():
          return forge.succeed(
              "su git -c 'git -C /var/lib/forge/inventory.git cat-file -p delivery/laptop3' | sed -n 's/^store: //p'"
          ).strip()

      with subtest("host enroll --delivery moves laptop3 to another registry, with its id"):
          assert manifest_store() == "${registryUrl}", manifest_store()
          status, out = forge.execute("su git -c ${moveEnroll} 2>&1")
          print(out)
          print(laptop3.execute("journalctl -u config-auto-update -n 120 --no-pager -o cat")[1])
          out = flat(out)
          assert status == 0, f"the move exited {status}"
          for want in [
              "laptop3 takes its configuration from ${registryUrl}, and is to take it from ${registryUrl2}, with its id, ${id}.",
              "laptop3's configuration takes ${registryUrl2}, as id ${id}",
              "committed: feat(hosts): laptop3 moves to another registry",
              "laptop3's registry changed, from ${registryUrl} to ${registryUrl2}.",
              "laptop3 took the commits of its last delivery from ${registryUrl}: it runs the configuration that names ${registryUrl2}",
              "laptop3 runs the configuration with its new registry, ${registryUrl2} (--moved)",
              "laptop3 takes its deliveries from ${registryUrl2}",
              # The login: the key from the maintainer's agent, nothing forwarded.
              "your agent holds the key of /home/git/support.pub: support logs in with it, through one connection for the run, and nothing is forwarded",
              "support's sudo needs no password: a rule lets it in",
          ]:
              assert want in out, f"output lacks {want!r}"
          assert "ssh-agent -D" not in out, "an agent of fleetmgr's own was started"
          assert manifest_store() == "${registryUrl2}", manifest_store()
          for ref in ["main", "host/laptop3"]:
              forge.succeed(
                  f"su git -c 'git -C /var/lib/forge/inventory.git show {ref}:hosts/laptop3/delivery.nix'"
                  " | grep -qF 'url = \"${registryUrl2}\";'"
              )
          assert origin() == "file:///var/lib/fleet-sync/delivery/config.git", origin()
          # Its fetch asks the new registry: the script the unit runs names it.
          laptop3.succeed(
              "systemctl cat fleetmgr-delivery-fetch.service | sed -n 's/^ExecStart=//p'"
              " | xargs grep -qF -- '--url ${registryUrl2}'"
          )
          laptop3.fail("test -e /var/lib/fleet-sync/status")
          assert last("source") == "registry", last("source")
          assert key_files() == [], key_files()

      with subtest("laptop3 takes its next delivery from the new registry"):
          taken = last("tagger_date")
          status, out = forge.execute(
              "su git -c '${asMaintainer} fleetmgr host deliver laptop3 --flake /home/git/inv --repo /home/git/w --renew --yes' 2>&1"
          )
          print(out)
          assert status == 0, f"host deliver exited {status}"
          assert "registry changed" not in out, "the run still takes laptop3 for one that moves"
          status, log = sync()
          assert status == 0, f"the sync failed:\n{log}"
          assert last("tagger_date") > taken, (last("tagger_date"), taken)
          laptop3.fail("test -e /var/lib/fleet-sync/status")

      with subtest("--forge moves laptop3 back to the forge, with deploy keys made and registered"):
          status, out = forge.execute("su git -c ${forgeEnroll} 2>&1")
          print(out)
          print(laptop3.execute("journalctl -u config-auto-update -n 120 --no-pager -o cat")[1])
          out = flat(out)
          assert status == 0, f"fleetmgr host enroll --forge exited {status}"
          for want in [
              "its definition gives it a registry, ${registryUrl2}: --forge moves it back to the forge",
              "committed: host-enroll: laptop3, its deploy keys added",
              "hosts/laptop3/delivery.nix goes: it sets nothing but conf.fleet.delivery",
              "committed: feat(hosts): laptop3 fetches from the forge again",
              "its last: it moves back to the forge",
              "laptop3 fetches from ${inventoryUrl}, took the commits of its last delivery, and its sync has no notice",
              "it fetches from the forge, which needs its deploy keys",
          ]:
              assert want in out, f"output lacks {want!r}"
          assert origin() == "${inventoryUrl}", origin()
          assert key_files() == ["config_deploy_key", "config_deploy_key.pub", "secrets_deploy_key", "secrets_deploy_key.pub"], key_files()
          ak = forge.succeed("cat /home/git/.ssh/authorized_keys")
          for k in ["secrets_deploy_key", "config_deploy_key"]:
              pub = laptop3.succeed(f"cut -d' ' -f1,2 /var/lib/fleet/{k}.pub").strip()
              assert pub in ak, f"{k} is not registered"
          assert "secrets_deploy_pubkey" in record(), record()
          forge.succeed(
              "su git -c 'git -C /var/lib/forge/secrets.git log -1 --format=%s host/laptop3'"
              " | grep -qx 'host-enroll: laptop3, its deploy keys added'"
          )
          for ref in ["main", "host/laptop3"]:
              forge.fail(f"su git -c 'git -C /var/lib/forge/inventory.git cat-file -e {ref}:hosts/laptop3/delivery.nix'")

      with subtest("laptop3 syncs from the forge alone"):
          status, log = sync()
          assert status == 0, f"the sync failed:\n{log}"
          assert origin() == "${inventoryUrl}", origin()
          laptop3.fail("test -e /var/lib/fleet-sync/status")
          tip = forge.succeed("su git -c 'git -C /var/lib/forge/inventory.git rev-parse host/laptop3'").strip()
          assert laptop3.succeed("cat /var/lib/fleet-sync/accepted").strip() == tip
          forge.succeed("su git -c 'ssh -o BatchMode=yes support@laptop3 sudo -n true'")
    '';
}
