# Test of `fleetmgr signing-key add`, `use` and `remove` on a running host
# whose sync checks each commit it fetches against the signers file of the
# configuration it runs. One node, `pi1`, built from
# tests/fleet/signing-keys-host, is both the host and the maintainer's
# machine: root there keeps the inventory checkout and runs fleetmgr, and logs
# in as support to read what pi1 runs. The checks:
# - add puts a post-quantum key (ML-DSA-44 with Ed25519) beside the old key
#   in the inventory's list, in a commit signed with the old key, pushes it,
#   and updates the maintainer's copy of the inventory's keys; the checkout
#   keeps signing with the old key;
# - until pi1 runs that commit, use refuses and changes nothing, and pi1
#   refuses a commit signed with the new key, which is why use waits;
# - once pi1 has synced, use passes and the checkout signs with the new key,
#   and pi1 takes a commit signed with it: the host checks a post-quantum
#   signature;
# - remove refuses the key the checkout signs with, and takes the old key out
#   in a commit signed with the new one; once pi1 has synced, it refuses a
#   commit signed with the old key; the last key is never removed.
# fleet-manager's list is not covered here: its checkout must fetch from
# fleet-manager's address. The Go tests cover it, and hostBranches.
# The VM cannot evaluate a real configuration, so the inventory is a stand-in
# flake whose one host reads the inventory's fleet/allowed_signers, and whose
# system's activation is the real system's. That activation also takes the
# stand-in's list as the signers file the sync checks, and its commit as the
# revision pi1 runs, as a real switch does.
# Run it with `nix build .#checks.x86_64-linux.fleet-signing-keys`.
{
  pkgs,
  inputs,
  self,
}:
let
  lib = pkgs.lib;
  keys = import (pkgs.path + "/nixos/tests/ssh-keys.nix") pkgs;
  mkHost = import ../lib/mkHost.nix { inherit inputs; };
  hostNode = mkHost.modulesFor {
    hostName = "pi1";
    hostDir = ./signing-keys-host;
  };

  fixtures =
    pkgs.runCommand "fleet-signing-keys-fixtures" { nativeBuildInputs = [ pkgs.openssh ]; }
      ''
        mkdir "$out"
        ssh-keygen -q -t ed25519 -N "" -C "old@test" -f "$out/old"
        ssh-keygen -q -t mldsa44-ed25519 -N "" -C "pq@test" -f "$out/pq"
        echo "maintainer@test namespaces=\"git\" $(cut -d' ' -f1,2 "$out/old.pub")" > "$out/allowed_signers"
        echo "pq@test namespaces=\"git\" $(cut -d' ' -f1,2 "$out/pq.pub")" > "$out/pq_signers"
      '';

  # The lock file of a flake with no inputs, so that nix writes none.
  flakeLock = pkgs.writeText "flake.lock" ''{"nodes":{"root":{}},"root":"root","version":7}'';

  # The inventory, as fleetmgr and pi1's sync read it: hosts fetch main, and
  # pi1 checks commits against the inventory's list. Its system is the whole
  # stand-in, which the test fills with the real system's files: every commit
  # is another system, which the sync switches to, and the activation finds
  # the list beside it.
  standInFlake = pkgs.writeText "flake.nix" ''
    {
      outputs = _: {
        fleetLayout = {
          hosts = "hosts";
          hostBranches = false;
          users = null;
          shared = [ ];
        };
        nixosConfigurations.pi1.config = {
          system.build = {
            toplevel = ./.;
            nixos-rebuild = ./.;
          };
          conf.fleet.signing.allowedSignersFile = ./fleet/allowed_signers;
        };
      };
    }
  '';
  # Activates the real system (whose path the test puts in /srv/real-system),
  # takes the stand-in's list as the signers file and its commit as the
  # revision, and points /run/current-system at itself, so the next sync
  # finds it running.
  standInSwitch = pkgs.writeScript "switch-to-configuration" ''
    #!/bin/sh
    c=${pkgs.coreutils}/bin
    here=$("$c/dirname" "$("$c/dirname" "$("$c/readlink" -f "$0")")")
    case "$1" in test|switch) ;; *) exit 0 ;; esac
    "$("$c/cat" /srv/real-system)/bin/switch-to-configuration" test || exit
    "$c/cp" "$here/fleet/allowed_signers" /var/lib/test-signers || exit
    ${lib.getExe pkgs.git} -C /etc/nixos rev-parse HEAD > /var/lib/test-revision || exit
    "$c/ln" -sfn "$here" /run/current-system
  '';
