# Periodic sync of conf.fleet.repo into the local checkout, followed by a
# rebuild from it.
#
# Build and activation are separate steps: a build failure leaves the running
# system untouched (nothing to roll back), while an activation failure means
# the profile already moved and needs a rollback. Collapsing both into one
# `nixos-rebuild switch` would make the two failure modes indistinguishable.
{
  config,
  lib,
  pkgs,
  ...
}:
let
  cfg = config.conf.fleet;
  au = cfg.autoUpdate;

  # Public keys only, copied into the store. /dev/null when unset, which the
  # assertion below only allows for a host with no upstream.
  signers =
    if cfg.signing.allowedSignersFile != null then "${cfg.signing.allowedSignersFile}" else "/dev/null";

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

  # A host that takes its commits from the registry (fleet/delivery.nix) fetches
  # them from the two mirrors the delivery step fills, with no key; the
  # records keep naming conf.fleet.repo.url. Everything else is the same.
  delivery = import ./delivery-step.nix { inherit config lib pkgs; };
  configOrigin = if delivery.on then delivery.configMirror else cfg.repo.url;
  secretsRepo = if delivery.on then delivery.secretsMirror else config.conf.secrets.repo.url;
  # The bundle holds the host's branch of the secrets repository, whatever
  # conf.secrets.repo.ref says.
  secretsRef = if delivery.on then "host/${config.conf.host.name}" else config.conf.secrets.repo.ref;

  syncScript = pkgs.writeShellApplication {
    name = "config-auto-update";
    runtimeInputs = [
      pkgs.git
      pkgs.nixos-rebuild
      config.nix.package
      pkgs.coreutils
      pkgs.diffutils # cmp
      pkgs.getent
      pkgs.systemd
      pkgs.openssh # ssh-keygen, which git uses to verify SSH signatures
    ];
    text = ''
      repo=${lib.escapeShellArg cfg.localPath}
      ref=${lib.escapeShellArg cfg.repo.ref}
      host=${lib.escapeShellArg config.conf.host.name}

      log() { echo "config-auto-update: $*"; }

      # Why the last run stopped, for the notice every account gets
      # (fleet/sync-status.nix): what went wrong, in words for whoever is at
      # the machine, and since when. A run that ends well removes it. A fetch
      # that fails leaves it as it is, since the next run simply retries.
      status=/var/lib/fleet-sync/status
      target=""
      record() {  # record KIND MESSAGE: note the problem for everyone
        since="$(date -Is)"
        if [ -r "$status" ] && grep -qxF "kind=$1" "$status" && grep -qxF "commit=$target" "$status"; then
          since="$(sed -n 's/^since=//p' "$status")"
        fi
        tmp="$(mktemp "$status.XXXXXX")"
        printf 'kind=%s\ncommit=%s\nsince=%s\nmessage=%s\n${lib.optionalString delivery.on "delivery_format=1\\n"}' "$1" "$target" "$since" "$2" > "$tmp"
        chmod 0644 "$tmp"
        mv -f "$tmp" "$status"
      }
      stop() {  # stop KIND MESSAGE: record the problem and end the run
        record "$@"
        exit 1
      }

      # logind stops a user's systemd (user@<uid>.service) ten seconds after
      # their last session ends. An activation that reaches it while it stops
      # fails, though nothing is wrong with the configuration: home-manager
      # cannot switch the user's units, and switch-to-configuration cannot
      # reload them. So an activation first waits for those to stop, and one
      # that fails while one stopped is tried once more before it counts.
      # A user's systemd has a session of its own, and some sessions do not
      # keep it running either; the user's other sessions do.
      pinned() {  # pinned UID: whether a session keeps the user's systemd running
        for s in $(loginctl show-user "$1" -p Sessions --value 2>/dev/null); do
          case "$(loginctl show-session "$s" -p Class --value 2>/dev/null)" in
            manager | manager-early | background-light | none | "") ;;
            *) return 0 ;;
          esac
        done
        return 1
      }
      stopping() {  # the users whose systemd is stopping or about to
        loginctl list-users --no-legend 2>/dev/null | while read -r uid name _; do
          systemctl is-active --quiet "user@$uid.service" || continue
          [ "$(loginctl show-user "$uid" -p Linger --value 2>/dev/null)" = no ] || continue
          pinned "$uid" && continue
          echo "$name"
        done
        systemctl list-units --plain --no-legend --state=deactivating 'user@*.service' | cut -d' ' -f1
      }
      settle() {  # wait, for two minutes at most, until none is
        waited=0
        while users="$(stopping | tr '\n' ' ')" && [ -n "$users" ]; do
          if [ "$waited" -ge 120 ]; then
            log "activating while the systemd of ''${users% } still stops"
            return 0
          fi
          [ "$waited" -gt 0 ] || log "waiting for the systemd of ''${users% } to stop, after the last session ended"
          sleep 2
          waited=$((waited + 2))
        done
      }
      managers() { systemctl list-units --plain --no-legend --state=active 'user@*.service' | cut -d' ' -f1 | sort; }
      activate() {  # activate COMMAND...: run an activation, again once if a user's systemd stopped under it
        settle
        before="$(managers)"
        "$@" && return 0
        gone="$(comm -23 <(printf '%s\n' "$before") <(managers) | tr '\n' ' ')"
        [ -n "''${gone// }" ] || return 1
        log "the activation failed while ''${gone% } stopped; activating again"
        settle
        "$@"
      }

      # Whether the maintainer can still log in: the account and its keys, the
      # sudo rule, sshd's configuration and sshd itself. Activation restores
      # all of it, but only runs when the configuration or the secrets change,
      # so what a user with root broke would otherwise stay. Sets problem to
      # what is wrong. sudoers and sshd_config are compared by content with
      # what the system was built with, whether NixOS links or copies them.
      # Which account, and which file holds its keys, the system says in
      # etc/fleet/support (fleet/support.nix), so a new system is checked as
      # it defines support; a system without that file has no support account,
      # and nothing to check.
      problem=""
      support_intact() {  # support_intact SYSTEM
        local marker="$1/etc/fleet/support" user keys
        problem=""
        [ -r "$marker" ] || return 0
        user="$(sed -n 's/^user=//p' "$marker")"
        keys="$(sed -n 's/^keys=//p' "$marker")"
        if ! getent passwd "$user" >/dev/null; then
          problem="the account $user does not exist"
        elif [ ! -s "$keys" ]; then
          problem="the keys file $keys is missing or empty"
        elif ! cmp -s /etc/sudoers /etc/static/sudoers; then
          problem="/etc/sudoers differs from the one the system was built with"
        elif ! cmp -s /etc/ssh/sshd_config /etc/static/ssh/sshd_config; then
          problem="/etc/ssh/sshd_config differs from the one the system was built with"
        elif ! systemctl is-active --quiet sshd.service; then
          problem="sshd is not running"
        fi
        [ -z "$problem" ]
      }
      # Right after an activation, sshd may still be on its way up: support
      # counts as broken only when it stays so for half a minute.
      support_settles() {  # support_settles SYSTEM
        local waited=0
        until support_intact "$1"; do
          [ "$waited" -lt 30 ] || return 1
          sleep 3
          waited=$((waited + 3))
        done
      }
      # For a run that found the system already right: activate it again if
      # support is broken, and stop if that does not mend it.
      repair_support() {
        support_intact "$running" && return 0
        log "support access is broken ($problem); activating the running system again to repair it"
        "$running/bin/switch-to-configuration" test || true
        systemctl start sshd.service || true
        if support_intact "$running"; then
          log "repaired support access"
        else
          log "support access is still broken: $problem"
          stop support "Support access to this machine is broken and could not be repaired: $problem. Updates still apply; the maintainer cannot log in to help."
        fi
      }${lib.optionalString delivery.on ''

        # This machine takes its commits from the registry (fleet/delivery.nix):
        # the delivery step downloads and checks its file, or the one in its
        # inbox, and only then puts the commits in the mirrors the syncs below
        # fetch from. A run that finds nothing newer goes on with the mirrors
        # as they are.
        rc=0
        ${lib.getExe delivery.step} || rc=$?
        reason="$(cat ${delivery.dir}/reason 2>/dev/null || true)"
        case "$rc" in
          0 | 20) ;;
          10) exit 1 ;;  # the registry could not be reached; the next run retries
          21) stop delivery-missing "The registry has no update for this machine, so it is not updating. It keeps running its current configuration." ;;
          22) stop delivery-refused "The latest update for this machine from the registry failed its checks (''${reason:-a check failed}), so it is not taking it. It keeps running its current configuration." ;;
          23) stop time "This machine's clock is not synchronized, or reads earlier than its last update was signed, so it cannot tell whether an update is current and is not updating. It keeps running its current configuration." ;;
          24) stop delivery-behind "The registry holds an older update for this machine than the one it has (of ''${reason:-its commits}), so it is not updating for now. It keeps running its current configuration." ;;
          25) stop rollback "The registry has served this machine an older update than the one it has (of ''${reason:-its commits}) several runs in a row; it could be an attempt to take the machine back. It keeps running its current configuration." ;;
          26) stop stale "The update this machine has from the registry is past the date the maintainer vouched for it until, and no newer one has arrived, so it is not updating. It keeps running its current configuration." ;;
          # The file in the inbox failed a check: whoever put it there over SSH
          # sees why, and the next run asks the registry. No notice.
          27) log "the file in the inbox was refused (''${reason:-a check failed}); the next run asks the registry"; exit 1 ;;
          *) log "the delivery step failed with code $rc"; exit 1 ;;
        esac

        # Every git command of this run's syncs checks the objects it fetches
        # and reads signatures as SSH ones, until the commits are recorded.
        export GIT_CONFIG_COUNT=2 GIT_CONFIG_KEY_0=fetch.fsckObjects GIT_CONFIG_VALUE_0=true \
          GIT_CONFIG_KEY_1=gpg.format GIT_CONFIG_VALUE_1=ssh
      ''}${lib.optionalString secretsOn ''

        # The snapshot of the secrets the running system was last activated
        # with. Activation is what decrypts them into /run/secrets, so a
        # snapshot that moved while the configuration did not needs one more
        # activation. A run that fails at it leaves the record as it was, and
        # the next run tries again.
        applied=/var/lib/fleet-sync/secrets-applied
        snapshot() { readlink ${lib.escapeShellArg config.conf.secrets.statePath}/secrets 2>/dev/null || true; }
        record_applied() {
          install -d -m 0755 /var/lib/fleet-sync
          snapshot > "$applied.tmp" && chmod 0644 "$applied.tmp" && mv -f "$applied.tmp" "$applied"
        }
        # The snapshot the running system was last activated with, while the
        # state directory still holds it. Every run keeps it, so that a
        # system that fails to start with a new one can go back to it.
        applied_name() {
          local a
          a="$(cat "$applied" 2>/dev/null || true)"
          a="''${a#snapshots/}"
          if [ -n "$a" ] && [ -d ${lib.escapeShellArg config.conf.secrets.statePath}/snapshots/"$a" ]; then
            echo "$a"
          fi
        }
        keep=()
        if [ -n "$(applied_name)" ]; then
          keep=(--keep "$(applied_name)")
        fi
        # use NAME: makes the snapshot NAME the one in use, which the next
        # activation, and the next boot, decrypt. The one it replaces stays.
        use() { ${lib.getExe secretsSync.sync} use ${secretsArgs} --snapshot "$1" "''${keep[@]}" >/dev/null; }
        # The snapshot to go back to when an activation with a new one fails,
        # set just before the new one is used.
        back=""
        go_back() {  # go_back: makes the snapshot to go back to the one in use again
          if [ -z "$back" ]; then
            log "there is no earlier snapshot of the secrets to go back to"
            return 1
          fi
          if [ "$(snapshot)" != "snapshots/$back" ]; then
            log "going back to the secrets of snapshots/$back"
            use "$back"
          fi
        }

        # Secrets first: a host whose snapshot cannot be refreshed or verified
        # must not go on to build and activate against a stale one. The new
        # snapshot is only made here, and the one in use stays: sops-nix
        # decrypts every secret a system declares at activation, and at boot,
        # all of them or none, so a snapshot that lacks one would leave this
        # machine without any, its login keys included. Which configuration
        # will run with it is known only once that is fetched and built; it
        # is checked against that, below, and becomes the one in use just
        # before the activation.
        rc=0
        staged="$(${lib.getExe secretsSync.sync} sync ${secretsArgs} \
          --repo ${lib.escapeShellArg secretsRepo} \
          --ref ${lib.escapeShellArg secretsRef} \
          --signers ${signers} --stage "''${keep[@]}")" || rc=$?
        staged="''${staged##*$'\n'}"
        # The users whose own branch the sync could not take a file from. The
        # state directory is root-only, so the notice every account gets
        # (fleet/sync-status.nix) reads a copy here.
        userProblems=/var/lib/fleet-sync/user-problems
        if [ -s ${lib.escapeShellArg config.conf.secrets.statePath}/user-problems ]; then
          install -d -m 0755 /var/lib/fleet-sync
          install -m 0644 ${lib.escapeShellArg config.conf.secrets.statePath}/user-problems "$userProblems.tmp" \
            && mv -f "$userProblems.tmp" "$userProblems"
        else
          rm -f "$userProblems"
        fi
        if [ "$rc" -ne 0 ]; then
          log "secrets sync failed with code $rc"
          case "$rc" in
            10) exit 1 ;;  # the fetch failed; the next run retries
            11) stop secrets-signature "The latest change to this machine's secrets is not signed by a trusted key, so the machine is not updating. It keeps running its current configuration." ;;
            15) stop secrets-key "The latest change to this machine's secrets holds a file this machine's key cannot open, so it is not taking it, nor updating. It keeps running its current configuration with the secrets it has." ;;
            16) stop secrets-rollback "The latest change to this machine's secrets does not follow the one it last accepted, so it is not updating; it could be an attempt to bring back old secrets. It keeps running its current configuration. If the history was rewritten on purpose, remove /var/lib/fleet/accepted/host on this machine to accept it." ;;
            *)  stop secrets "This machine could not refresh or verify its secrets, so it is not updating. It keeps running its current configuration." ;;
          esac
        fi
      ''}

      if [ ! -d "$repo/.git" ]; then
        # The first-boot clone makes it whenever it is missing, and keeps
        # trying until it can, so a machine whose checkout was lost, whatever
        # the cause, mends itself.
        log "no git checkout at $repo; starting the first-boot clone to make it"
        systemctl start --no-block fleetmgr-bootstrap.service || log "could not start fleetmgr-bootstrap"
        stop checkout "The configuration checkout at $repo is missing, so this machine cannot update until it is made again."
      fi

      # The checkout is evaluated as root; whoever can write it owns the machine.
      owner="$(stat -c %U "$repo")"
      mode="$(stat -c %a "$repo")"
      if [ "$owner" != root ] || [ $(( 8#$mode & 8#022 )) -ne 0 ]; then
        log "refusing: $repo is owned by $owner with mode $mode; it must be root-owned and not group- or world-writable"
        stop checkout "The configuration checkout at $repo has the wrong owner or permissions, so this machine will not update from it."
      fi

      # Fleet machines pull. The push URL is set to something that cannot
      # work, on every run, so a stray `git push` from this checkout fails.
      # The real control is the read-only credential the machine holds.
      git -C "$repo" remote set-url --push origin no_push
      # And it fetches from the URL its configuration names, set on every run,
      # so a change of repository reaches the checkout: the next fetch comes
      # from the new one, and resetLocalChanges moves the checkout over, even
      # to an unrelated history. What it fetches is verified as always.
      git -C "$repo" remote set-url origin ${lib.escapeShellArg configOrigin}
      # Only the branch it tracks, even for a git fetch run by hand: with
      # lib.mkFleet's hostBranches, the other branches hold other hosts'
      # definitions.
      git -C "$repo" config remote.origin.fetch "+refs/heads/$ref:refs/remotes/origin/$ref"
      ${lib.optionalString (!delivery.on) (import ./config-fetch.nix { inherit config lib; }).line}

      # The network may not be up yet on a machine that does not wait for it
      # at boot, so the fetch is retried with a growing pause.
      attempt=0
      until git -C "$repo" fetch --prune origin "$ref"; do
        attempt=$((attempt + 1))
        if [ "$attempt" -ge 10 ]; then
          log "fetch of $ref failed after $attempt attempts"
          exit 1
        fi
        sleep $((attempt * 15))
      done
      target="$(git -C "$repo" rev-parse FETCH_HEAD)"
      before="$(git -C "$repo" rev-parse HEAD)"

      # Nothing is checked out, built or activated unless the fetched commit
      # carries an SSH signature from the signers file this configuration ships.
      if ! git -C "$repo" -c gpg.ssh.allowedSignersFile=${signers} verify-commit "$target" >/dev/null 2>&1; then
        log "refusing: commit $target on $ref is not signed by an allowed signer"
        stop signature "The latest configuration change is not signed by a trusted key, so this machine is not applying it. It keeps running its current configuration."
      fi

      # A signature says who made a commit, not that it is the latest: anyone
      # who can push could serve an old signed commit again and take the
      # machine back to it. So the machine remembers the last commit it
      # accepted, and takes only that commit or one that follows it.
      # That holds when the configuration moves to another repository too: the
      # record never starts over by itself, since right after a move anyone
      # who can push to the new repository could serve an old commit of it. A
      # new URL for the same history passes as it is. A move to another
      # history stops until the record is removed on the machine, right after
      # the switch that moved it. The URL kept beside the record only tells
      # the two apart.
      accepted=/var/lib/fleet-sync/accepted
      url=${lib.escapeShellArg cfg.repo.url}
      if [ -s "$accepted" ]; then
        last="$(cat "$accepted")"
        if ! git -C "$repo" merge-base --is-ancestor "$last" "$target" 2>/dev/null; then
          if [ -s "$accepted.url" ] && [ "$(cat "$accepted.url")" != "$url" ]; then
            log "refusing: $target on $ref of $url does not follow $last, the last commit this machine accepted, from $(cat "$accepted.url")"
            stop moved "This machine's configuration now comes from $url, whose history does not include the commit it last applied, from $(cat "$accepted.url"), so it is not applying it. It keeps running its current configuration. If the move was on purpose, remove /var/lib/fleet-sync/accepted on this machine right after the switch that moved it; its next sync then starts from the newest commit there."
          fi
          log "refusing: $target on $ref does not follow $last, the last commit this machine accepted"
          stop rollback "The latest configuration change does not follow the one this machine last applied, so it is not applying it; it could be an attempt to take the machine back to an older configuration. It keeps running its current configuration. If the history was rewritten on purpose, remove /var/lib/fleet-sync/accepted on this machine to accept it."
        fi
      fi

      ${
        if au.resetLocalChanges then
          ''
            git -C "$repo" reset --hard "$target"
          ''
        else
          ''
            if ! git -C "$repo" merge --ff-only "$target"; then
              log "$repo has diverged from origin/$ref and cannot fast-forward"
              log "this machine is parked on a revision no upstream describes"
              stop diverged "The configuration checkout at $repo has changes of its own and cannot follow $ref, so this machine is not updating. It keeps running its current configuration."
            fi
          ''
      }

      # The checkout belongs to the fleet: it is the verified commit and
      # nothing else. HEAD is detached at it, origin is the only remote, and
      # it holds only the branch it tracks, so what a machine set up by hand
      # or moved from another repository left behind goes. Local branches go
      # too when local changes do. Best effort: a failure is logged, and
      # never stops the update.
      tidy() {
        git -C "$repo" checkout -q --detach "$target" || return 1
        git -C "$repo" remote | while read -r r; do
          [ "$r" = origin ] || git -C "$repo" remote remove "$r" || exit 1
        done || return 1
        # --no-deref: origin/HEAD is a symbolic ref, and deleting through it
        # would delete the branch it names.
        git -C "$repo" for-each-ref --format='%(refname)' refs/remotes/origin | while read -r r; do
          [ "$r" = "refs/remotes/origin/$ref" ] || git -C "$repo" update-ref --no-deref -d "$r" || exit 1
        done || return 1${lib.optionalString au.resetLocalChanges ''

          git -C "$repo" for-each-ref --format='%(refname:short)' refs/heads | while read -r b; do
            git -C "$repo" branch -q -D "$b" || exit 1
          done || return 1''}
      }
      tidy || log "could not tidy $repo; it stays at $target"

      # Recorded now, before the build: the commit is verified and checked
      # out, and a build that fails is fixed by a newer commit on top of it.
      printf '%s\n' "$target" > "$accepted.tmp" && chmod 0644 "$accepted.tmp" && mv -f "$accepted.tmp" "$accepted"
      printf '%s\n' "$url" > "$accepted.url.tmp" && chmod 0644 "$accepted.url.tmp" && mv -f "$accepted.url.tmp" "$accepted.url"${lib.optionalString delivery.on ''

        # The syncs took the commits of the delivery the step checked: its
        # freshness record is now this machine's (fleet/delivery.nix).
        if [ -f ${delivery.dir}/last.new ]; then
          mv -f ${delivery.dir}/last.new ${delivery.dir}/last
        fi
        unset GIT_CONFIG_COUNT GIT_CONFIG_KEY_0 GIT_CONFIG_VALUE_0 GIT_CONFIG_KEY_1 GIT_CONFIG_VALUE_1''}
      after="$(git -C "$repo" rev-parse HEAD)"
      log "revision $before -> $after (tracking $ref)"${lib.optionalString secretsOn ''

        # The new snapshot must hold every secret the configuration that will
        # run with it declares, or activation would decrypt none of them;
        # refuse before building. That configuration is the one at $repo:
        # once it builds, it is either the new system this run switches to,
        # or the same as the running one. Checking against it, and not the
        # running one, is what lets a configuration and its secrets change
        # together, as when a new secret arrives with the configuration that
        # uses it, or an account goes from both at once. Changed apart, the
        # first to arrive waits for the other, with this notice, and the host
        # keeps running with the snapshot it has.
        rc=0
        ${lib.getExe secretsSync.sync} check ${secretsArgs} --config "$repo" --snapshot "$staged" || rc=$?
        if [ "$rc" -ne 0 ]; then
          log "secrets check failed with code $rc"
          stop secrets-missing "The latest configuration needs a secret that this machine's latest secrets do not have, so neither is applied. The machine keeps running its current configuration with the secrets it has."
        fi
      ''}

      if ! newSystem="$(nix build --no-link --print-out-paths \
            "$repo#nixosConfigurations.$host.config.system.build.toplevel")"; then
        log "build of $after failed — running system left untouched"
        stop build "The latest configuration does not build on this machine, so it keeps running its current one."
      fi

      running="$(readlink -f /run/current-system)"${lib.optionalString secretsOn ''

        # The new snapshot passed every check: it is the one in use from here
        # on, for the activation below and for the next boot. Until that
        # activation succeeds, the one to go back to is the snapshot the
        # running system was activated with, or, when that is gone, the one
        # in use now.
        back="$(applied_name)"
        if [ -z "$back" ]; then
          back="$(snapshot)"
          back="''${back#snapshots/}"
        fi
        if [ "$(snapshot)" != "snapshots/$staged" ] && ! use "$staged"; then
          stop secrets "This machine could not refresh or verify its secrets, so it is not updating. It keeps running its current configuration."
        fi''}
      if [ "$newSystem" = "$running" ]; then${lib.optionalString secretsOn ''

        if [ "$(snapshot)" != "$(cat "$applied" 2>/dev/null || true)" ]; then
          # The configuration is the same and the secrets are not: the running
          # system is activated again, so they reach /run/secrets and the units
          # that use them restart. test, not switch: the boot entry is right.
          log "secrets changed to $(snapshot); activating the running system again"
          if activate "$running/bin/switch-to-configuration" test; then
            if support_settles "$running"; then
              record_applied
              log "running $after with the secrets of $(snapshot)"
              rm -f "$status"
              exit 0
            fi
            kind=support-rollback
            failed="Support access to this machine broke with its new secrets ($problem)"
          else
            kind=activation
            failed="This machine could not start with its new secrets"
          fi
          # The snapshot it ran with comes back and is activated again, so
          # neither the running system nor the next boot is left with secrets
          # it failed to start with, or that locked the maintainer out. The
          # next run tries again.
          log "$failed"
          if go_back; then
            if activate "$running/bin/switch-to-configuration" test; then
              systemctl start sshd.service || true
              record_applied
              log "running $after again with the secrets of $(snapshot)"
              stop "$kind" "$failed, so it went back to the ones it had. It keeps running its current configuration."
            fi
            log "activating it again with the secrets of $(snapshot) failed too"
          fi
          stop "$kind" "$failed, and going back to the ones it had failed too. Some services may not be running."
        fi''}
        log "already running the configuration at $after"
        repair_support
        rm -f "$status"
        exit 0
      fi

      # Target this generation by number, not `--rollback` ("one back"), which
      # would quietly downgrade the machine if the switch failed before moving
      # the profile.
      systemProfile=/nix/var/nix/profiles/system
      previousLink="$(basename "$(readlink "$systemProfile")")"
      previousGen="''${previousLink#system-}"
      previousGen="''${previousGen%-link}"
      log "activating $newSystem (current generation $previousGen)"

      # The generation this run started from, activated again with the
      # snapshot it ran with: the pair that last worked, for the running
      # system and for the next boot alike. The secrets go back only with the
      # generation, since the new snapshot was checked against the new one.
      roll_back() {${lib.optionalString secretsOn ''

        go_back || log "generation $previousGen starts with the secrets of $(snapshot)"''}
        nix-env -p "$systemProfile" --switch-generation "$previousGen" \
          && activate "$systemProfile/bin/switch-to-configuration" switch
      }

      # A new system that still has a support account (it says so in
      # etc/fleet/support) must leave the maintainer able to log in. If it
      # does not, the switch is undone, whether rollbackOnFailure is on or
      # not: losing access to a machine is not acceptable, and a machine
      # nobody can reach cannot be fixed from afar. A new system that turns
      # support off is left as it is. The next run tries the switch again,
      # as after a failed activation.
      support_or_roll_back() {
        support_settles "$newSystem" && return 0
        broke="$problem"
        log "support access is broken after the switch ($broke); returning to generation $previousGen, whatever rollbackOnFailure says"
        if ! roll_back; then
          log "ROLLBACK FAILED; the system may be in a mixed state"
          stop support "The latest configuration broke support access to this machine ($broke), and going back to the previous one failed. This machine may be partly updated, and the maintainer may not be able to log in to help."
        fi
        systemctl start sshd.service || true${lib.optionalString secretsOn ''

          record_applied''}
        if support_intact "$(readlink -f "$systemProfile")"; then
          log "rolled back to generation $previousGen; support access works again"
          stop support-rollback "The latest configuration broke support access to this machine ($broke), so it went back to its previous one. It keeps running that until a fixed configuration arrives."
        fi
        log "support access is still broken after the rollback: $problem"
        stop support "The latest configuration broke support access to this machine ($broke), and going back to the previous one did not mend it ($problem). The maintainer cannot log in to help."
      }

      if ! activate nixos-rebuild switch --flake "$repo#$host"; then
        ${
          if au.rollbackOnFailure then
            ''
              log "activation failed — returning to generation $previousGen"
              if roll_back; then${lib.optionalString secretsOn ''

                record_applied''}
                log "rolled back to generation $previousGen; this machine no longer"
                log "matches $after and will show as drift until upstream is fixed"
                stop activation "The latest configuration failed to start, so this machine went back to its previous one."
              else
                log "ROLLBACK FAILED; the system may be in a mixed state"
                stop activation "The latest configuration failed to start, and going back to the previous one failed too. This machine may be partly updated."
              fi
            ''
          else
            ''
              # Left as it is, unless that leaves the maintainer locked out. The
              # new snapshot stays with the new generation, which the next boot
              # starts, and which it was checked against.
              support_or_roll_back
              log "activation failed at $after and rollbackOnFailure is off —"
              log "leaving the system as it is, which may be partially activated"
              stop activation "The latest configuration failed to start. This machine may be partly updated."
            ''
        }
      fi

      support_or_roll_back${lib.optionalString secretsOn ''

        record_applied''}
      rm -f "$status"

      # Reported, not acted on: rolling back on any degraded state would put a
      # machine with one pre-existing failed unit into a rollback loop on every
      # tick. A real health gate would need to compare against a baseline.
      state="$(systemctl is-system-running || true)"
      log "system state after switch: $state"
      if [ "$state" != "running" ]; then
        systemctl --failed --no-legend --plain || true
      fi

      ${lib.optionalString au.allowReboot ''
        booted="$(readlink -f /run/booted-system/kernel /run/booted-system/initrd 2>/dev/null || true)"
        built="$(readlink -f "$newSystem/kernel" "$newSystem/initrd" 2>/dev/null || true)"
        if [ "$booted" != "$built" ]; then
          log "kernel or initrd changed — rebooting"
          systemctl reboot
        fi
      ''}

      log "done at $after"
    '';
  };
  # null means "sync if this machine has an upstream at all", so a fleet host
  # converges by virtue of having been given a repository and a standalone
  # machine is left alone. An explicit value wins either way.
  enabled = if au.enable != null then au.enable else cfg.repo.url != null;
in
{
  config = lib.mkMerge [
    {
      assertions = [
        {
          assertion = cfg.repo.url == null || cfg.signing.allowedSignersFile != null;
          message =
            "conf.fleet.repo.url is set but conf.fleet.signing.allowedSignersFile"
            + " is null: a fleet host must verify what it fetches before building it.";
        }
        {
          assertion =
            !(import ./config-fetch.nix { inherit config lib; }).ssh || config.conf.secrets.repo.url != null;
          message =
            "conf.fleet.repo.url is an SSH address, which this host would fetch with its"
            + " own configuration key, but conf.secrets.repo.url is null, so it has no"
            + " identity and no key. Set conf.secrets.repo.url, or give an https://"
            + " address for a public repository.";
        }
        {
          assertion = cfg.repo.url == null || !(lib.hasPrefix "http://" cfg.repo.url);
          message =
            "conf.fleet.repo.url uses plain http://, which lets anyone on the path"
            + " serve configuration to this machine. Use https:// or ssh.";
        }
        {
          assertion = !(au.enable == true && cfg.repo.url == null);
          message =
            "conf.fleet.autoUpdate.enable is true but"
            + " conf.fleet.repo.url is null: there is nothing to sync from."
            + " Leave enable unset to have it follow whether a repository is"
            + " configured.";
        }
      ];
    }

    (lib.mkIf (enabled && cfg.repo.url != null && config.conf.platform == "nixos") {

      systemd.services.config-auto-update = {
        description = "Sync ${cfg.localPath} from ${cfg.repo.ref} and rebuild";
        documentation = [ "https://github.com/nnishant776/fleet-manager" ];

        after = [ "network-online.target" ];
        wants = [ "network-online.target" ];

        # Required because this service is part of the configuration it
        # activates; otherwise switch-to-configuration restarts it mid-run and
        # the run is killed by its own success.
        restartIfChanged = false;

        # Not sandboxed further: this unit exists to replace the running system,
        # so it needs /nix, /etc, /boot and the profile writable, and ProtectHome
        # would break nix's cache under /root. PrivateTmp is the one thing that
        # costs nothing.
        serviceConfig = {
          Type = "oneshot";
          PrivateTmp = true;
          ExecStart = lib.getExe syncScript;
          # /var/lib/fleet-sync, readable by every account, holds the status
          # file the notice in fleet/sync-status.nix reads, and the last commit
          # this machine accepted.
          StateDirectory = "fleet-sync";
          StateDirectoryMode = "0755";
        };
      };

      # None with autoUpdate.dates = null: the host syncs by hand only, and the
      # unit above runs only when something starts it.
      systemd.timers.config-auto-update = lib.mkIf (au.dates != null) {
        description = "Timer for ${cfg.localPath} configuration sync";
        wantedBy = [ "timers.target" ];
        timerConfig = {
          OnCalendar = au.dates;
          RandomizedDelaySec = au.randomizedDelaySec;
          # Machines that were off at the scheduled time still converge.
          Persistent = true;
        };
      };
    })
  ];
}
