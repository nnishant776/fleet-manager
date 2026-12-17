# What the registry serves in tests/fleet/delivery.nix, made the way the
# maintainer's tools make it, to the plan's Interfaces: real git, a manifest
# signed with a key in the host's allowed_signers, the bundle padded as
# fleetmgr host deliver pads it and encrypted with age to the host's bundle key
# (not its age.key). Good files and every kind of bad one. The test makes the
# registry's manifests for them.
#
# The dates are fixed, from t0 on, and the test sets the host's clock to
# match, so nothing depends on the day it runs. The certificate of the test's
# CA and of the registry's names are good from 2020 to 2099 for the same
# reason.
{ pkgs }:
let
  hostName = "laptop3";
  id = "5e1f0c3a9b7d4e2f8a6c1b0d9e8f7a6b";
  # The registry, and the host it sends its blobs on to.
  registry = "registry.example.org";
  blobs = "blobs.example.org";
  repository = "example-org/fleet-delivery";
  registryUrl = "oci://${registry}/${repository}";
  # 2027-03-01T00:00:00Z
  t0 = 1803859200;
  day = 86400;

  # The configuration on the host's branch: a stand-in that builds, since the
  # VM cannot evaluate a real one (as in tests/fleet/sync-status.nix). Its
  # system is a directory whose switch-to-configuration does nothing, so the
  # machine stays as it is and the test driver keeps its tools.
  standIn = pkgs.writeText "flake.nix" ''
    {
      outputs = _: {
        nixosConfigurations.${hostName}.config = {
          system.build = {
            toplevel = ./system;
            nixos-rebuild = ./system;
          };
          sops.secrets = { };
        };
      };
    }
  '';
  standInSwitch = pkgs.writeText "switch-to-configuration" ''
    #!/bin/sh
    exit 0
  '';
