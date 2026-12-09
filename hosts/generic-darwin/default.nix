{ config, pkgs, lib, ... }: {
  nixpkgs.hostPlatform = "aarch64-darwin";
  # The nix-darwin state version this host was set up with, never left to the
  # flake's default.
  system.stateVersion = 6;

  conf = {
    role = "developer";

    host.name = "generic-darwin";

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
