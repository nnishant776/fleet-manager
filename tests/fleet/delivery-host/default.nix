# The machine in tests/fleet/delivery.nix: a fleet host with secrets that
# syncs from a forge on its own disk, and from the registry in its `delivery`
# specialisation. The repositories, the keys and the registry come from the
# test. Not under hosts/, so it is never a flake output.
{ ... }:
{
  nixpkgs.hostPlatform = "x86_64-linux";

  conf = {
    role = "minimal";
    machineType = "vm";
    host.name = "laptop3";
  };
}
