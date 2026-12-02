# Delivery: a host that takes its configuration and secrets from the store
# (conf.fleet.delivery.url) instead of fetching them from the forge. A host
# without it is not touched by anything here.
{ config, lib, ... }:
let
  cfg = config.conf.fleet;
  d = cfg.delivery;
in
{
  config = lib.mkIf (d.url != null) {
    assertions = [
      {
        assertion = d.id != null && builtins.match "[0-9a-f]{32}" d.id != null;
        message =
          "conf.fleet.delivery.url is set but conf.fleet.delivery.id is not 32"
          + " lowercase hexadecimal digits: the host asks the store for its file by its id.";
      }
      {
        assertion = builtins.match "https://[^[:space:]]+" d.url != null;
        message =
          "conf.fleet.delivery.url must be an https:// address with no spaces: the"
          + " host downloads its file over HTTPS only.";
      }
      {
        assertion = config.conf.secrets.repo.url != null;
        message =
          "conf.fleet.delivery.url is set but conf.secrets.repo.url is null: the"
          + " file at the store is encrypted to the host's identity, which only a"
          + " host with secrets has.";
      }
      {
        assertion = cfg.repo.url != null;
        message =
          "conf.fleet.delivery.url is set but conf.fleet.repo.url is null: it still"
          + " says where the configuration lives, and the host's records name it.";
      }
    ];
  };
}
