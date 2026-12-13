# What the install test's inventory adds to each of its hosts, so that the
# host, installed and booted from its own disk, runs as a node of the test:
# the test driver's shell, QEMU's virtio drivers, and an address on the test
# network, with the forge's name. The host's own folder stays as fleetmgr host
# new writes it. The test builds the installer with the same module, so the
# system it installs is the one the installer holds.
{
  forge,
  address,
  address6,
}:
{ lib, modulesPath, ... }:
{
  imports = [
    (modulesPath + "/testing/test-instrumentation.nix")
    (modulesPath + "/profiles/qemu-guest.nix")
  ];

  # The test network has no DHCP. The other nodes know the host by both
  # addresses, and ssh tries the IPv6 one first.
  networking.interfaces.eth1.ipv4.addresses = [
    {
      inherit address;
      prefixLength = 24;
    }
  ];
  networking.interfaces.eth1.ipv6.addresses = [
    {
      address = address6;
      prefixLength = 64;
    }
  ];
  networking.hosts.${forge} = [ "forge" ];

  # The test driver gives root an empty password for the console; the
  # fleet's root stays locked, and the driver needs no password.
  users.users.root.hashedPasswordFile = lib.mkForce null;
}
