# tests/fleet/host on the unstable branch, for the mkhost-channel check. Not
# under hosts/, so it is never a flake output.
{ ... }:
{
  nixpkgs.hostPlatform = "x86_64-linux";

  conf = {
    role = "minimal";
    machineType = "vm";
    host.name = "checkout";
    host.channel = "unstable";

    users.accounts.bob = {
      fullName = "Bob";
      privileged = false;
    };
  };
}