in
{
  inherit
    hostName
    id
    registry
    blobs
    repository
    registryUrl
    t0
    day
    ;

  files =
    pkgs.runCommand "fleet-delivery-fixtures"
      {
        nativeBuildInputs = with pkgs; [
          git
          openssh
          age
          sops
          coreutils
          gnused
          openssl
        ];
      }
      ''
        export HOME="$TMPDIR/home"
        mkdir -p "$HOME" "$out/files"
        k="$TMPDIR/keys"
        mkdir -p "$k"

        # The maintainer signs; a stranger's key is in no signers file; dave is a
        # user with a branch of his own.
        for key in maintainer stranger dave; do
          ssh-keygen -q -t ed25519 -N "" -C "$key@test" -f "$k/$key"
        done
        echo "maintainer@test namespaces=\"git\" $(cut -d' ' -f1,2 "$k/maintainer.pub")" > "$out/allowed_signers"
        for key in host desk1 recovery dave-age; do
          age-keygen -pq=false -o "$k/$key.key" 2>/dev/null
        done
        age-keygen -pq -o "$k/bundle.key" 2>/dev/null
        age-keygen -pq -o "$k/desk1-bundle.key" 2>/dev/null
        host="$(age-keygen -y "$k/host.key")"
        bundle="$(age-keygen -y "$k/bundle.key")"
        desk1_bundle="$(age-keygen -y "$k/desk1-bundle.key")"
        desk1="$(age-keygen -y "$k/desk1.key")"
        recovery="$(age-keygen -y "$k/recovery.key")"
        dave="$(age-keygen -y "$k/dave-age.key")"

        # The host's identity, as os-install --identity reads it.
        ssh-keygen -q -t ed25519 -N "" -C "fleet-secrets@${hostName}" -f "$k/secrets_deploy"
        ssh-keygen -q -t ed25519 -N "" -C "fleet-config@${hostName}" -f "$k/config_deploy"
        {
          echo "version: 1"
          echo "host: ${hostName}"
          echo "age_key: |"
          sed 's/^/  /' "$k/host.key"
          echo "bundle_key: |"
          sed 's/^/  /' "$k/bundle.key"
          echo "secrets_deploy_key: |"
          sed 's/^/  /' "$k/secrets_deploy"
          echo "config_deploy_key: |"
          sed 's/^/  /' "$k/config_deploy"
        } > "$out/identity.yaml"

        # The test's CA, which the host trusts, and the certificate of the
        # registry's names: its own, and the one it sends blobs on to.
        openssl req -x509 -newkey ec -pkeyopt ec_paramgen_curve:P-256 -nodes \
          -keyout "$k/ca.key" -out "$out/ca.crt" -subj /CN=fleet-delivery-test-ca \
          -not_before 20200101000000Z -not_after 20991231235959Z 2>/dev/null
        openssl req -new -newkey ec -pkeyopt ec_paramgen_curve:P-256 -nodes \
          -keyout "$out/registry.key" -out "$k/registry.csr" -subj /CN=${registry} 2>/dev/null
        printf 'subjectAltName=DNS:${registry},DNS:${blobs}\nbasicConstraints=CA:FALSE\n' > "$k/registry.ext"
        openssl x509 -req -in "$k/registry.csr" -CA "$out/ca.crt" -CAkey "$k/ca.key" -CAcreateserial \
          -out "$out/registry.crt" -not_before 20200101000000Z -not_after 20991231235959Z \
          -extfile "$k/registry.ext" 2>/dev/null

        signed() {  # signed KEY GIT-ARGS...: git as KEY's owner, signing
          git -c gpg.format=ssh -c "user.signingKey=$k/$1" -c commit.gpgSign=true \
            -c "user.name=$1" -c "user.email=$1@test" "''${@:2}"
        }
        export GIT_AUTHOR_DATE="@${toString t0} +0000" GIT_COMMITTER_DATE="@${toString t0} +0000"

        # Every commit, in one repository.
        w="$TMPDIR/world"
        git init -q -b main "$w"
        cd "$w"

        # The inventory: the host's branch, C1 (the stand-in) to C4, a commit
        # with no author line on C2, and another host's branch.
        git switch -q --orphan host/${hostName}
        cp ${standIn} flake.nix
        mkdir -p system/bin
        cp ${standInSwitch} system/bin/switch-to-configuration
        chmod 0755 system/bin/switch-to-configuration
        echo stand-in > system/nixos-version
        git add -A
        signed maintainer commit -q -m one
        C1="$(git rev-parse HEAD)"
        for n in two three four; do
          signed maintainer commit -q --allow-empty -m "$n"
        done
        C2="$(git rev-parse HEAD~2)" C3="$(git rev-parse HEAD~1)" C4="$(git rev-parse HEAD)"
        CNA="$(printf 'tree %s\nparent %s\ncommitter maintainer <maintainer@test> ${toString t0} +0000\n\nno author\n' \
          "$(git rev-parse "$C2^{tree}")" "$C2" | git hash-object -t commit -w --literally --stdin)"
        git update-ref refs/heads/no-author "$CNA"
        git switch -q --orphan host/desk1
        echo '{ }' > desk1.nix
        git add desk1.nix
        signed maintainer commit -q -m desk1
        D1="$(git rev-parse HEAD)"

        # The secrets: the host's branch, S1 to S3, its file listing dave; dave's
        # branch, U1 to U3, and UX, a commit on U1 that U2 and U3 do not follow.
        hostfile() {  # hostfile N
          printf 'value: "%s"\nusers:\n  dave:\n    signing_key: "%s"\n    age_recipient: "%s"\n' \
            "$1" "$(cut -d' ' -f1,2 "$k/dave.pub")" "$dave" > hosts/${hostName}.yaml
          sops --encrypt --in-place --age "$host,$recovery" hosts/${hostName}.yaml
        }
        git switch -q --orphan secrets-host
        mkdir hosts
        for n in 1 2 3; do
          hostfile "$n"
          git add -A
          signed maintainer commit -q -m "secrets $n"
        done
        S1="$(git rev-parse HEAD~2)" S2="$(git rev-parse HEAD~1)" S3="$(git rev-parse HEAD)"
        davefile() {  # davefile NOTE
          printf 'note: "%s"\n' "$1" > users/dave/${hostName}.yaml
          sops --encrypt --in-place --age "$dave,$host,$recovery" users/dave/${hostName}.yaml
          git add -A
          signed dave commit -q -m "dave $1"
        }
        git switch -q --orphan secrets-dave
        mkdir -p users/dave
        for n in 1 2 3; do
          davefile "$n"
        done
        U1="$(git rev-parse HEAD~2)" U2="$(git rev-parse HEAD~1)" U3="$(git rev-parse HEAD)"
        git switch -q -c secrets-dave-x "$U1"
        davefile x
        UX="$(git rev-parse HEAD)"

        # The forge the host syncs from before delivery: C1, S1 and U1.
        git init -q --bare -b main "$out/inventory.git"
        git push -q "$out/inventory.git" "$C1:refs/heads/host/${hostName}" "$D1:refs/heads/host/desk1"
        git init -q --bare -b main "$out/secrets.git"
        git push -q "$out/secrets.git" "$S1:refs/heads/host/${hostName}" "$U1:refs/heads/user/dave"

        for v in C1 C2 C3 C4 CNA D1 S1 S2 S3 U1 U2 U3 UX; do
          echo "$v=''${!v}"
        done > "$out/commits"

        # seal NAME BUNDLE RECIPIENT PAD: the file, as fleetmgr host deliver seals
        # it: a line with the bundle's length, the bundle, and zeros up to
        # the padded size, encrypted. deliver pads to Padmé's size with a
        # floor of 64 KiB; these bundles are far below the floor. PAD makes
        # it bad: none (the bundle alone, as before padding), v2 (another
        # line), past-end (a length past the end), nonzero (padding that is
        # not all zeros).
        seal() {
          local n line rest
          n="$(stat -c %s "$2")"
          line="fleetmgr-delivery-v1 $n"
          rest=$((65536 - ''${#line} - 1 - n))
          [ "$rest" -gt 0 ] || rest=0
          {
            case "$4" in
              none) cat "$2" ;;
              v2) printf 'fleetmgr-delivery-v2 %s\n' "$n"; cat "$2"; head -c "$rest" /dev/zero ;;
              past-end) printf 'fleetmgr-delivery-v1 %s\n' "$((n + 1))"; cat "$2" ;;
              nonzero) printf '%s\n' "$line"; cat "$2"; head -c 1024 /dev/zero; printf x; head -c 1024 /dev/zero ;;
              *) printf '%s\n' "$line"; cat "$2"; head -c "$rest" /dev/zero ;;
            esac
          } | age -r "$3" -o "$out/files/$1.age"
        }

        # deliver NAME [VAR=VALUE...]: a file as the maintainer's tools make it.
        # By default the host's C3, S3 and dave at U3 (floor U3), signed at
        # t0 + 1 day for 14 days, by the maintainer, to the host's bundle key. VARs change one
        # thing: what the manifest says (mhost, mid, mregistry, mconfig), the refs
        # (configref, extra, tagname), the users (users: name:tip:floor ...), the
        # times, the key, the recipient, and the padding (pad, as seal's).
        deliver() {
          local name="$1"
          shift
          local config="$C3" secrets="$S3" users="dave:$U3:$U3" at=$((${toString t0} + ${toString day}))
          local window=14 key=maintainer recipient="$bundle" mhost=${hostName} mid=${id} mregistry=${registryUrl}
          local mconfig="" configref="" tagname="delivery/${hostName}" extra="" pad=""
          local "$@"
          local notafter=$((at + window * ${toString day}))
          local s="$TMPDIR/scratch-$name" spec u tip floor
          local -a refs=(refs/config/host refs/secrets/host)
          git init -q --bare "$s"
          git --git-dir="$s" fetch -q "$w" '+refs/heads/*:refs/world/*'
          git --git-dir="$s" update-ref refs/config/host "''${configref:-$config}"
          git --git-dir="$s" update-ref refs/secrets/host "$secrets"
          {
            echo "format: 1"
            echo "host: $mhost"
            echo "id: $mid"
            echo "store: $mregistry"
            echo "config: ''${mconfig:-$config}"
            echo "secrets: $secrets"
            for spec in $users; do
              u="''${spec%%:*}" tip="''${spec#*:}"
              floor="''${tip#*:}" tip="''${tip%%:*}"
              git --git-dir="$s" update-ref "refs/users/$u" "$tip"
              refs+=("refs/users/$u")
              echo "user: $u $floor"
            done
            echo "not-after: $(date -u -d "@$notafter" +%Y-%m-%dT%H:%M:%SZ)"
          } > "$s/manifest"
          GIT_COMMITTER_DATE="@$at +0000" git --git-dir="$s" -c gpg.format=ssh \
            -c "user.signingKey=$k/$key" -c user.name=maintainer -c user.email=maintainer@test \
            tag -s --cleanup=verbatim -F "$s/manifest" "$tagname" "''${mconfig:-$config}"
          if [ "$tagname" != "delivery/${hostName}" ]; then
            git --git-dir="$s" update-ref "refs/tags/delivery/${hostName}" "$(git --git-dir="$s" rev-parse "refs/tags/$tagname")"
            git --git-dir="$s" update-ref -d "refs/tags/$tagname"
          fi
          refs+=("refs/tags/delivery/${hostName}")
          if [ -n "$extra" ]; then
            git --git-dir="$s" update-ref refs/heads/extra "$config"
            refs+=(refs/heads/extra)
          fi
          git --git-dir="$s" bundle create -q "$s.bundle" "''${refs[@]}"
          seal "$name" "$s.bundle" "$recipient" "$pad"
        }

        t() { echo $((${toString t0} + $1 * ${toString day})); }
        # Good: the first delivery, C2 S2 U2, signed at t0; the next, C3 S3 with
        # dave ahead of his floor; the same signed again; and renewed later.
        deliver good config="$C2" secrets="$S2" users="dave:$U2:$U2" at="$(t 0)"
        deliver ahead users="dave:$U3:$U2"
        deliver again at=$(($(t 1) + 3600))
        deliver renewed at="$(t 20)"
        # Signed before what the host has: the first delivery's commits with
        # dave ahead, signed half a day before it, as CI delivers a user's push
        # under a manifest older than one the host took another way; the next
        # delivery's commits, signed half a day before it; and the commits of
        # "again", signed an hour before it for 20 days, so that its window is
        # still open when that of "again" has ended.
        deliver older-ahead config="$C2" secrets="$S2" users="dave:$U3:$U2" at=$(($(t 0) - 43200))
        deliver older-same users="dave:$U3:$U2" at=$(($(t 0) + 43200))
        deliver older-longer at="$(t 1)" window=20
        # Through the inbox: the commits of "renewed", signed half a day after it;
        # and the first delivery's, signed a quarter of a day after it.
        deliver inbox-renewal at=$(($(t 20) + 43200))
        deliver inbox-older config="$C2" secrets="$S2" users="dave:$U2:$U2" at=$(($(t 20) + 21600))
        # Refused.
        deliver other-host recipient="$desk1_bundle"
        deliver to-age-key recipient="$host"
        deliver stranger key=stranger
        deliver wrong-host mhost=desk1
        deliver wrong-id mid=ffffffffffffffffffffffffffffffff
        deliver wrong-registry mregistry=oci://${registry}/example-org/other-delivery
        deliver not-its-refs configref="$C4"
        deliver relabelled config="$D1" users="" mhost=desk1 mid=0123456789abcdef0123456789abcdef tagname=delivery/desk1
        deliver below-floor users="dave:$U2:$U3"
        deliver rewritten users="dave:$UX:$U2"
        deliver extra-ref extra=1
        deliver no-author config="$CNA"
        deliver long-window window=29
        deliver expired config="$C2" secrets="$S2" users="dave:$U2:$U2" at="$(t -20)"
        deliver future at="$(t 30)"
        deliver unpadded pad=none
        deliver bad-line pad=v2
        deliver past-end pad=past-end
        deliver nonzero pad=nonzero
        head -c "$(($(stat -c %s "$out/files/ahead.age") / 2))" "$out/files/ahead.age" > "$out/files/truncated.age"
        { printf 'age-encryption.org/v1\n'; head -c 2097152 /dev/urandom; } > "$out/files/oversized.age"
        head -c 4096 /dev/urandom > "$out/files/not-age.age"
      '';
}
