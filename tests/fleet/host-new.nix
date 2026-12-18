# Runs `fleetmgr host new` on a scratch inventory and a scratch secrets
# repository with real git and signing. A stub `nix` answers what the command
# asks of the flakes: the layout, the hosts' addresses, timezone, locale and
# release, and what the new host evaluates to, which it reads from the file
# the command wrote. The inventory and the secrets repository have GitHub
# addresses, as a private inventory's and its secrets can; git reaches them over
# a stand-in for ssh that runs the git command on this machine, and
# fleet-manager's address is rewritten to a local repository. The deploy keys
# are registered by the real gh, pointed at a stand-in for GitHub's API
# (host-new-github.py), an HTTPS server on this machine. The checks:
# - with no --forge, and no registry in the inventory's lib.mkFleet, the run
#   stops before it writes anything, naming deliveryUrl and --forge;
# - the rest runs with --forge, in an inventory whose lib.mkFleet sets
#   deliveryUrl: --forge wins, and desk1 gets no registry;
# - part 1, with every answer a flag: config/hosts/desk1/conf.nix, with the
#   answers, and an empty default.nix are written, laid out with nixfmt (Nix
#   reads them back), and committed with the subject the command knows its
#   own by, signed,
#   pushed to origin's main, and host/desk1 is published; install prep's
#   checks pass and print the install line;
# - part 2 stops with no enrollment file, saying to give --from;
# - with an enrollment file made by `fleetmgr-secrets-sync init`, host/desk1
#   of the secrets repository holds hosts/desk1.yaml, support's keys, alice's
#   login keys given with --keys (she has --no-password, so no password), and
#   bob's password hash, each encrypted to desk1 and to the recovery
#   recipient; it is pushed and signed. This run is on a pseudo-terminal that
#   expect plays, as a person would: it types bob's password when asked for it,
#   and again when asked to repeat it, and the hash verifies it. gh registered
#   the host's deploy key on the secrets repository and its configuration key
#   on the inventory, each read-only and titled desk1, and no other key;
# - the same command again, off a terminal, with --keys, support's keys and
#   all, does not ask for bob's password again, finds the keys registered
#   already and posts none, changes no branch in any repository, and nor does
#   one without --support-keys.
# The install itself is not run: it fetches and builds what the installer
# installs, which a sandbox cannot.
# Run it with `nix build .#checks.x86_64-linux.fleet-host-new`.
{
  pkgs,
  fleetmgr,
  secretsSync,
}:
pkgs.runCommand "fleet-host-new"
  {
    nativeBuildInputs = with pkgs; [
      git
      openssh
      gnutar
      coreutils
      diffutils
      gnugrep
      gnused
      age
      sops
      mkpasswd
      yq-go
      jq
      perl
      expect
      gh
      python3
      openssl
    ];
  }
  ''
    set -euo pipefail
    export HOME=$PWD/home XDG_STATE_HOME=$PWD/state XDG_DATA_HOME=$PWD/data
    export GIT_TERMINAL_PROMPT=0
    mkdir -p "$HOME" bin state/fleet
    git config --global user.name test
    git config --global user.email test@example.com
    git config --global init.defaultBranch main
    ssh-keygen -q -t ed25519 -N "" -f signing
    echo "test namespaces=\"git\" $(cut -d' ' -f1,2 signing.pub)" > signers
    git config --global gpg.format ssh
    git config --global user.signingKey "$PWD/signing"
    git config --global commit.gpgSign true
    # The secrets repository's commits are checked against this, outside every
    # checkout, as fleetmgr setup arranges.
    git config --global gpg.ssh.allowedSignersFile "$PWD/signers"

    # The maintainer's recovery identity, and its recipient as fleetmgr setup caches it.
    age-keygen -pq=false -o maint.key 2>/dev/null
    age-keygen -y maint.key > state/fleet/recovery.pub
    export SOPS_AGE_KEY_FILE=$PWD/maint.key

    # ssh, as git calls it, runs the command it is given on this machine, in
    # forge/, where a server's git user would have the repositories.
    cat > bin/fakessh <<'EOF2'
    #!/bin/sh
    for a; do cmd=$a; done
    cd "$FORGE_ROOT"
    exec sh -c "$cmd"
    EOF2
    chmod +x bin/fakessh
    export GIT_SSH_COMMAND=$PWD/bin/fakessh
    export FORGE_ROOT=$PWD/forge

    export INV=$PWD/inv
    # Both repositories have GitHub addresses, as the registration of their keys
    # looks for, and the checkouts' remotes are those addresses as they are: git
    # reaches them over the fake ssh, which runs in forge/, where a server's git
    # user has them at the paths the addresses give. (An insteadOf rule would
    # not do: git remote get-url, which the command reads a remote with, shows
    # the rewritten address.)
    export INV_URL=git@github.com:example-org/inventory.git SECRETS_URL=git@github.com:example-org/secrets.git
    mkdir -p forge/example-org
    ln -s ../../origin.git forge/example-org/inventory.git
    ln -s ../../secrets-origin.git forge/example-org/secrets.git
    cat > bin/nix <<'EOF2'
    #!/bin/sh
    case "$*" in
      *"#fleetLayout"*) echo '{"hostBranches":true,"hosts":"config/hosts","users":null,"shared":[],"deliveryUrl":'"''${FLEET_DELIVERY_URL:-null}"'}' ;;
      *"c.config.conf.fleet.repo.url) cs"*) printf '{"alpha":"%s"}\n' "$INV_URL" ;;
      *"c.config.conf.secrets.repo.url) cs"*) printf '{"alpha":"%s"}\n' "$SECRETS_URL" ;;
      *"c.config.conf.host.timezone) cs"*) echo '{"alpha":"Europe/Berlin"}' ;;
      *"c.config.conf.host.locale) cs"*) echo '{"alpha":"en_US.UTF-8"}' ;;
      *"system.nixos.release"*) echo 26.05 ;;
      *"attrNames c.config.conf.users.accounts"*)
        case "$*" in *darwinConfigurations*) echo '{}' ;; *) echo '{"alpha":[],"desk1":["alice","bob"]}' ;; esac ;;
      *darwinConfigurations*) echo '{}' ;;
      *"toplevel.drvPath) cs"*) echo '{"alpha":"/nix/store/alpha.drv","desk1":"/nix/store/desk1.drv"}' ;;
      *"path:"*"nixosConfigurations.desk1.config.system.build.toplevel.drvPath"*) echo /nix/store/desk1.drv ;;
      "eval --raw "*"nixosConfigurations.desk1.config.conf.fleet.repo.url"*) printf '%s' "$INV_URL" ;;
      "eval --raw "*"nixosConfigurations.desk1.config.conf.fleet.repo.ref"*) printf 'host/desk1' ;;
      *"nixosConfigurations.desk1.config.conf.fleet.repo.url"*) printf '"%s"\n' "$INV_URL" ;;
      *"nixosConfigurations.desk1.config.conf.fleet.repo.ref"*) echo '"host/desk1"' ;;
      *"nixosConfigurations.desk1.config.conf.fleet.signing.allowedSignersFile"*) cat "$INV/fleet/allowed_signers" ;;
      *"nixosConfigurations.desk1.config.conf.secrets.repo.url"*) printf '"%s"\n' "$SECRETS_URL" ;;
      *"nixosConfigurations.desk1.config.conf.users.accounts"*) echo '["alice","bob"]' ;;
      *) echo "stub nix: not expected: $*" >&2; exit 1 ;;
    esac
    EOF2
    chmod +x bin/nix
    # The writer has Nix read back what it writes; the stub stands in for nix
    # alone.
    ln -s ${pkgs.nix}/bin/nix-instantiate bin/nix-instantiate
    export NIX_STATE_DIR=$PWD/nix-state
    export PATH=$PWD/bin:${fleetmgr}/bin:${secretsSync}/bin:$PATH

    # fleet-manager: a bare origin with a signed bootstrap that supports pinned
    # installs. Its public address is rewritten to it once the keys are trusted.
    git init -q --bare fm-origin.git
    git clone -q "file://$PWD/fm-origin.git" fm 2>/dev/null
    (
      cd fm
      mkdir -p fleet
      cp ../signers fleet/allowed_signers
      printf '#!/bin/sh\n# pinned-installs: 1 test\n' > bootstrap
      git add -A
      git commit -q -m "fleet-manager"
      git push -q origin main
      git remote set-url origin https://github.com/nnishant776/fleet-manager
      git update-ref refs/remotes/origin/main HEAD
    )
    fm_rev=$(git -C fm rev-parse HEAD)
    fleetmgr trust signers --flake fm --yes > trust.out 2>&1 || { cat trust.out; exit 1; }
    git config --global url."file://$PWD/fm-origin.git".insteadOf https://github.com/nnishant776/fleet-manager
    # The fleet-manager commit you trusted last, as fleetmgr repo add records it.
    mkdir -p state/fleet/repos/github.com/nnishant776/fleet-manager/trusted
    echo "$fm_rev" > state/fleet/repos/github.com/nnishant776/fleet-manager/trusted/main
    chmod 600 state/fleet/repos/github.com/nnishant776/fleet-manager/trusted/main

    # The inventory: one host, alpha, pinning that fleet-manager commit.
    git init -q --bare origin.git
    git clone -q "file://$PWD/origin.git" inv 2>/dev/null
    (
      cd inv
      mkdir -p fleet config/hosts/alpha
      cp ../signers fleet/allowed_signers
      echo '{ }' > flake.nix
      printf '{"nodes":{"fleet-manager":{"locked":{"type":"git","url":"https://github.com/nnishant776/fleet-manager","rev":"%s"}}},"root":"root","version":7}\n' "$fm_rev" > flake.lock
      echo alpha-1 > config/hosts/alpha/default.nix
      git add -A
      git commit -q -m inventory
      git push -q origin main
      git remote set-url origin "$INV_URL"
      git fetch -q origin main
    )
    fleetmgr trust signers --flake inv --yes > trust.out 2>&1 || { cat trust.out; exit 1; }

    # The secrets repository, as fleetmgr-secrets starts it.
    git init -q --bare secrets-origin.git
    git clone -q "file://$PWD/secrets-origin.git" secrets 2>/dev/null
    (
      cd secrets
      echo "# Secrets" > README.md
      git add -A
      git commit -q -m "fleetmgr-secrets, empty"
      git push -q origin main
      git remote set-url origin "$SECRETS_URL"
    )

    ssh-keygen -q -t ed25519 -N "" -C support@maintainer -f support-key
    cp support-key.pub support-keys.pub
    ssh-keygen -q -t ed25519 -N "" -C alice@laptop -f alice-key
    cp alice-key.pub alice-keys.pub

    # A stand-in for GitHub's API, for the real gh to register the deploy keys
    # with: an HTTPS server on this machine, with a certificate of its own that gh
    # is told to trust, and gh told to take it for its GitHub Enterprise host
    # (https://localhost:PORT/api/v3/), signed in with a token the stand-in knows.
    # It keeps each repository's keys in github-keys.json, and logs every request.
    openssl req -x509 -newkey rsa:2048 -nodes -keyout github.key -out github.crt -days 2 \
      -subj /CN=localhost -addext "subjectAltName=DNS:localhost,IP:127.0.0.1" 2> /dev/null
    python3 ${./host-new-github.py} github.crt github.key github.port github-requests.log github-keys.json \
      example-org/inventory example-org/secrets 2> github.err &
    github=$!
    trap 'rc=$?; [ $rc = 0 ] || { echo "== what the GitHub stand-in saw:"; cat github-requests.log github.err; }; kill $github 2> /dev/null || true' EXIT
    timeout 30 sh -c 'until [ -s github.port ]; do sleep 0.2; done' || { echo "the GitHub stand-in did not start"; cat github.err; exit 1; }
    export GH_HOST=localhost:$(cat github.port) GH_ENTERPRISE_TOKEN=test-token SSL_CERT_FILE=$PWD/github.crt
    export GH_CONFIG_DIR=$PWD/gh-config GH_NO_UPDATE_NOTIFIER=1 GH_PROMPT_DISABLED=1
    # How many keys gh has posted, by the stand-in's log.
    posts() { grep -c "^POST /api/v3/repos/[^/]*/[^/]*/keys " github-requests.log || true; }

    # Every answer as a flag, but bob's password.
    answers=(--flake inv --repo secrets --yes
      --platform x86_64-linux --role developer --machine-type desktop --boot uefi --disk /dev/nvme0n1
      --network networkmanager --account 'alice:Alice Liddell:admin' --account 'bob:Bob Example' --state-version 26.05
      --no-password alice --keys alice=alice-keys.pub)
    new() { fleetmgr host new desk1 "''${answers[@]}" "$@"; }
    # The same on a terminal, which expect plays: it types bob's password when
    # asked for it, and again when asked to repeat it.
    cat > bin/typed.exp <<'EOF2'
    set timeout 120
    spawn {*}$argv
    stty rows 50 columns 100 < $spawn_out(slave,name)
    expect {
      "Password for bob" { send "pw-bob\r" }
      timeout { puts "\nno prompt for bob's password"; exit 1 }
      eof { puts "\nended before it asked for bob's password"; exit 1 }
    }
    expect {
      "Again" { send "pw-bob\r" }
      timeout { puts "\nno prompt to type it again"; exit 1 }
      eof { puts "\nended before it asked again"; exit 1 }
    }
    expect eof
    catch wait result
    exit [lindex $result 3]
    EOF2
    export TERM=xterm-256color
    new_typed() { expect bin/typed.exp fleetmgr host new desk1 "''${answers[@]}" "$@"; }
    refs() { git -C "$1" for-each-ref --format='%(refname) %(objectname)'; }

    # Without --forge, and with no registry in the inventory's lib.mkFleet,
    # the run stops before it writes anything, and says what to do.
    if new > out0 2>&1; then echo "host new went on with no registry to give"; cat out0; exit 1; fi
    { grep -qF deliveryUrl out0 && grep -qF -e --forge out0; } || { echo "the stop does not name deliveryUrl and --forge"; cat out0; exit 1; }
    [ ! -e inv/config/hosts/desk1 ] || { echo "host new wrote desk1's folder with no registry to give"; cat out0; exit 1; }

    # From here on the inventory has a registry, and desk1 fetches from the
    # forge all the same: --forge.
    export FLEET_DELIVERY_URL='"oci://ghcr.io/example-org/fleet"'
    answers+=(--forge)

    # Part 1, and part 2 stopping for want of the enrollment file.
    if new > out1 2>&1; then echo "part 2 went on with no enrollment file"; cat out1; exit 1; fi
    grep -qF -e "--from" out1 || { echo "the stop does not say to give --from"; cat out1; exit 1; }
    d=inv/config/hosts/desk1/conf.nix
    [ -f $d ] || { echo "conf.nix was not written"; cat out1; exit 1; }
    [ -f inv/config/hosts/desk1/default.nix ] || { echo "default.nix was not written"; cat out1; exit 1; }
    [ "$(ls inv/config/hosts/desk1)" = "$(printf 'conf.nix\ndefault.nix')" ] || { echo "wrote more than conf.nix and default.nix"; ls inv/config/hosts/desk1; exit 1; }
    for want in 'platform = "x86_64-linux";' 'stateVersion = "26.05";' 'locale = "en_US.UTF-8";' \
      'device = "/dev/nvme0n1";' 'encrypt = true;' "users.accounts.alice" "users.accounts.bob" "privileged = true;" "$INV_URL"; do
      grep -qF -e "$want" $d || { echo "conf.nix lacks: $want"; cat $d; exit 1; }
    done
    if grep -q 'nixpkgs.hostPlatform\|system.stateVersion' inv/config/hosts/desk1/*.nix; then echo "wrote NixOS's own options, not conf's"; exit 1; fi
    if grep -q 'delivery' inv/config/hosts/desk1/*.nix; then echo "--forge, and desk1 has a registry"; cat $d; exit 1; fi
    ${pkgs.nixfmt}/bin/nixfmt --check inv/config/hosts/desk1/*.nix || { echo "not laid out with nixfmt"; exit 1; }
    [ "$(git -C origin.git log -1 --format=%s main)" = "feat(hosts): desk1, set up by fleetmgr host new" ] \
      || { echo "main lacks the commit"; cat out1; exit 1; }
    git -C origin.git -c gpg.ssh.allowedSignersFile="$PWD/signers" verify-commit main 2>/dev/null \
      || { echo "main is not signed by the trusted key"; exit 1; }
    [ "$(git -C origin.git show main:config/hosts/desk1/conf.nix)" = "$(cat $d)" ]
    git -C origin.git rev-parse -q --verify host/desk1 > /dev/null || { echo "host/desk1 is not published"; cat out1; exit 1; }
    git -C origin.git -c gpg.ssh.allowedSignersFile="$PWD/signers" verify-commit host/desk1 2>/dev/null \
      || { echo "host/desk1 is not signed by the trusted key"; exit 1; }
    git -C origin.git ls-tree -r --name-only host/desk1 | grep -qx config/hosts/desk1/default.nix
    git -C origin.git ls-tree -r --name-only host/desk1 | grep -qx config/hosts/desk1/conf.nix
    if git -C origin.git ls-tree -r --name-only host/desk1 | grep -q alpha; then echo "host/desk1 holds alpha"; exit 1; fi
    grep -qF "REV=$fm_rev FLAKE=" out1 || { echo "no install line"; cat out1; exit 1; }
    grep -qF "$(git -C origin.git rev-parse host/desk1)" out1 || { echo "the install line does not name host/desk1's commit"; cat out1; exit 1; }
    [ -z "$(git -C inv status --porcelain)" ] || { echo "the inventory checkout is not clean"; exit 1; }
    if git -C secrets-origin.git rev-parse -q --verify host/desk1 > /dev/null; then echo "part 2 ran"; exit 1; fi

    # The installer's side: desk1's identity and enrollment file. desk1
    # fetches from the forge, so the installer makes its deploy keys.
    fleetmgr-secrets-sync init --state idstate --host desk1 --deploy-keys
    [ -f idstate/desk1.enroll ]
    sum="$(sha256sum idstate/desk1.enroll | cut -d' ' -f1)"

    # A hash that is not the file's stops part 2 before anything is enrolled.
    if new --from idstate/desk1.enroll --enroll-sha256 "$(echo "$sum" | tr 0-9a-f a-f0-9)" --support-keys support-keys.pub > out1b 2>&1; then echo "a wrong hash was taken"; cat out1b; exit 1; fi
    grep -qF "not the file the host made" out1b || { echo "no word on the wrong hash"; cat out1b; exit 1; }
    if git -C secrets-origin.git rev-parse -q --verify host/desk1 > /dev/null; then echo "a wrong hash enrolled the host"; exit 1; fi

    new_typed --from idstate/desk1.enroll --enroll-sha256 "$sum" --support-keys support-keys.pub > out2 2>&1 || { cat out2; exit 1; }
    # Typed in hidden: what is on the screen does not show it.
    if grep -qF pw-bob out2; then echo "the password was shown as it was typed"; cat out2; exit 1; fi
    git -C secrets-origin.git rev-parse -q --verify host/desk1 > /dev/null || { echo "host/desk1 of the secrets is not pushed"; cat out2; exit 1; }
    git -C secrets-origin.git -c gpg.ssh.allowedSignersFile="$PWD/signers" verify-commit host/desk1 2>/dev/null \
      || { echo "the secrets branch is not signed"; exit 1; }
    mkdir out
    git -C secrets-origin.git archive host/desk1 | tar -x -C out
    { age-keygen -y idstate/age.key; age-keygen -y maint.key; } | sort > want.recipients
    for f in hosts/desk1.yaml users/support/desk1.yaml users/alice/desk1.yaml users/bob/desk1.yaml; do
      [ -f out/$f ] || { echo "host/desk1 lacks $f"; git -C secrets-origin.git ls-tree -r --name-only host/desk1; exit 1; }
      yq '.sops.age[].recipient' out/$f | sort | diff want.recipients - \
        || { echo "$f is not encrypted to desk1 and the recovery recipient"; exit 1; }
    done
    sops -d --extract '["authorized_keys"]' out/users/support/desk1.yaml | grep -qF "$(cut -d" " -f2 support-key.pub)" \
      || { echo "support's keys are not stored"; exit 1; }
    # Alice has --no-password and --keys: her file holds her login keys and no password.
    sops -d --extract '["authorized_keys"]' out/users/alice/desk1.yaml | grep -qF "$(cut -d" " -f2 alice-key.pub)" \
      || { echo "alice's keys are not stored"; exit 1; }
    sops -d --output-type json out/users/alice/desk1.yaml | jq -e 'has("password") | not' > /dev/null \
      || { echo "alice got a password though --no-password"; exit 1; }
    # Bob's hash, which he typed, verifies it, as the parity check does.
    hash=$(sops -d --extract '["password"]' out/users/bob/desk1.yaml)
    perl -e 'exit(crypt($ARGV[0], $ARGV[1]) eq $ARGV[1] ? 0 : 1)' pw-bob "$hash" \
      || { echo "bob's stored hash does not verify the password he typed"; exit 1; }
    sops -d --output-type json out/users/bob/desk1.yaml | jq -e 'has("authorized_keys") | not' > /dev/null \
      || { echo "bob got keys though --keys gave him none"; exit 1; }
    # gh registered each key on its own repository, read-only, titled desk1: the
    # secrets repository has the host's deploy key, and the inventory its
    # configuration key.
    registered() { # registered REPOSITORY KEYFILE
      [ "$(jq -c --arg r "$1" '.[$r] | map([.key, .title, .read_only])' github-keys.json)" \
          = "$(jq -nc --arg k "$(cut -d' ' -f1,2 $2)" '[[$k, "desk1", true]]')" ] \
        || { echo "$1 does not hold exactly $2, read-only, as desk1"; cat github-keys.json; exit 1; }
    }
    registered example-org/secrets idstate/secrets_deploy_key.pub
    registered example-org/inventory idstate/config_deploy_key.pub
    [ "$(posts)" = 2 ] || { echo "gh posted other than the two keys"; exit 1; }

    # Later runs change nothing.
    mkdir before
    refs origin.git > before/origin
    refs secrets-origin.git > before/secrets-origin
    refs secrets > before/secrets
    refs inv > before/inv
    # The same command again, as the line a stopped run prints gives it:
    # support's keys are the ones stored, so they are left alone. Then without
    # --support-keys, which are on the branch now.
    unchanged() { # unchanged OUT: that the run that wrote OUT changed nothing
      for r in origin secrets-origin secrets inv; do
        d=$r.git
        [ -d $d ] || d=$r
        refs $d | diff before/$r - || { echo "a later run changed the refs of $r"; cat $1; exit 1; }
      done
      [ -z "$(git -C inv status --porcelain)" ] || { echo "a later run left the inventory dirty"; cat $1; exit 1; }
      [ -z "$(git -C secrets status --porcelain)" ] || { echo "a later run left the secrets dirty"; cat $1; exit 1; }
      [ "$(posts)" = 2 ] || { echo "a later run posted a key"; cat $1; exit 1; }
    }
    new --from idstate/desk1.enroll --enroll-sha256 "$sum" --support-keys support-keys.pub > out3 2>&1 || { cat out3; exit 1; }
    for want in "it is enrolled already, with this identity" "stay as they are: the same keys" "nothing to push" "an earlier run added it" "alice gets no password" "bob has a password stored already"; do
      grep -qF -e "$want" out3 || { echo "the third run does not say: $want"; cat out3; exit 1; }
    done
    [ "$(grep -cF "registered already, read-only, as desk1" out3)" = 2 ] || { echo "the third run does not find both keys registered"; cat out3; exit 1; }
    unchanged out3
    new --from idstate/desk1.enroll --enroll-sha256 "$sum" > out4 2>&1 || { cat out4; exit 1; }
    grep -qF "holds them already" out4 || { echo "the fourth run does not say support's keys are there"; cat out4; exit 1; }
    grep -qF "bob has a password stored already" out4 || { echo "the fourth run asks for bob's password again"; cat out4; exit 1; }
    [ "$(grep -cF "registered already, read-only, as desk1" out4)" = 2 ] || { echo "the fourth run does not find both keys registered"; cat out4; exit 1; }
    unchanged out4

    echo "host new: desk1 is written, published and enrolled, and later runs change nothing"
    touch $out
  ''
