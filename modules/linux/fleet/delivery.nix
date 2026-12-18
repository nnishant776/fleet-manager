# Delivery: a host that takes its configuration and secrets from the registry
# (conf.fleet.delivery.url) instead of fetching them from the forge. A host
# without it is not touched by anything here.
#
# At each sync (fleet/sync.nix), before anything is fetched, the step in
# fleet/delivery-step.nix checks the clock and the freshness record, has the
# unit below download and decrypt the host's file in a sandbox, checks the
# bundle and its manifest as root, and only then fills two mirrors, root's
# alone, that today's syncs fetch from. The unit is the only part that talks
# to the registry; root never parses what arrives before git has read it once
# there.
#
# When the registry fails, the maintainer can put the file in the inbox over
# SSH instead (fleetmgr host deliver --protocol ssh): a second unit reads it
# there, with no network, and every check is the same.
{
  config,
  lib,
  pkgs,
  ...
}:
let
  cfg = config.conf.fleet;
  d = cfg.delivery;
  au = cfg.autoUpdate;
  # As in fleet/sync.nix: the units exist wherever the sync does.
  enabled = if au.enable != null then au.enable else cfg.repo.url != null;
  delivery = import ./delivery-step.nix { inherit config lib pkgs; };
  oci = import ../../../lib/delivery-oci.nix;
  isOci = d.url != null && builtins.match oci.urlPattern d.url != null;

  # A registry may send the file on to the hosts of blobHosts, and to no
  # other.
  fetch = pkgs.writeShellScript "fleetmgr-delivery-fetch" ''
    exec ${delivery.tool}/bin/fleetmgr-delivery fetch \
      --url ${lib.escapeShellArg d.url} --id ${lib.escapeShellArg d.id} \
      --host ${lib.escapeShellArg config.conf.host.name} \
      --max-bytes ${toString d.maxBytes}${lib.optionalString isOci " --blob-hosts ${lib.escapeShellArg (lib.concatStringsSep " " d.blobHosts)}"}
  '';
  # The same, from the file in the inbox, which the unit gets as its standard
  # input: systemd opens it, as root, and the unit never needs to read the
  # inbox.
  fromFile = pkgs.writeShellScript "fleetmgr-delivery-file" ''
    exec ${delivery.tool}/bin/fleetmgr-delivery fetch --file - \
      --id ${lib.escapeShellArg d.id} --host ${lib.escapeShellArg config.conf.host.name} \
      --max-bytes ${toString d.maxBytes}
  '';

  # Stage one's sandbox, for the download and for the inbox alike: a user of
  # its own that exists only while it runs, with nothing of the machine's but
  # its bundle key (not age.key), given as a credential, and the ETag the sync
  # asks with. It leaves its result in its state directory,
  # /var/lib/private/fleetmgr-delivery, which only root can reach once it has
  # exited.
  sandbox = {
    Type = "oneshot";
    DynamicUser = true;
    StateDirectory = "fleetmgr-delivery";
    StateDirectoryMode = "0700";
    LoadCredential = [
      "bundle-identity:${config.conf.secrets.statePath}/bundle.key"
      "request:${delivery.dir}/request"
    ];
    PrivateTmp = true;
    UMask = "0077";
    # What one file can cost: memory, processes, time (a oneshot's whole
    # run is its start, so RuntimeMaxSec would not apply), and the size
    # of any file it writes.
    MemoryMax = "512M";
    TasksMax = 64;
    TimeoutStartSec = "15min";
    LimitFSIZE = toString (d.maxBytes + 1048576);
    LimitCORE = "0";
    NoNewPrivileges = true;
    ProtectSystem = "strict";
    ProtectHome = true;
    PrivateDevices = true;
    PrivateIPC = true;
    ProtectKernelTunables = true;
    ProtectKernelModules = true;
    ProtectKernelLogs = true;
    ProtectControlGroups = true;
    ProtectClock = true;
    ProtectHostname = true;
    ProtectProc = "invisible";
    ProcSubset = "pid";
    RestrictNamespaces = true;
    RestrictRealtime = true;
    RestrictSUIDSGID = true;
    LockPersonality = true;
    MemoryDenyWriteExecute = true;
    SystemCallArchitectures = "native";
    SystemCallFilter = [
      "@system-service"
      "~@privileged"
    ];
    CapabilityBoundingSet = "";
    RemoveIPC = true;
  };
