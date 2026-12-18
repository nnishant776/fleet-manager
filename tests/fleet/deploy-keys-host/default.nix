# The machine in tests/fleet/deploy-keys.nix: a running host enrolled with
# its deploy keys, which fetches its configuration and its secrets from the
# forge over SSH, and whose logins come only from its secrets: support's
# (keysFromSecrets, which the test sets) and admin's. Its `delivery`
# specialisation, which the test adds, takes them from a registry instead.
# The keys and repository URLs come from the test. Not under hosts/, so it
# is never a flake output.
{ ... }:
{
  nixpkgs.hostPlatform = "x86_64-linux";

  conf = {
    role = "minimal";
    machineType = "vm";
    host.name = "laptop3";

    users.accounts.admin = {
      fullName = "Admin";
      privileged = true;
      # Key only, from its file in the secrets.
      secrets.password = false;
      secrets.authorizedKeys = true;
      secrets.sudoKeys = true;
    };
  };
}
