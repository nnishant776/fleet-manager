# The host side of delivery (modules/linux/fleet/delivery.nix): fetching a
# host's file from the store, unprivileged, and checking the bundle it holds,
# as root. Built here, not in a module, so that whatever else takes a
# delivery runs exactly these checks.
#
# The file is a git bundle encrypted with age to the host. The bundle holds
# exactly refs/config/host, refs/secrets/host, refs/users/<name> for each
# user, and refs/tags/delivery/<host>: an annotated tag, signed with SSH, on
# the configuration commit, whose message is the manifest:
#
#   format: 1
#   host: <name>
#   id: <32 hex>
#   store: <url>
#   config: <40 hex>
#   secrets: <40 hex>
#   user: <name> <40 hex>         0 or more: the floor of each user's branch
#   not-after: <YYYY-MM-DDTHH:MM:SSZ>
#
# exactly these lines, in this order, nothing before or after.
{ pkgs }:
{
  tool = pkgs.writeShellApplication {
    name = "fleetmgr-delivery";
    runtimeInputs = with pkgs; [
      coreutils
      gnused
      gnugrep
      findutils
      diffutils
      curl
      age
      git
      openssh
    ];
    text = ''
      usage() {
        cat >&2 <<'EOF'
      usage: fleetmgr-delivery fetch --url URL --host H --max-bytes N
                                     [--out DIR] [--identity FILE] [--request FILE]
             fleetmgr-delivery check --bundle FILE --repo DIR --host H --id ID --store URL
                                     --window-days N --signers FILE [--reason FILE] [--now SECONDS]
             fleetmgr-delivery mirror --repo CHECKED --dir DIR --host H --ref REF [--user U]...

      fetch downloads the host's file from the store, decrypts it, filters
      what it holds, and leaves DIR/result, and with a new file DIR/bundle,
      for root to take. It runs unprivileged; DIR, the identity and the
      request default to the unit's state and credentials directories.

      check takes a bundle into DIR, a new repository, and checks it and its
      manifest. It prints what the manifest says, and exits with 30 when the
      delivery is refused, 31 when its manifest was signed after this
      machine's time, 32 when the manifest's window has ended. --reason FILE
      gets why, in words.

      mirror puts the commits of a repository check made into DIR/config.git,
      as refs/heads/REF, and DIR/secrets.git, as host/H and user/U for each
      user the manifest lists, root's alone; each keeps no other ref. The
      syncs fetch from them.
      EOF
        exit "''${1:-1}"
      }

      fail() {
        echo "fleetmgr-delivery: $*" >&2
        exit 1
      }

      [ $# -gt 0 ] || usage
      case "$1" in
        -h|--help) usage 0 ;;
        fetch|check|mirror) command="$1"; shift ;;
        *) echo "fleetmgr-delivery: unknown command '$1'" >&2; usage ;;
      esac

      url="" host="" max="" out="" identity="" request=""
      bundle="" repo="" id="" store="" window="" signers="" reason_file="" now="" dir="" ref=""
      users=()
      while [ $# -gt 0 ]; do
        case "$1" in
          --url)         url="''${2:?--url needs a value}"; shift 2 ;;
          --host)        host="''${2:?--host needs a value}"; shift 2 ;;
          --max-bytes)   max="''${2:?--max-bytes needs a value}"; shift 2 ;;
          --out)         out="''${2:?--out needs a value}"; shift 2 ;;
          --identity)    identity="''${2:?--identity needs a value}"; shift 2 ;;
          --request)     request="''${2:?--request needs a value}"; shift 2 ;;
          --bundle)      bundle="''${2:?--bundle needs a value}"; shift 2 ;;
          --repo)        repo="''${2:?--repo needs a value}"; shift 2 ;;
          --id)          id="''${2:?--id needs a value}"; shift 2 ;;
          --store)       store="''${2:?--store needs a value}"; shift 2 ;;
          --window-days) window="''${2:?--window-days needs a value}"; shift 2 ;;
          --signers)     signers="''${2:?--signers needs a value}"; shift 2 ;;
          --reason)      reason_file="''${2:?--reason needs a value}"; shift 2 ;;
          --now)         now="''${2:?--now needs a value}"; shift 2 ;;
          --dir)         dir="''${2:?--dir needs a value}"; shift 2 ;;
          --ref)         ref="''${2:?--ref needs a value}"; shift 2 ;;
          --user)        users+=("''${2:?--user needs a value}"); shift 2 ;;
          -h|--help)     usage 0 ;;
          *) echo "fleetmgr-delivery: unknown option '$1'" >&2; usage ;;
        esac
      done

      [ -n "$host" ] || { echo "fleetmgr-delivery: --host is required" >&2; usage; }
      [[ "$host" =~ ^[a-z0-9][a-z0-9-]{0,62}$ ]] || fail "not a host name: $host"

      # Git reads no configuration but what each command gives it, and asks
      # nothing.
      export GIT_CONFIG_NOSYSTEM=1 GIT_CONFIG_GLOBAL=/dev/null GIT_TERMINAL_PROMPT=0
      export LC_ALL=C

      # The refs a bundle's header lists, as sorted "<object> <ref>" lines.
      # Fails unless the header is that of a complete bundle (no
      # prerequisites, no filter, SHA-1 objects) of exactly the refs a
      # delivery to HOST has, each once.
      bundle_refs() {  # bundle_refs BUNDLE HOST
        local line first=1 ended=0 config=0 secrets=0 tag=0 ref
        local -A seen=()
        local -a refs=()
        while IFS= read -r line; do
          if [ "$first" -eq 1 ]; then
            first=0
            case "$line" in
              "# v2 git bundle" | "# v3 git bundle") continue ;;
              *) return 1 ;;
            esac
          fi
          if [ -z "$line" ]; then
            ended=1
            break
          fi
          [ "$line" != "@object-format=sha1" ] || continue
          [[ "$line" =~ ^[0-9a-f]{40}\ (refs/[a-z0-9/-]+)$ ]] || return 1
          ref="''${BASH_REMATCH[1]}"
          [ -z "''${seen[$ref]:-}" ] || return 1
          seen[$ref]=1
          case "$ref" in
            refs/config/host) config=1 ;;
            refs/secrets/host) secrets=1 ;;
            "refs/tags/delivery/$2") tag=1 ;;
            refs/users/*) [[ "''${ref#refs/users/}" =~ ^[a-z0-9][a-z0-9-]{0,62}$ ]] || return 1 ;;
            *) return 1 ;;
          esac
          refs+=("$line")
        done < <(head -c 1048576 "$1" 2>/dev/null | sed '/^$/q')
        [ "$ended" -eq 1 ] && [ "$config" -eq 1 ] && [ "$secrets" -eq 1 ] && [ "$tag" -eq 1 ] || return 1
        printf '%s\n' "''${refs[@]}" | sort
      }

      case "$command" in
        fetch)
          [ -n "$url" ] && [ -n "$max" ] || usage
          [[ "$max" =~ ^[1-9][0-9]{0,11}$ ]] || fail "not a size: $max"
          out="''${out:-''${STATE_DIRECTORY:-}}"
          identity="''${identity:-''${CREDENTIALS_DIRECTORY:-}/bundle-identity}"
          request="''${request:-''${CREDENTIALS_DIRECTORY:-}/request}"
          [ -n "$out" ] && [ -d "$out" ] || fail "no directory to hand the file over in"
          umask 077

          # Only what this run makes is handed over. The directory may be
          # reached through a link, as DynamicUser makes it, so find starts
          # from what the link names.
          find -H "$out" -mindepth 1 -maxdepth 1 -exec rm -rf -- {} +
          tmp="$(mktemp -d)"
          trap 'rm -rf "$tmp"' EXIT

          # What root reads: one word, and for a new file its ETag and the
          # store's sequence number. Root checks every line.
          result() {  # result WORD [LINE...]
            {
              printf 'result=%s\n' "$1"
              shift
              if [ $# -gt 0 ]; then printf '%s\n' "$@"; fi
            } > "$out/result.tmp"
            mv -f "$out/result.tmp" "$out/result"
            exit 0
          }
          drop() {  # drop WORD WHY: refuse the file
            echo "fleetmgr-delivery: refusing the file: $2" >&2
            result refused "reason=$1"
          }

          # The ETag of the last file that passed every check, so that the
          # store answers 304 when it has nothing newer.
          etag=""
          if [ -r "$request" ]; then
            etag="$(sed -n '/^etag=/{s///p;q}' "$request")"
          fi
          [[ "$etag" =~ ^\"[0-9a-f]{64}\"$ ]] || etag=""
          ask=(-H "Accept: application/octet-stream")
          if [ -n "$etag" ]; then
            ask+=(-H "If-None-Match: $etag")
          fi

          attempt=0
          while :; do
            rc=0
            code="$(curl --disable --proto =https --tlsv1.2 --silent --show-error --globoff \
              --connect-timeout 30 --max-time 240 --max-filesize "$max" \
              "''${ask[@]}" -D "$tmp/headers" -o "$tmp/file" -w '%{http_code}' "$url")" || rc=$?
            case "$rc" in
              0) break ;;
              # curl's own limit, or the unit's on file sizes.
              63 | 153) drop too-large "it is larger than $max bytes" ;;
            esac
            attempt=$((attempt + 1))
            if [ "$attempt" -ge 3 ]; then
              echo "fleetmgr-delivery: the store could not be reached (curl exit $rc)" >&2
              result unreachable
            fi
            sleep $((attempt * 10))
          done

          [[ "$code" =~ ^[0-9]{3}$ ]] || code=000
          case "$code" in
            200) ;;
            304)
              if [ -n "$etag" ]; then
                result unchanged
              fi
              echo "fleetmgr-delivery: the store answered 304 to a request that named no file" >&2
              result unreachable
              ;;
            404) result missing ;;
            *)
              echo "fleetmgr-delivery: the store answered $code" >&2
              result unreachable
              ;;
          esac

          [ -f "$tmp/file" ] || drop not-age "it is empty"
          [ "$(stat -c %s "$tmp/file")" -le "$max" ] || drop too-large "it is larger than $max bytes"
          printf 'age-encryption.org/v1\n' > "$tmp/magic"
          head -c 22 "$tmp/file" | cmp -s - "$tmp/magic" || drop not-age "it is not an age file"
          sum="$(sha256sum "$tmp/file" | cut -d' ' -f1)"
          seq="$(tr -d '\r' < "$tmp/headers" | sed -n 's/^x-fleet-seq:[[:space:]]*//Ip' | tail -n 1)"
          [[ "$seq" =~ ^[0-9]{1,18}$ ]] || seq=""

          if ! age --decrypt -i "$identity" -o "$tmp/bundle" "$tmp/file" 2>"$tmp/err"; then
            cat "$tmp/err" >&2
            drop decrypt "it does not decrypt with this machine's bundle key, or it is damaged"
          fi

          # A first filter, so that root never takes a bundle git has not
          # already read once, here: the header, the refs, and every object
          # through git's checks.
          bundle_refs "$tmp/bundle" "$host" > "$tmp/refs" \
            || drop refs "its bundle does not hold exactly the refs of a delivery"
          git init -q --bare --template= "$tmp/scratch"
          s() {
            git --git-dir="$tmp/scratch" -c fetch.fsckObjects=true -c transfer.fsckObjects=true \
              -c gpg.format=ssh "$@"
          }
          if ! s bundle verify -q "$tmp/bundle" >/dev/null 2>"$tmp/err"; then
            cat "$tmp/err" >&2
            drop bundle "its bundle is damaged or not complete"
          fi
          s bundle list-heads "$tmp/bundle" | sort > "$tmp/heads"
          cmp -s "$tmp/refs" "$tmp/heads" || drop refs "its bundle does not hold exactly the refs of a delivery"
          if ! s fetch -q --no-write-fetch-head "$tmp/bundle" 'refs/*:refs/*' 2>"$tmp/err"; then
            cat "$tmp/err" >&2
            drop fsck "git's checks of the objects in its bundle failed"
          fi

          cp "$tmp/bundle" "$out/bundle.tmp"
          mv -f "$out/bundle.tmp" "$out/bundle"
          result new "etag=\"$sum\"" "seq=$seq"
          ;;

        check)
          [ -n "$bundle" ] && [ -n "$repo" ] && [ -n "$id" ] && [ -n "$store" ] \
            && [ -n "$window" ] && [ -n "$signers" ] || usage
          [[ "$window" =~ ^[1-9][0-9]{0,5}$ ]] || fail "not a number of days: $window"
          now="''${now:-$(date +%s)}"
          [[ "$now" =~ ^[0-9]{1,12}$ ]] || fail "not a time: $now"
          [ ! -e "$repo" ] || fail "$repo exists already"

          refuse() {  # refuse CODE WHY: refuse the delivery, saying why in words
            echo "fleetmgr-delivery: refusing the delivery: $2" >&2
            if [ -n "$reason_file" ]; then
              printf '%s\n' "$2" > "$reason_file"
            fi
            exit "$1"
          }
          bad="its manifest is not in the form of format 1"

          tmp="$(mktemp -d)"
          trap 'rm -rf "$tmp"' EXIT

          # A repository of its own, which nothing but this run has written,
          # and every object through git's checks again.
          bundle_refs "$bundle" "$host" > "$tmp/refs" \
            || refuse 30 "its bundle does not hold exactly the refs of a delivery"
          git init -q --bare --template= "$repo"
          g() {
            git --git-dir="$repo" -c fetch.fsckObjects=true -c transfer.fsckObjects=true \
              -c gpg.format=ssh -c "gpg.ssh.allowedSignersFile=$signers" "$@"
          }
          g bundle verify -q "$bundle" >/dev/null 2>&1 || refuse 30 "its bundle is damaged or not complete"
          g bundle list-heads "$bundle" | sort > "$tmp/heads"
          cmp -s "$tmp/refs" "$tmp/heads" || refuse 30 "its bundle does not hold exactly the refs of a delivery"
          if ! g fetch -q --no-write-fetch-head "$bundle" 'refs/*:refs/*' 2>"$tmp/err"; then
            cat "$tmp/err" >&2
            refuse 30 "git's checks of the objects in its bundle failed"
          fi
          g for-each-ref --format='%(objectname) %(refname)' | sort > "$tmp/have"
          cmp -s "$tmp/refs" "$tmp/have" || refuse 30 "its bundle does not hold exactly the refs of a delivery"

          is() {  # is TYPE OBJECT
            [ "$(g cat-file -t "$2" 2>/dev/null)" = "$1" ]
          }
          tag_oid="$(sed -n "s|^\([0-9a-f]*\) refs/tags/delivery/$host\$|\1|p" "$tmp/have")"
          config_oid="$(sed -n 's|^\([0-9a-f]*\) refs/config/host$|\1|p' "$tmp/have")"
          secrets_oid="$(sed -n 's|^\([0-9a-f]*\) refs/secrets/host$|\1|p' "$tmp/have")"
          is tag "$tag_oid" || refuse 30 "its manifest is not an annotated tag"
          if ! is commit "$config_oid" || ! is commit "$secrets_oid"; then
            refuse 30 "its branches are not commits"
          fi
          declare -A tips=()
          while read -r o r; do
            case "$r" in
              refs/users/*)
                is commit "$o" || refuse 30 "its branches are not commits"
                tips[''${r#refs/users/}]="$o"
                ;;
            esac
          done < "$tmp/have"

          # Who signed it: only a key of the signers file of the system this
          # machine runs, which nothing delivered changes.
          if ! g verify-tag "$tag_oid" >/dev/null 2>"$tmp/err"; then
            cat "$tmp/err" >&2
            refuse 30 "its manifest is not signed by a trusted key"
          fi

          # The manifest, read strictly: anything else is refused.
          g cat-file tag "$tag_oid" > "$tmp/tag"
          [ "$(tr -cd '\000\r' < "$tmp/tag" | wc -c)" -eq 0 ] || refuse 30 "$bad"
          [ "$(tail -c 1 "$tmp/tag" | od -An -tx1 | tr -d ' \n')" = 0a ] || refuse 30 "$bad"
          mapfile -t lines < "$tmp/tag"
          n="''${#lines[@]}"
          [[ "''${lines[0]:-}" =~ ^object\ ([0-9a-f]{40})$ ]] || refuse 30 "$bad"
          tag_object="''${BASH_REMATCH[1]}"
          [ "''${lines[1]:-}" = "type commit" ] || refuse 30 "$bad"
          [ "''${lines[2]:-}" = "tag delivery/$host" ] || refuse 30 "its manifest is the tag of another host"
          [[ "''${lines[3]:-}" =~ ^tagger\ .*\ ([0-9]{1,12})\ [+-][0-9]{4}$ ]] || refuse 30 "$bad"
          tagger=$((10#''${BASH_REMATCH[1]}))
          [ "''${lines[4]-x}" = "" ] || refuse 30 "$bad"
          [ "''${lines[5]:-}" = "format: 1" ] || refuse 30 "its manifest is not of format 1, the only one this machine reads"
          [[ "''${lines[6]:-}" =~ ^host:\ ([a-z0-9][a-z0-9-]{0,62})$ ]] || refuse 30 "$bad"
          [ "''${BASH_REMATCH[1]}" = "$host" ] || refuse 30 "its manifest is for another host"
          [[ "''${lines[7]:-}" =~ ^id:\ ([0-9a-f]{32})$ ]] || refuse 30 "$bad"
          [ "''${BASH_REMATCH[1]}" = "$id" ] || refuse 30 "its manifest is for another id"
          [[ "''${lines[8]:-}" =~ ^store:\ [^[:space:]]+$ ]] || refuse 30 "$bad"
          [ "''${lines[8]}" = "store: $store" ] || refuse 30 "its manifest names another store"
          [[ "''${lines[9]:-}" =~ ^config:\ ([0-9a-f]{40})$ ]] || refuse 30 "$bad"
          config="''${BASH_REMATCH[1]}"
          [[ "''${lines[10]:-}" =~ ^secrets:\ ([0-9a-f]{40})$ ]] || refuse 30 "$bad"
          secrets="''${BASH_REMATCH[1]}"
          i=11
          declare -A floors=()
          order=()
          while [[ "''${lines[$i]:-}" =~ ^user:\ ([a-z0-9][a-z0-9-]{0,62})\ ([0-9a-f]{40})$ ]]; do
            u="''${BASH_REMATCH[1]}"
            [ -z "''${floors[$u]:-}" ] || refuse 30 "$bad"
            floors[$u]="''${BASH_REMATCH[2]}"
            order+=("$u")
            i=$((i + 1))
          done
          [[ "''${lines[$i]:-}" =~ ^not-after:\ ([0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}Z)$ ]] \
            || refuse 30 "$bad"
          not_after_text="''${BASH_REMATCH[1]}"
          i=$((i + 1))
          [ "''${lines[$i]:-}" = "-----BEGIN SSH SIGNATURE-----" ] || refuse 30 "$bad"
          last=$((n - 1))
          [ "$last" -gt $((i + 1)) ] && [ "''${lines[$last]}" = "-----END SSH SIGNATURE-----" ] || refuse 30 "$bad"
          for ((j = i + 1; j < last; j++)); do
            [[ "''${lines[$j]}" =~ ^[A-Za-z0-9+/=]+$ ]] || refuse 30 "$bad"
          done
          not_after="$(date -u -d "$not_after_text" +%s 2>/dev/null)" \
            && [ "$(date -u -d "@$not_after" +%Y-%m-%dT%H:%M:%SZ)" = "$not_after_text" ] \
            || refuse 30 "$bad"

          # When: signed before now, good until after now, and good for no
          # longer than twice the fleet's window.
          [ "$tagger" -le "$now" ] || refuse 31 "its manifest was signed after this machine's time, so the clock is behind"
          [ "$not_after" -gt "$now" ] || refuse 32 "its manifest's window ended at $not_after_text"
          [ "$not_after" -le $((tagger + 2 * window * 86400)) ] \
            || refuse 30 "its manifest's window is longer than twice the fleet's"

          # What: exactly the commits the manifest names, and each user's
          # branch at its floor or after it.
          [ "$config" = "$config_oid" ] && [ "$tag_object" = "$config_oid" ] \
            || refuse 30 "its manifest names another configuration commit than its bundle holds"
          [ "$secrets" = "$secrets_oid" ] \
            || refuse 30 "its manifest names another secrets commit than its bundle holds"
          [ "''${#tips[@]}" -eq "''${#order[@]}" ] || refuse 30 "its users are not the ones its manifest lists"
          for u in "''${order[@]}"; do
            tip="''${tips[$u]:-}"
            [ -n "$tip" ] || refuse 30 "its users are not the ones its manifest lists"
            if [ "$tip" != "''${floors[$u]}" ]; then
              if ! g cat-file -e "''${floors[$u]}^{commit}" 2>/dev/null \
                 || ! g merge-base --is-ancestor "''${floors[$u]}" "$tip"; then
                refuse 30 "the branch of $u is older than the commit its manifest sets as its floor, or was rewritten"
              fi
            fi
          done

          printf 'format=1\nconfig=%s\nsecrets=%s\nnot_after=%s\ntagger_date=%s\n' \
            "$config" "$secrets" "$not_after_text" "$(date -u -d "@$tagger" +%Y-%m-%dT%H:%M:%SZ)"
          for u in "''${order[@]}"; do
            printf 'user=%s %s\n' "$u" "''${tips[$u]}"
          done
          ;;

        mirror)
          [ -n "$repo" ] && [ -n "$dir" ] && [ -n "$ref" ] || usage
          [ -d "$repo" ] && [ -d "$dir" ] || fail "no repository at $repo, or no directory $dir"
          [[ "$ref" =~ ^[A-Za-z0-9][A-Za-z0-9._/-]*$ ]] || fail "not a branch: $ref"
          for u in "''${users[@]}"; do
            [[ "$u" =~ ^[a-z0-9][a-z0-9-]{0,62}$ ]] || fail "not a user's name: $u"
          done
          umask 077

          # mirror NAME REFSPEC...: update a mirror to hold exactly the refs the
          # refspecs make
          mirror() {
            local m="$dir/$1.git" spec
            local -A keep=()
            shift
            if [ ! -d "$m" ]; then
              git init -q --bare --template= "$m"
            fi
            git --git-dir="$m" config uploadpack.allowFilter true
            git --git-dir="$m" -c fetch.fsckObjects=true -c transfer.fsckObjects=true -c gpg.format=ssh \
              fetch -q --no-write-fetch-head "$repo" "$@"
            for spec in "$@"; do
              keep[''${spec#*:}]=1
            done
            git --git-dir="$m" symbolic-ref HEAD "''${1#*:}"
            while read -r r; do
              [ -n "''${keep[$r]:-}" ] || git --git-dir="$m" update-ref -d "$r"
            done < <(git --git-dir="$m" for-each-ref --format='%(refname)')
          }
          mirror config "+refs/config/host:refs/heads/$ref"
          specs=("+refs/secrets/host:refs/heads/host/$host")
          for u in "''${users[@]}"; do
            specs+=("+refs/users/$u:refs/heads/user/$u")
          done
          mirror secrets "''${specs[@]}"
          ;;
      esac
    '';
  };
}
