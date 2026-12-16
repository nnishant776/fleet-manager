# Test of `fleetmgr support-key add` and `fleetmgr support-key remove` on a
# running host whose support account takes its login keys from its secrets,
# as a Pi host's does. A `forge` node serves the secrets repository over SSH
# and plays the maintainer's machine; `pi1` is built from
# tests/fleet/support-keys-host. The checks:
# - add puts a post-quantum key (ML-DSA-44 with Ed25519) beside support's
#   key, syncs pi1, and tests it; a login with that key alone then works,
#   which also shows sshd takes the key type;
# - a key the host refuses fails add's test even when the maintainer's SSH
#   settings offer a key that gets in: add reads which key the host accepted;
# - remove takes a key out only after another key lets support in, and checks
#   the removed key is refused; support's first key is removed that way, and
#   no longer logs in;
# - remove refuses the last key, whether the key to remove is the one given
#   to log in with or the one the maintainer's usual login gets in with, and
#   the forge is left as it was.
# The VM cannot evaluate a real configuration, so a stand-in flake, pi1's
# configuration repository, describes a system whose activation is the real
# system's: the sync then decrypts the secrets for real. Another stand-in, the
# maintainer's inventory, says pi1 takes support's keys from its secrets. A
# host whose folder lists support's keys needs a rebuild the VM cannot do;
# the Go tests cover that path.
# Run it with `nix build .#checks.x86_64-linux.fleet-support-keys`.
{
  pkgs,
  inputs,
  self,
}:
let
  lib = pkgs.lib;
  mkHost = import ../lib/mkHost.nix { inherit inputs; };
  hostNode = mkHost.modulesFor {
    hostName = "pi1";
    hostDir = ./support-keys-host;
  };

  fixtures =
    pkgs.runCommand "fleet-support-keys-fixtures"
      {
        nativeBuildInputs = with pkgs; [
          age
          openssh
          git
          sops
          coreutils
        ];
      }
      ''
        export HOME="$TMPDIR/home"
        mkdir -p "$HOME" "$out"
        age-keygen -pq=false -o "$out/recovery.key" 2>/dev/null
        age-keygen -y "$out/recovery.key" > "$out/recovery.pub"
        age-keygen -pq=false -o "$out/host.key" 2>/dev/null
        age-keygen -y "$out/host.key" > "$out/host.pub"
        for key in signing support restricted secrets_deploy config_deploy; do
          ssh-keygen -q -t ed25519 -N "" -C "$key@test" -f "$out/$key"
        done
        # The post-quantum key add puts beside support's first one.
        ssh-keygen -q -t mldsa44-ed25519 -N "" -C "pq@test" -f "$out/pq"
        echo "maintainer@test namespaces=\"git\" $(cut -d' ' -f1,2 "$out/signing.pub")" > "$out/allowed_signers"

        # pi1's identity, as init --from-identity reads it.
        {
          echo "version: 1"
          echo "host: pi1"
          echo "age_key: |"
          sed 's/^/  /' "$out/host.key"
          echo "secrets_deploy_key: |"
          sed 's/^/  /' "$out/secrets_deploy"
          echo "config_deploy_key: |"
          sed 's/^/  /' "$out/config_deploy"
        } > "$out/identity.yaml"

        signed_git() {
          git -c gpg.format=ssh -c "user.signingkey=$out/signing" -c commit.gpgsign=true \
            -c user.name=maintainer -c user.email=maintainer@test "$@"
        }

        # The secrets repository with pi1 enrolled: its branch holds its own
        # file and support's, with support's first key, both encrypted to its
        # key and the recovery key, and the enrollment record.
        git init -q --bare -b main "$out/secrets.git"
        git init -q -b main "$TMPDIR/secrets"
        (
          cd "$TMPDIR/secrets"
          echo "# Secrets" > README.md
          git add -A
          signed_git commit -q -m "fleetmgr-secrets, empty"
          git push -q "$out/secrets.git" main
          git switch -q --orphan host/pi1
          mkdir -p hosts users/support
          echo 'note: pi1' > hosts/pi1.yaml
          { echo "authorized_keys: |"; sed 's/^/  /' "$out/support.pub"; } > users/support/pi1.yaml
          for f in hosts/pi1.yaml users/support/pi1.yaml; do
            sops --encrypt --in-place --age "$(cat "$out/host.pub"),$(cat "$out/recovery.pub")" "$f"
          done
          {
            echo "version: 1"
            echo "host: pi1"
            echo "created: 2026-12-01T00:00:00Z"
            echo "age_recipient: $(cat "$out/host.pub")"
            echo "secrets_deploy_pubkey: $(ssh-keygen -y -f "$out/secrets_deploy")"
            echo "config_deploy_pubkey: $(ssh-keygen -y -f "$out/config_deploy")"
          } > enroll
          git add -A
          signed_git commit -q -m "host-enroll: pi1"
          git push -q "$out/secrets.git" host/pi1
        )
      '';

  secretsUrl = "ssh://git@forge/var/lib/forge/secrets.git";
  # The lock file of a flake with no inputs, so that nix writes none.
  flakeLock = pkgs.writeText "flake.lock" ''{"nodes":{"root":{}},"root":"root","version":7}'';

  # pi1's configuration as its sync reads it: a system that the sync builds,
  # a directory the test fills with the real system's files, and a
  # switch-to-configuration that activates the real system (whose path the
  # test puts in /srv/real-system), which decrypts the secrets, and then
  # points /run/current-system at itself, so the next sync finds it running.
  standInFlake = pkgs.writeText "flake.nix" ''
    {
      outputs = _: {
        nixosConfigurations.pi1.config = {
          system.build = {
            toplevel = ./system;
            nixos-rebuild = ./system;
          };
          sops.secrets = { };
        };
      };
    }
  '';
  standInSwitch = pkgs.writeScript "switch-to-configuration" ''
    #!/bin/sh
    c=${pkgs.coreutils}/bin
    here=$("$c/dirname" "$("$c/dirname" "$("$c/readlink" -f "$0")")")
    case "$1" in test|switch) ;; *) exit 0 ;; esac
    "$("$c/cat" /srv/real-system)/bin/switch-to-configuration" test || exit
    "$c/ln" -sfn "$here" /run/current-system
  '';

  # pi1's definition as support-key reads it on the maintainer's machine:
  # support's keys come from its secrets.
  inventoryFlake = pkgs.writeText "flake.nix" ''
    {
      outputs = _: {
        nixosConfigurations.pi1.config.conf.fleet.support = { user = "support"; keysFromSecrets = true; };
      };
    }
  '';