in
{
  config = lib.mkMerge [
    {
      assertions = [
        {
          assertion = d.id == null || d.url != null;
          message =
            "conf.fleet.delivery.id is set but no registry is: set conf.fleet.delivery.url,"
            + " or deliveryUrl in the inventory's lib.mkFleet, which a host with an id takes.";
        }
      ];
    }
    (lib.mkIf (d.url != null) {
      assertions = [
        {
          assertion = d.id != null && builtins.match "[0-9a-f]{32}" d.id != null;
          message =
            "conf.fleet.delivery.url is set but conf.fleet.delivery.id is not 32"
            + " lowercase hexadecimal digits: the host asks the registry for its file by its id.";
        }
        {
          assertion = isOci;
          message =
            "conf.fleet.delivery.url must be oci://<registry>/<repository>, a lower-case"
            + " registry host with an optional port and a repository path as OCI defines it:"
            + " the host downloads its file over HTTPS only.";
        }
        {
          assertion = config.conf.secrets.repo.url != null;
          message =
            "conf.fleet.delivery.url is set but conf.secrets.repo.url is null: the"
            + " file at the registry is encrypted to the host's bundle key, which only a"
            + " host with secrets has.";
        }
        {
          assertion = cfg.repo.url != null;
          message =
            "conf.fleet.delivery.url is set but conf.fleet.repo.url is null: it still"
            + " says where the configuration lives, and the host's records name it.";
        }
      ];
    })

    # The first-boot clone (fleet/bootstrap.nix) takes its first delivery with
    # the same units, whether or not the host syncs after.
    (lib.mkIf (delivery.on && cfg.repo.url != null && config.conf.platform == "nixos") {
      # Stage one: the download, the decryption and a first look at the
      # bundle.
      systemd.services.${delivery.unit} = {
        description = "Download and decrypt this machine's delivery, unprivileged";
        documentation = [ "https://github.com/nnishant776/fleet-manager" ];
        # Started by the sync alone, run by run, and never more often than it.
        restartIfChanged = false;
        startLimitIntervalSec = 0;
        serviceConfig = sandbox // {
          ExecStart = fetch;
          RestrictAddressFamilies = [
            "AF_UNIX"
            "AF_INET"
            "AF_INET6"
          ];
        };
      };

      # Stage one from the inbox: the same, with the file as its standard
      # input and no network at all. It runs as the download's user, so that
      # the hand-off keeps its owner.
      systemd.services.${delivery.fileUnit} = {
        description = "Decrypt this machine's delivery from its inbox, unprivileged and offline";
        documentation = [ "https://github.com/nnishant776/fleet-manager" ];
        restartIfChanged = false;
        startLimitIntervalSec = 0;
        serviceConfig = sandbox // {
          ExecStart = fromFile;
          User = delivery.unit;
          StandardInput = "file:${delivery.inboxFile}";
          PrivateNetwork = true;
          RestrictAddressFamilies = [ "AF_UNIX" ];
        };
      };

      # The clock: a sync waits until the kernel's clock has been synchronized,
      # for five minutes at most; one that ran without decides nothing about
      # windows. NixOS ships the waiting unit but does not include it.
      systemd.additionalUpstreamSystemUnits = [ "systemd-time-wait-sync.service" ];
      systemd.services.systemd-time-wait-sync.serviceConfig.TimeoutStartSec = lib.mkDefault "5min";

      # The mirrors, the freshness record and the work of stage two: root's
      # alone, and the inbox, which only root writes to.
      systemd.tmpfiles.rules = [
        "d ${delivery.dir} 0700 root root -"
        "d ${delivery.inbox} 0700 root root -"
      ];
    })

    (lib.mkIf (delivery.on && enabled && cfg.repo.url != null && config.conf.platform == "nixos") {
      systemd.services.config-auto-update = {
        after = [
          "time-sync.target"
          "systemd-time-wait-sync.service"
        ];
        wants = [ "systemd-time-wait-sync.service" ];
      };
    })
  ];
}
