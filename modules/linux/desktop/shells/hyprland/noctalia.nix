{ lib, config, ... }:
let
  cfg = config.conf.desktop;
  isNoctalia =
    cfg.enable && cfg.environments.hyprland.enable && (cfg.environments.hyprland.shell == "noctalia");
in
{
  # nixpkgs' own noctalia module, on either branch: pkgs.noctalia from the
  # host's nixpkgs, so it shares the system's packages and comes from
  # cache.nixos.org. Its version follows conf.host.channel.
  config = lib.mkIf isNoctalia {
    programs.noctalia = {
      enable = true;
      # NetworkManager, Bluetooth, UPower and power-profiles-daemon, each as
      # a default. TuneD, where it runs, turns power-profiles-daemon off.
      recommendedServices.enable = true;
    };
  };
}
