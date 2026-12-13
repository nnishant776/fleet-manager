# The greeter belongs to the host, not to a desktop environment. ReGreet,
# run inside cage via greetd, is the only login manager this flake configures
# and it serves every installed environment via XDG_DATA_DIRS. Environment
# modules must not enable a greeter of their own, or two would race for the
# seat.
{
  pkgs,
  lib,
  config,
  ...
}:
let
  cfg = config.conf.desktop;

  enabled = builtins.filter (e: e.on) [
    {
      name = "gnome";
      on = cfg.environments.gnome.enable;
    }
    {
      name = "hyprland";
      on = cfg.environments.hyprland.enable;
    }
    {
      name = "sway";
      on = cfg.environments.sway.enable;
    }
  ];

  # commands.x11_prefix needs absolute store paths, since the greeter session
  # has no PATH for startx to resolve against. Wired only when the host has an
  # X server, so xinit stays out of closures that never need it.
  hasX11 = config.services.xserver.enable;

  # Any of these alongside regreet means two greeters fighting over the seat.
  # dux-greeter and noctalia-greeter are nixpkgs' own greeters.
  otherDisplayManagers = [
    config.services.displayManager.gdm.enable
    config.services.displayManager.sddm.enable
    config.services.xserver.displayManager.lightdm.enable
    config.services.displayManager.dux-greeter.enable
    config.services.displayManager.noctalia-greeter.enable
  ];
in
{
  config = lib.mkIf cfg.enable {
    services.displayManager.regreet.enable = true;

    # The regreet module's own command, with the greeter's output sent to the
    # journal (journalctl -t greeter). greetd connects the greeter's stdout and
    # stderr to the VT, and cage logs at wlroots' INFO level by default (it can
    # only be raised), so its startup lines would otherwise print in blue on
    # tty1 until cage takes the display. Seat and display access go through
    # logind, not stdio, so cage is unaffected.
    services.greetd.settings.default_session.command = lib.concatStringsSep " " [
      "${pkgs.systemd}/bin/systemd-cat --identifier=greeter --"
      "${pkgs.dbus}/bin/dbus-run-session"
      (lib.getExe pkgs.cage)
      (lib.escapeShellArgs config.services.displayManager.regreet.cageArgs)
      "--"
      (lib.getExe config.services.displayManager.regreet.package)
    ];

    # Set as a whole `settings` value rather than
    # settings.commands.x11_prefix = lib.mkIf ..., since a property inside
    # freeform TOML data would serialise the override marker into the file.
    services.displayManager.regreet.settings = lib.mkIf hasX11 {
      commands.x11_prefix = [
        "${pkgs.xorg.xinit}/bin/startx"
        "${pkgs.coreutils}/bin/env"
      ];
    };

    assertions = [
      {
        assertion = !(lib.any lib.id otherDisplayManagers);
        message =
          "conf.desktop: a second display manager is enabled alongside regreet,"
          + " and they will race for the seat. regreet is the only greeter this"
          + " flake configures (modules/linux/desktop/greeter/regreet.nix);"
          + " environment modules must not enable one of their own.";
      }
    ];

    warnings =
      lib.optional (enabled == [ ])
        "conf.desktop.enable is set but no environment is enabled; this host offers no session to log into.";
  };
}
