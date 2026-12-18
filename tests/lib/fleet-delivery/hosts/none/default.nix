{ ... }:
{
  nixpkgs.hostPlatform = "x86_64-linux";
  conf = {
    role = "minimal";
    machineType = "vm";
    host.name = "none";
  };

}
