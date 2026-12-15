# Delivery: a host that takes its configuration and secrets from the store
# (conf.fleet.delivery.url) instead of fetching them from the forge. A host
# without it is not touched by anything here.
#
# At each sync (fleet/sync.nix), before anything is fetched, the step in
# fleet/delivery-step.nix checks the clock and the freshness record, has the
# unit below download and decrypt the host's file in a sandbox, checks the
# bundle and its manifest as root, and only then fills two mirrors, root's
# alone, that today's syncs fetch from. The unit is the only part that talks
# to the store; root never parses what arrives before git has read it once
# there.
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
  # other; an https:// store does not send it on.
  fetch = pkgs.writeShellScript "fleetmgr-delivery-fetch" ''
    exec ${delivery.tool}/bin/fleetmgr-delivery fetch \
      --url ${lib.escapeShellArg d.url} --id ${lib.escapeShellArg d.id} \
      --host ${lib.escapeShellArg config.conf.host.name} \
      --max-bytes ${toString d.maxBytes}${lib.optionalString isOci " --blob-hosts ${lib.escapeShellArg (lib.concatStringsSep " " d.blobHosts)}"}
  '';
in
{
  config = lib.mkMerge [
    (lib.mkIf (d.url != null) {
      assertions = [
        {
          assertion = d.id != null && builtins.match "[0-9a-f]{32}" d.id != null;
          message =
            "conf.fleet.delivery.url is set but conf.fleet.delivery.id is not 32"
            + " lowercase hexadecimal digits: the host asks the store for its file by its id.";
        }
        {
          assertion = isOci || builtins.match "https://[^[:space:]]+" d.url != null;
          message =
            "conf.fleet.delivery.url must be oci://<registry>/<repository>, a lower-case"
            + " registry host with an optional port and a repository path as OCI defines it,"
            + " or an https:// address with no spaces: the host downloads its file over HTTPS only.";
        }
        {
          assertion = config.conf.secrets.repo.url != null;
          message =
            "conf.fleet.delivery.url is set but conf.secrets.repo.url is null: the"
            + " file at the store is encrypted to the host's bundle key, which only a"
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
      # bundle, as a user of its own that exists only while it runs, with
      # nothing of the machine's but its bundle key (not age.key), given as a credential,
      # and the ETag the sync asks with. It leaves its result in its state
      # directory, /var/lib/private/fleetmgr-delivery, which only root can
      # reach once it has exited.
      systemd.services.${delivery.unit} = {
        description = "Download and decrypt this machine's delivery, unprivileged";
        documentation = [ "https://github.com/nnishant776/fleet-manager" ];
        # Started by the sync alone, run by run, and never more often than it.
        restartIfChanged = false;
        startLimitIntervalSec = 0;
        serviceConfig = {
          Type = "oneshot";
          ExecStart = fetch;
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
          RestrictAddressFamilies = [
            "AF_UNIX"
            "AF_INET"
            "AF_INET6"
          ];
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
      };

      # The clock: a sync waits until the kernel's clock has been synchronized,
      # for five minutes at most; one that ran without decides nothing about
      # windows. NixOS ships the waiting unit but does not include it.
      systemd.additionalUpstreamSystemUnits = [ "systemd-time-wait-sync.service" ];
      systemd.services.systemd-time-wait-sync.serviceConfig.TimeoutStartSec = lib.mkDefault "5min";

      # The mirrors, the freshness record and the work of stage two: root's
      # alone.
      systemd.tmpfiles.rules = [ "d ${delivery.dir} 0700 root root -" ];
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
