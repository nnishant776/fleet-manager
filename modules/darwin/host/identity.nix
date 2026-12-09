{ config, lib, ... }:
{
  networking.hostName = config.conf.host.name;
  # Only for a Mac whose folder sets none; a declared host sets its own.
  system.stateVersion = lib.mkDefault 6;
}
