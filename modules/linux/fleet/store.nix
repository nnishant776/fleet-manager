# services.fleetmgr-store: the store delivery hosts fetch their encrypted
# bundles from (tools/fleetmgr/cmd/fleetmgr-store), on a machine of the
# maintainer's alone. Off unless enabled, and not imported by ./default.nix: the
# store machine imports it itself, as the flake's nixosModules.fleetmgr-store,
# so no other host's configuration changes. The store machine is never a
# delivery host of its own store: it syncs from the forge, or is managed by
# hand, so a store that is down does not stop its own repair. A store open to
# the internet is best a standalone host in a DMZ, with no secrets but
# cloudflared's tunnel credential (docs/delivery-runbook.md, "The store
# machine in a DMZ"); a machine with conf.secrets.repo.url set gets a warning.
#
# One service, started by its socket, /run/fleetmgr-store/store.sock, which
# only the socket group (cloudflared's) may open; no port is open on the
# machine. The service runs as the static user fleetmgr-store, owns the store
# (dataDir, directories 0750, files 0640), and is sandboxed so that it can
# write nothing else. It reaches the network for one thing only: the OIDC
# issuer's keys.
#
# The maintainer's signed requests are checked against store_signers, which is
# made here at build time from the inventory's fleet/allowed_signers: each
# line's options become namespaces="fleet-store", so a store request can never
# pass for a commit signature, and the two files cannot drift. Hosts' copies
# keep namespaces="git".
#
# A timer prunes each id to its newest pruneKeep versions; the service itself
# never removes one. backup.snapshotCommand or backup.copyTo keep what a
# taken-over service could unlink, for the maintainer; hosts never read them.
#
# Behind Cloudflare, a tunnel sends the store's one hostname to the socket, and
# its unit joins the socket's group, for example:
#
#   services.cloudflared = {
#     enable = true;
#     tunnels."<tunnel id>" = {
#       credentialsFile = "/var/lib/cloudflared/<tunnel id>.json";
#       default = "http_status:404";
#       ingress."store.example.org" = "unix:/run/fleetmgr-store/store.sock";
#     };
#   };
#   systemd.services."cloudflared-tunnel-<tunnel id>".serviceConfig.SupplementaryGroups = [ "cloudflared" ];
#
# Keep cloudflared's log level at info (its default) or above: at debug it logs
# request headers, and with them tokens. Add at Cloudflare a cache rule that
# bypasses /v1/, and WAF rules for methods, rates and body size; none of them is
# the boundary, since the service enforces every rule itself.
{
  config,
  lib,
  pkgs,
  ...
}:
let
  cfg = config.services.fleetmgr-store;
  socket = "/run/fleetmgr-store/store.sock";
  user = "fleetmgr-store";

  # store_signers: every key line of the inventory's allowed_signers, then the
  # ci keys, with namespaces="fleet-store" as their only option. A line with
  # any other option stops the build, so nothing is silently dropped or
  # widened (a valid-before would be lost, a cert-authority changed).
  storeSigners =
    pkgs.runCommand "fleetmgr-store-signers"
      {
        signers = cfg.allowedSignersFile;
        ci = lib.concatStrings (lib.mapAttrsToList (p: k: "${p} ${k}\n") cfg.ciKeys);
        passAsFile = [ "ci" ];
      }
      ''
        re='^([^[:space:]]+)[[:space:]]+(namespaces="[^"]*"[[:space:]]+)?((ssh-|ecdsa-|sk-)[^[:space:]]+[[:space:]]+[A-Za-z0-9+/]+=*([[:space:]].*)?)$'
        rewrite() {
          while IFS= read -r line || [ -n "$line" ]; do
            line="''${line#"''${line%%[![:space:]]*}"}"
            case "$line" in "" | "#"*) continue ;; esac
            if [[ $line =~ $re ]]; then
              printf '%s namespaces="fleet-store" %s\n' "''${BASH_REMATCH[1]}" "''${BASH_REMATCH[3]}"
            else
              echo "fleetmgr-store: $2 has a line that is not <principals> [namespaces=\"...\"] <key>: $line" >&2
              exit 1
            fi
          done < "$1"
        }
        rewrite "$signers" "allowedSignersFile" > "$out"
        rewrite "$ciPath" "ciKeys" >> "$out"
        if ! grep -q . "$out"; then
          echo "fleetmgr-store: no key in allowedSignersFile" >&2
          exit 1
        fi
      '';

  configFile = pkgs.writeText "fleetmgr-store.json" (
    builtins.toJSON {
      hostname = cfg.hostname;
      data_dir = cfg.dataDir;
      signers_file = "${storeSigners}";
      ci_principals = lib.attrNames cfg.ciKeys;
      ssh_keygen = "${pkgs.openssh}/bin/ssh-keygen";
      prune_keep = cfg.pruneKeep;
      oidc =
        if cfg.oidc.enable then
          {
            inherit (cfg.oidc)
              issuer
              audience
              ref
              environment
              ;
            repository_id = cfg.oidc.repositoryId;
            repository_owner_id = cfg.oidc.repositoryOwnerId;
            workflow_ref = cfg.oidc.workflowRef;
          }
        else
          null;
      limits = {
        max_body_bytes = cfg.limits.maxBodyBytes;
        min_free_bytes = cfg.limits.minFreeBytes;
        ci_max_versions = cfg.limits.ciMaxVersions;
        ci_max_bytes = cfg.limits.ciMaxBytes;
        per_minute = cfg.limits.perMinute;
        unverified_per_minute = cfg.limits.unverifiedPerMinute;
      };
    }
  );

  # The plan's sandbox for the service ("The unit"); the prune adds no network.
  sandbox = {
    User = user;
    Group = user;
    UMask = "0027";
    ProtectSystem = "strict";
    ReadWritePaths = [ cfg.dataDir ];
    ProtectHome = true;
    PrivateTmp = true;
    PrivateDevices = true;
    NoNewPrivileges = true;
    CapabilityBoundingSet = "";
    SystemCallFilter = [ "@system-service" ];
    SystemCallArchitectures = "native";
    MemoryDenyWriteExecute = true;
    LockPersonality = true;
    ProtectProc = "invisible";
    RestrictAddressFamilies = [
      "AF_UNIX"
      "AF_INET"
      "AF_INET6"
    ];
    MemoryMax = cfg.memoryMax;
    TasksMax = cfg.tasksMax;
  };

  # Root's own copy: never overwritten, never deleted, and root's, with no
  # owner or mode taken from the store, so the store's user can reach none
  # of it.
  backupScript = pkgs.writeShellScript "fleetmgr-store-backup" ''
    set -eu
    ${lib.optionalString (cfg.backup.snapshotCommand != null) cfg.backup.snapshotCommand}
    ${lib.optionalString (cfg.backup.copyTo != null) ''
      ${pkgs.rsync}/bin/rsync -rlt --ignore-existing --no-devices --no-specials \
        ${lib.escapeShellArg "${cfg.dataDir}/"} ${lib.escapeShellArg "${cfg.backup.copyTo}/"}
    ''}
  '';

  hostnameRe = "[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?(\\.[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?)*";
