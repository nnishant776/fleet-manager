{ lib, ... }:
{
  conf.host.platform = lib.mkForce "aarch64-linux";
}
