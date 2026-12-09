{ lib, ... }: {
  options.conf.host = {
    name = lib.mkOption {
      type = lib.types.str;
      default = "localhost";
      description = ''
        Hostname. Must equal the name of this host's directory under `hosts/`,
        since `nixos-rebuild switch` resolves `#$(hostname)` and home
        configurations are keyed `<user>@<host>`.
      '';
    };
    timezone = lib.mkOption {
      type = lib.types.str;
      default = "Asia/Kolkata";
      description = "Timezone string.";
    };
    stateVersion = lib.mkOption {
      type = lib.types.strMatching "[0-9]{2}\\.(05|11)";
      default = import ../../../lib/state-version.nix;
      example = "26.05";
      description = ''
        The release this host was installed with. On NixOS it sets
        `system.stateVersion`; the host's homes take it as Home Manager's
        `home.stateVersion`. Every declared host sets its own and never
        changes it; the default is for hosts installed from now on. A Mac's
        `system.stateVersion` is nix-darwin's own number, set apart.
      '';
    };
    locale = lib.mkOption {
      type = lib.types.str;
      default = "en_IN";
      description = "Default locale; also sets the `LC_*` variables.";
    };
  };
}
