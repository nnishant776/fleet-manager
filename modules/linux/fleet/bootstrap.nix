# First boot of a fleet machine: clone the configuration it was installed from
# into conf.fleet.localPath, at the revision the running system was built from,
# so that `git -C /etc/nixos rev-parse HEAD` describes the machine from the
# start. Runs until a checkout exists; after that the sync owns it. A host
# that takes its commits from a registry (fleet/delivery.nix) takes them as its
# syncs do, through the delivery step and its mirrors, never from the forge.
{
  config,
  lib,
  pkgs,
  ...
}:
let
  cfg = config.conf.fleet;
  # The commit to check out: none when the system was built from a tree with
  # uncommitted changes (a revision ending in -dirty), or from no git at all,
  # which has no revision anything could be checked out to.
  revision =
    if builtins.match "[0-9a-f]{40}|[0-9a-f]{64}" cfg.revision != null then cfg.revision else null;

  # Present only on a host that opted in to secrets; see fleet/secrets-sync.nix.
  secretsOn = config.conf.secrets.repo.url != null;
  secretsSync = import ../../../lib/secrets-sync.nix {
    inherit pkgs;
    nix = config.nix.package;
    pins = import ../../../lib/forge-host-keys.nix { text = config.conf.fleet.forge.sshHostKeys; };
  };
  secretsArgs = lib.escapeShellArgs [
    "--state"
    config.conf.secrets.statePath
    "--host"
    config.conf.host.name
  ];
  # Same file the configuration sync verifies against (see fleet/sync.nix).
  signers =
    if cfg.signing.allowedSignersFile != null then "${cfg.signing.allowedSignersFile}" else "/dev/null";

  # A host that takes its commits from a registry (fleet/delivery.nix) takes its
  # first ones as each of its syncs does: its identity, then the delivery
  # step, which checks the file and its manifest against the signers this
  # system was built with and fills the mirrors, then the secrets from the
  # mirror, and the checkout is cloned from the other. What the installer
  # seeded are the records the step and the syncs compare with; without
  # them, the manifest is the whole check. Nothing is taken unchecked.
  delivery = import ./delivery-step.nix { inherit config lib pkgs; };
  cloneFrom = if delivery.on then delivery.configMirror else cfg.repo.url;
  deliveryFirst = ''

    # Secrets before the configuration, as on any host; the unit retries.
    install -d -m 0755 /var/lib/fleet-sync
    rc=0
    ${lib.getExe secretsSync.sync} init ${secretsArgs} || rc=$?
    if [ "$rc" -ne 0 ]; then
      echo "fleetmgr-bootstrap: the identity could not be made (code $rc); retrying"
      exit 1
    fi
    rc=0
    ${lib.getExe delivery.step} || rc=$?
    case "$rc" in
      0 | 20) ;;
      10)
        # The registry could not be reached. A machine whose installer took
        # its file, checked it, and recorded it, from the registry or from a
        # file while the registry was down, goes on with it, as a sync keeps
        # what it has; one with no delivery yet waits for the registry.
        if [ ! -f ${delivery.dir}/last ]; then
          echo "fleetmgr-bootstrap: the registry could not be reached, and this machine has no delivery yet; retrying"
          exit 1
        fi
        echo "fleetmgr-bootstrap: the registry could not be reached; going on with the delivery the installer took"
        ;;
      *)
        echo "fleetmgr-bootstrap: the delivery step ended with code $rc: $(cat ${delivery.dir}/reason 2>/dev/null || true); retrying"
        exit 1
        ;;
    esac
    # As in the sync: every git command checks the objects it fetches.
    export GIT_CONFIG_COUNT=2 GIT_CONFIG_KEY_0=fetch.fsckObjects GIT_CONFIG_VALUE_0=true \
      GIT_CONFIG_KEY_1=gpg.format GIT_CONFIG_VALUE_1=ssh
    # A host that has a snapshot keeps it, as on a host without a registry.
    if [ ! -e ${lib.escapeShellArg config.conf.secrets.statePath}/secrets ]; then
      rc=0
      ${lib.getExe secretsSync.sync} sync ${secretsArgs} \
        --repo ${delivery.secretsMirror} \
        --ref ${lib.escapeShellArg "host/${config.conf.host.name}"} \
        --signers ${signers} || rc=$?
      if [ "$rc" -ne 0 ]; then
        echo "fleetmgr-bootstrap: secrets sync failed with code $rc; retrying"
        exit 1
      fi
    fi
  '';
  # What the registry delivered holds the commit this system was built from, at
  # its tip or before it; anything else is an older delivery, or another
  # history, and is not taken.
  deliveryRevision =
    if revision != null then
      ''
        if git -C "$tmp/checkout" merge-base --is-ancestor ${revision} HEAD 2>/dev/null \
           && git -C "$tmp/checkout" checkout --quiet ${revision}; then
          installed=${revision}
        else
          echo "fleetmgr-bootstrap: what the registry delivered does not hold ${revision}, the commit this system was built from; retrying"
          exit 1
        fi
      ''
    else
      ''
        echo "fleetmgr-bootstrap: this system was built from uncommitted changes; checkout left at the tip of ${cfg.repo.ref}, which its manifest names"
        installed="$(git -C "$tmp/checkout" rev-parse HEAD)"
      '';
  # The delivery the step took is this machine's now, as the sync makes it.
  deliveryRecord = ''

    if [ -f ${delivery.dir}/last.new ]; then
      mv -f ${delivery.dir}/last.new ${delivery.dir}/last
    fi
  '';

  bootstrap = pkgs.writeShellApplication {
    name = "fleetmgr-bootstrap";
    runtimeInputs = [
      pkgs.git
      pkgs.openssh
      pkgs.coreutils
      pkgs.systemd
    ];
    text = ''
      repo=${lib.escapeShellArg cfg.localPath}${
        lib.optionalString (secretsOn && !delivery.on) ''

          # Secrets before the configuration: accounts and passwords come from
          # the snapshot, so nothing is cloned until it exists. Exiting here
          # leaves the unit's condition true and the restart policy retrying.
          # A host that has a snapshot keeps it (the install fetched it, or the
          # checkout went missing later): the sync takes the next one, once it
          # has checked it against the configuration that will run with it,
          # which this clone cannot know. A host on the forge fetches over SSH
          # with its deploy keys, so its init makes them when missing.
          rc=0
          ${lib.getExe secretsSync.sync} init ${secretsArgs} --deploy-keys || rc=$?
          if [ "$rc" -eq 0 ] && [ ! -e ${lib.escapeShellArg config.conf.secrets.statePath}/secrets ]; then
            ${lib.getExe secretsSync.sync} sync ${secretsArgs} \
              --repo ${lib.escapeShellArg config.conf.secrets.repo.url} \
              --ref ${lib.escapeShellArg config.conf.secrets.repo.ref} \
              --signers ${signers} || rc=$?
          fi
          if [ "$rc" -ne 0 ]; then
            echo "fleetmgr-bootstrap: secrets sync failed with code $rc; retrying"
            exit 1
          fi
        ''
      }${lib.optionalString delivery.on deliveryFirst}
      ${lib.optionalString (!delivery.on) (import ./config-fetch.nix { inherit config lib; }).line}

      # Clone beside the target and move it into place, so a half-finished
      # clone never looks like a checkout.
      tmp="$(mktemp -d "$(dirname "$repo")/.fleetmgr-bootstrap.XXXXXX")"
      trap 'rm -rf "$tmp"' EXIT
      # Only the branch it tracks: with lib.mkFleet's hostBranches, the others
      # hold other hosts' definitions.
      git clone --single-branch --branch ${lib.escapeShellArg cfg.repo.ref} ${lib.escapeShellArg cloneFrom} "$tmp/checkout"
      installed=""
      ${
        if delivery.on then
          deliveryRevision
        else if revision != null then
          ''
            if git -C "$tmp/checkout" checkout --quiet ${revision}; then
              installed=${revision}
            else
              echo "fleetmgr-bootstrap: revision ${revision} not on ${cfg.repo.ref}; left at its tip, the sync will converge"
            fi
          ''
        else
          ''
            echo "fleetmgr-bootstrap: this system was built from uncommitted changes; checkout left at the tip of ${cfg.repo.ref}"
          ''
      }
      # Fleet machines pull; see fleet/sync.nix.
      git -C "$tmp/checkout" remote set-url --push origin no_push

      # The checkout belongs to the fleet, so whatever is there without one
      # goes; fleetmgr host enroll warns about it before the switch.
      if [ -d "$repo" ] && [ ! -L "$repo" ] && [ -n "$(ls -A "$repo")" ]; then
        echo "fleetmgr-bootstrap: replacing $repo, which holds no checkout"
      fi
      rm -rf "$repo"
      mv "$tmp/checkout" "$repo"

      # The revision the system was installed from is the first commit this
      # machine accepted, so the sync refuses an older one from its very first
      # run; see fleet/sync.nix. A checkout left at the tip records nothing,
      # and the first sync trusts what it fetches.
      if [ -n "$installed" ]; then
        accepted=/var/lib/fleet-sync/accepted
        install -d -m 0755 /var/lib/fleet-sync
        printf '%s\n' "$installed" > "$accepted.tmp" && chmod 0644 "$accepted.tmp" && mv -f "$accepted.tmp" "$accepted"
        # And the repository it came from, which the record holds for.
        printf '%s\n' ${lib.escapeShellArg cfg.repo.url} > "$accepted.url.tmp" && chmod 0644 "$accepted.url.tmp" && mv -f "$accepted.url.tmp" "$accepted.url"
      fi${lib.optionalString delivery.on deliveryRecord}

      # The audit rules loaded at boot, before the checkout existed, so they
      # watch its path as a name only; loading them again watches everything
      # in it from now on (audit/auditd.nix).
      systemctl try-restart audit-rules-nixos.service || true
      echo "fleetmgr-bootstrap: $repo at $(git -C "$repo" rev-parse HEAD)"
    '';
  };
