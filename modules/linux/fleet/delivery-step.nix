# What a delivery host (conf.fleet.delivery.url) does at each sync before
# today's syncs run: shared by the sync (sync.nix), which runs the step, and
# fleet/delivery.nix, which makes the units it uses. `on` says whether this
# host takes deliveries at all; on a host that does not, nothing here is
# used.
#
# The step decides about the clock, has an unprivileged unit download and
# decrypt the host's file (or read it from the inbox, where the maintainer
# puts one over SSH when the registry fails), checks the bundle and its manifest as root in a
# repository of its own, and only when every check has passed puts the
# commits in two mirrors, root's alone, that the syncs then fetch from. Its
# exit status tells the sync what to record:
#    0  a new delivery passed, and the mirrors hold it
#   10  the registry could not be reached; the next run tries again
#   20  nothing newer at the registry; the mirrors hold what was taken last
#   21  the registry has no file for this host (delivery-missing)
#   22  the file failed a check (delivery-refused), the reason in dir/reason
#   23  the clock is not synchronized, or wrong (time)
#   24  the file is older than what the host has (delivery-behind)
#   25  ... for more than three runs in a row (rollback)
#   26  what the host has passed its window, and nothing newer passed (stale)
#   27  the file in the inbox failed a check, the reason in dir/reason; no
#       notice: whoever put it there sees it, and the next run asks the
#       registry
{
  config,
  lib,
  pkgs,
}:
let
  cfg = config.conf.fleet;
  d = cfg.delivery;
  host = config.conf.host.name;
  state = config.conf.secrets.statePath;

  dir = "/var/lib/fleet-sync/delivery";
  # The unprivileged unit's state directory: DynamicUser keeps it under
  # /var/lib/private, which only root can enter.
  handoff = "/var/lib/private/fleetmgr-delivery";
  unit = "fleetmgr-delivery-fetch";
  # The file the maintainer puts in the inbox over SSH (fleetmgr host deliver
  # --protocol ssh), and the unit that reads it, as stage one, with no
  # network.
  inbox = "${dir}/inbox";
  inboxFile = "${inbox}/${toString d.id}.age";
  fileUnit = "fleetmgr-delivery-file";

  tool = (import ../../../lib/delivery.nix { inherit pkgs; }).tool;

  signers =
    if cfg.signing.allowedSignersFile != null then "${cfg.signing.allowedSignersFile}" else "/dev/null";

  step = pkgs.writeShellApplication {
    name = "fleetmgr-delivery-step";
    runtimeInputs = [
      tool
      pkgs.coreutils
      pkgs.gnused
      pkgs.gnugrep
      pkgs.git
      pkgs.systemd
      pkgs.util-linux
    ];
    text = ''
      dir=${dir}
      handoff=${handoff}
      unit=${unit}.service
      inboxed=${inboxFile}
      host=${lib.escapeShellArg host}
      ref=${lib.escapeShellArg cfg.repo.ref}
      state=${lib.escapeShellArg state}
      max=${toString d.maxBytes}

      log() { echo "fleetmgr-delivery: $*"; }
      # Why the file was refused, in words for the notice every account gets.
      say() { printf '%s\n' "$*" > "$dir/reason"; }

      umask 077
      install -d -m 0700 "$dir"
      # The sync and the first-boot clone both run this step: one at a time.
      exec 9>"$dir/lock"
      flock 9
      rm -f "$dir/reason"
      export GIT_CONFIG_NOSYSTEM=1 GIT_CONFIG_GLOBAL=/dev/null GIT_TERMINAL_PROMPT=0

      # The clock first: a machine whose clock has not been synchronized
      # decides nothing about windows.
      if ! systemctl is-active --quiet systemd-time-wait-sync.service; then
        log "the clock is not synchronized, so nothing is decided about deliveries"
        exit 23
      fi
      now="$(date +%s)"

      # The freshness record: what the last delivery that passed every check
      # said, and the ETag of the file it came in.
      # first KEY FILE: the value of the first KEY= line of FILE
      first() { sed -n "/^$1=/{s///p;q}" "$2"; }
      record() {
        if [ -f "$dir/last" ]; then
          first "$1" "$dir/last"
        fi
      }
      seconds() {  # seconds TIME: a time of the record, or nothing
        [[ "$1" =~ ^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}Z$ ]] && date -u -d "$1" +%s 2>/dev/null || true
      }
      etag="$(record etag)"
      [[ "$etag" =~ ^\"[0-9a-f]{64}\"$ ]] || etag=""
      not_after="$(seconds "$(record not_after)")"
      signed="$(seconds "$(record tagger_date)")"
      if [ -n "$signed" ] && [ "$now" -lt "$signed" ]; then
        log "the clock reads $(date -u -d "@$now" +%FT%TZ), before $(record tagger_date), when the delivery this machine has was signed"
        exit 23
      fi
      # Past its window, the run ends stale whatever the registry answers, unless
      # a newer delivery passes; it still asks.
      stale=0
      if [ -n "$not_after" ] && [ "$now" -ge "$not_after" ]; then
        stale=1
        log "the delivery this machine has was good until $(record not_after)"
      fi
      end() {  # end CODE: end the run, stale before anything but the clock
        if [ "$stale" -eq 1 ]; then
          exit 26
        fi
        exit "$1"
      }

      # A file in the inbox comes before the registry. Only root writes
      # there: fleetmgr, as support over SSH, when the registry fails. Stage
      # one reads it with no network, every check is the same, and it is
      # removed when the run ends, whatever became of it. A file from the
      # inbox that fails a check ends the run with 27, not with a notice:
      # whoever put it there sees why, and the next run asks the registry.
      source=registry via=""
      thefile="the registry's file"
      refuse() {  # refuse: the file failed a check, the reason in dir/reason
        if [ "$source" = local ]; then
          log "the file in the inbox was refused: $(cat "$dir/reason" 2>/dev/null || true)"
          end 27
        fi
        end 22
      }
      if [ -e "$inboxed" ] || [ -L "$inboxed" ]; then
        trap 'rm -f -- "$inboxed"' EXIT
        source=local via=", from the inbox" thefile="the file in the inbox" unit=${fileUnit}.service
        info="$(stat -c '%F|%u|%h|%s' -- "$inboxed")"
        if ! [[ "$info" =~ ^regular\ (empty\ )?file\|0\|1\|([0-9]+)$ ]] || [ "''${BASH_REMATCH[2]}" -gt "$max" ]; then
          log "the file in the inbox is not a file of root's, with one link, of at most $max bytes"
          say "it is not a file root put there, of at most $max bytes"
          refuse
        fi
        log "taking the file in the inbox instead of asking the registry"
      fi

      # Without both mirrors nothing counts as unchanged.
      if [ ! -d "$dir/config.git" ] || [ ! -d "$dir/secrets.git" ]; then
        etag=""
      fi

      # Stage one, in its sandbox: download, decrypt, filter.
      printf 'etag=%s\n' "$etag" > "$dir/request"
      if ! systemctl start "$unit"; then
        log "stage one did not finish in its sandbox; see journalctl -u $unit"
        say "the download did not finish in its sandbox"
        refuse
      fi

      # What it left. Stage one has exited and its control group is gone, so
      # nothing writes there now; root takes only regular files of its own
      # user, of a size it expects, and never runs git in its directory.
      owner="$(stat -c %u "$handoff")"
      if [ "$(stat -c '%u %a' /var/lib/private)" != "0 700" ] || [ "$owner" = 0 ]; then
        log "$handoff is not the download's own directory"
        say "the download left its file where root cannot trust it"
        refuse
      fi
      handed() {  # handed NAME LIMIT: a regular file of stage one's, not linked, of at most LIMIT bytes
        local info
        info="$(stat -c '%F|%u|%h|%s' "$handoff/$1" 2>/dev/null)" || return 1
        [[ "$info" =~ ^regular\ (empty\ )?file\|([0-9]+)\|1\|([0-9]+)$ ]] || return 1
        [ "''${BASH_REMATCH[2]}" = "$owner" ] && [ "''${BASH_REMATCH[3]}" -le "$2" ]
      }
      if ! handed result 4096; then
        log "the download left no result root can take"
        say "the download left no result"
        refuse
      fi
      result="$(first result "$handoff/result")"
      case "$result" in
        new) ;;
        unchanged)
          if [ -z "$etag" ]; then
            log "the registry answered that nothing changed to a request that named no file"
            end 10
          fi
          if [ "$source" = local ]; then
            log "the file in the inbox is the one this machine took last"
            end 20
          fi
          rm -f "$dir/behind"
          log "the registry has nothing newer than the delivery this machine has"
          end 20
          ;;
        missing)
          log "the registry has no file for this machine's id"
          end 21
          ;;
        unreachable)
          log "the registry could not be reached; the next run tries again"
          end 10
          ;;
        refused)
          case "$(first reason "$handoff/result")" in
            too-large) say "the file is larger than this machine takes" ;;
            not-age) say "the file is not encrypted with age" ;;
            decrypt) say "the file does not decrypt with this machine's bundle key, or it is damaged" ;;
            refs) say "the file does not hold exactly the branches of a delivery" ;;
            bundle) say "the bundle in the file is damaged or not complete" ;;
            fsck) say "git's checks of the objects in the file failed" ;;
            manifest) say "the registry's manifest for this machine is not that of a delivery" ;;
            token) say "the registry asks for a token elsewhere than from itself, or for more than reading" ;;
            redirect) say "the registry sent the file on to an address this machine does not take it from" ;;
            blob) say "the file the registry sent is not the one its manifest names" ;;
            padding) say "the file does not hold a bundle padded as a delivery's is" ;;
            *) say "the file failed a check" ;;
          esac
          log "the download refused the file: $(cat "$dir/reason")"
          refuse
          ;;
        *)
          log "the download left a result this machine does not know"
          say "the download left a result this machine does not know"
          refuse
          ;;
      esac
      new_etag="$(first etag "$handoff/result")"
      seq="$(first seq "$handoff/result")"
      [[ "$seq" =~ ^[0-9]{0,18}$ ]] || seq=""
      if ! [[ "$new_etag" =~ ^\"[0-9a-f]{64}\"$ ]] || ! handed bundle "$max"; then
        log "the download left no file root can take"
        say "the download left no file root can take"
        refuse
      fi

      # Stage two: root's own copy, in a repository root makes.
      work="$dir/work"
      rm -rf "$work"
      install -d -m 0700 "$work"
      cp -- "$handoff/bundle" "$work/bundle"
      rm -f -- "$handoff/bundle"
      rc=0
      fleetmgr-delivery check --bundle "$work/bundle" --repo "$work/repo" \
        --host "$host" --id ${lib.escapeShellArg d.id} --registry ${lib.escapeShellArg d.url} \
        --window-days ${toString d.windowDays} --signers ${signers} \
        --reason "$dir/reason" --now "$now" > "$work/manifest" || rc=$?
      case "$rc" in
        0) ;;
        31) exit 23 ;;
        # A window that has ended: stale when this machine has nothing newer
        # either. While what this machine has is still good, the file is an
        # older one than it took, a registry behind a delivery that came
        # another way: nothing newer, and no notice, since the window of what
        # it has still says when it is stale. A file in the inbox is refused:
        # there is no registry to catch up.
        32)
          if [ "$source" = local ]; then
            refuse
          fi
          if [ -n "$not_after" ] && [ "$stale" -eq 0 ]; then
            log "$thefile is past its window; the delivery this machine has is good until $(record not_after)"
            rm -f "$dir/reason"
            rm -rf "$work"
            exit 20
          fi
          exit 26
          ;;
        *)
          [ -s "$dir/reason" ] || say "the file failed a check"
          refuse
          ;;
      esac
      manifest() { sed -n "s/^$1=//p" "$work/manifest"; }
      config="$(manifest config)"
      secrets="$(manifest secrets)"
      mapfile -t users < <(manifest user)

      # Older than what this machine took last, though signed and inside its
      # window: a registry a little behind, which happens. Said as such for three
      # runs, then as a rollback. The records are the syncs' own.
      r() {  # r FILE: a record's commit, or nothing
        if [ -f "$1" ]; then
          head -n 1 "$1" | grep -xE '[0-9a-f]{40}' || true
        fi
      }
      w() { git --git-dir="$work/repo" "$@"; }
      # An older file does not hold the newer commits the records name, but
      # the mirrors hold every delivery this machine took.
      for m in config secrets; do
        if [ -d "$dir/$m.git" ]; then
          w -c fetch.fsckObjects=true -c gpg.format=ssh fetch -q --no-write-fetch-head \
            "$dir/$m.git" "+refs/heads/*:refs/had/$m/*"
        fi
      done
      older() {  # older RECORD TIP: TIP comes before RECORD
        [ -n "$1" ] && [ "$1" != "$2" ] && w cat-file -e "$1^{commit}" 2>/dev/null \
          && w merge-base --is-ancestor "$2" "$1"
      }
      if [ -d "$state/accepted" ]; then
        secrets_record="$(r "$state/accepted/host")"
      else
        secrets_record="$(r "$state/accepted")"
      fi
      behind=()
      if older "$(r /var/lib/fleet-sync/accepted)" "$config"; then behind+=("the configuration"); fi
      if older "$secrets_record" "$secrets"; then behind+=("this machine's secrets"); fi
      for line in "''${users[@]}"; do
        u="''${line%% *}"
        if older "$(r "$state/accepted/user-$u")" "''${line#* }"; then behind+=("the secrets of $u"); fi
      done
      if [ "''${#behind[@]}" -gt 0 ]; then
        what=""
        for b in "''${behind[@]}"; do
          what="''${what:+$what, }$b"
        done
        # From the inbox it is a mistake, not a registry behind.
        if [ "$source" = local ]; then
          say "it holds older commits than this machine has, of $what"
          refuse
        fi
        runs="$(cat "$dir/behind" 2>/dev/null || true)"
        [[ "$runs" =~ ^[0-9]{1,6}$ ]] || runs=0
        runs=$((runs + 1))
        echo "$runs" > "$dir/behind"
        log "the registry's file holds older commits than this machine has, of $what; $runs run(s) in a row"
        say "$what"
        if [ "$runs" -le 3 ]; then
          end 24
        fi
        end 25
      fi
      rm -f "$dir/behind"

      # The freshness record never moves back. A file signed before the
      # delivery this machine has is newer only for a commit that follows one
      # the records name, as when CI delivered a user's push under the older
      # manifest. Without one it is nothing newer; with one its commits are
      # taken, and the record keeps the window of the later manifest. Such a
      # file never renews a window that has ended: only a later signature
      # does.
      later=0
      file_signed="$(seconds "$(manifest tagger_date)")"
      if [ -n "$signed" ] && [ -n "$file_signed" ] && [ "$file_signed" -lt "$signed" ]; then
        if [ "$stale" -eq 1 ]; then
          log "$thefile was signed $(manifest tagger_date), before the delivery this machine has ($(record tagger_date)), so it does not renew its window"
          rm -rf "$work"
          exit 26
        fi
        newer() {  # newer RECORD TIP: TIP follows RECORD
          [ -n "$1" ] && [ "$1" != "$2" ] && w cat-file -e "$1^{commit}" 2>/dev/null \
            && w merge-base --is-ancestor "$1" "$2"
        }
        ahead=()
        if newer "$(r /var/lib/fleet-sync/accepted)" "$config"; then ahead+=("the configuration"); fi
        if newer "$secrets_record" "$secrets"; then ahead+=("this machine's secrets"); fi
        for line in "''${users[@]}"; do
          u="''${line%% *}"
          if newer "$(r "$state/accepted/user-$u")" "''${line#* }"; then ahead+=("the secrets of $u"); fi
        done
        if [ "''${#ahead[@]}" -eq 0 ]; then
          log "$thefile was signed $(manifest tagger_date), before the delivery this machine has ($(record tagger_date)), and holds nothing newer"
          rm -rf "$work"
          exit 20
        fi
        later=1
      fi

      # Every check has passed: the mirrors take the commits, and keep no
      # other ref (lib/delivery.nix, which the installer runs too).
      mine=()
      for line in "''${users[@]}"; do
        mine+=(--user "''${line%% *}")
      done
      fleetmgr-delivery mirror --repo "$work/repo" --dir "$dir" --host "$host" --ref "$ref" "''${mine[@]}"

      # The freshness record of this delivery, which the sync makes the
      # record once the syncs have taken its commits. Its window is that of
      # the later manifest.
      window_end="$(manifest not_after)" window_signed="$(manifest tagger_date)"
      if [ "$later" -eq 1 ]; then
        window_end="$(record not_after)" window_signed="$(record tagger_date)"
      fi
      {
        printf 'etag=%s\n' "$new_etag"
        printf 'seq=%s\n' "$seq"
        printf 'not_after=%s\n' "$window_end"
        printf 'tagger_date=%s\n' "$window_signed"
        printf 'format=1\n'
        printf 'source=%s\n' "$source"
      } > "$dir/last.new.tmp"
      mv -f "$dir/last.new.tmp" "$dir/last.new"
      if [ "$later" -eq 1 ]; then
        log "took the delivery signed $(manifest tagger_date)''${seq:+, version $seq}''${via}, for its newer commits of ''${ahead[*]}: configuration $config, secrets $secrets; the window stays that of the delivery signed $window_signed"
      else
        log "took the delivery signed $(manifest tagger_date)''${seq:+, version $seq}''${via}: configuration $config, secrets $secrets"
      fi
      rm -rf "$work"
      exit 0
    '';
  };
in
{
  on = d.url != null;
  inherit
    dir
    handoff
    unit
    inbox
    inboxFile
    fileUnit
    tool
    step
    ;
  configMirror = "file://${dir}/config.git";
  secretsMirror = "file://${dir}/secrets.git";
}
