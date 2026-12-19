# The host side of the fleet's secrets: the sync
# script and the identity viewer. Built here, not in a module, so that the
# fleet modules and os-install install the same scripts. pins is the forge's
# host keys (lib/forge-host-keys.nix): a host passes its own,
# conf.fleet.forge.sshHostKeys; os-install, GitHub's.
{
  pkgs,
  nix ? pkgs.nix,
  pins ? import ./forge-host-keys.nix { },
}:
{
  sync = pkgs.writeShellApplication {
    name = "fleetmgr-secrets-sync";
    runtimeInputs = with pkgs; [
      git
      openssh
      age
      sops
      yq-go
      coreutils
      util-linux
      findutils
      gnugrep
      gawk
      nix
    ];
    text = ''
      usage() {
        cat >&2 <<'EOF'
      usage: fleetmgr-secrets-sync init  --state DIR --host H [--deploy-keys] [--from-identity FILE] [--force]
             fleetmgr-secrets-sync sync  --state DIR --host H --repo URL [--ref main] --signers FILE
                                         [--stage] [--keep NAME]...
             fleetmgr-secrets-sync use   --state DIR --host H --snapshot NAME [--keep NAME]...
             fleetmgr-secrets-sync check --state DIR --host H --config FLAKEREF [--snapshot NAME]
             fleetmgr-secrets-sync rekey --state DIR --host H [--status | --finish]

        init     make the host's keys: age.key, bundle.key (opens the delivery
                 bundles in stage one, which so never holds age.key), and the
                 enrollment file; whatever is missing is made, the rest is kept
        --deploy-keys
                 with init, make the two deploy keys too, when missing: only a
                 host that fetches from the forge over SSH needs them. Without
                 it, init makes none, and keeps any the host has
        sync     fetch, check and make a snapshot, and make it the one in use;
                 with --stage, only make it, and print its name for use
        use      make a snapshot the one in use, once it opens with this host's key
        check    whether a snapshot (the one in use by default) holds every
                 secret the configuration declares
        rekey    move the host to a new, post-quantum key in two steps, run by
                 fleetmgr host rekey: rekey adds the new key before the old one
                 in age.key and keeps the old one alone in age.key.old, rewrites
                 the enrollment file for the new key and prints its sha256;
                 rekey --finish drops the old key once every snapshot kept here
                 opens with the new key alone; rekey --status says how far a
                 move is and which files open, changing nothing
        --keep   a snapshot not to remove, besides the one in use and the one
                 it replaced last

      exit codes: 10 fetch failed, 11 commit not signed by an allowed signer,
      12 check found missing files or keys, 13 bad state directory, 14 identity
      missing or not writable, 15 a file of the snapshot does not decrypt with
      this host's key, 16 commit does not follow the one accepted last (a rollback),
      17 a snapshot kept here does not open with the new key alone (the old key stays)
      EOF
        exit "''${1:-1}"
      }

      fail() {  # fail CODE MESSAGE...
        local code="$1"
        shift
        echo "fleetmgr-secrets-sync: $*" >&2
        exit "$code"
      }

      [ $# -gt 0 ] || usage
      case "$1" in
        -h|--help) usage 0 ;;
        init|sync|use|check|rekey) command="$1"; shift ;;
        *) echo "fleetmgr-secrets-sync: unknown command '$1'" >&2; usage ;;
      esac

      state=/var/lib/fleet
      host=""
      from_identity=""
      deploy_keys=0
      force=0
      repo=""
      ref=main
      signers=""
      config=""
      stage_only=0
      keep=()
      snapshot_name=""
      finish=0
      status=0

      while [ $# -gt 0 ]; do
        case "$1" in
          --state)         state="''${2:?--state needs a value}"; shift 2 ;;
          --host)          host="''${2:?--host needs a value}"; shift 2 ;;
          --from-identity) from_identity="''${2:?--from-identity needs a value}"; shift 2 ;;
          --deploy-keys)   deploy_keys=1; shift ;;
          --force)         force=1; shift ;;
          --repo)          repo="''${2:?--repo needs a value}"; shift 2 ;;
          --ref)           ref="''${2:?--ref needs a value}"; shift 2 ;;
          --signers)       signers="''${2:?--signers needs a value}"; shift 2 ;;
          --config)        config="''${2:?--config needs a value}"; shift 2 ;;
          --stage)         stage_only=1; shift ;;
          --keep)          keep+=("''${2:?--keep needs a value}"); shift 2 ;;
          --snapshot)      snapshot_name="''${2:?--snapshot needs a value}"; shift 2 ;;
          --finish)        finish=1; shift ;;
          --status)        status=1; shift ;;
          -h|--help)       usage 0 ;;
          *) echo "fleetmgr-secrets-sync: unknown option '$1'" >&2; usage ;;
        esac
      done

      [ -n "$host" ] || { echo "fleetmgr-secrets-sync: --host is required" >&2; usage; }

      # The state directory holds private keys; refuse one that somebody else
      # could have tampered with.
      check_state() {
        local owner mode
        [ -d "$state" ] || fail 13 "$state does not exist or is not a directory"
        owner="$(stat -c %U "$state")"
        mode="$(stat -c %a "$state")"
        if [ "$owner" != "$(id -un)" ] || [ $(( 8#$mode & 8#077 )) -ne 0 ]; then
          fail 13 "$state is owned by $owner with mode $mode; it must belong to $(id -un) and have no group or other access"
        fi
      }

      # The keys were once named after their type, and the secrets one earlier
      # still just deploy_ed25519; whichever runs first, init or a sync, renames
      # them once. Of two old secrets keys, the newer name is the one in use.
      rename_old_keys() {
        local pair old new
        for pair in secrets_deploy_ed25519:secrets_deploy_key \
                    deploy_ed25519:secrets_deploy_key \
                    config_deploy_ed25519:config_deploy_key; do
          old="''${pair%%:*}"
          new="''${pair##*:}"
          if [ -e "$state/$old" ] && [ ! -e "$state/$new" ]; then
            mv "$state/$old" "$state/$new"
            if [ -e "$state/$old.pub" ]; then
              mv "$state/$old.pub" "$state/$new.pub"
            fi
          fi
        done
      }

      # The commands that change the keys or the snapshots (init, sync, use,
      # and rekey but for --status) run one at a time: each holds an
      # exclusive lock on $state/.lock from here until it exits. rekey
      # --finish checks every snapshot and then drops the old key; a use that
      # made another snapshot current between the two could leave the host
      # with one only the old key opens, and so, from the next boot, with no
      # secret at all, its login keys included. Serialised, a use either comes
      # first, and --finish sees the snapshot it made current, or comes after,
      # and its own check, with the new key alone, refuses one the old key
      # sealed. check only reads, and takes no lock, so it runs inside any of
      # them, or beside them.
      # Called in the state directory, so the path holds when --state is
      # relative too.
      lock_state() {
        exec 9>.lock
        flock 9 || fail 13 "cannot lock $state/.lock"
      }

      # The snapshots live in $state/snapshots, each named by the hash of its
      # manifest, and $state/secrets links the one in use: sops-nix reads the
      # files through that link at every activation, and at boot. These run in
      # $state.
      in_use() {  # the name of the snapshot in use, or nothing
        local link
        link="$(readlink secrets 2>/dev/null || true)"
        echo "''${link#snapshots/}"
      }
      # sops-nix decrypts the files a system declares at activation, all of
      # them or none: a single file this host cannot open would leave it with
      # no secret at all from the next boot on, its login keys included. So a
      # snapshot becomes the one in use only once every file in it opens.
      opens() {  # opens DIR: whether every file of the snapshot DIR decrypts with this host's key
        local f
        for f in "$1/hosts/$host.yaml" "$1"/users/*/"$host.yaml"; do
          [ -f "$f" ] || continue
          if ! SOPS_AGE_KEY_FILE="$state/age.key" sops -d --output /dev/null "$f"; then
            echo "fleetmgr-secrets-sync: ''${f#"$1"/} does not decrypt with this host's key" >&2
            return 1
          fi
        done
      }
      make_current() {  # make_current NAME
        if [ "$(in_use)" != "$1" ]; then
          ln -sfn "snapshots/$1" secrets.tmp && mv -T secrets.tmp secrets
        fi
      }
      prune() {  # prune NAME...: removes every snapshot but those named
        local d k kept
        while IFS= read -r -d "" d; do
          kept=0
          for k in "$@"; do
            if [ -n "$k" ] && [ "''${d#snapshots/}" = "$k" ]; then kept=1; fi
          done
          [ "$kept" -eq 1 ] || rm -rf "$d"
        done < <(find snapshots -mindepth 1 -maxdepth 1 -print0)
      }
      snapshot_named() {  # snapshot_named NAME: refuses a name that is no snapshot here
        if [[ ! "$1" =~ ^[0-9a-f]{64}$ ]] || [ ! -d "$state/snapshots/$1" ]; then
          fail 1 "there is no snapshot $1 in $state/snapshots"
        fi
      }
      # The recipient of the first identity in a key file. A host moving to a
      # new key (rekey) holds the new one first and the old one after it, and
      # the first is the one it is enrolled with; age-keygen -y prints one
      # line per identity.
      first_recipient() {  # first_recipient FILE
        local all
        all="$(age-keygen -y "$1")" || return 1
        [ -n "$all" ] || return 1
        printf '%s\n' "''${all%%$'\n'*}"
      }

      # The key that opens a delivery bundle before the secrets are in place
      # (stage one). Its own key, so that stage one never holds age.key.
      # Post-quantum like age.key; made when missing, so a host from before
      # it existed gets one on the next init (or rekey).
      ensure_bundle_key() {
        if [ ! -e bundle.key ]; then
          age-keygen -pq -o bundle.key >/dev/null 2>&1 || fail 14 "age-keygen failed"
          chmod 600 bundle.key
        fi
      }

      # The enrollment file, $host.enroll, for the keys in the state directory
      # (the current one): the first identity of age.key, the recipient of
      # bundle.key, and each deploy key the host has. A host with no deploy
      # keys, as one that takes deliveries has, gets a file without their
      # fields. Rewritten only when missing or out of step with the key
      # files, so a second run changes nothing; a file from before the keys
      # were renamed is rewritten once.
      write_enroll() {
        local recipient bundle_recipient secrets_pubkey="" config_pubkey=""
        ensure_bundle_key
        recipient="$(first_recipient age.key)" || fail 14 "cannot read the recipient of age.key"
        bundle_recipient="$(first_recipient bundle.key)" || fail 14 "cannot read the recipient of bundle.key"
        if [ -f secrets_deploy_key ]; then
          secrets_pubkey="$(cat secrets_deploy_key.pub)" || fail 14 "cannot read secrets_deploy_key.pub"
        fi
        if [ -f config_deploy_key ]; then
          config_pubkey="$(cat config_deploy_key.pub)" || fail 14 "cannot read config_deploy_key.pub"
        fi
        if [ ! -f "$host.enroll" ] \
           || [ "$(yq '.age_recipient' "$host.enroll")" != "$recipient" ] \
           || [ "$(yq '.bundle_recipient' "$host.enroll")" != "$bundle_recipient" ] \
           || [ "$(yq '.secrets_deploy_pubkey // ""' "$host.enroll")" != "$secrets_pubkey" ] \
           || [ "$(yq '.config_deploy_pubkey // ""' "$host.enroll")" != "$config_pubkey" ]; then
          {
            echo "version: 1"
            echo "host: $host"
            echo "created: $(date -u +%FT%TZ)"
            echo "age_recipient: $recipient"
            echo "bundle_recipient: $bundle_recipient"
            if [ -n "$secrets_pubkey" ]; then
              echo "secrets_deploy_pubkey: $secrets_pubkey"
            fi
            if [ -n "$config_pubkey" ]; then
              echo "config_deploy_pubkey: $config_pubkey"
            fi
          } > "$host.enroll.tmp" || fail 14 "cannot write $host.enroll"
          chmod 644 "$host.enroll.tmp"
          mv -f "$host.enroll.tmp" "$host.enroll"
        fi
      }

      case "$command" in
        init)
          umask 077
          mkdir -p "$state" || fail 14 "cannot create $state"
          chmod 700 "$state" || fail 14 "cannot set the mode of $state"
          cd "$state"
          lock_state
          rename_old_keys

          if [ -n "$from_identity" ]; then
            [ -f "$from_identity" ] || fail 14 "no such identity document: $from_identity"
            [ "$(yq '.version' "$from_identity")" = 1 ] \
              || fail 14 "$from_identity: unsupported version"
            [ "$(yq '.host' "$from_identity")" = "$host" ] \
              || fail 14 "$from_identity is the identity of $(yq '.host' "$from_identity"), not $host"
            if [ -e age.key ] || [ -e secrets_deploy_key ]; then
              [ "$force" -eq 1 ] || fail 14 "$state already has an identity; --force replaces it"
            fi
            yq '.age_key' "$from_identity" > age.key || fail 14 "cannot write age.key"
            chmod 600 age.key
            # Documents exported before the keys were renamed say deploy_key and
            # config_key. A host without deploy keys exports none, and the
            # identity is the document's: a key it lacks goes, and
            # --deploy-keys makes a new one below.
            if yq -e '.secrets_deploy_key // .deploy_key' "$from_identity" >/dev/null 2>&1; then
              yq '.secrets_deploy_key // .deploy_key' "$from_identity" > secrets_deploy_key \
                || fail 14 "cannot write secrets_deploy_key"
              chmod 600 secrets_deploy_key
              ssh-keygen -y -f secrets_deploy_key > secrets_deploy_key.pub \
                || fail 14 "secrets deploy key in $from_identity is not a valid private key"
              chmod 644 secrets_deploy_key.pub
            else
              rm -f secrets_deploy_key secrets_deploy_key.pub
            fi
            # Documents exported before the configuration key existed have
            # none, nor do a host's without deploy keys; the same holds.
            if yq -e '.config_deploy_key // .config_key' "$from_identity" >/dev/null 2>&1; then
              yq '.config_deploy_key // .config_key' "$from_identity" > config_deploy_key \
                || fail 14 "cannot write config_deploy_key"
              chmod 600 config_deploy_key
              ssh-keygen -y -f config_deploy_key > config_deploy_key.pub \
                || fail 14 "configuration deploy key in $from_identity is not a valid private key"
              chmod 644 config_deploy_key.pub
            else
              rm -f config_deploy_key config_deploy_key.pub
            fi
            # Documents exported before the bundle key existed have none; one is
            # made below.
            if yq -e '.bundle_key' "$from_identity" >/dev/null 2>&1; then
              yq '.bundle_key' "$from_identity" > bundle.key \
                || fail 14 "cannot write bundle.key"
              chmod 600 bundle.key
              age-keygen -y bundle.key >/dev/null 2>&1 \
                || fail 14 "bundle key in $from_identity is not a valid age key"
            else
              rm -f bundle.key
            fi
          else
            if [ "$force" -eq 1 ]; then
              rm -f age.key bundle.key secrets_deploy_key secrets_deploy_key.pub config_deploy_key config_deploy_key.pub
            fi
            if [ ! -e age.key ]; then
              # Post-quantum: ML-KEM-768 with X25519, age1pq1… as recipient.
              age-keygen -pq -o age.key >/dev/null 2>&1 || fail 14 "age-keygen failed"
              chmod 600 age.key
            fi
          fi

          # The deploy keys, for a host that fetches from the forge over SSH:
          # secrets_deploy_key reads the secrets repository, config_deploy_key
          # a private configuration repository. Made only with --deploy-keys,
          # and then added to an identity made before either existed. A host
          # that takes deliveries needs neither, so without the flag none is
          # made, and any it has is kept: removing one is a step of its own.
          # (An identity replaced from a document has only the document's.)
          if [ "$deploy_keys" -eq 1 ]; then
            for pair in secrets_deploy_key:fleet-secrets config_deploy_key:fleet-config; do
              key="''${pair%%:*}"
              if [ ! -e "$key" ]; then
                rm -f "$key.pub"
                ssh-keygen -q -t ed25519 -N "" -C "''${pair##*:}@$host" -f "$key" \
                  || fail 14 "ssh-keygen failed"
                chmod 600 "$key"
                chmod 644 "$key.pub"
              fi
            done
          fi

          # Keys may have been restored without their public half; a public
          # half without its key is left from one removed, and goes too.
          for key in secrets_deploy_key config_deploy_key; do
            if [ -e "$key" ] && [ ! -e "$key.pub" ]; then
              ssh-keygen -y -f "$key" > "$key.pub" || fail 14 "cannot derive $key.pub"
              chmod 644 "$key.pub"
            elif [ ! -e "$key" ]; then
              rm -f "$key.pub"
            fi
          done

          write_enroll
          ;;

        sync)
          [ -n "$repo" ] || { echo "fleetmgr-secrets-sync: sync needs --repo" >&2; usage; }
          [ -n "$signers" ] || { echo "fleetmgr-secrets-sync: sync needs --signers" >&2; usage; }
          check_state
          cd "$state"
          lock_state
          rename_old_keys
          [ -f age.key ] || fail 14 "no identity: $state/age.key is missing (run init)"
          umask 077

          tmp="$(mktemp -d)"
          trap 'rm -rf "$tmp"' EXIT

          # A repository on this machine, as the mirror a delivery fills, is
          # read with no key. Anything else is the forge, over SSH, with the
          # host's key only: a forge that also takes passwords fails the
          # fetch rather than asking for one, at the install's terminal too.
          case "$repo" in
            file://*|/*) ;;
            *)
              [ -f secrets_deploy_key ] \
                || fail 14 "no identity: $state/secrets_deploy_key is missing, which fetching $repo needs (run init --deploy-keys)"
              export GIT_SSH_COMMAND="ssh -i $state/secrets_deploy_key -o IdentitiesOnly=yes -o BatchMode=yes ${pins.options} -o UserKnownHostsFile=$state/known_hosts -o StrictHostKeyChecking=accept-new"
              ;;
          esac

          # One bare repository for the whole run, a ref per branch. Nothing is
          # checked out: the files are read with git show.
          g() { git --git-dir="$tmp/repo" "$@"; }
          init_repo() {
            rm -rf "$tmp/repo"
            git init -q --bare "$tmp/repo"
            g remote add origin "$repo"
          }
          init_repo
          fetched=0
          # Partial where the forge allows it; some servers refuse the filter
          # outright, and a plain shallow fetch then does the job.
          filter=(--filter=blob:none)
          fetch_once() {
            if g fetch --quiet "''${filter[@]}" "$@" 2>"$tmp/err"; then
              return 0
            fi
            if [ "''${#filter[@]}" -gt 0 ] && grep -qiE 'filter.*(not supported|unsupported|not recognized)|(not supported|unsupported).*filter' "$tmp/err"; then
              filter=()
              # The refused filter may have left its marks in the repository.
              if [ "$fetched" -eq 0 ]; then
                init_repo
              fi
              g fetch --quiet "$@" 2>"$tmp/err"
              return
            fi
            return 1
          }
          fetch_retry() {  # fetch_retry WHAT ARGS...: git fetch, with retries
            local what="$1" attempt=0
            shift
            until fetch_once "$@"; do
              attempt=$((attempt + 1))
              cat "$tmp/err" >&2
              # Trying again does not change the key the forge shows.
              if grep -q 'Host key verification failed' "$tmp/err"; then
                fail 10 "the forge at $repo did not show the host key this host knows for it, so nothing was fetched; a machine in the middle would look like this"
              fi
              if [ "$attempt" -ge 5 ]; then
                if grep -q 'Permission denied (publickey)' "$tmp/err"; then
                  echo "fleetmgr-secrets-sync: the forge rejected this host's deploy key; it has to be enrolled:" >&2
                  echo "fleetmgr-secrets-sync: show it with 'sudo fleetmgr-identity' and its hash with 'sudo fleetmgr-identity --sum', and run 'fleetmgr secrets host-enroll $host --from FILE --enroll-sha256 HASH' on the maintainer's machine" >&2
                fi
                fail 10 "fetch of $what from $repo failed after $attempt attempts"
              fi
              sleep $((attempt * 15))
            done
            fetched=1
          }

          fetch_retry "$ref" --depth 1 origin "+refs/heads/$ref:refs/fleet/host"

          commit="$(g rev-parse refs/fleet/host)"
          if ! g -c "gpg.ssh.allowedSignersFile=$signers" verify-commit "$commit" >/dev/null 2>&1; then
            fail 11 "commit $commit on $ref is not signed by an allowed signer"
          fi

          # The rollback records, one per branch, in $state/accepted. They were
          # one file, the host's; it moves to accepted/host once.
          if [ ! -e accepted ] && [ -d accepted.new ]; then
            mv -T accepted.new accepted
          fi
          if [ -f accepted ]; then
            rm -rf accepted.new
            mkdir accepted.new
            mv accepted accepted.new/host
            mv -T accepted.new accepted
          fi
          mkdir -p accepted

          # A signature does not stop an old signed commit from being served
          # again, which would bring back secrets that have since been
          # replaced. The commit accepted last, kept in $state/accepted/host,
          # must be this one or an ancestor of it. The repository holds the tip
          # only, so when the tip has moved its history is fetched first:
          # commits and trees, not the files. Removing the record accepts
          # whatever comes next, for a history rewritten on purpose.
          if [ -s accepted/host ]; then
            last="$(cat accepted/host)"
            if [ "$last" != "$commit" ]; then
              if ! g fetch --quiet "''${filter[@]}" --depth 2147483647 origin "+refs/heads/$ref:refs/fleet/host" 2>"$tmp/err"; then
                cat "$tmp/err" >&2
                fail 10 "fetch of the history of $ref from $repo failed"
              fi
              if [ "$(g rev-parse refs/fleet/host)" != "$commit" ]; then
                fail 10 "$ref on $repo moved while its history was fetched; the next run starts again"
              fi
              if ! g merge-base --is-ancestor "$last" "$commit" 2>/dev/null; then
                fail 16 "commit $commit on $ref does not follow $last, the last commit this host accepted; to accept it on purpose, remove $state/accepted/host"
              fi
            fi
          fi

          # The host's file, and from it the users this host serves from
          # their own branches. The key is encrypted; nothing else of the
          # file is read here. No such key: no such users.
          hostfile="$tmp/host.yaml"
          have_host_file=0
          if [ -n "$(g ls-tree --name-only "$commit" -- "hosts/$host.yaml")" ]; then
            g show "$commit:hosts/$host.yaml" > "$hostfile"
            have_host_file=1
          fi
          own="$(first_recipient "$state/age.key")" || fail 14 "cannot read the recipient of $state/age.key"
          listed=()
          if [ "$have_host_file" -eq 1 ] && [ "$(yq '.users != null' "$hostfile")" = true ]; then
            if SOPS_AGE_KEY_FILE="$state/age.key" sops -d --extract '["users"]' "$hostfile" > "$tmp/users.yaml" 2>"$tmp/sops-err" \
               && mapfile -t listed < <(yq 'keys | .[]' "$tmp/users.yaml"); then
              :
            else
              # The check at the end says so with its own message and code.
              cat "$tmp/sops-err" >&2
              echo "fleetmgr-secrets-sync: the users of $host cannot be read; none is taken from its own branch this time" >&2
              listed=()
            fi
          fi

          # The recovery recipient is the other one in the host's file. While
          # the maintainer moves to a new recovery key (fleetmgr secrets
          # recovery rotate, then finish) there are two, the new one and the
          # previous one, and a user's file names the same two.
          recovery=""
          if [ "$have_host_file" -eq 1 ]; then
            recovery="$(yq '(.sops.age // [])[].recipient' "$hostfile" | grep -vxF "$own" || true)"
          fi
          recovery_problem=""
          if [ -z "$recovery" ]; then
            recovery_problem="hosts/$host.yaml has no recipient besides this host's own, so a user's file cannot be checked"
          elif [ "$(printf '%s\n' "$recovery" | grep -c .)" -gt 2 ]; then
            recovery_problem="hosts/$host.yaml has more than two recipients besides this host's own, so a user's file cannot be checked"
          fi

          problems="$tmp/problems"
          : > "$problems"
          problem() {  # problem USER REASON
            printf '%s %s\n' "$1" "$2" >> "$problems"
            echo "fleetmgr-secrets-sync: user $1: $2" >&2
          }

          # Which of the listed users have a branch, and a fetch of those.
          declare -A listed_set=() has_branch=()
          valid=()
          for u in "''${listed[@]}"; do
            if [[ ! "$u" =~ ^[a-z0-9][a-z0-9-]*$ ]]; then
              problem "$(printf '%s' "$u" | tr -c 'a-z0-9-' '?')" "is not a valid user name"
              continue
            fi
            listed_set[$u]=1
            valid+=("$u")
          done
          if [ "''${#valid[@]}" -gt 0 ]; then
            if ! heads="$(g ls-remote origin 'refs/heads/user/*' 2>"$tmp/err")"; then
              cat "$tmp/err" >&2
              fail 10 "listing the user branches of $repo failed"
            fi
            refspecs=()
            for u in "''${valid[@]}"; do
              if printf '%s\n' "$heads" | cut -f2 | grep -qxF "refs/heads/user/$u"; then
                has_branch[$u]=1
                refspecs+=("+refs/heads/user/$u:refs/fleet/user/$u")
              fi
            done
            if [ "''${#refspecs[@]}" -gt 0 ]; then
              fetch_retry "the user branches" --depth 1 origin "''${refspecs[@]}"
            fi
          fi

          # What a user's file has to be before the host takes it: the tip of
          # the user's branch signed by the user's key or an allowed signer, not
          # older than the one accepted last, the file encrypted to exactly the
          # user, this host and the recovery key, and a password that is a
          # hash. Prints why not, in one line, when it is not.
          pw_re='^(\$[0-9a-z]+\$[^[:space:]]+|![^[:space:]]*)$'
          check_user() {  # check_user USER
            local u="$1" key recipient tip last allowed file have want pw
            if [ -z "''${has_branch[$u]:-}" ]; then
              echo "has no branch user/$u"
              return 1
            fi
            key="$(U="$u" yq '.[strenv(U)].signing_key // ""' "$tmp/users.yaml" | head -n 1 | cut -d' ' -f1,2)"
            recipient="$(U="$u" yq '.[strenv(U)].age_recipient // ""' "$tmp/users.yaml" | head -n 1)"
            if [[ ! "$key" =~ ^[a-z0-9@.-]+\ [A-Za-z0-9+/=]+$ ]]; then
              echo "is listed without a signing key this host can use"
              return 1
            fi
            if [[ ! "$recipient" =~ ^age1[a-z0-9]+$ ]]; then
              echo "is listed without an age recipient"
              return 1
            fi
            if [ -n "$recovery_problem" ]; then
              echo "$recovery_problem"
              return 1
            fi

            tip="$(g rev-parse "refs/fleet/user/$u")"
            allowed="$tmp/allowed-$u"
            { cat "$signers"; printf '\nuser-%s namespaces="git" %s\n' "$u" "$key"; } > "$allowed"
            if ! g -c "gpg.ssh.allowedSignersFile=$allowed" verify-commit "$tip" >/dev/null 2>&1; then
              echo "commit $tip on user/$u is not signed by the user's key or an allowed signer"
              return 1
            fi

            if [ -s "accepted/user-$u" ]; then
              last="$(cat "accepted/user-$u")"
              if [ "$last" != "$tip" ]; then
                if ! g fetch --quiet "''${filter[@]}" --depth 2147483647 origin "+refs/heads/user/$u:refs/fleet/user/$u" 2>"$tmp/err"; then
                  echo "the history of user/$u could not be fetched"
                  return 1
                fi
                if [ "$(g rev-parse "refs/fleet/user/$u")" != "$tip" ]; then
                  echo "user/$u moved while its history was fetched"
                  return 1
                fi
                if ! g merge-base --is-ancestor "$last" "$tip" 2>/dev/null; then
                  echo "commit $tip on user/$u does not follow $last, the last commit accepted from it; to accept it on purpose, remove $state/accepted/user-$u"
                  return 1
                fi
              fi
            fi

            file="users/$u/$host.yaml"
            if [ -z "$(g ls-tree --name-only "$tip" -- "$file")" ] || ! g show "$tip:$file" > "$tmp/user-$u.yaml" 2>/dev/null; then
              echo "user/$u holds no $file"
              return 1
            fi
            have="$(yq '(.sops.age // [])[].recipient' "$tmp/user-$u.yaml" | LC_ALL=C sort -u)"
            want="$(printf '%s\n' "$recipient" "$own" "$recovery" | LC_ALL=C sort -u)"
            if [ "$have" != "$want" ] \
               || [ "$(yq '[.sops.pgp, .sops.kms, .sops.gcp_kms, .sops.azure_kv, .sops.hc_vault] | map(select(. != null and length > 0)) | length' "$tmp/user-$u.yaml")" != 0 ]; then
              echo "$file is not encrypted to exactly the user, this host and the recovery key"
              return 1
            fi
            # The recipients a file names are what its writer says, and the
            # user writes this one. A file this host cannot open would take
            # every secret of the host with it at activation, so it is kept out.
            if ! SOPS_AGE_KEY_FILE="$state/age.key" sops -d --output /dev/null "$tmp/user-$u.yaml" 2>/dev/null; then
              echo "$file does not decrypt with this host's key"
              return 1
            fi
            if [ "$(yq '.password != null' "$tmp/user-$u.yaml")" = true ]; then
              if ! pw="$(SOPS_AGE_KEY_FILE="$state/age.key" sops -d --extract '["password"]' "$tmp/user-$u.yaml" 2>/dev/null)"; then
                echo "the password in $file does not decrypt with this host's key"
                return 1
              fi
              if [[ ! "$pw" =~ $pw_re ]]; then
                echo "the password in $file is not a password hash"
                return 1
              fi
            fi
            printf '%s\n' "$tip" > "$tmp/user-$u.commit"
          }

          # What the snapshot in use records for a user whose file is kept.
          kept_line() {  # kept_line USER
            local rest=""
            if [ -f secrets/manifest ]; then
              # shellcheck disable=SC2016 # $1 and $2 are awk's fields, not the shell's
              rest="$(awk -v u="$1" '$1 == "user" && $2 == u { $1 = ""; $2 = ""; sub(/^ +/, ""); print }' secrets/manifest)"
            fi
            case "$rest" in
              "")      rest="kept unknown" ;;
              kept\ *) ;;
              *)       rest="kept $rest" ;;
            esac
            echo "user $1 $rest"
          }

          mkdir -p snapshots
          stage=snapshots/.new
          rm -rf "$stage"
          mkdir -p "$stage"
          lines="$tmp/user-lines"
          : > "$lines"
          if [ "$have_host_file" -eq 1 ]; then
            mkdir "$stage/hosts"
            cp "$hostfile" "$stage/hosts/$host.yaml"
          fi

          take() {  # take USER FILE: the file goes into the snapshot being made
            mkdir -p "$stage/users/$1"
            cp "$2" "$stage/users/$1/$host.yaml"
          }

          taken=()
          for u in "''${valid[@]}"; do
            if reason="$(check_user "$u")"; then
              take "$u" "$tmp/user-$u.yaml"
              echo "user $u $(cat "$tmp/user-$u.commit")" >> "$lines"
              taken+=("$u")
            else
              problem "$u" "$reason"
              # Whatever the snapshot in use holds for it stays.
              if [ -f "secrets/users/$u/$host.yaml" ]; then
                take "$u" "secrets/users/$u/$host.yaml"
                kept_line "$u" >> "$lines"
              fi
            fi
          done

          # The users who are not listed have their files on the host's branch.
          # A listed user's file there, if any, is not read.
          while IFS= read -r path; do
            [[ "$path" =~ ^users/([^/]+)/([^/]+)$ ]] || continue
            [ "''${BASH_REMATCH[2]}" = "$host.yaml" ] || continue
            u="''${BASH_REMATCH[1]}"
            [ -z "''${listed_set[$u]:-}" ] || continue
            if [[ "$u" =~ ^(\.|\.\.)$ ]]; then continue; fi
            g show "$commit:$path" > "$tmp/branch-user.yaml"
            take "$u" "$tmp/branch-user.yaml"
            echo "user $u host-branch" >> "$lines"
          done < <(g ls-tree -r --name-only "$commit" -- users)

          # The manifest names what the snapshot was made from, and its hash
          # names the snapshot: a run that changes nothing makes no new one.
          { echo "host $commit"; LC_ALL=C sort "$lines"; } > "$stage/manifest"
          find "$stage" -type d -exec chmod 700 {} +
          find "$stage" -type f -exec chmod 600 {} +
          name="$(sha256sum "$stage/manifest" | cut -d' ' -f1)"
          if [ -d "snapshots/$name" ]; then
            rm -rf "$stage"
          else
            mv -T "$stage" "snapshots/$name"
          fi

          # Rewritten every run; the notice at the machine reads it.
          if [ -s "$problems" ]; then
            install -m 0644 "$problems" user-problems.tmp && mv -f user-problems.tmp user-problems
          else
            rm -f user-problems
          fi

          # A snapshot with a file this host cannot open goes no further: the
          # one in use stays, and so do the records, so that a fixed commit can
          # follow the one in use or this one.
          if ! opens "snapshots/$name"; then
            if [ "$(in_use)" != "$name" ]; then
              rm -rf "snapshots/$name"
            fi
            fail 15 "the snapshot of $commit on $ref holds a file this host's key does not open, so the one in use stays: enrollment incomplete or re-key pending"
          fi

          printf '%s\n' "$commit" > accepted/host.tmp && mv -f accepted/host.tmp accepted/host
          for u in "''${taken[@]}"; do
            printf '%s\n' "$(cat "$tmp/user-$u.commit")" > "accepted/user-$u.tmp" && mv -f "accepted/user-$u.tmp" "accepted/user-$u"
          done

          # With --stage the snapshot is only made: the fleet's sync makes it
          # the one in use (use) after checking it against the configuration
          # that will run with it (check), which it knows only once it has
          # fetched and built that configuration.
          if [ "$stage_only" -eq 1 ]; then
            prune "$name" "$(in_use)" "''${keep[@]}"
          else
            replaced="$(in_use)"
            make_current "$name"
            prune "$name" "$replaced" "''${keep[@]}"
          fi

          echo "$name"
          ;;

        use)
          [ -n "$snapshot_name" ] || { echo "fleetmgr-secrets-sync: use needs --snapshot" >&2; usage; }
          check_state
          cd "$state"
          lock_state
          snapshot_named "$snapshot_name"
          if ! opens "snapshots/$snapshot_name"; then
            fail 15 "snapshot $snapshot_name holds a file this host's key does not open, so the one in use stays"
          fi
          # The one it replaces stays until the next sync or use, so that a
          # system that fails to start with the new one can go back to it.
          replaced="$(in_use)"
          make_current "$snapshot_name"
          prune "$snapshot_name" "$replaced" "''${keep[@]}"
          echo "$snapshot_name"
          ;;

        rekey)
          check_state
          cd "$state"
          # --status only reads, and answers while a sync runs.
          if [ "$status" -eq 0 ]; then
            lock_state
          fi
          rename_old_keys
          [ -f age.key ] || fail 14 "no identity: $state/age.key is missing (run init)"
          umask 077
          # In the state directory, which only root reads: a copy of a key
          # goes nowhere else.
          tmp="$(mktemp -d "$PWD/.rekey.XXXXXX")"
          trap 'rm -rf "$tmp"' EXIT

          # The secret lines of a key file, one per identity, in order.
          secret_lines() { grep '^AGE-SECRET-KEY-' "$1" || true; }
          count() { grep -c . || true; }
          # The first identity of a key file alone: its lines up to and
          # including its secret.
          first_key() {  # first_key FILE OUT
            awk '{ print } /^AGE-SECRET-KEY-/ { exit }' "$1" > "$2"
          }
          short() {  # short RECIPIENT: its start, as messages show it
            if [ "''${#1}" -gt 70 ]; then printf '%s…' "''${1:0:24}"; else printf '%s' "$1"; fi
          }
          # How far a move is: none (no age.key.old), half (age.key.old
          # written, age.key still the old key alone), pending (age.key holds
          # the new key, then the old one), dropped (age.key holds the new key
          # alone, age.key.old is still there), or unknown (anything else).
          move_state() {
            local keys old
            if [ ! -e age.key.old ]; then echo none; return; fi
            keys="$(secret_lines age.key)"
            old="$(secret_lines age.key.old)"
            if [ "$(printf '%s\n' "$old" | count)" -ne 1 ]; then
              echo unknown
            elif [ "$keys" = "$old" ]; then
              echo half
            elif [ "$(printf '%s\n' "$keys" | count)" -eq 2 ] && [ "$(printf '%s\n' "$keys" | sed -n 2p)" = "$old" ]; then
              echo pending
            elif [ "$(printf '%s\n' "$keys" | count)" -eq 1 ]; then
              echo dropped
            else
              echo unknown
            fi
          }
          # The files of a snapshot, relative to it: the host's own, then its
          # users'.
          snapshot_files() {  # snapshot_files DIR
            local f
            for f in "$1"/hosts/"$host".yaml "$1"/users/*/"$host".yaml; do
              [ -f "$f" ] && printf '%s\n' "''${f#"$1"/}"
            done
            return 0
          }
          opens_with() {  # opens_with KEYFILE FILE: whether the file decrypts with the key
            SOPS_AGE_KEY_FILE="$1" sops -d --output /dev/null "$2" >/dev/null 2>&1
          }
          # The snapshots kept here besides the one in use: the one the running
          # system was last activated with, the one the last use replaced, and
          # any the sync was told to keep. The fleet's sync makes one of them
          # the one in use again when a system fails to start with a newer
          # one, and the next boot decrypts whatever is in use then.
          kept_snapshots() {
            local d current
            current="$(in_use)"
            for d in snapshots/*/; do
              [ -d "$d" ] || continue
              d="''${d%/}"
              d="''${d#snapshots/}"
              [ "$d" = "$current" ] || printf '%s\n' "$d"
            done
            return 0
          }
          all_open_with() {  # all_open_with KEYFILE DIR: whether every file of the snapshot DIR decrypts with the key
            local f
            while IFS= read -r f; do
              opens_with "$1" "$2/$f" || return 1
            done < <(snapshot_files "$2")
          }

          move="$(move_state)"
          if [ "$move" = unknown ]; then
            fail 14 "$state/age.key and $state/age.key.old are not as rekey leaves them; look at them before going on"
          fi

          if [ "$status" -eq 1 ]; then
            first_key age.key "$tmp/first.key"
            echo "move $move"
            case "$(secret_lines age.key | sed -n 1p)" in
              AGE-SECRET-KEY-PQ-*) echo "key post-quantum" ;;
              *)                   echo "key classic" ;;
            esac
            echo "recipient $(first_recipient age.key)"
            if [ -e age.key.old ]; then
              echo "old $(first_recipient age.key.old)"
            fi
            if [ -d secrets ]; then
              echo "snapshot $(basename "$(readlink -f secrets)")"
              while IFS= read -r f; do
                all=fail first=fail
                if opens_with age.key "secrets/$f"; then all=ok; fi
                if opens_with "$tmp/first.key" "secrets/$f"; then first=ok; fi
                echo "file $f all=$all first=$first"
              done < <(snapshot_files secrets)
            else
              echo "snapshot none"
            fi
            while IFS= read -r d; do
              first=fail
              if all_open_with "$tmp/first.key" "snapshots/$d"; then first=ok; fi
              echo "kept $d first=$first"
            done < <(kept_snapshots)
            exit 0
          fi

          if [ "$finish" -eq 0 ]; then
            # The enrollment file names each deploy key the host has, so a
            # key needs its public half; a host with none has nothing to name.
            for key in secrets_deploy_key config_deploy_key; do
              if [ -f "$key" ] && [ ! -f "$key.pub" ]; then
                fail 14 "no $state/$key.pub: run init first"
              fi
            done
            case "$move" in
              dropped)
                fail 14 "a move to a new key was finished, but $state/age.key.old is still there: run rekey --finish"
                ;;
              none)
                n="$(secret_lines age.key | count)"
                [ "$n" -eq 1 ] || fail 14 "$state/age.key holds $n identities; a move starts from one"
                cp age.key age.key.old.tmp
                chmod 600 age.key.old.tmp
                mv -f age.key.old.tmp age.key.old
                ;;
            esac
            if [ "$move" != pending ]; then
              # The new key, made once: a run that stopped before age.key
              # took it finds it here and uses it.
              if ! age-keygen -y age.key.new >/dev/null 2>&1; then
                rm -f age.key.new age.key.new.tmp
                age-keygen -pq -o age.key.new.tmp >/dev/null 2>&1 || fail 14 "age-keygen failed"
                chmod 600 age.key.new.tmp
                mv -f age.key.new.tmp age.key.new
              fi
              # The new key first: init, the sync and the enrollment file read
              # the first; sops, sops-nix and age open files sealed to either.
              cat age.key.new age.key.old > age.key.tmp
              chmod 600 age.key.tmp
              mv -f age.key.tmp age.key
              rm -f age.key.new
            fi
            write_enroll
            new="$(first_recipient age.key)"
            echo "fleetmgr-secrets-sync: $state/age.key holds the new key, $(short "$new"), then the old one, $(short "$(first_recipient age.key.old)"), which is also in age.key.old" >&2
            echo "fleetmgr-secrets-sync: $state/$host.enroll names the new key; its sha256 follows" >&2
            sha256sum "$host.enroll" | cut -d' ' -f1
            exit 0
          fi

          # --finish: the old key goes once every file of every snapshot kept
          # here opens with the new key alone: the one in use, and the ones
          # the fleet's sync could go back to. The lock is held from the first
          # of these checks until age.key.old is gone, so no sync or use can
          # make another snapshot current in between.
          case "$move" in
            none)
              echo "fleetmgr-secrets-sync: no move to finish: $state/age.key holds $(secret_lines age.key | count) identity, and there is no age.key.old" >&2
              exit 0
              ;;
            half)
              fail 17 "the new key is not in $state/age.key yet: run rekey first"
              ;;
          esac
          [ -d secrets ] || fail 17 "there is no snapshot in $state/secrets to check; the old key stays"
          [ -f "secrets/hosts/$host.yaml" ] || fail 17 "the snapshot in use has no hosts/$host.yaml to check; the old key stays"
          first_key age.key "$tmp/new.key"
          bad=()
          while IFS= read -r f; do
            opens_with "$tmp/new.key" "secrets/$f" || bad+=("$f")
          done < <(snapshot_files secrets)
          if [ "''${#bad[@]}" -gt 0 ]; then
            fail 17 "these files of the snapshot in use do not open with the new key alone, so the old key stays: ''${bad[*]}. Re-encrypt them to the new key and sync (fleetmgr host rekey does both), then finish again"
          fi
          # A kept snapshot that only the old key opens would leave the host
          # with no secret at all, its login keys included, the moment the
          # sync went back to it, or the host started with it. It goes at a
          # later sync: one after the system has started with the snapshot
          # now in use, which the sync then keeps as the way back instead.
          old=()
          while IFS= read -r d; do
            all_open_with "$tmp/new.key" "snapshots/$d" || old+=("$d")
          done < <(kept_snapshots)
          if [ "''${#old[@]}" -gt 0 ]; then
            fail 17 "the sync keeps these snapshots as a way back, and they hold files that open only with the old key, so it stays: ''${old[*]}. The sync drops them once the system has started with the snapshot in use and it syncs again; wait for that sync, or start it, then finish again"
          fi
          if [ "$move" = pending ]; then
            cp "$tmp/new.key" age.key.tmp
            chmod 600 age.key.tmp
            [ "$(age-keygen -y age.key.tmp)" = "$(first_recipient age.key)" ] \
              || fail 14 "the new key could not be taken out of $state/age.key on its own; nothing was changed"
            mv -f age.key.tmp age.key
          fi
          if ! shred -u age.key.old 2>/dev/null; then
            rm -f age.key.old
          fi
          echo "fleetmgr-secrets-sync: every snapshot kept here opens with the new key alone; the old key is gone, and $state/age.key holds the new one only" >&2
          ;;

        check)
          [ -n "$config" ] || { echo "fleetmgr-secrets-sync: check needs --config" >&2; usage; }
          check_state
          snapshot="$state/secrets"
          if [ -n "$snapshot_name" ]; then
            snapshot_named "$snapshot_name"
            snapshot="$state/snapshots/$snapshot_name"
          fi

          if ! declared="$(nix eval --json "$config#nixosConfigurations.$host.config.sops.secrets" \
                --apply 'builtins.mapAttrs (_: s: { inherit (s) sopsFile key; })')"; then
            echo "fleetmgr-secrets-sync: could not evaluate the secrets of $host in $config" >&2
            exit 1
          fi

          # Keys are looked up as sops-nix does: a / nests (hotspot/wls0 is wls0
          # under hotspot), and an empty key is the whole file.
          # shellcheck disable=SC2016 # $s is yq's variable, not the shell's
          lookup='((strenv(k) | split("/") | .[]) as $s ireduce (.; .[$s])) != null'
          problems=0
          while IFS=$'\t' read -r file key; do
            [ -n "$file" ] || continue
            path="$snapshot/''${file#*/secrets/}"
            if [ ! -f "$path" ]; then
              echo "missing: $path"
              problems=1
            elif [ -n "$key" ] && [ "$(k="$key" yq "$lookup" "$path")" != true ]; then
              echo "missing key $key in $path"
              problems=1
            fi
          done < <(printf '%s' "$declared" | yq -p=json '.[] | .sopsFile + "\t" + .key')

          [ "$problems" -eq 0 ] || exit 12
          ;;
      esac
    '';
  };

  identity = pkgs.writeShellApplication {
    name = "fleetmgr-identity";
    runtimeInputs = with pkgs; [
      yq-go
      coreutils
      openssh
    ];
    text = ''
      usage() {
        cat >&2 <<'EOF'
      usage: fleetmgr-identity [--state DIR] [--sum | --export]

        (no flag)  print the enrollment file
        --sum      print the file's sha256 in groups of four hex digits
        --export   print the identity document, private keys included (root only)
      EOF
        exit "''${1:-1}"
      }

      state=/var/lib/fleet
      mode=print

      while [ $# -gt 0 ]; do
        case "$1" in
          --state)   state="''${2:?--state needs a value}"; shift 2 ;;
          --sum)     mode=sum; shift ;;
          --export)  mode="export"; shift ;;
          -h|--help) usage 0 ;;
          *) echo "fleetmgr-identity: unknown option '$1'" >&2; usage ;;
        esac
      done

      enroll="$(find "$state" -maxdepth 1 -name '*.enroll' | sort | head -n 1)"
      [ -n "$enroll" ] || { echo "fleetmgr-identity: no enrollment file in $state" >&2; exit 1; }

      case "$mode" in
        print) cat "$enroll" ;;
        sum)
          hash="$(sha256sum "$enroll")"
          hash="''${hash%% *}"
          echo "sha256: $(echo "$hash" | sed 's/..../& /g; s/ $//')"
          ;;
        export)
          if [ "$(id -u)" -ne 0 ]; then
            echo "fleetmgr-identity: --export prints private keys and needs root" >&2
            exit 1
          fi
          echo "version: 1"
          echo "host: $(yq '.host' "$enroll")"
          echo "age_key: |"
          sed 's/^/  /' "$state/age.key"
          # A host enrolled before the bundle key existed has none until init.
          if [ -f "$state/bundle.key" ]; then
            echo "bundle_key: |"
            sed 's/^/  /' "$state/bundle.key"
          fi
          # A key init or the sync has not renamed yet goes by an old name. A
          # host without deploy keys, as one that takes deliveries, has none.
          for secrets_key in secrets_deploy_key secrets_deploy_ed25519 deploy_ed25519; do
            if [ -f "$state/$secrets_key" ]; then
              echo "secrets_deploy_key: |"
              sed 's/^/  /' "$state/$secrets_key"
              break
            fi
          done
          for config_key in config_deploy_key config_deploy_ed25519; do
            if [ -f "$state/$config_key" ]; then
              echo "config_deploy_key: |"
              sed 's/^/  /' "$state/$config_key"
              break
            fi
          done
          ;;
      esac
    '';
  };
}
