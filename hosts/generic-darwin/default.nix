{
  config,
  pkgs,
  lib,
  ...
}:
{
  nixpkgs.hostPlatform = "aarch64-darwin";
  # nix-darwin's own state version, a number apart from conf.host.stateVersion.
  system.stateVersion = 6;

  conf = {
    role = "developer";

    host.name = "generic-darwin";
    # The release this host's homes were set up with; they keep it when the
    # fleet moves to a newer release.
    host.stateVersion = "26.05";

    users.accounts.admin = {
      fullName = "Administrator";
      email = "admin@example.com";
    };

    homebrew.enable = false;

    development = {
      enable = true;
      sdk = {
        base.enable = true;
        cpp.enable = true;
        nix.enable = true;
        lua.enable = true;
      };
      editors = {
        neovim.enable = true;
      };
      tools = {
        gemini.enable = true;
      };
    };
  };
}
