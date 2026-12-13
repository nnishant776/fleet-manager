# Test conf.fleet.killUserProcesses: what an account leaves running ends when
# it logs out, and only an administrator can turn lingering on. The machine
# boots with it off, and switches to a specialisation with it on, so the test
# shows the change, and that a switch brings it in with no reboot.
# - Off: a process bob leaves behind outlives his SSH session, and he can
#   turn lingering on for himself, as systemd allows anyone.
# - On, after the switch: bob's and ann's leftovers end with their sessions,
#   support's does not; bob cannot turn lingering on, ann can, and support
#   grants it to bob with sudo.
# - A second machine, with it on and no polkit: bob is refused there too.
# - Which hosts get it when nothing sets it is checked at evaluation, below.
# Run it with `nix build .#checks.x86_64-linux.fleet-logout`.
{ pkgs, inputs }:
let
  lib = pkgs.lib;
  mkHost = import ../../lib/mkHost.nix { inherit inputs; };
  hostNode = mkHost.modulesFor {
    hostName = "checkout";
    hostDir = ./host;
  };
  keys = import (pkgs.path + "/nixos/tests/ssh-keys.nix") pkgs;

  # The default: on where the fleet manages the host, not on a personal one,
  # and an explicit value wins.
  host = mkHost {
    hostName = "checkout";
    hostDir = ./host;
  };
  kill =
    modules:
    (host.extendModules { inherit modules; }).config.services.logind.settings.Login.KillUserProcesses;
  managed = {
    conf.fleet.repo.url = "https://example.org/fleet.git";
  };
  defaults =
    assert !(kill [ ]);
    assert kill [ managed ];
    assert
      !(kill [
        managed
        { conf.fleet.personal.enable = true; }
      ]);
    assert
      !(kill [
        managed
        { conf.fleet.killUserProcesses = false; }
      ]);
    assert kill [ { conf.fleet.killUserProcesses = true; } ];
    true;

  machine = extra: {
    imports = hostNode.modules ++ [
      {
        # No ESP and no bootable disk in the test VM.
        boot.loader.systemd-boot.enable = lib.mkForce false;
        boot.loader.grub.enable = lib.mkForce false;

        conf.fleet.support = {
          enable = true;
          sshKeys = [ keys.snakeOilEd25519PublicKey ];
        };
        # bob is ordinary; sshd admits only ssh-users, which privileged
        # accounts get by themselves.
        conf.users.accounts.bob = {
          sshKeys = [ keys.snakeOilEd25519PublicKey ];
          groups = [ "ssh-users" ];
        };
        conf.users.accounts.ann = {
          fullName = "Ann";
          privileged = true;
          sshKeys = [ keys.snakeOilEd25519PublicKey ];
        };
      }
      extra
    ];
  };
in
assert defaults;
pkgs.testers.runNixOSTest {
  name = "fleet-logout";

  # As in tests/secrets/vm-test.nix: the host modules take flakeLib as a
  # module argument, and set nixpkgs.config themselves.
  node.specialArgs = hostNode.specialArgs;
  node.pkgsReadOnly = false;
  # See tests/fleet/safe-directory.nix: NetworkManager leaves the test
  # network's interface alone.
  defaults.networking.networkmanager.unmanaged = [ "eth1" ];

  nodes.checkout = machine {
    conf.fleet.killUserProcesses = false;
    specialisation.managed.configuration.conf.fleet.killUserProcesses = lib.mkForce true;
  };

  nodes.nopolkit = machine {
    conf.fleet.killUserProcesses = true;
    security.polkit.enable = lib.mkForce false;
  };

  testScript = ''
    ssh = "ssh -n -i /root/key -o StrictHostKeyChecking=no -o UserKnownHostsFile=/dev/null -o BatchMode=yes"

    def prepare(m):
        m.wait_for_unit("multi-user.target")
        m.wait_for_unit("sshd.service")
        m.succeed("install -m 0600 ${keys.snakeOilEd25519PrivateKey} /root/key")

    # Starts a process that leaves the session's terminal behind, as nohup or
    # a detached tmux does, and logs out.
    def leave_running(m, user, seconds):
        m.succeed(f"{ssh} {user}@localhost 'setsid -f sleep {seconds} </dev/null >/dev/null 2>&1'")

    def running(m, user, seconds):
        return m.execute(f"pgrep -u {user} -xf 'sleep {seconds}'")[0] == 0

    # The login is over: each of the account's login sessions has gone, or
    # is closing, which is when logind would stop what is left in it. Its
    # systemd has a session of its own (class manager), which stays.
    def no_session(m, user):
        m.wait_until_succeeds(
            f"for s in $(loginctl show-user {user} -p Sessions --value 2>/dev/null); do"
            f" [ \"$(loginctl show-session $s -p Class --value)\" != user ]"
            f" || [ \"$(loginctl show-session $s -p State --value)\" = closing ] || exit 1; done"
        )

    start_all()
    prepare(checkout)
    prepare(nopolkit)

    with subtest("off: a leftover outlives its session, and anyone can linger"):
        leave_running(checkout, "bob", 1001)
        no_session(checkout, "bob")
        assert running(checkout, "bob", 1001), "bob's process ended with it off"
        checkout.succeed(f"{ssh} bob@localhost loginctl enable-linger")
        checkout.succeed("test -e /var/lib/systemd/linger/bob")
        checkout.succeed(f"{ssh} bob@localhost loginctl disable-linger")
        checkout.succeed("pkill -u bob -xf 'sleep 1001'")

    with subtest("the switch turns it on, with no reboot"):
        checkout.succeed("/run/current-system/specialisation/managed/bin/switch-to-configuration test")
        checkout.succeed("grep -qx 'KillUserProcesses=true' /etc/systemd/logind.conf")
        checkout.succeed("grep -qx 'KillExcludeUsers=root support' /etc/systemd/logind.conf")

    with subtest("on: leftovers end with their session, except support's"):
        leave_running(checkout, "bob", 1002)
        leave_running(checkout, "ann", 1003)
        leave_running(checkout, "support", 1004)
        checkout.wait_until_fails("pgrep -u bob -xf 'sleep 1002'")
        checkout.wait_until_fails("pgrep -u ann -xf 'sleep 1003'")
        no_session(checkout, "support")
        assert running(checkout, "support", 1004), "support's process ended"

    with subtest("on: only an administrator lingers, or grants it"):
        checkout.fail(f"{ssh} bob@localhost loginctl enable-linger")
        checkout.fail("test -e /var/lib/systemd/linger/bob")
        checkout.succeed(f"{ssh} ann@localhost loginctl enable-linger")
        checkout.succeed("test -e /var/lib/systemd/linger/ann")
        checkout.succeed(f"{ssh} support@localhost sudo loginctl enable-linger bob")
        checkout.succeed("test -e /var/lib/systemd/linger/bob")

    with subtest("no polkit: bob is refused all the same"):
        nopolkit.succeed("grep -qx 'KillUserProcesses=true' /etc/systemd/logind.conf")
        nopolkit.fail(f"{ssh} bob@localhost loginctl enable-linger")
        nopolkit.fail("test -e /var/lib/systemd/linger/bob")
        leave_running(nopolkit, "bob", 1005)
        nopolkit.wait_until_fails("pgrep -u bob -xf 'sleep 1005'")
  '';
}