in
pkgs.testers.runNixOSTest {
  name = "fleet-signing-keys";

  node.specialArgs = hostNode.specialArgs;
  node.pkgsReadOnly = false;
  # The test network has a fixed address and no DHCP; NetworkManager, which
  # fleet hosts run, would otherwise try DHCP on it and take it down.
  defaults.networking.networkmanager.unmanaged = [ "eth1" ];

  nodes.pi1 = {
    imports = hostNode.modules ++ [
      {
        boot.loader.systemd-boot.enable = lib.mkForce false;
        boot.loader.grub.enable = lib.mkForce false;
        # The sync activates the system, which tests leave out by default.
        system.switch.enable = true;

        conf.fleet = {
          repo.url = "file:///srv/inventory.git";
          # A file the stand-in's activation writes, as a switch to a new
          # configuration brings its own list.
          signing.allowedSignersFile = "/var/lib/test-signers";
          support = {
            enable = true;
            sshKeys = [ keys.snakeOilEd25519PublicKey ];
          };
          # The test starts every sync.
          autoUpdate.dates = null;
        };
        # The test makes the checkout itself.
        systemd.services.fleetmgr-bootstrap.enable = false;
        # The revision the stand-in's activation writes: every activation
        # would put a file written in /etc back.
        environment.etc."org/revision".source = lib.mkForce "/var/lib/test-revision";
        environment.systemPackages = [
          pkgs.git
          self.packages.${pkgs.stdenv.hostPlatform.system}.fleetmgr
        ];
      }
    ];
  };

  testScript = ''
    def flat(text):
        return " ".join(text.split())

    copy = "/root/.local/state/fleet/repos/file/srv/inventory/allowed_signers"

    pi1.wait_for_unit("multi-user.target")
    pi1.wait_for_unit("sshd.service")

    # The maintainer: both keys, a login as support, and the inventory
    # checkout, signing with the old key, its one commit pushed; the copy of
    # the inventory's keys fleetmgr checks against, with the old key; and
    # pi1's checkout, running the system it booted with the old key's list.
    pi1.succeed(
        "readlink -f /run/current-system > /srv/real-system",
        "install -m 644 ${fixtures}/allowed_signers /var/lib/test-signers",
        "install -m 600 ${fixtures}/old ${fixtures}/pq /root/",
        "install -m 644 ${fixtures}/old.pub ${fixtures}/pq.pub /root/",
        "install -D -m 600 ${keys.snakeOilEd25519PrivateKey} /root/.ssh/id_ed25519",
        "ssh-keyscan -t ed25519 pi1 > /root/.ssh/known_hosts 2>/dev/null",
        "install -D -m 644 ${fixtures}/allowed_signers " + copy,
        "git init -q --bare -b main /srv/inventory.git",
        "mkdir -p /root/inv/bin /root/inv/fleet",
        "cp ${standInFlake} /root/inv/flake.nix",
        "cp ${flakeLock} /root/inv/flake.lock",
        "cp ${fixtures}/allowed_signers /root/inv/fleet/allowed_signers",
        "for f in \"$(cat /srv/real-system)\"/*; do [ \"''${f##*/}\" = bin ] || ln -s \"$f\" /root/inv/; done",
        "install -m 0755 ${standInSwitch} /root/inv/bin/switch-to-configuration",
        "cd /root/inv && git init -q -b main"
        " && git remote add origin file:///srv/inventory.git"
        " && git config user.name maintainer && git config user.email maintainer@test"
        " && git config gpg.format ssh && git config user.signingKey /root/old.pub"
        " && git config commit.gpgSign true && git config gpg.ssh.allowedSignersFile " + copy +
        " && git add -A && git commit -q -m stand-in && git push -q origin main",
        "rm -rf /etc/nixos && git clone -q file:///srv/inventory.git /etc/nixos",
    )

    def fleetmgr(args, timeout=600):
        # Bounded and printed, so that a step that hangs shows where.
        status, out = pi1.execute(f"cd /root && HOME=/root timeout {timeout} fleetmgr {args} --yes 2>&1")
        print(out)
        return status, out

    def sync():
        return pi1.execute("systemctl start config-auto-update.service")[0] == 0

    def runs():
        return pi1.succeed("cat /etc/org/revision").strip()

    def main():
        return pi1.succeed("git -C /srv/inventory.git rev-parse main").strip()

    def lists(path, key):
        return pi1.execute(f"grep -qF \"$(cut -d' ' -f2 /root/{key}.pub)\" {path}")[0] == 0

    def signing_key():
        return pi1.succeed("git -C /root/inv config user.signingKey").strip()

    def push_signed_with(key, n):
        # A commit on main signed with the key, from a clone of its own, so
        # the inventory checkout stays as fleetmgr left it.
        pi1.succeed(
            "rm -rf /tmp/w && git clone -q file:///srv/inventory.git /tmp/w",
            f"echo {n} > /tmp/w/n && git -C /tmp/w add n",
            f"git -C /tmp/w -c gpg.format=ssh -c user.signingKey=/root/{key}.pub -c commit.gpgSign=true"
            f" -c user.name=maintainer -c user.email=maintainer@test commit -q -m 'commit {n}'",
            "git -C /tmp/w push -q origin HEAD:main",
        )
        return main()

    def refused(commit, before):
        # pi1 refuses the commit and keeps running what it ran.
        assert not sync(), f"pi1 took {commit}"
        status = pi1.succeed("cat /var/lib/fleet-sync/status")
        assert "kind=signature" in status and f"commit={commit}" in status, status
        assert runs() == before, f"pi1 runs {runs()}, not {before}"

    add = "signing-key add --flake /root/inv --key /root/pq --kind pq --label pq@test"
    use = "signing-key use --flake /root/inv --key /root/pq"

    with subtest("pi1 runs the first commit, signed with the old key"):
        assert sync(), "the first sync failed"
        first = main()
        assert runs() == first, f"pi1 runs {runs()}, not {first}"

    with subtest("add trusts the post-quantum key beside the old one, in a commit signed with the old key"):
        status, out = fleetmgr(add)
        assert status == 0, f"signing-key add exited {status}"
        assert "each host that checks signatures reads the inventory's list (1)" in flat(out), out
        added = main()
        assert added != first, "nothing was pushed"
        pi1.succeed(f"git -C /root/inv -c gpg.ssh.allowedSignersFile=${fixtures}/allowed_signers verify-commit {added}")
        for path in ["/root/inv/fleet/allowed_signers", copy]:
            assert lists(path, "old") and lists(path, "pq"), path
        assert signing_key() == "/root/old.pub", signing_key()
        # Run again, it changes nothing.
        status, out = fleetmgr(add)
        assert status == 0 and "the inventory's list has the key already" in out, out
        assert main() == added, "a second add pushed again"

    with subtest("until pi1 runs it, use refuses, and pi1 refuses a commit signed with the new key"):
        status, out = fleetmgr(use)
        assert status != 0, "use passed while pi1 runs the old list"
        assert f"pi1 runs {first[:12]}, whose list does not have the key yet" in flat(out), out
        assert signing_key() == "/root/old.pub", signing_key()
        early = push_signed_with("pq", 1)
        refused(early, first)
        pi1.succeed(f"git -C /srv/inventory.git update-ref refs/heads/main {added}")

    with subtest("once pi1 runs the new list, use signs with the key, and pi1 takes its commits"):
        assert sync(), "pi1 did not take the commit that adds the key"
        assert runs() == added, f"pi1 runs {runs()}, not {added}"
        assert lists("/var/lib/test-signers", "pq")
        status, out = fleetmgr(use)
        assert status == 0, f"signing-key use exited {status}"
        assert f"pi1 runs {added[:12]}, whose list has the key" in flat(out), out
        assert signing_key() == "/root/pq.pub", signing_key()
        pi1.succeed(
            "echo 2 > /root/inv/n && git -C /root/inv add n && git -C /root/inv commit -q -m 'commit 2'",
            "git -C /root/inv push -q origin HEAD:main",
            "git -C /root/inv -c gpg.ssh.allowedSignersFile=${fixtures}/pq_signers verify-commit HEAD",
        )
        signed = main()
        assert sync(), "pi1 refused a commit signed with the post-quantum key"
        assert runs() == signed, f"pi1 runs {runs()}, not {signed}"

    with subtest("remove refuses the key in use, and takes the old key out"):
        status, out = fleetmgr("signing-key remove --flake /root/inv --key /root/pq.pub")
        assert status != 0 and "/root/inv signs with it" in flat(out), out
        assert main() == signed, "a refused removal pushed"
        status, out = fleetmgr("signing-key remove --flake /root/inv --key /root/old.pub")
        assert status == 0, f"signing-key remove exited {status}"
        removed = main()
        pi1.succeed(f"git -C /root/inv -c gpg.ssh.allowedSignersFile=${fixtures}/pq_signers verify-commit {removed}")
        for path in ["/root/inv/fleet/allowed_signers", copy]:
            assert lists(path, "pq") and not lists(path, "old"), path

    with subtest("pi1 takes the list without the old key, then refuses the old key's commits"):
        assert sync(), "pi1 did not take the commit that removes the old key"
        assert runs() == removed, f"pi1 runs {runs()}, not {removed}"
        assert not lists("/var/lib/test-signers", "old")
        late = push_signed_with("old", 3)
        refused(late, removed)
        pi1.succeed(f"git -C /srv/inventory.git update-ref refs/heads/main {removed}")

    with subtest("the last key is never removed"):
        status, out = fleetmgr("signing-key remove --flake /root/inv --key /root/pq.pub")
        assert status != 0 and "it is the last key of the inventory's list" in flat(out), out
        assert main() == removed, "a refused removal pushed"
  '';
}