in
{
  config = lib.mkIf (cfg.repo.url != null && config.conf.platform == "nixos") {
    systemd.services.fleetmgr-bootstrap = {
      description = "Clone the fleet configuration into ${cfg.localPath} on first boot";
      wantedBy = [ "multi-user.target" ];
      wants = [ "network-online.target" ] ++ lib.optional delivery.on "systemd-time-wait-sync.service";
      after = [
        "network-online.target"
      ]
      ++ lib.optionals delivery.on [
        "time-sync.target"
        "systemd-time-wait-sync.service"
      ];
      unitConfig.ConditionPathExists = "!${cfg.localPath}/.git";
      # Part of the configuration it clones; restarting it on a switch would
      # be pointless once a checkout exists, and the condition skips it then.
      restartIfChanged = false;
      serviceConfig = {
        Type = "oneshot";
        ExecStart = lib.getExe bootstrap;
        # No network yet on a machine that does not wait for it: keep trying.
        Restart = "on-failure";
        RestartSec = 60;
        # As for the sync: the secrets clone in /tmp goes with the run, even
        # one that is killed.
        PrivateTmp = true;
      };
    };

    # The sync needs the checkout; on first boot it waits for the clone.
    systemd.services.config-auto-update.after = [ "fleetmgr-bootstrap.service" ];
  };
}
