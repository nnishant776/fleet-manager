{ ... }:
{
  nixpkgs.hostPlatform = "x86_64-linux";
  conf = {
    role = "minimal";
    machineType = "vm";
    host.name = "inherits";
  };
  conf.fleet.delivery.id = "0123456789abcdef0123456789abcdef";
}
