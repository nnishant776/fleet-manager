# Installs a host from this flake onto a machine booted from installer media.
#
# The live ISO keeps its writable store and / on tmpfs, so anything built or
# downloaded there lives in RAM. Installing therefore happens in two steps that
# keep the system off the installer:
#
#   1. The host's disko script partitions, formats and mounts the disks at
#      /mnt; then the swap the layout declares is turned on, so the evaluation
#      in step 2 can spill to the new disk instead of exhausting RAM.
#   2. nixos-install builds and downloads straight into /mnt/nix/store, with
#      its scratch space on /mnt too, reusing whatever the ISO already holds.
#
# The host and the target disks come from flags or from pickers.
#
# A host that fetches secrets also gets its identity here, before the first
# boot: its keys are generated (or carried over) into the state directory on
# the new disk, and the enrollment file is shown for the maintainer to
# register. A host that fetches from the forge gets its deploy keys too; a
# host that takes deliveries gets none.
#
# A host that takes its configuration from a registry (conf.fleet.delivery.url)
# is installed from its file there, given --delivery, --delivery-id and
# --signers-sha256 from the line fleetmgr install prep prints: the installer
# waits until the registry has a file its identity opens, checks it as the host
# does, against the signers file of the commit the line pins, installs from
# that commit, and seeds every record the host's first sync compares with.
# The registry is an OCI one (oci://); it may send
# the file on only to the hosts lib/delivery-oci.nix lists for it, the
# default of conf.fleet.delivery.blobHosts, since the host's configuration
# is not known before its file is taken. With --delivery-file it takes the
# file from a path instead, one fleetmgr host deliver --protocol file wrote,
# and checks it the same way: for an install while the registry is down, or
# with the file carried on a stick.
{ pkgs, self }:
let
  secretsSync = import ../secrets-sync.nix { inherit pkgs; };
  delivery = (import ../delivery.nix { inherit pkgs; }).tool;
  oci = import ../delivery-oci.nix;
  pins = import ../forge-host-keys.nix { };
  cloneFlake = import ../clone-flake.nix { inherit pkgs; };
