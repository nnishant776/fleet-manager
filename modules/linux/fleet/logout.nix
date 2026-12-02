# What an account leaves running ends with its session, on a host the fleet
# manages (conf.fleet.killUserProcesses). Two parts: logind stops a session's
# processes when the session ends, and only an administrator can turn on
# lingering, which would otherwise keep them running under the account's own
# systemd.
{ config, lib, ... }:
let
  fleet = config.conf.fleet;
  support = fleet.support;

  # null: on for a host the fleet manages, but not for a personal one. An
  # explicit value wins either way.
  enabled =
    if fleet.killUserProcesses != null then fleet.killUserProcesses
    else fleet.repo.url != null && !fleet.personal.enable;

  # The support account exists when conf.fleet.support made it.
  hasSupport = config.conf.users.accounts ? ${support.user};
in
{
  config = lib.mkIf (enabled && config.conf.platform == "nixos") {
    services.logind.settings.Login = {
      KillUserProcesses = true;
      # Replaces logind's default, which is root alone. Support's work runs
      # over SSH, and a dropped connection must not stop it halfway.
      KillExcludeUsers = lib.concatStringsSep " " ([ "root" ] ++ lib.optional hasSupport support.user);
    };

    # NixOS neither restarts nor reloads logind on a switch, so a changed
    # logind.conf would wait for the next boot. A reload reads it again and
    # keeps every session.
    systemd.services.systemd-logind.reloadTriggers = [
      config.environment.etc."systemd/logind.conf".source
    ];

    # systemd lets any account turn lingering on for itself. Here only wheel
    # can; anyone else is refused, and an administrator grants it with
    # `sudo loginctl enable-linger <account>` (set-user-linger, which needs an
    # administrator already). The same action turns it off, so that is
    # refused too. Without polkit, logind refuses it for anyone but root.
    security.polkit.extraConfig = ''
      polkit.addRule(function(action, subject) {
        if (action.id == "org.freedesktop.login1.set-self-linger" && !subject.isInGroup("wheel")) {
          return polkit.Result.NO;
        }
      });
    '';
  };
}
