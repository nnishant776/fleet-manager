{ lib, ... }:
{
  config = {
    # Each a default, so a host can set its own.
    services.journald.settings.Journal = {
      SystemMaxUse = lib.mkDefault "1G";
      MaxRetentionSec = lib.mkDefault "90day";
    };
    # Sending it elsewhere: loki.nix, with conf.fleet.logs.lokiUrl.
  };
}
