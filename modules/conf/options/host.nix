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
      # Every month NixOS has released in: 13.10 and 14.04 to 26.05 and
      # 26.11. An old machine brought in keeps the release it was installed
      # with.
      type = lib.types.strMatching "[0-9]{2}\\.(03|04|05|09|10|11|12)";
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
    platform = lib.mkOption {
      type = lib.types.nullOr (
        lib.types.enum [
          "x86_64-linux"
          "aarch64-linux"
          "x86_64-darwin"
          "aarch64-darwin"
        ]
      );
      default = null;
      example = "x86_64-linux";
      description = ''
        The platform the host runs on; it sets `nixpkgs.hostPlatform`.
        lib/mkHost.nix reads it before it evaluates the host, so set it in the
        host's `conf.nix` or `default.nix`, as a plain value. A host may set
        `nixpkgs.hostPlatform` in its `default.nix` instead. Not to be confused
        with `conf.platform`, the kind of system (NixOS or nix-darwin), which
        lib/mkHost.nix sets.
      '';
    };
    channel = lib.mkOption {
      type = lib.types.enum [
        "stable"
        "unstable"
      ];
      default = "stable";
      description = ''
        The nixpkgs branch the host runs on: the stable release, or unstable.
        Home Manager and nix-darwin follow it. lib/mkHost.nix reads it before
        it evaluates the host, so set it in the host's `conf.nix` or
        `default.nix`, as a plain value.
      '';
    };
    locale = lib.mkOption {
      type = lib.types.str;
      default = "en_IN";
      description = "Default locale; also sets the `LC_*` variables.";
    };
  };
}