in
pkgs.writeShellApplication {
  name = "os-install";
  runtimeInputs =
    (with pkgs; [
      jq
      fzf
      util-linux
      coreutils
      nixos-install-tools
      age
      sops
      git
      openssh
    ])
    ++ [
      secretsSync.sync
      secretsSync.identity
      cloneFlake
      delivery
      pkgs.systemd
    ];
  text = ''
    usage() {
      cat >&2 <<'EOF'
    usage: os-install [-H HOST] [-d [NAME=]DEVICE]... [--flake REF] [--yes]
                      [--identity FILE] [--no-enroll] [--enroll-out PATH]
                      [--delivery URL --delivery-id ID --signers-sha256 HEX
                       [--delivery-file PATH]]

      -H, --host HOST        host to install (a directory under hosts/)
      -d, --disk [NAME=]DEV  physical device for a disk in the host's layout;
                             NAME may be omitted when the layout has one disk
          --flake REF        flake to install from (default: the one running this);
                             a private one, git+ssh://…, the host reads with its
                             own configuration key, so its identity is made
                             first, in memory, and the install waits until its
                             keys are registered
      -y, --yes              do not ask for confirmation before erasing
          --identity FILE    carry over the identity document written by
                             'fleetmgr-identity --export' on the old install,
                             instead of generating a new identity
          --no-enroll        do not wait for the host to be enrolled
          --enroll-out PATH  also copy the enrollment file to PATH, for
                             example on a mounted USB stick
          --delivery URL     the registry the host takes its configuration from,
                             oci://REGISTRY/REPOSITORY:
                             it is installed from its file there, checked,
                             instead of from the forge; --flake must name the
                             commit (?rev=), as fleetmgr install prep's line does
          --delivery-id ID   with --delivery: the host's id at the registry
          --signers-sha256 HEX
                             with --delivery: the SHA-256 of fleet/allowed_signers
                             in that commit, which the file is checked with
          --delivery-file PATH
                             with --delivery: take the host's file from PATH,
                             written by fleetmgr host deliver --protocol file,
                             instead of from the registry; it is checked the
                             same way, and waited for until it is there

    Anything not given as a flag is chosen from a list, when run in a terminal.
    A host with an encrypted layout asks for one passphrase, used for every
    encrypted disk.
    Whether a firmware boot entry is written follows the host's
    conf.hardware.boot.efiVariables.
    EOF
      exit "''${1:-1}"
    }

    # Partitioning and installing both need root. On the NixOS ISO the default
    # user has passwordless sudo.
    if [ "$(id -u)" -ne 0 ]; then
      exec sudo "$0" "$@"
    fi

    passfile=""
    ramState=""
    signersFile=""
    cleanup() {
      if [ -n "$signersFile" ]; then
        rm -f "$signersFile"
      fi
      if [ -n "$passfile" ]; then
        rm -f "$passfile"
      fi
      # The identity made in memory for a private flake; by now it is on the
      # new disk, or the install did not happen.
      if [ -n "$ramState" ]; then
        rm -rf "$ramState"
      fi
    }
    trap cleanup EXIT

    # The installer ISO does not enable flakes, and sudo above drops the
    # caller's environment, so turn them on here for every nix call below.
    export NIX_CONFIG="experimental-features = nix-command flakes"

    # path: so Nix reads the store copy as a plain directory; a bare store path
    # is taken for a git repository, which root-owned store paths fail as. A
    # path: flake has no revision of its own, so it is passed along: the
    # installed system records it, and the first-boot clone checks it out.
    ownFlake="path:${self}${pkgs.lib.optionalString (self ? rev) "?rev=${self.rev}"}"
    flake="$ownFlake"
    host=""
    assumeYes=false
    confirm=""
    declare -A disks=()
    unnamedDisk=""
    identity=""
    noEnroll=false
    enrollOut=""
    deliveryUrl=""
    deliveryId=""
    signersSha256=""
    deliveryFile=""

    while [ $# -gt 0 ]; do
      case "$1" in
        -H|--host)  host="''${2:?--host needs a value}"; shift 2 ;;
        -d|--disk)
          case "''${2:?--disk needs a value}" in
            *=*) disks["''${2%%=*}"]="''${2#*=}" ;;
            *)   unnamedDisk="$2" ;;
          esac
          shift 2 ;;
        --flake)    flake="''${2:?--flake needs a value}"; shift 2 ;;
        -y|--yes)   assumeYes=true; shift ;;
        --identity) identity="''${2:?--identity needs a value}"; shift 2 ;;
        --no-enroll) noEnroll=true; shift ;;
        --enroll-out) enrollOut="''${2:?--enroll-out needs a value}"; shift 2 ;;
        --delivery) deliveryUrl="''${2:?--delivery needs a value}"; shift 2 ;;
        --delivery-id) deliveryId="''${2:?--delivery-id needs a value}"; shift 2 ;;
        --signers-sha256) signersSha256="''${2:?--signers-sha256 needs a value}"; shift 2 ;;
        --delivery-file) deliveryFile="''${2:?--delivery-file needs a value}"; shift 2 ;;
        -h|--help)  usage 0 ;;
        *)          echo "os-install: unknown argument '$1'" >&2; usage ;;
      esac
    done

    ${pkgs.lib.optionalString (!(self ? rev)) ''
      if [ "$flake" = "$ownFlake" ]; then
        echo "os-install: this flake has uncommitted changes, so the installed system" >&2
        echo "  records no revision, and its configuration checkout starts at the tip" >&2
        echo "  of the tracked branch, which may not match what is installed." >&2
      fi
    ''}
    if [ -n "$identity" ]; then
      # Made absolute because the init step below runs from another directory.
      identity="$(realpath -e -- "$identity")" \
        || { echo "os-install: no such identity document: $identity" >&2; exit 1; }
    fi

    interactive=false
    [ -t 0 ] && [ -t 1 ] && interactive=true

    need() {  # need WHAT — fail when a value is missing and there is no terminal
      if ! $interactive; then
        echo "os-install: $1 not given, and there is no terminal to choose in" >&2
        usage
      fi
    }

    pick() {  # pick HEADER — a dropdown over stdin, printing the chosen line
      fzf --height=40% --layout=reverse --border --no-multi --header="$1" \
        || { echo "os-install: nothing chosen; nothing was changed" >&2; exit 1; }
    }

    # A host that takes its configuration from a registry, --delivery: as a
    # private flake, its identity comes first, and then the installer takes
    # the host's file from the registry instead of the configuration from the
    # forge, once the file is there and opens with that identity.
    delivery=false
    if [ -n "$deliveryUrl$deliveryId$signersSha256" ]; then
      delivery=true
      ociUrl=${pkgs.lib.escapeShellArg "^${oci.urlPattern}$"}
      [[ "$deliveryUrl" =~ $ociUrl ]] \
        || { echo "os-install: --delivery must be oci://<registry>/<repository>: $deliveryUrl" >&2; exit 1; }
      [[ "$deliveryId" =~ ^[0-9a-f]{32}$ ]] \
        || { echo "os-install: --delivery-id must be 32 hexadecimal digits" >&2; exit 1; }
      [[ "$signersSha256" =~ ^[0-9a-f]{64}$ ]] \
        || { echo "os-install: --signers-sha256 must be 64 hexadecimal digits" >&2; exit 1; }
      pinnedRev=""
      case "$flake" in
        *"?"*)
          IFS='&' read -r -a params <<< "''${flake#*\?}"
          for p in "''${params[@]}"; do
            case "$p" in rev=*) pinnedRev="''${p#rev=}" ;; esac
          done
          ;;
      esac
      [[ "$pinnedRev" =~ ^[0-9a-f]{40}$ ]] \
        || { echo "os-install: --delivery installs the commit --flake pins (?rev=), as fleetmgr install prep's line gives it" >&2; exit 1; }
      if $noEnroll; then
        echo "os-install: --no-enroll does not go with --delivery: the host's file at the registry is made once it is enrolled" >&2
        exit 1
      fi
      deliveryMax=33554432
      # Where the file comes from, for the messages; the path is made absolute,
      # since the init step below runs from another directory, and need not
      # be there yet: the stick may come later.
      from="$deliveryUrl" source=registry theFile="the registry's file" taking="the download"
      once="Once it is enrolled and delivered" fromWhat="the registry"
      if [ -n "$deliveryFile" ]; then
        deliveryFile="$(realpath -m -- "$deliveryFile")"
        from="$deliveryFile" source=local theFile="the file at $deliveryFile" taking="reading the file"
        once="Once it is enrolled and its file written there" fromWhat="the file"
      fi
    elif [ -n "$deliveryFile" ]; then
      echo "os-install: --delivery-file goes with --delivery, --delivery-id and --signers-sha256, from fleetmgr install prep's line" >&2
      exit 1
    fi

    # A private flake, git+ssh://, can only be read with the
    # host's own configuration key, so the identity comes first, made in
    # memory (/run is a tmpfs), and is enrolled before anything is fetched.
    # The flake is cloned with that key and installed from the clone, which
    # keeps its revision. The identity reaches the new disk below, as one
    # carried over with --identity does.
    private=false
    case "$flake" in git+ssh://*) private=true ;; esac
    if $private || $delivery; then
      if [ -z "$host" ]; then
        echo "os-install: a private flake needs the host (-H): it cannot be read to list them yet" >&2
        exit 1
      fi
      ramState="$(umask 077; mktemp -d /run/os-install-identity.XXXXXX)"
      initArgs=(--state "$ramState" --host "$host")
      if [ -n "$identity" ]; then
        initArgs+=(--from-identity "$identity")
      fi
      # A private flake is fetched from the forge with the host's own
      # configuration key; a host that takes deliveries has no deploy keys.
      if ! $delivery; then
        initArgs+=(--deploy-keys)
      fi
      fleetmgr-secrets-sync init "''${initArgs[@]}"
      if [ -z "$identity" ]; then
        echo
        echo "Enrollment file for $host: $ramState/$host.enroll"
        fleetmgr-identity --state "$ramState" --sum
        if [ -n "$enrollOut" ]; then
          cp -- "$ramState/$host.enroll" "$enrollOut"
          echo "os-install: enrollment file copied to $enrollOut"
        else
          echo "Copy the file over SSH with sudo cat: the directory is root's."
        fi
        echo "The maintainer types the hash above."
        if $delivery; then
          echo "On the maintainer's machine: fleetmgr host new $host --from <that file> --enroll-sha256 <the hash>, with the flags it was set up with,"
          echo "enrolls it and delivers it. Or: fleetmgr secrets host-enroll $host --from <that file> --enroll-sha256 <the hash>, push host/$host,"
          echo "and fleetmgr host deliver $host. It has no deploy keys: it takes its configuration and secrets from its file only."
        else
          echo "On the maintainer's machine: fleetmgr secrets host-enroll $host --from <that file> --enroll-sha256 <the hash>,"
          echo "push host/$host, then register its deploy key read-only on the secrets"
          echo "repository and its configuration key read-only on the configuration repository."
        fi
      fi
      # The document the step after nixos-install reads, as with --identity.
      fleetmgr-identity --state "$ramState" --export > "$ramState/identity.yaml"
      identity="$ramState/identity.yaml"
    fi

    if $delivery; then
      dwork="$ramState/delivery"
      deliveryClone="" deliveryWindow="" deliveryEtag="" deliverySeq="" why=""

      # take_delivery takes the host's file from the registry, or from
      # --delivery-file, and checks it, as
      # the host checks each one, with what the line pins: 0 when it passed
      # every check, 1 when there is none to take yet, why in $why. A line
      # that cannot be right ends the install.
      take_delivery() {
        local handoff=/var/lib/private/os-install-delivery owner result config rc d
        why=""
        rm -rf "$dwork"
        install -d -m 0700 "$dwork"
        # Stage one, as on the host: the download, the decryption and a first
        # look, as a user of its own with nothing but the bundle key. A file
        # given by path is opened here, by root, and read by that user from
        # standard input, with no network, as the host reads its inbox.
        local fetch=(--url "$deliveryUrl") input=/dev/null network=()
        if [ -n "$deliveryFile" ]; then
          local info
          if ! info="$(stat -L -c '%F|%s' -- "$deliveryFile" 2>/dev/null)"; then
            why="there is no file at $deliveryFile yet"
            return 1
          fi
          if ! [[ "$info" =~ ^regular\ (empty\ )?file\|([0-9]+)$ ]]; then
            why="$deliveryFile is not a file"
            return 1
          fi
          if [ "''${BASH_REMATCH[2]}" -gt "$deliveryMax" ]; then
            why="$deliveryFile is larger than $deliveryMax bytes, which no host's file is"
            return 1
          fi
          fetch=(--file -) input="$deliveryFile" network=(-p PrivateNetwork=yes)
        fi
        if ! systemd-run --quiet --wait --collect --pipe --unit=os-install-delivery \
            -p DynamicUser=yes -p StateDirectory=os-install-delivery -p StateDirectoryMode=0700 \
            -p "LoadCredential=bundle-identity:$ramState/bundle.key" -p PrivateTmp=yes -p NoNewPrivileges=yes \
            -p ProtectSystem=strict -p ProtectHome=yes -p UMask=0077 -p MemoryMax=512M \
            -p "LimitFSIZE=$((deliveryMax + 1048576))" "''${network[@]}" \
            ${delivery}/bin/fleetmgr-delivery fetch "''${fetch[@]}" --id "$deliveryId" --host "$host" \
            --max-bytes "$deliveryMax" --request /dev/null <"$input"; then
          why="$taking did not finish (journalctl -u os-install-delivery)"
          return 1
        fi
        # Root takes only regular files of the download's own user.
        owner="$(stat -c %u "$handoff" 2>/dev/null)" || owner=0
        handed() {  # handed NAME LIMIT
          local info
          info="$(stat -c '%F|%u|%h|%s' "$handoff/$1" 2>/dev/null)" || return 1
          [[ "$info" =~ ^regular\ (empty\ )?file\|([0-9]+)\|1\|([0-9]+)$ ]] || return 1
          [ "$owner" != 0 ] && [ "''${BASH_REMATCH[2]}" = "$owner" ] && [ "''${BASH_REMATCH[3]}" -le "$2" ]
        }
        if ! handed result 4096; then
          why="the download left no result"
          return 1
        fi
        result="$(sed -n '/^result=/{s///p;q}' "$handoff/result")"
        case "$result" in
          new) ;;
          missing) why="the registry has no file for $host yet"; return 1 ;;
          unreachable) why="the registry could not be reached"; return 1 ;;
          refused)
            why="$theFile was refused ($(sed -n '/^reason=/{s///p;q}' "$handoff/result")); before it is enrolled, a host's file is not for this identity"
            return 1
            ;;
          *) why="the download left a result this installer does not know"; return 1 ;;
        esac
        deliveryEtag="$(sed -n '/^etag=/{s///p;q}' "$handoff/result")"
        deliverySeq="$(sed -n '/^seq=/{s///p;q}' "$handoff/result")"
        [[ "$deliverySeq" =~ ^[0-9]{0,18}$ ]] || deliverySeq=""
        if ! [[ "$deliveryEtag" =~ ^\"[0-9a-f]{64}\"$ ]] || ! handed bundle "$deliveryMax" \
           || ! cp -- "$handoff/bundle" "$dwork/bundle"; then
          why="the download left no file to take"
          return 1
        fi
        rm -f -- "$handoff/bundle"

        # The commit the line pins, and the signers file in it, whose SHA-256
        # the line names: what everything else is checked with.
        g() {
          git --git-dir="$dwork/scratch" -c fetch.fsckObjects=true -c transfer.fsckObjects=true -c gpg.format=ssh "$@"
        }
        git init -q --bare --template= "$dwork/scratch"
        if ! g fetch -q --no-write-fetch-head "$dwork/bundle" 'refs/*:refs/*' 2>"$dwork/err"; then
          cat "$dwork/err" >&2
          why="git's checks of the objects in the file failed"
          return 1
        fi
        if ! config="$(g rev-parse -q --verify 'refs/config/host^{commit}')"; then
          why="the file holds no configuration"
          return 1
        fi
        if [ "$config" != "$pinnedRev" ]; then
          if g merge-base --is-ancestor "$pinnedRev" "$config" 2>/dev/null; then
            echo "os-install: $theFile holds $config, which is newer than $pinnedRev, the commit the line pins:" >&2
            echo "  run fleetmgr install prep $host again, and its new line here" >&2
            exit 1
          fi
          why="$theFile holds $config, not $pinnedRev, the commit the line pins: run fleetmgr host deliver $host"
          return 1
        fi
        if ! g show "$pinnedRev:fleet/allowed_signers" > "$dwork/allowed_signers" 2>/dev/null \
           || [ "$(sha256sum < "$dwork/allowed_signers" | cut -d' ' -f1)" != "$signersSha256" ]; then
          echo "os-install: fleet/allowed_signers in $pinnedRev is not the file the line names by its SHA-256:" >&2
          echo "  run fleetmgr install prep $host again" >&2
          exit 1
        fi
        if ! g -c "gpg.ssh.allowedSignersFile=$dwork/allowed_signers" verify-commit "$pinnedRev" >/dev/null 2>&1; then
          echo "os-install: $pinnedRev is not signed by a key of its fleet/allowed_signers" >&2
          exit 1
        fi

        # The configuration at that commit, once: the fleet's window, and the
        # registry and id it gives the host, which must be the line's.
        if [ -z "$deliveryClone" ]; then
          deliveryClone="$ramState/flake"
          rm -rf "$deliveryClone"
          if ! git init -q "$deliveryClone" \
             || ! git -C "$deliveryClone" -c fetch.fsckObjects=true fetch -q "$dwork/scratch" "+refs/config/host:refs/heads/installed" \
             || ! git -C "$deliveryClone" checkout -q --detach "$pinnedRev"; then
            echo "os-install: could not check out $pinnedRev" >&2
            exit 1
          fi
          if ! d="$(nix eval --json "git+file://$deliveryClone#nixosConfigurations.$host.config.conf.fleet.delivery" \
                --apply 'd: { inherit (d) url id windowDays; }')"; then
            echo "os-install: could not read $host's conf.fleet.delivery at $pinnedRev" >&2
            exit 1
          fi
          if [ "$(jq -r '.url' <<<"$d")" != "$deliveryUrl" ] || [ "$(jq -r '.id' <<<"$d")" != "$deliveryId" ]; then
            echo "os-install: $host's configuration at $pinnedRev gives it another registry or id than the line names: run fleetmgr install prep $host again" >&2
            exit 1
          fi
          deliveryWindow="$(jq -r '.windowDays' <<<"$d")"
        fi

        # The manifest, as the host checks it (lib/delivery.nix): signed with
        # that file, this host's, inside its window, naming exactly the
        # commits the file holds.
        rc=0
        fleetmgr-delivery check --bundle "$dwork/bundle" --repo "$dwork/repo" --host "$host" --id "$deliveryId" \
          --registry "$deliveryUrl" --window-days "$deliveryWindow" --signers "$dwork/allowed_signers" \
          --reason "$dwork/reason" > "$dwork/manifest" || rc=$?
        case "$rc" in
          0) return 0 ;;
          31)
            echo "os-install: the file's manifest was signed after this installer's time: set its clock (date -s), and run this again" >&2
            exit 1
            ;;
          32) why="its manifest's window has ended: run fleetmgr host deliver $host --renew"; return 1 ;;
          *) why="it failed a check: $(cat "$dwork/reason" 2>/dev/null || echo "see above")"; return 1 ;;
        esac
      }

      attempt=0
      until take_delivery; do
        attempt=$((attempt + 1))
        if $interactive; then
          read -r -p "Nothing to take for $host from $from yet: $why. $once, press Enter to try again (Ctrl-D stops) " _ \
            || { echo; echo "os-install: stopped; nothing was changed" >&2; exit 1; }
        elif [ "$attempt" -ge 60 ]; then
          echo "os-install: nothing to take for $host from $from for 30 minutes ($why); nothing was changed" >&2
          exit 1
        else
          echo "os-install: nothing to take for $host from $from yet ($why); trying again in 30 seconds" >&2
          sleep 30
        fi
      done
      flake="git+file://$deliveryClone"
      echo "os-install: took $host's file from $from''${deliverySeq:+, version $deliverySeq}, signed $(sed -n 's/^tagger_date=//p' "$dwork/manifest"): $pinnedRev"
    elif $private; then
      # git+ssh://git@github.com/o/r?ref=x&rev=y is what git clones, a branch,
      # and the commit to install, which fleetmgr install prep checked; without
      # ?rev=, the newest commit there.
      url="''${flake#git+}"
      url="''${url%%\?*}"
      clone="$ramState/flake"
      # The host's key only: a forge that also takes passwords fails the fetch
      # rather than asking for one on this terminal.
      export GIT_SSH_COMMAND="ssh -i $ramState/config_deploy_key -o IdentitiesOnly=yes -o BatchMode=yes ${pins.options} -o UserKnownHostsFile=$ramState/known_hosts -o StrictHostKeyChecking=accept-new"
      attempt=0
      until fleetmgr-clone-flake "$flake" "$clone"; do
        rm -rf "$clone"
        attempt=$((attempt + 1))
        if $interactive; then
          read -r -p "Could not fetch $url yet. Once its keys are registered, or the commit pushed, press Enter to try again (Ctrl-D stops) " _ \
            || { echo; echo "os-install: stopped; nothing was changed" >&2; exit 1; }
        elif [ "$attempt" -ge 60 ]; then
          echo "os-install: could not fetch $url for 30 minutes; nothing was changed" >&2
          exit 1
        else
          echo "os-install: could not fetch $url; trying again in 30 seconds" >&2
          sleep 30
        fi
      done
      unset GIT_SSH_COMMAND
      flake="git+file://$clone"
      echo "os-install: fetched $url at $(git -C "$clone" rev-parse --short HEAD)"
    fi

    if [ -z "$host" ]; then
      need "the host"
      host="$(nix eval --json "$flake#nixosConfigurations" --apply builtins.attrNames \
        | jq -r '.[]' | pick "Host to install from $flake")"
    fi

    # Everything about the host this needs, in one evaluation.
    facts="$(nix eval --json "$flake#nixosConfigurations.$host.config" --apply 'c: {
      disks = builtins.mapAttrs (_: d: d.device) c.disko.devices.disk;
      swap = map (s: s.device) c.swapDevices;
      bios = c.conf.hardware.boot.mode == "bios";
      luks = builtins.attrValues (builtins.mapAttrs (_: d: d.device) c.boot.initrd.luks.devices);
      tpm2 = c.conf.hardware.boot.tpm2Unlock;
      secrets = c.conf.secrets.repo.url != null;
      secretsRepo = c.conf.secrets.repo.url;
      secretsRef = c.conf.secrets.repo.ref;
      statePath = c.conf.secrets.statePath;
      # The file text, not its path: the store path it names need not
      # exist on this machine (under Nix 2.35 it did not).
      signersText = let f = c.conf.fleet.signing.allowedSignersFile; in
        if f == null then null else builtins.readFile f;
      repo = c.conf.fleet.repo.url;
      repoRef = c.conf.fleet.repo.ref;
    }')"

    mapfile -t declared < <(jq -r '.disks | keys[]' <<<"$facts")
    if [ "''${#declared[@]}" -eq 0 ]; then
      echo "os-install: host '$host' declares no disk layout: set conf.hardware.disk.enable or add hosts/$host/disko-config.nix" >&2
      exit 1
    fi

    if [ -n "$unnamedDisk" ]; then
      if [ "''${#declared[@]}" -ne 1 ]; then
        echo "os-install: '$host' declares disks ''${declared[*]}; name the one '$unnamedDisk' is for: -d NAME=$unnamedDisk" >&2
        exit 1
      fi
      disks["''${declared[0]}"]="$unnamedDisk"
    fi

    # The disk this installer booted from is never offered.
    bootMedium=""
    if src="$(findmnt -no SOURCE /iso 2>/dev/null)" && [ -n "$src" ]; then
      bootMedium="/dev/$(lsblk -no PKNAME "$src" | head -1)"
    fi

    for name in "''${declared[@]}"; do
      if [ -z "''${disks[$name]:-}" ]; then
        need "a device for disk '$name'"
        taken=" ''${disks[*]} $bootMedium "
        disks[$name]="$(lsblk --nodeps --noheadings --exclude 7,11 --output PATH,SIZE,TRAN,MODEL \
          | while read -r path rest; do
              case "$taken" in *" $path "*) ;; *) printf '%-14s %s\n' "$path" "$rest" ;; esac
            done \
          | pick "Device for disk '$name' of $host (it will be erased)" | cut -d' ' -f1)"
      fi
      if [ ! -b "''${disks[$name]}" ]; then
        echo "os-install: ''${disks[$name]} is not a block device" >&2
        exit 1
      fi
      if [ "''${disks[$name]}" = "$bootMedium" ]; then
        echo "os-install: ''${disks[$name]} is the installer's own boot medium" >&2
        exit 1
      fi
      # GRUB on BIOS installs to the device written in the layout, not to the
      # one chosen here, so the two must agree.
      if [ "$(jq -r '.bios' <<<"$facts")" = true ] \
         && [ "$(jq -r --arg n "$name" '.disks[$n]' <<<"$facts")" != "''${disks[$name]}" ]; then
        echo "os-install: '$host' boots with BIOS; set disko.devices.disk.$name.device to ''${disks[$name]} in its layout first" >&2
        exit 1
      fi
    done

    echo
    echo "Installing $host from $flake"
    for name in "''${!disks[@]}"; do
      echo "  $name -> ''${disks[$name]}  (ALL DATA ON IT WILL BE ERASED)"
    done
    if ! $assumeYes; then
      need "confirmation (or --yes)"
      read -r -p "Type the host name to continue: " confirm
      if [ "$confirm" != "$host" ]; then
        echo "os-install: not confirmed; nothing was changed" >&2
        exit 1
      fi
    fi

    # One passphrase for every LUKS container, kept in a file only root can
    # read under /run (a tmpfs) for disko to read; the exit trap removes it.
    if [ "$(jq -r '.luks | length' <<<"$facts")" -gt 0 ]; then
      need "the disk passphrase"
      while true; do
        read -rs -p "Passphrase for the encrypted disks: " pass1; echo
        read -rs -p "Repeat the passphrase: " pass2; echo
        if [ -z "$pass1" ]; then
          echo "os-install: the passphrase may not be empty" >&2
        elif [ "$pass1" != "$pass2" ]; then
          echo "os-install: the passphrases differ" >&2
        else
          break
        fi
      done
      passfile="$(umask 077; mktemp /run/os-install-passphrase.XXXXXX)"
      printf '%s' "$pass1" > "$passfile"
      unset pass1 pass2
    fi

    # Step 1: the host's disko script with the chosen devices patched in.
    mapping="{}"
    for name in "''${!disks[@]}"; do
      mapping="$(jq -c --arg n "$name" --arg d "''${disks[$name]}" '. + {($n): $d}' <<<"$mapping")"
    done
    export OS_INSTALL_DISKS="$mapping" OS_INSTALL_FLAKE="$flake" OS_INSTALL_HOST="$host"
    export OS_INSTALL_PASSFILE="$passfile"
    # shellcheck disable=SC2016 # a Nix expression; its interpolations are for Nix, not bash
    diskoScript="$(nix build --impure --no-link --print-out-paths --expr '
      let
        flake = builtins.getFlake (builtins.getEnv "OS_INSTALL_FLAKE");
        host = flake.nixosConfigurations.''${builtins.getEnv "OS_INSTALL_HOST"};
        # The host evaluation brings its own nixpkgs lib: a private
        # inventory has fleet-manager as its only input, not nixpkgs.
        lib = host.lib;
        devices = builtins.fromJSON (builtins.getEnv "OS_INSTALL_DISKS");
        passfile = builtins.getEnv "OS_INSTALL_PASSFILE";
        # Every LUKS container reads the one passphrase from the same file;
        # other partitions are left as the layout declares them.
        luksOnly = lib.filterAttrs (_: part: (part.content.type or "") == "luks");
        patched = host.extendModules { modules = [
          { disko.devices.disk = lib.mapAttrs (_: device: { device = lib.mkForce device; }) devices; }
          (lib.mkIf (passfile != "") {
            disko.devices.disk = lib.mapAttrs
              (_: d: {
                content.partitions = lib.mapAttrs
                  (_: _: { content.passwordFile = lib.mkForce passfile; })
                  (luksOnly (d.content.partitions or { }));
              })
              host.config.disko.devices.disk;
          })
        ]; };
      in patched.config.system.build.diskoScript')"

    # Wipes, formats and mounts at /mnt. An encrypted layout takes the
    # passphrase given above.
    "$diskoScript"

    # disko formats swap but its mount step leaves it off (its fs entries are
    # ordered by mount point, and swap has none), so turn on what the host
    # declares. The evaluation and build in step 2 can then page to the new
    # disk; on an encrypted layout the swap is inside LUKS.
    while read -r swap; do
      if [ -b "$swap" ] && ! swapon --show=NAME --noheadings | grep -qx "$(readlink -f "$swap")"; then
        if swapon "$swap"; then
          echo "os-install: swap on $swap"
        else
          echo "os-install: warning: could not turn on swap $swap; continuing in RAM only" >&2
        fi
      fi
    done < <(jq -r '.swap[]' <<<"$facts")

    # Step 2: build and download straight onto the new disk.
    nixos-install --flake "$flake#$host" --root /mnt --no-root-passwd --no-channel-copy

    # The identity goes onto the new disk while /mnt is still mounted.
    enrollSkipped=false
    if [ "$(jq -r '.secrets' <<<"$facts")" = true ]; then
      statePath="$(jq -r '.statePath' <<<"$facts")"
      state="/mnt$statePath"
      initArgs=(--state "$state" --host "$host")
      if [ -n "$identity" ]; then
        initArgs+=(--from-identity "$identity")
      fi
      # A host on the forge fetches its secrets over SSH with its deploy key.
      if ! $delivery; then
        initArgs+=(--deploy-keys)
      fi
      fleetmgr-secrets-sync init "''${initArgs[@]}"

      if [ -z "$identity" ]; then
        echo
        echo "Enrollment file for $host: $state/$host.enroll"
        fleetmgr-identity --state "$state" --sum
        if [ -n "$enrollOut" ]; then
          cp -- "$state/$host.enroll" "$enrollOut"
          echo "os-install: enrollment file copied to $enrollOut"
        else
          echo "Copy the file over SSH with sudo cat: the directory is root's."
        fi
        echo "The maintainer types the hash above."
        if $noEnroll; then
          enrollSkipped=true
        elif $interactive; then
          echo "On the maintainer's machine: fleetmgr secrets host-enroll $host --from <that file> --enroll-sha256 <the hash>"
          if ! read -r -p "Enroll the host now on the maintainer's machine, then press Enter (Ctrl-D skips) " _; then
            echo
            enrollSkipped=true
          fi
        fi
      fi

      secretsRepo="$(jq -r '.secretsRepo' <<<"$facts")"
      secretsRef="$(jq -r '.secretsRef' <<<"$facts")"
      signers=""
      if [ "$(jq -r '.signersText != null' <<<"$facts")" = true ]; then
        signersFile="$(mktemp /run/os-install-signers.XXXXXX)"
        jq -j '.signersText' <<<"$facts" > "$signersFile"
        signers="$signersFile"
      fi
      if $delivery; then
        # Every record the host's first sync compares with, from what was
        # checked above: its configuration's, its secrets' and its users',
        # and the delivery's, beside the mirrors its syncs fetch from. None,
        # when its secrets do not decrypt yet: its first boot takes the
        # file again, with the manifest as the whole check.
        fleetSync=/mnt/var/lib/fleet-sync
        install -d -m 0755 "$fleetSync"
        install -d -m 0700 "$fleetSync/delivery"
        mine=()
        while read -r u _; do
          mine+=(--user "$u")
        done < <(sed -n 's/^user=//p' "$dwork/manifest")
        fleetmgr-delivery mirror --repo "$dwork/repo" --dir "$fleetSync/delivery" --host "$host" \
          --ref "$(jq -r '.repoRef' <<<"$facts")" "''${mine[@]}"
        rc=0
        GIT_CONFIG_COUNT=2 GIT_CONFIG_KEY_0=fetch.fsckObjects GIT_CONFIG_VALUE_0=true \
          GIT_CONFIG_KEY_1=gpg.format GIT_CONFIG_VALUE_1=ssh \
          fleetmgr-secrets-sync sync --state "$state" --host "$host" --repo "file://$fleetSync/delivery/secrets.git" \
            --ref "host/$host" --signers "$dwork/allowed_signers" || rc=$?
        if [ "$rc" -eq 0 ]; then
          printf '%s\n' "$pinnedRev" > "$fleetSync/accepted"
          jq -r '.repo' <<<"$facts" > "$fleetSync/accepted.url"
          chmod 0644 "$fleetSync/accepted" "$fleetSync/accepted.url"
          {
            printf 'etag=%s\n' "$deliveryEtag"
            printf 'seq=%s\n' "$deliverySeq"
            printf 'not_after=%s\n' "$(sed -n 's/^not_after=//p' "$dwork/manifest")"
            printf 'tagger_date=%s\n' "$(sed -n 's/^tagger_date=//p' "$dwork/manifest")"
            printf 'format=1\n'
            printf 'source=%s\n' "$source"
          } > "$fleetSync/delivery/last"
          chmod 0600 "$fleetSync/delivery/last"
          echo "os-install: secrets in place, and the records of what it took from $fromWhat"
        else
          rm -rf "$fleetSync/delivery" "$state/accepted"
          rm -f "$fleetSync/accepted" "$fleetSync/accepted.url"
          echo "os-install: secrets sync exited with code $rc (see the message above): no record is kept, and $host takes its file again at boot" >&2
        fi
      elif $enrollSkipped; then
        echo "os-install: enrollment skipped; the secrets are fetched after boot"
      elif [ -z "$signers" ]; then
        echo "os-install: warning: $host sets no conf.fleet.signing.allowedSignersFile; secrets not fetched" >&2
      else
        rc=0
        fleetmgr-secrets-sync sync --state "$state" --host "$host" \
          --repo "$secretsRepo" --ref "$secretsRef" --signers "$signers" || rc=$?
        case "$rc" in
          0)  echo "os-install: secrets in place" ;;
          15) echo "os-install: secrets fetched but not yet decryptable by this host: finish enrollment, the host retries at boot" >&2 ;;
          10) echo "os-install: deploy key not accepted yet: register it, the host retries at boot" >&2 ;;
          *)  echo "os-install: secrets sync exited with code $rc (see the message above); the host retries at boot" >&2 ;;
        esac
      fi
    fi

    swapoff --all || true

    echo
    echo "Installed $host. Remove the installer media and reboot. Then:"
    if [ "$(jq -r '.repo != null' <<<"$facts")" = true ]; then
      echo "  - On first boot with network, the machine clones its configuration into"
      echo "    /etc/nixos and starts syncing from it."
    fi
    if [ "$(jq -r '.tpm2' <<<"$facts")" = true ]; then
      echo "  - To unlock with the TPM as well as the passphrase (needs a TPM2 chip):"
      jq -r '.luks[] | "      sudo systemd-cryptenroll --tpm2-device=auto --tpm2-pcrs=7 " + .' <<<"$facts"
    fi
    if $enrollSkipped; then
      echo "  - Enrollment was skipped. Keep the hash shown above: enrolling needs it."
      echo "    The file is $statePath/$host.enroll, on the fleetmgr volume; booted"
      echo "    from the installer, sha256sum of it shows the hash again."
    fi
  '';
}
