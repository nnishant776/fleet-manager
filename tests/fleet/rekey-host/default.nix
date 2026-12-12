# The machine in tests/fleet/rekey.nix: a running host enrolled with a
# classic age key, whose logins come only from its secrets: support's
# (keysFromSecrets, which the test sets) and admin's. The keys and repository
# URLs come from the test. Not under hosts/, so it is never a flake output.
{ ... }:
{
  nixpkgs.hostPlatform = "x86_64-linux";

  conf = {
    role = "minimal";
    machineType = "vm";
    host.name = "pi1";

    users.accounts.admin = {
      fullName = "Admin";
      privileged = true;
      # Key only, as on a Pi host, and from its file in the secrets.
      secrets.password = false;
      secrets.authorizedKeys = true;
      secrets.sudoKeys = true;
    };
  };
}
