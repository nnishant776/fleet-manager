{
  config,
  lib,
  flakeLib,
  ...
}:
let
  users = config.conf.users.accounts;

  # Groups that confer root or near-root (wheel: sudo; docker/podman: rootful
  # sockets; libvirtd: VM disk passthrough; networkmanager: a blanket polkit
  # YES for every org.freedesktop.NetworkManager.* action; wpa_supplicant:
  # wpa_cli, which joins any network and rewrites the saved ones). These must
  # follow from a user's `privileged` flag — never from a hand-written group
  # list, and never from a service merely being enabled.
  privilegedGroups = [
    "wheel"
    "docker"
    "podman"
    "libvirtd"
    "networkmanager"
    "wpa_supplicant"
  ];

  net = config.conf.networking;
  networkManager = net.enable && net.backend == "networkmanager";
  # The group exists only while the networkd backend runs wpa_supplicant.
  wpaControl =
    net.enable && net.backend == "networkd" && net.wireless.enable && net.wireless.wifi.enable;

  # Accounts whose sudo also takes an SSH key.
  # Keys in the configuration (`sudoSshKeys`) or in the secrets repository
  # (`secrets.sudoKeys`, on a host that has one); both are read together.
  secretsHost = config.conf.secrets.repo.url != null;
  hasSudoKeys = u: u.sudoSshKeys != [ ] || (secretsHost && u.secrets.sudoKeys);
  sudoKeyUsers = lib.filterAttrs (_: u: u.privileged && hasSudoKeys u) users;
  # Only the accounts that list keys in the configuration get a file in /etc.
  sudoKeyFileUsers = lib.filterAttrs (_: u: u.sudoSshKeys != [ ]) sudoKeyUsers;
  fromSecrets = lib.any (u: secretsHost && u.secrets.sudoKeys) (lib.attrValues users);

  # Deliberately NOT in the list above: `kvm`. /dev/kvm is world-accessible by
  # default udev rule, so the group grants nothing and is given to every user,
  # not just privileged ones, as insurance against that mode ever tightening.
  # An unprivileged user still runs VMs via libvirt session mode, plain qemu,
  # or `nixos-rebuild build-vm`; what they lose without `libvirtd` is
  # system-mode libvirt (bridged networking, PCI/USB passthrough, boot-time
  # VMs, host storage pools).

  # What a non-privileged user needs in order to join and switch networks.
  # Deliberately omitted: settings.modify.system, settings.modify.global-dns,
  # settings.modify.hostname, wifi.share.open, wifi.share.protected,
  # checkpoint-rollback and reload — none has a legitimate non-admin use. This
  # still permits settings.modify.own, so a connection a user owns can carry
  # its own ipv4.dns; pinning the resolver is a network-layer job, not a
  # polkit one.
  networkUserActions = [
    "org.freedesktop.NetworkManager.enable-disable-network"
    "org.freedesktop.NetworkManager.enable-disable-wifi"
    "org.freedesktop.NetworkManager.enable-disable-wwan"
    "org.freedesktop.NetworkManager.network-control"
    "org.freedesktop.NetworkManager.wifi.scan"
    "org.freedesktop.NetworkManager.settings.modify.own"
    "org.freedesktop.NetworkManager.sleep-wake"
    "org.freedesktop.NetworkManager.enable-disable-statistics"
    "org.freedesktop.NetworkManager.enable-disable-connectivity-check"
  ];

  groupsFor =
    user:
    user.groups
    # Seat access for a graphical session: not privilege-relevant.
    ++ lib.optionals config.conf.desktop.enable [
      "video"
      "input"
    ]
    # Not a privilege — see the note on kvm above.
    ++ lib.optionals config.conf.virtualisation.enable [ "kvm" ]
    ++ lib.optionals user.privileged (
      [ "wheel" ]
      ++ lib.optionals config.conf.sharing.ssh.enable [ "ssh-users" ]
      ++ lib.optionals networkManager [ "networkmanager" ]
      ++ lib.optionals wpaControl [ "wpa_supplicant" ]
      ++ lib.optionals config.conf.containers.enable [
        "docker"
        "podman"
      ]
      ++ lib.optionals config.conf.virtualisation.enable [ "libvirtd" ]
    )
    # Under networkd there is no narrow equivalent: unprivileged users cannot
    # change networks at all.
    ++ lib.optionals (!user.privileged && networkManager) [ "network-users" ];

  offendingGroups = user: lib.intersectLists user.groups privilegedGroups;

  # manageAccount exists for Darwin, where accounts come from MDM. On Linux it
  # must stay true — asserted below rather than half-supported.
  accountManaged = flakeLib.accountManaged config.conf.platform;