in
{
  options.services.fleetmgr-store = {
    enable = lib.mkEnableOption "fleetmgr-store, the store delivery hosts fetch their bundles from";

    package = lib.mkOption {
      type = lib.types.package;
      default = pkgs.callPackage ../../../tools/fleetmgr/store-package.nix { };
      defaultText = lib.literalExpression "fleet-manager's tools/fleetmgr/store-package.nix";
      description = "The fleetmgr-store package.";
    };

    hostname = lib.mkOption {
      type = lib.types.strMatching hostnameRe;
      example = "store.example.org";
      description = ''
        The store's public hostname. Every signed request names it, so a
        request made for another store is refused here; CI's tokens are
        for the audience `fleet-store:<hostname>`.
      '';
    };

    dataDir = lib.mkOption {
      type = lib.types.strMatching "/.*";
      default = "/var/lib/fleetmgr-store";
      description = "The store: one directory per delivery id, owned by the fleetmgr-store user, the only place it may write.";
    };

    allowedSignersFile = lib.mkOption {
      type = lib.types.path;
      example = lib.literalExpression "../../fleet/allowed_signers";
      description = ''
        The inventory's fleet/allowed_signers, from which the store's own
        signers file is made at build time: each line's options become
        `namespaces="fleet-store"`. Its keys are the maintainer's: they may
        upload, create ids, retire and revive them.
      '';
    };

    ciKeys = lib.mkOption {
      type = lib.types.attrsOf lib.types.str;
      default = { };
      example = {
        ci = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAI...";
      };
      description = ''
        For a forge whose Actions issue no OIDC token: principal = key of
        CI's own SSH key, which signs requests as the maintainer does. Such
        a principal may only upload to an id that exists, and ask
        /v1/check. A stored secret, unlike the GitHub token.
      '';
    };

    socketGroup = lib.mkOption {
      type = lib.types.str;
      default = "cloudflared";
      description = "The group that may open the socket: cloudflared's, whose unit must join it.";
    };

    oidc = {
      enable = lib.mkEnableOption "uploads by the inventory's GitHub Actions workflow, with an OIDC token";
      issuer = lib.mkOption {
        type = lib.types.strMatching "https://[^/?#]+(/[^?#]*[^/?#])?";
        default = "https://token.actions.githubusercontent.com";
        description = "The token issuer, whose keys are fetched from its discovery document. GitHub's; another only for tests.";
      };
      audience = lib.mkOption {
        type = lib.types.str;
        default = "fleet-store:${cfg.hostname}";
        defaultText = lib.literalExpression ''"fleet-store:''${hostname}"'';
        description = "The audience a token must have, exactly.";
      };
      repositoryId = lib.mkOption {
        type = lib.types.nullOr (lib.types.strMatching "[0-9]{1,20}");
        default = null;
        example = "123456789";
        description = "The inventory repository's numeric id (`gh api repos/<owner>/<inventory> --jq .id`), which survives renames.";
      };
      repositoryOwnerId = lib.mkOption {
        type = lib.types.nullOr (lib.types.strMatching "[0-9]{1,20}");
        default = null;
        example = "987654321";
        description = "The inventory owner's numeric id (`--jq .owner.id`).";
      };
      workflowRef = lib.mkOption {
        type = lib.types.nullOr lib.types.str;
        default = null;
        example = "example-org/inventory/.github/workflows/deliver.yml@refs/heads/main";
        description = "The delivery workflow on main; both job_workflow_ref and workflow_ref must be this.";
      };
      ref = lib.mkOption {
        type = lib.types.str;
        default = "refs/heads/main";
        description = "The branch the workflow runs from.";
      };
      environment = lib.mkOption {
        type = lib.types.nullOr lib.types.str;
        default = null;
        example = "delivery";
        description = ''
          The Actions environment the job runs in, the one that holds the
          secrets repository's deploy key; a token from any other must be
          refused. Null is for a repository without environments (a private
          repository on GitHub's free plan): the token must then carry none.
        '';
      };
    };

    limits = {
      maxBodyBytes = lib.mkOption {
        type = lib.types.ints.positive;
        default = 33554432;
        description = "The largest upload, in bytes.";
      };
      minFreeBytes = lib.mkOption {
        type = lib.types.ints.unsigned;
        default = 2147483648;
        description = "Uploads are refused when the store's filesystem would have less free than this.";
      };
      ciMaxVersions = lib.mkOption {
        type = lib.types.ints.positive;
        default = 50;
        description = "CI may not add to an id that holds this many versions, until it is pruned.";
      };
      ciMaxBytes = lib.mkOption {
        type = lib.types.ints.positive;
        default = 1073741824;
        description = "CI may not add to an id that would then hold more than this, until it is pruned.";
      };
      perMinute = lib.mkOption {
        type = lib.types.ints.positive;
        default = 60;
        description = "Requests a minute for each identity (the maintainer's key, CI).";
      };
      unverifiedPerMinute = lib.mkOption {
        type = lib.types.ints.positive;
        default = 10;
        description = "Write requests a minute whose identity fails, for each client address; past it the address is refused before any check.";
      };
    };

    pruneKeep = lib.mkOption {
      type = lib.types.ints.positive;
      default = 20;
      description = "The prune keeps this many of each id's newest versions.";
    };

    pruneInterval = lib.mkOption {
      type = lib.types.str;
      default = "hourly";
      description = "When the prune runs (systemd.time OnCalendar).";
    };

    backup = {
      snapshotCommand = lib.mkOption {
        type = lib.types.nullOr lib.types.str;
        default = null;
        example = "zfs snapshot tank/fleetmgr-store@$(date -u +%Y%m%dT%H%M%SZ)";
        description = "A command, run as root, that snapshots the store's filesystem (ZFS or btrfs).";
      };
      copyTo = lib.mkOption {
        type = lib.types.nullOr (lib.types.strMatching "/.*");
        default = null;
        example = "/var/backup/fleetmgr-store";
        description = ''
          Where root copies the store, when its filesystem has no snapshots:
          files already copied are never overwritten and none is deleted, and
          the directory is root's alone.
        '';
      };
      interval = lib.mkOption {
        type = lib.types.str;
        default = "hourly";
        description = "When the snapshot or copy runs (systemd.time OnCalendar).";
      };
    };

    memoryMax = lib.mkOption {
      type = lib.types.str;
      default = "512M";
      description = "The service's MemoryMax.";
    };

    tasksMax = lib.mkOption {
      type = lib.types.ints.positive;
      default = 128;
      description = "The service's TasksMax: its threads and the ssh-keygen it runs.";
    };
  };

  config = lib.mkIf cfg.enable (
    lib.mkMerge [
      {
        # A machine without the fleet's options holds no secrets either.
        warnings = lib.optional (lib.attrByPath [ "conf" "secrets" "repo" "url" ] null config != null) (
          "This machine runs fleetmgr-store and has conf.secrets.repo.url set, so it holds an"
          + " age identity and deploy keys. A store open to the internet should hold no secrets:"
          + " make it a standalone host (no conf.fleet.repo.url or conf.secrets.repo.url) and"
          + " deploy it by push from your own network."
        );

        assertions = [
          {
            assertion =
              !cfg.oidc.enable
              || (
                cfg.oidc.repositoryId != null && cfg.oidc.repositoryOwnerId != null && cfg.oidc.workflowRef != null
              );
            message = "services.fleetmgr-store.oidc needs repositoryId, repositoryOwnerId and workflowRef, the inventory's delivery workflow.";
          }
          {
            assertion =
              !cfg.oidc.enable
              || cfg.oidc.workflowRef == null
              ||
                builtins.match "[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+/\\.github/workflows/[A-Za-z0-9_.-]+\\.ya?ml@${lib.escapeRegex cfg.oidc.ref}" cfg.oidc.workflowRef
                != null;
            message = "services.fleetmgr-store.oidc.workflowRef must be <owner>/<inventory>/.github/workflows/<file>@${cfg.oidc.ref}.";
          }
          {
            assertion = lib.all (p: builtins.match "[A-Za-z0-9][A-Za-z0-9._@+-]{0,127}" p != null) (
              lib.attrNames cfg.ciKeys
            );
            message = "services.fleetmgr-store.ciKeys: each principal is letters, digits and ._@+- only.";
          }
          {
            # A fleet host has conf.fleet.delivery; a machine without the fleet's
            # options is no delivery host either.
            assertion = lib.attrByPath [ "conf" "fleet" "delivery" "url" ] null config == null;
            message =
              "services.fleetmgr-store is on a host that takes its configuration from a store"
              + " (conf.fleet.delivery.url is set). The store machine syncs from the forge, or is"
              + " managed by hand, so that a store that is down does not stop its own repair:"
              + " unset conf.fleet.delivery.url on it.";
          }
        ];

        users.users.${user} = {
          isSystemUser = true;
          group = user;
          description = "fleetmgr-store";
        };
        users.groups.${user} = { };
        users.groups.${cfg.socketGroup} = { };

        systemd.tmpfiles.settings."10-fleetmgr-store".${cfg.dataDir}.d = {
          inherit user;
          group = user;
          mode = "0750";
        };

        systemd.sockets.fleetmgr-store = {
          description = "fleetmgr-store's socket, for cloudflared";
          wantedBy = [ "sockets.target" ];
          listenStreams = [ socket ];
          socketConfig = {
            SocketUser = "root";
            SocketGroup = cfg.socketGroup;
            SocketMode = "0660";
            Accept = false;
          };
        };

        # Started at boot too, not only by the first request: a signed request
        # made before the service started is refused, as a replay could be.
        systemd.services.fleetmgr-store = {
          description = "fleetmgr-store, the store delivery hosts fetch their bundles from";
          wantedBy = [ "multi-user.target" ];
          requires = [ "fleetmgr-store.socket" ];
          after = [
            "fleetmgr-store.socket"
            "network.target"
          ];
          serviceConfig = sandbox // {
            ExecStart = "${lib.getExe cfg.package} -config ${configFile}";
            Restart = "on-failure";
          };
        };

        systemd.services.fleetmgr-store-prune = {
          description = "Prune fleetmgr-store to each id's newest versions";
          serviceConfig = sandbox // {
            Type = "oneshot";
            ExecStart = "${lib.getExe cfg.package} -config ${configFile} -prune";
            PrivateNetwork = true;
            RestrictAddressFamilies = [ "AF_UNIX" ];
          };
        };
        systemd.timers.fleetmgr-store-prune = {
          wantedBy = [ "timers.target" ];
          timerConfig = {
            OnCalendar = cfg.pruneInterval;
            Persistent = true;
            RandomizedDelaySec = "5m";
          };
        };
      }

      (lib.mkIf (cfg.backup.snapshotCommand != null || cfg.backup.copyTo != null) {
        systemd.tmpfiles.settings."10-fleetmgr-store-backup" = lib.mkIf (cfg.backup.copyTo != null) {
          ${cfg.backup.copyTo}.d = {
            user = "root";
            group = "root";
            mode = "0700";
          };
        };
        systemd.services.fleetmgr-store-backup = {
          description = "Keep a copy of fleetmgr-store that its service cannot change";
          path = [ pkgs.coreutils ];
          serviceConfig = {
            Type = "oneshot";
            ExecStart = backupScript;
            UMask = "0077";
          };
        };
        systemd.timers.fleetmgr-store-backup = {
          wantedBy = [ "timers.target" ];
          timerConfig = {
            OnCalendar = cfg.backup.interval;
            Persistent = true;
          };
        };
      })
    ]
  );
}
