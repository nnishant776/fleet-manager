# Test of `fleetmgr host rekey` and `fleetmgr secrets user-remove` on a running
# host enrolled with a classic age key, whose logins come only from its
# secrets, as a Pi host's do. A `forge` node serves the secrets repository over
# SSH and plays the maintainer's machine; `pi1` is built from
# tests/fleet/rekey-host. The checks:
# - a first run of host rekey makes the new key on the host, beside the old
#   one, re-encrypts and commits, and stops when the push fails; support
#   still logs in, and after a reboot too, with the files still sealed to the
#   old key;
# - once that commit reaches the forge and pi1 syncs, pi1 starts with the
#   re-encrypted files, and its sync keeps the snapshot before them, which
#   only the old key opens, as a way back: rekey --finish refuses, and the
#   old key stays;
# - a second run carries on from there: the host syncs again, which drops
#   that snapshot, the new key alone must open every file, and only then is
#   the old key dropped; support logs in after each step and after another
#   reboot, and host check notes the classic key that is left, the recovery
#   key;
# - user-remove refuses support's file, a file the host's definition still
#   declares secrets from, and a file the system pi1 runs still decrypts
#   secrets from; it removes a file nothing needs, and the host syncs without
#   it and support still logs in.
# The VM cannot evaluate a real configuration, so a stand-in flake, pi1's
# configuration repository, describes a system whose activation is the real
# system's: the sync then decrypts the secrets for real. Another stand-in, the
# maintainer's inventory, says what user-remove reads of pi1's definition.
# Run it with `nix build .#checks.x86_64-linux.fleet-host-rekey`.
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
    hostDir = ./rekey-host;
  };

  fixtures =
    pkgs.runCommand "fleet-rekey-fixtures"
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
        # Classic keys, as hosts and maintainers had before keys were made
        # post-quantum: the maintainer's recovery identity and pi1's own.
        age-keygen -pq=false -o "$out/recovery.key" 2>/dev/null
        age-keygen -y "$out/recovery.key" > "$out/recovery.pub"
        age-keygen -pq=false -o "$out/host.key" 2>/dev/null
        age-keygen -y "$out/host.key" > "$out/host.pub"
        for key in signing support admin secrets_deploy config_deploy; do
          ssh-keygen -q -t ed25519 -N "" -C "$key@test" -f "$out/$key"
        done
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

        # The secrets repository with pi1 enrolled: its branch holds its own file,
        # the files of support, admin and an account it no longer has, all
        # encrypted to its classic key and the recovery key, and the enrollment
        # record, with the deploy keys as init writes them.
        git init -q --bare -b main "$out/secrets.git"
        git init -q -b main "$TMPDIR/secrets"
        (
          cd "$TMPDIR/secrets"
          echo "# Secrets" > README.md
          git add -A
          signed_git commit -q -m "fleetmgr-secrets, empty"
          git push -q "$out/secrets.git" main
          git switch -q --orphan host/pi1
          mkdir -p hosts users/support users/admin users/olduser
          echo 'note: before the move' > hosts/pi1.yaml
          { echo "authorized_keys: |"; sed 's/^/  /' "$out/support.pub"; } > users/support/pi1.yaml
          {
            echo "authorized_keys: |"; sed 's/^/  /' "$out/admin.pub"
            echo "sudo_keys: |"; sed 's/^/  /' "$out/admin.pub"
          } > users/admin/pi1.yaml
          echo 'note: an account pi1 no longer has' > users/olduser/pi1.yaml
          for f in hosts/pi1.yaml users/*/pi1.yaml; do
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

  # pi1's definition as user-remove reads it on the maintainer's machine:
  # support's keys come from its secrets, and it declares support's file,
  # and olduser's while `declares` says so. Admin's secrets are left out, as
  # if its account had just been taken out of the definition: what the host
  # runs still decrypts them.
  inventoryFlake =
    declares:
    pkgs.writeText "flake.nix" ''
      {
        outputs = _: {
          nixosConfigurations.pi1.config = {
            conf.fleet.support = { user = "support"; keysFromSecrets = true; };
            sops.secrets = {
              "users/support/authorized_keys" = { sopsFile = "/var/lib/fleet/secrets/users/support/pi1.yaml"; key = "authorized_keys"; };
              ${lib.optionalString declares ''"users/olduser/authorized_keys" = { sopsFile = "/var/lib/fleet/secrets/users/olduser/pi1.yaml"; key = "authorized_keys"; };''}
            };
          };
        };
      }
    '';
in
pkgs.testers.runNixOSTest {
  name = "fleet-host-rekey";

  node.specialArgs = hostNode.specialArgs;
  node.pkgsReadOnly = false;
  # The test network has a fixed address and no DHCP; NetworkManager, which
  # fleet hosts run, would otherwise try DHCP on it and take it down.
  defaults.networking.networkmanager.unmanaged = [ "eth1" ];

  nodes.forge = { pkgs, ... }: {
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

  nodes.pi1 = { config, ... }: {
    imports = hostNode.modules ++ [
      {
        boot.loader.systemd-boot.enable = lib.mkForce false;
        boot.loader.grub.enable = lib.mkForce false;
        # The sync activates the system, which tests leave out by default.
        system.switch.enable = true;
        # What the test adds to the store, the stand-in system the sync
        # switches to among it, is still there after a reboot.
        virtualisation.writableStoreUseTmpfs = false;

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
        # The revision of the stand-in configuration, which the test writes: host
        # check compares it with the checkout, and every activation would put a
        # file written in /etc back.
        environment.etc."org/revision".source = lib.mkForce "/var/lib/test-revision";
        environment.systemPackages = [ pkgs.git ];

        # Stands in for os-install's identity step: pi1's classic identity.
        systemd.services.rekey-test-seed = {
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
    # recipient as fleetmgr setup caches it, support's key to log in with,
    # pi1's host key known, a signing clone of the secrets repository, and a
    # directory for the stand-in inventory.
    forge.succeed(
        "install -o git -m 600 ${fixtures}/recovery.key ${fixtures}/signing /home/git/",
        "install -o git -m 600 ${fixtures}/support /home/git/.ssh/id_ed25519",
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

    def sync_pi1():
        status, _ = pi1.execute("systemctl start config-auto-update.service")
        log = pi1.succeed("journalctl -u config-auto-update -n 60 --no-pager -o cat")
        assert status == 0, f"the sync failed:\n{log}"

    def fleetmgr(args, timeout=900):
        # Bounded and printed, so that a step that hangs shows where.
        status, out = forge.execute(
            f"cd /home/git && timeout {timeout} su git -c 'SOPS_AGE_KEY_FILE=/home/git/recovery.key"
            f" fleetmgr {args}' 2>&1"
        )
        print(out)
        return status, out

    def support_logs_in():
        out = forge.succeed(
            "su git -c 'ssh -o BatchMode=yes -o ConnectTimeout=10 -o ControlPath=none support@pi1 sudo -n id -u'"
        ).strip()
        assert out == "0", f"support's sudo gave {out!r}"
        pi1.succeed("test -s /run/secrets/users/support/authorized_keys")

    def keys_on_pi1():
        # The kind of each key in age.key, in order.
        return pi1.succeed(
            "sed -n 's/^\\(AGE-SECRET-KEY-\\(PQ-\\)\\{0,1\\}\\).*/\\1/p' /var/lib/fleet/age.key"
        ).split()

    def status_on_pi1():
        return pi1.succeed("fleetmgr-secrets-sync rekey --state /var/lib/fleet --host pi1 --status")

    def tip():
        return forge.succeed("su git -c 'git -C /var/lib/forge/secrets.git rev-parse host/pi1'").strip()

    def reboot():
        pi1.shutdown()
        pi1.start()
        pi1.wait_for_unit("multi-user.target")
        pi1.wait_for_unit("sshd.service")

    rekey = "host rekey pi1 --flake /var/empty --repo /home/git/w --recovery \"\" --yes"
    old = pi1.succeed("cat ${fixtures}/host.pub").strip()

    with subtest("pi1 syncs with its classic key, and support logs in with the key from its secrets"):
        sync_pi1()
        assert keys_on_pi1() == ["AGE-SECRET-KEY-"], keys_on_pi1()
        support_logs_in()

    with subtest("a first run that cannot push leaves pi1 with both keys, and every login working"):
        forge.succeed(
            "mkdir -p /var/lib/forge/secrets.git/hooks",
            "printf '#!/bin/sh\\necho the forge takes no pushes now >&2\\nexit 1\\n' > /var/lib/forge/secrets.git/hooks/pre-receive",
            "chmod 755 /var/lib/forge/secrets.git/hooks/pre-receive",
        )
        before = tip()
        status, out = fleetmgr(rekey)
        assert status != 0, "the run went on although the push failed"
        for want in ["the new key is on pi1, before the old one", "committed: host-rekey: pi1",
                     "Push the branches", "carries on from here"]:
            assert want in out, f"output lacks {want!r}"
        assert "the old key is gone" not in out
        assert tip() == before, "the forge took a push"
        assert keys_on_pi1() == ["AGE-SECRET-KEY-PQ-", "AGE-SECRET-KEY-"], keys_on_pi1()
        assert "move pending" in status_on_pi1(), status_on_pi1()
        pi1.succeed("test -f /var/lib/fleet/age.key.old")
        support_logs_in()

    with subtest("pi1 boots in the middle of the move, and support still logs in"):
        reboot()
        support_logs_in()
        assert keys_on_pi1() == ["AGE-SECRET-KEY-PQ-", "AGE-SECRET-KEY-"], keys_on_pi1()

    with subtest("the old key stays while pi1 keeps a snapshot that only the old key opens"):
        # The commit the first run made reaches the forge, and pi1 syncs once:
        # it starts with the re-encrypted files, and its sync keeps the
        # snapshot it had, sealed to the old key alone, to go back to.
        kept = pi1.succeed("readlink /var/lib/fleet/secrets").strip().removeprefix("snapshots/")
        forge.succeed(
            "rm /var/lib/forge/secrets.git/hooks/pre-receive",
            "su git -c 'git -C /home/git/w push -q origin host/pi1'",
        )
        sync_pi1()
        st = status_on_pi1()
        assert "file hosts/pi1.yaml all=ok first=ok" in st and f"kept {kept} first=fail" in st, st
        status, out = pi1.execute("fleetmgr-secrets-sync rekey --state /var/lib/fleet --host pi1 --finish 2>&1")
        assert status == 17, f"rekey --finish exited {status}: {out}"
        assert "keeps these snapshots as a way back" in flat(out) and kept in out, out
        assert keys_on_pi1() == ["AGE-SECRET-KEY-PQ-", "AGE-SECRET-KEY-"], keys_on_pi1()
        pi1.succeed("test -f /var/lib/fleet/age.key.old")
        support_logs_in()

    with subtest("a second run carries on, and drops the old key only once the new one opens every snapshot"):
        status, out = fleetmgr(rekey)
        assert status == 0, f"fleetmgr host rekey exited {status}"
        for want in ["this run carries on from there", "keeps no snapshot that needs the old key",
                     "the old key is gone from pi1", "holds one key, its new post-quantum one"]:
            assert want in out, f"output lacks {want!r}"
        assert keys_on_pi1() == ["AGE-SECRET-KEY-PQ-"], keys_on_pi1()
        pi1.fail(f"test -e /var/lib/fleet/snapshots/{kept}")
        pi1.fail("test -e /var/lib/fleet/age.key.old")
        st = status_on_pi1()
        assert "move none" in st and "key post-quantum" in st, st
        new = [l.split(" ", 1)[1] for l in st.splitlines() if l.startswith("recipient ")][0]
        assert new.startswith("age1pq1"), new
        # Every file of pi1 on the forge is encrypted to the new key, and none to the old.
        for f in ["hosts/pi1.yaml", "users/support/pi1.yaml", "users/admin/pi1.yaml", "users/olduser/pi1.yaml"]:
            doc = forge.succeed(f"su git -c 'git -C /var/lib/forge/secrets.git show host/pi1:{f}'")
            assert new in doc and old not in doc, f"{f} is not encrypted to the new key alone"
        forge.succeed(
            "su git -c 'git -C /var/lib/forge/secrets.git -c gpg.ssh.allowedSignersFile=${fixtures}/allowed_signers"
            " verify-commit host/pi1'"
        )
        support_logs_in()

    with subtest("pi1 boots with the new key alone, and host check notes the classic key left"):
        reboot()
        support_logs_in()
        status, out = fleetmgr("host check pi1 --flake /var/empty")
        assert status == 0, f"fleetmgr host check exited {status}"
        assert "your recovery key, which is classic" in flat(out) and "is named by 4 files" in flat(out), out
        assert "the host's own key, which is classic" not in flat(out), out

    def user_remove(user):
        return fleetmgr(f"secrets user-remove {user} pi1 --flake /home/git/inv --repo /home/git/w --yes", timeout=300)

    def inventory(declares):
        forge.succeed(f"install -o git -m 644 {declares} /home/git/inv/flake.nix")

    with subtest("user-remove refuses every file something still needs"):
        before = tip()
        inventory("${inventoryFlake true}")
        status, out = user_remove("support")
        assert status != 0 and "lock support out" in flat(out), out
        status, out = user_remove("olduser")
        assert status != 0 and "still declares secrets from users/olduser/pi1.yaml" in flat(out), out
        # The definition no longer declares admin's secrets, but the system pi1
        # runs still decrypts them.
        inventory("${inventoryFlake false}")
        status, out = user_remove("admin")
        assert status != 0 and "Check what pi1 runs" in out and "secrets from users/admin/pi1.yaml. Once its definition" in flat(out), out
        assert tip() == before, "a refused removal changed the forge"

    with subtest("user-remove removes a file nothing needs, and pi1 syncs without it"):
        status, out = user_remove("olduser")
        assert status == 0, f"fleetmgr secrets user-remove exited {status}"
        assert "committed: user-remove: olduser on pi1" in out, out
        forge.fail("su git -c 'git -C /var/lib/forge/secrets.git cat-file -e host/pi1:users/olduser/pi1.yaml'")
        forge.succeed("su git -c 'git -C /var/lib/forge/secrets.git cat-file -e host/pi1:users/admin/pi1.yaml'")
        sync_pi1()
        pi1.fail("test -e /var/lib/fleet/secrets/users/olduser/pi1.yaml")
        pi1.succeed("test -f /var/lib/fleet/secrets/users/support/pi1.yaml")
        support_logs_in()
  '';
}