in
pkgs.testers.runNixOSTest {
  name = "fleet-support-keys";

  node.specialArgs = hostNode.specialArgs;
  node.pkgsReadOnly = false;
  # The test network has a fixed address and no DHCP; NetworkManager, which
  # fleet hosts run, would otherwise try DHCP on it and take it down.
  defaults.networking.networkmanager.unmanaged = [ "eth1" ];

  nodes.forge =
    { pkgs, ... }:
    {
      services.openssh.enable = true;
      # As on a maintainer's machine: fleetmgr evaluates flakes with plain nix.
      nix.settings.experimental-features = [
        "nix-command"
        "flakes"
      ];
      users.users.git.isNormalUser = true;
      environment.systemPackages = [
        pkgs.git
        self.packages.${pkgs.stdenv.hostPlatform.system}.fleetmgr
      ];

      systemd.services.forge-repos = {
        description = "Serve the fixture secrets repository, with pi1's deploy key registered";
        wantedBy = [ "multi-user.target" ];
        before = [ "sshd.service" ];
        requiredBy = [ "sshd.service" ];
        serviceConfig.Type = "oneshot";
        script = ''
          mkdir -p /var/lib/forge /home/git/.ssh
          cp -r --no-preserve=mode ${fixtures}/secrets.git /var/lib/forge/
          cut -d' ' -f1,2 ${fixtures}/secrets_deploy.pub > /home/git/.ssh/authorized_keys
          chmod 700 /home/git/.ssh
          chmod 600 /home/git/.ssh/authorized_keys
          chown -R git:users /var/lib/forge /home/git/.ssh
        '';
      };
    };

  nodes.pi1 =
    { config, ... }:
    {
      imports = hostNode.modules ++ [
        {
          boot.loader.systemd-boot.enable = lib.mkForce false;
          boot.loader.grub.enable = lib.mkForce false;
          # The sync activates the system, which tests leave out by default.
          system.switch.enable = true;

          conf.fleet = {
            repo.url = "file:///srv/config.git";
            signing.allowedSignersFile = "${fixtures}/allowed_signers";
            support.keysFromSecrets = true;
            # The test starts every sync.
            autoUpdate.dates = null;
          };
          conf.secrets.repo.url = secretsUrl;
          # The test makes the checkout itself.
          systemd.services.fleetmgr-bootstrap.enable = false;
          # The revision of the stand-in configuration, which the test writes:
          # every activation would put a file written in /etc back.
          environment.etc."org/revision".source = lib.mkForce "/var/lib/test-revision";
          environment.systemPackages = [ pkgs.git ];

          # Stands in for os-install's identity step.
          systemd.services.support-keys-test-seed = {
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
              } init --state /var/lib/fleet --host pi1 --from-identity ${fixtures}/identity.yaml
            '';
          };
        }
      ];
    };

  testScript = ''
    def flat(text):
        return " ".join(text.split())

    start_all()
    forge.wait_for_unit("sshd.service")
    pi1.wait_for_unit("multi-user.target")
    pi1.wait_for_unit("sshd.service")
    pi1.wait_until_succeeds("test -f /var/lib/fleet/age.key")

    # The forge as the maintainer's machine: the recovery identity and its
    # recipient as fleetmgr setup caches it, support's first key as the
    # default identity, the other keys beside it, pi1's host key known, a
    # signing clone of the secrets repository, and the stand-in inventory.
    forge.succeed(
        "install -o git -m 600 ${fixtures}/recovery.key ${fixtures}/signing /home/git/",
        "install -o git -m 600 ${fixtures}/support /home/git/.ssh/id_ed25519",
        "install -o git -m 644 ${fixtures}/support.pub /home/git/.ssh/id_ed25519.pub",
        "install -o git -m 600 ${fixtures}/pq ${fixtures}/restricted /home/git/",
        "install -o git -m 644 ${fixtures}/pq.pub ${fixtures}/restricted.pub /home/git/",
        "ssh-keyscan -t ed25519 pi1 >> /home/git/.ssh/known_hosts 2>/dev/null",
        "chown git /home/git/.ssh/known_hosts",
        "su git -c 'mkdir -p ~/.local/state/fleet && cp ${fixtures}/recovery.pub ~/.local/state/fleet/recovery.pub'",
        "su git -c 'git clone -q file:///var/lib/forge/secrets.git /home/git/w"
        " && git -C /home/git/w config user.name maintainer"
        " && git -C /home/git/w config user.email maintainer@test"
        " && git -C /home/git/w config gpg.format ssh"
        " && git -C /home/git/w config user.signingKey /home/git/signing"
        " && git -C /home/git/w config commit.gpgSign true"
        " && git -C /home/git/w config gpg.ssh.allowedSignersFile ${fixtures}/allowed_signers'",
        "su git -c 'mkdir -p /home/git/inv && cp ${flakeLock} /home/git/inv/flake.lock'",
        "install -o git -m 644 ${inventoryFlake} /home/git/inv/flake.nix",
    )

    # pi1's configuration repository, with the stand-in configuration in one
    # signed commit, and its checkout at that commit.
    pi1.succeed(
        "readlink -f /run/current-system > /srv/real-system",
        "install -m 600 ${fixtures}/signing /root/signing",
        "git init -q --bare -b main /srv/config.git",
        "mkdir -p /tmp/cfg/system/bin",
        "cp ${standInFlake} /tmp/cfg/flake.nix",
        "cp ${flakeLock} /tmp/cfg/flake.lock",
        "for f in \"$(cat /srv/real-system)\"/*; do [ \"''${f##*/}\" = bin ] || ln -s \"$f\" /tmp/cfg/system/; done",
        "install -m 0755 ${standInSwitch} /tmp/cfg/system/bin/switch-to-configuration",
        "cd /tmp/cfg && git init -q -b main && git add -A"
        " && git -c gpg.format=ssh -c user.signingkey=/root/signing -c commit.gpgsign=true"
        " -c user.name=maintainer -c user.email=maintainer@test commit -q -m stand-in"
        " && git push -q /srv/config.git main",
        "rm -rf /etc/nixos && git clone -q file:///srv/config.git /etc/nixos",
        "git -C /etc/nixos rev-parse HEAD > /var/lib/test-revision",
    )

    def fleetmgr(args, timeout=600):
        # Bounded and printed, so that a step that hangs shows where.
        status, out = forge.execute(
            f"cd /home/git && timeout {timeout} su git -c 'SOPS_AGE_KEY_FILE=/home/git/recovery.key"
            f" fleetmgr {args}' 2>&1"
        )
        print(out)
        return status, out

    def logs_in_with(key):
        # A login as support with that key alone, nothing from the ssh
        # settings or an agent.
        status, out = forge.execute(
            "su git -c 'ssh -F none -o UserKnownHostsFile=/home/git/.ssh/known_hosts -o BatchMode=yes"
            f" -o IdentitiesOnly=yes -o IdentityAgent=none -i {key} support@pi1 sudo -n id -u'"
        )
        return status == 0 and out.strip() == "0"

    def tip():
        return forge.succeed("su git -c 'git -C /var/lib/forge/secrets.git rev-parse host/pi1'").strip()

    common = "--flake /home/git/inv --repo /home/git/w --recovery \"\" --yes"

    with subtest("pi1 syncs, and support logs in with its first key from the secrets"):
        pi1.succeed("systemctl start config-auto-update.service")
        assert logs_in_with("/home/git/.ssh/id_ed25519")
        assert not logs_in_with("/home/git/pq")

    with subtest("add puts a post-quantum key beside the first, and tests it"):
        status, out = fleetmgr(f"support-key add pi1 --key /home/git/pq --kind pq {common}")
        assert status == 0, f"support-key add exited {status}"
        pq = forge.succeed("ssh-keygen -lf /home/git/pq.pub | cut -d' ' -f2").strip()
        assert f"/home/git/pq logs in ({pq}), and sudo gives root" in out, out
        assert logs_in_with("/home/git/pq"), "the post-quantum key does not log in alone"
        assert logs_in_with("/home/git/.ssh/id_ed25519"), "the first key no longer logs in"

    with subtest("a key the host refuses fails add's test, though the ssh settings offer one that gets in"):
        forge.succeed(
            "su git -c 'printf \"Host pi1\\n  IdentityFile ~/.ssh/id_ed25519\\n\" > ~/.ssh/config && chmod 600 ~/.ssh/config'"
        )
        status, out = fleetmgr(f"support-key add pi1 --key /home/git/restricted --kind software --from 203.0.113.7 {common}")
        assert status != 0, "add passed a key the host refuses"
        assert "the host let support in with another key" in flat(out), out
        assert not logs_in_with("/home/git/restricted")
        forge.succeed("rm /home/git/.ssh/config")

    with subtest("remove takes a key out once another lets support in, and checks it is refused"):
        status, out = fleetmgr(f"support-key remove pi1 --key /home/git/restricted.pub --login-key /home/git/pq {common}")
        assert status == 0, f"support-key remove exited {status}"
        assert "the host refuses /home/git/restricted.pub" in out, out
        status, out = fleetmgr(f"support-key remove pi1 --key /home/git/.ssh/id_ed25519.pub --login-key /home/git/pq {common}")
        assert status == 0, f"support-key remove exited {status}"
        assert "the host refuses /home/git/.ssh/id_ed25519.pub" in out, out
        assert not logs_in_with("/home/git/.ssh/id_ed25519"), "the removed key still logs in"
        assert logs_in_with("/home/git/pq"), "the post-quantum key no longer logs in"

    with subtest("remove refuses the last key, and the forge stays as it was"):
        before = tip()
        status, out = fleetmgr(f"support-key remove pi1 --key /home/git/pq.pub --login-key /home/git/pq {common}")
        assert status != 0 and "is the key to remove" in flat(out), out
        # The usual login gets in with the post-quantum key, the one to remove.
        forge.succeed(
            "install -o git -m 600 /home/git/pq /home/git/.ssh/id_mldsa44_ed25519",
            "install -o git -m 644 /home/git/pq.pub /home/git/.ssh/id_mldsa44_ed25519.pub",
        )
        status, out = fleetmgr(f"support-key remove pi1 --key /home/git/pq.pub {common}")
        assert status != 0 and "the only key that let support in is the one to remove" in flat(out), out
        assert tip() == before, "a refused removal changed the forge"
        assert logs_in_with("/home/git/pq")
  '';
}
