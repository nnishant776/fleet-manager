{ ... }:
{
  nixpkgs.hostPlatform = "x86_64-linux";
  conf = {
    role = "minimal";
    machineType = "vm";
    host.name = "own";
  };
  conf.fleet.delivery = {
    url = "oci://registry.example.org/example-org/fleet-delivery";
    id = "fedcba9876543210fedcba9876543210";
  };
}
