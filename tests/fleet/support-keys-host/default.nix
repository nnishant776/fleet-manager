# The machine in tests/fleet/support-keys.nix: a running host whose support
# account takes its login keys from its secrets (keysFromSecrets, which the
# test sets). The keys and repository URLs come from the test. Not under
# hosts/, so it is never a flake output.
{ ... }:
{
  nixpkgs.hostPlatform = "x86_64-linux";

  conf = {
    role = "minimal";
    machineType = "vm";
    host.name = "pi1";
  };
}
