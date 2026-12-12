# Background image for the login screen. The file is copied into the store so
# the greeter user can read it; ReGreet scales it to cover the screen. User
# avatars are not shown: ReGreet 0.3 reads only names and shells from
# AccountsService and has no widget for an icon.
{ config, lib, ... }:
let
  cfg = config.conf.desktop;
in {
  config = lib.mkMerge [
    # The organisation's wallpaper, kept next to this module. A host sets its
    # own path, or null for ReGreet's plain background.
    { conf.desktop.greeter.wallpaper = lib.mkDefault ./wallhaven-j5oy7m.jpg; }

    (lib.mkIf (cfg.enable && cfg.greeter.wallpaper != null) {
      # Drawn by GTK's CSS, not ReGreet's settings.background. ReGreet 0.5.0 loads that
      # setting with glycin, which the nixpkgs package can't run (NixOS/nixpkgs#557002), and
      # then plays the still image as a looping GStreamer video that leaks a file descriptor
      # per loop, freezing the greeter ~17 s after it starts. ReGreet's background picture
      # stays empty, so the window's image shows through; the login box and clock keep their
      # own backgrounds. A host wanting another fit adds a rule with lib.mkAfter.
      services.displayManager.regreet.extraCss = ''
        window {
          background-image: url("file://${cfg.greeter.wallpaper}");
          background-size: cover;
          background-position: center;
        }
      '';
    })
  ];
}