in
{
  config = {
    users.users = lib.mapAttrs (username: user: {
      extraGroups = lib.unique (groupsFor user);
    }) users;

    users.groups = lib.mkMerge [
      # Holds the narrow NetworkManager permissions below.
      (lib.mkIf networkManager { network-users = { }; })
      # sshd's AllowGroups (sharing/ssh.nix). Not a privilege: membership only
      # permits a login that still needs a key or password.
      (lib.mkIf config.conf.sharing.ssh.enable { ssh-users = { }; })
    ];

    # sudo is reachable only through wheel, which only `privileged` grants.
    security.sudo.execWheelOnly = true;

    # sudo by SSH key, per account (`sudoSshKeys`): pam_ssh_agent_auth checks
    # the forwarded agent's key against /etc/ssh/sudo_keys.d/<user>, a file of
    # root's that exists only for accounts that list sudo keys. Login keys do
    # not count, nor does ~/.ssh/authorized_keys, which anything running as
    # the user could add a key to. sudo only: login and su still want the
    # password.
    environment.etc = lib.mapAttrs' (
      username: user:
      lib.nameValuePair "ssh/sudo_keys.d/${username}" {
        text = lib.concatLines user.sudoSshKeys;
        # A copy owned by root, not a link into the store, which the module
        # would refuse: the store's directory is writable by the build users.
        mode = "0444";
      }
    ) sudoKeyFileUsers;
    # Keys from the secrets repository (`secrets.sudoKeys`) are in root's
    # 0400 file under /run/secrets, read at each sudo.
    security.pam.sshAgentAuth = lib.mkIf (sudoKeyUsers != { }) {
      enable = true;
      authorizedKeysFiles = [
        "/etc/ssh/sudo_keys.d/%u"
      ]
      ++ lib.optional fromSecrets "/run/secrets/users/%u/sudo_keys";
    };
    security.pam.services.sudo.sshAgentAuth = lib.mkIf (sudoKeyUsers != { }) true;
    # `sudo -n` (never prompt), as scripts and remote deploys use it, skips
    # authentication altogether unless told otherwise; then the key, which
    # needs no input, works there too, and a password still cannot.
    security.sudo.extraConfig = lib.mkIf (sudoKeyUsers != { }) ''
      Defaults noninteractive_auth
    '';

    # Non-privileged users are not in `networkmanager`, so NixOS' blanket rules
    # for that group never match them and this allowlist is what they get.
    # NixOS also has a blanket rule for org.freedesktop.ModemManager keyed on
    # the same group; nothing is allowlisted here for it, so a non-privileged
    # user can toggle WWAN but cannot drive the modem directly.
    security.polkit.extraConfig = lib.mkIf networkManager ''
      polkit.addRule(function(action, subject) {
        var allowed = [${lib.concatMapStringsSep "" (a: "\n    \"${a}\",") networkUserActions}
        ];
        if (subject.isInGroup("network-users") && allowed.indexOf(action.id) !== -1) {
          return polkit.Result.YES;
        }
      });
    '';

    assertions =
      (lib.mapAttrsToList (username: user: {
        assertion = user.sudoSshKeys == [ ] || user.privileged;
        message =
          "conf.users.accounts.${username} lists sudoSshKeys but is not privileged;"
          + " only privileged accounts can use sudo.";
      }) users)
      ++ (lib.mapAttrsToList (username: user: {
        assertion = !user.secrets.sudoKeys || user.privileged;
        message =
          "conf.users.accounts.${username} sets secrets.sudoKeys but is not privileged;"
          + " only privileged accounts can use sudo.";
      }) users)
      ++
        # `groups` is for non-privilege extras only, so that sudo-equivalent
        # access is declared in exactly one place and can be checked.
        (lib.mapAttrsToList (username: user: {
          assertion = offendingGroups user == [ ];
          message =
            "conf.users.accounts.${username} lists privilege-granting group(s) "
            + lib.concatStringsSep ", " (offendingGroups user)
            + " in `groups`. Set `privileged = true` instead — those groups are"
            + " derived from that flag.";
        }) users)
      ++
        # Defence in depth: check the merged result, so a grant arriving from any
        # other module is caught too. Only for accounts declared here — there is
        # no users.users entry to inspect for the others.
        (lib.mapAttrsToList (username: user: {
          assertion =
            user.privileged
            || lib.intersectLists config.users.users.${username}.extraGroups privilegedGroups == [ ];
          message =
            "conf.users.accounts.${username} is not privileged but ended up in "
            + lib.concatStringsSep ", " (
              lib.intersectLists config.users.users.${username}.extraGroups privilegedGroups
            )
            + ", which confers root or near-root. Something outside conf.users"
            + " granted it.";
        }) users)
      ++ (lib.mapAttrsToList (username: user: {
        assertion = accountManaged user;
        message =
          "conf.users.accounts.${username} has manageAccount = false, which is not"
          + " supported on Linux. Home-Manager's NixOS integration reads"
          + " users.users.${username}.name and .home unconditionally, so it needs"
          + " an account this configuration declares; and granting groups to an"
          + " account declared elsewhere would mean managing local groups that a"
          + " directory service may also own, with the GID collisions that"
          + " implies. The flag exists for Darwin, where accounts come from MDM.";
      }) users);

    # Not an assertion: a kiosk or an appliance managed entirely by the sync
    # timer legitimately has nobody who can sudo. On a workstation it is a
    # lockout, so it is worth saying out loud.
    warnings = lib.optional (!(lib.any (u: u.privileged) (lib.attrValues users))) (
      "conf.users.accounts on '${config.conf.host.name}' declares no privileged user,"
      + " so no account on this machine can use sudo. Intentional for an"
      + " appliance; a lockout for anything interactive."
    );
  };
}
