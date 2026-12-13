{ lib, ... }:
{
  conf.host.platform = lib.mkIf true "x86_64-linux";
}
