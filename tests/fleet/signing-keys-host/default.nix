# The machine in tests/fleet/signing-keys.nix: a running host whose sync
# checks each commit against the signers file of the configuration it runs.
# The repository, the signers file and support's key come from the test. Not
# under hosts/, so it is never a flake output.
{ ... }:
{
  nixpkgs.hostPlatform = "x86_64-linux";

  conf = {
    role = "minimal";
    machineType = "vm";
    host.name = "pi1";
  };
}
