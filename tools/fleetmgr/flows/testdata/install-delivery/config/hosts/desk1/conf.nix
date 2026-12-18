# desk1, set up by fleetmgr host new before it was installed.
{ ... }:
{
  conf = {
    host = {
      name = "desk1";
      platform = "x86_64-linux";
      # The release it is installed with, which some services' data depends on;
      # it stays when the fleet moves to a newer one.
      stateVersion = "26.05";
      timezone = "Europe/Berlin";
      locale = "en_US.UTF-8";
    };
    role = "minimal";
    machineType = "vm";
    # The installer lays the disk out from this: os-install -d can name
    # another disk at install time.
    hardware.disk = {
      enable = true;
      device = "/dev/nvme0n1";
      encrypt = true;
    };
    hardware.boot = {
      mode = "uefi";
      loader = "systemd-boot";
    };
    networking.backend = "networkd";
    users.accounts.alice = {
      fullName = "Alice Liddell";
      privileged = true;
      # No password: it stays locked, reached with a key.
      secrets.password = false;
      secrets.authorizedKeys = true;
    };
    # A fleet host: it updates itself from signed commits of this repository,
    # and takes its secrets, support's keys among them, from the secrets
    # repository.
    fleet = {
      repo.url = "ssh://git@forge/var/lib/forge/inventory.git";
      signing.allowedSignersFile = ../../../fleet/allowed_signers;
      support.keysFromSecrets = true;
      # It takes its configuration and secrets from the fleet's registry,
      # deliveryUrl in the inventory's lib.mkFleet, as one file encrypted to it,
      # instead of from the forge, and needs no deploy keys: this is its id there.
      delivery = {
        id = "0123456789abcdef0123456789abcdef";
      };
    };
    secrets.repo.url = "ssh://git@forge/var/lib/forge/secrets.git";
  };
}
