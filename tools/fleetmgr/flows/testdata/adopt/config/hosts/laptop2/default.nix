# laptop2, adopted into the fleet by fleetmgr host adopt, from the
# machine as it ran then. Its own configuration is in previous/, as
# it was; this file adds only what the fleet needs, and conf.nix its
# settings of the fleet's options.
{ lib, ... }:
{
  imports = [ ./previous/configuration.nix ];
  # A host with secrets takes login keys and passwords from them only; the
  # old configuration's are put aside.
  users.users = {
    root = {
      openssh.authorizedKeys.keys = lib.mkForce [ ];
      openssh.authorizedKeys.keyFiles = lib.mkForce [ ];
    };
    alice = {
      openssh.authorizedKeys.keys = lib.mkForce [ ];
      openssh.authorizedKeys.keyFiles = lib.mkForce [ ];
      hashedPassword = lib.mkForce null;
      initialPassword = lib.mkForce null;
      initialHashedPassword = lib.mkForce null;
      password = lib.mkForce null;
    };
    bob = {
      openssh.authorizedKeys.keys = lib.mkForce [ ];
      openssh.authorizedKeys.keyFiles = lib.mkForce [ ];
    };
  };
}
