# Runs fleetmgr's delivery through a store end to end, on a scratch inventory
# and a scratch secrets repository with real git, signing, sops and age,
# against a stand-in for the store (deliver-store.py) that answers the
# Interfaces section's HTTP API over HTTPS and checks every request as the
# real store does: the maintainer's signature with ssh-keygen against the
# store's signers file, CI's token, the body's hash, the content id. A stub
# `nix` answers what the commands ask of the inventory: its layout, desk1's
# accounts, and desk1's store. The checks:
# - fleetmgr secrets host-enroll and user-enroll give desk1 its branch of the
#   secrets, listing alice; inventory publish then publishes host/desk1,
#   signs its manifest, delivery/desk1, and uploads its bundle as the
#   maintainer. The tag verifies against the trusted keys and holds exactly
#   the manifest's lines; desk1's bundle key opens the file, and no other (not its age.key); the
#   bundle holds exactly desk1's four kinds of ref, at the tips, and its
#   content id is the one the upload named;
# - alice pushes to her branch; deliver --all --ci, with a fresh state and a
#   stand-in for GitHub's OIDC token, uploads a bundle with her commit,
#   signs nothing and leaves the manifest as it was; run again, it asks the
#   store once and uploads nothing;
# - a secrets commit the manifest does not name: CI skips desk1 and exits 2;
#   fleetmgr host secret, which pushes desk1's branch, then delivers it, with
#   a manifest signed anew that names the new commit;
# - desk1 moves back to the forge: main stops giving it a store, and publish
#   makes it one last delivery, with its manifest's id and store, naming the
#   commit that moves it; CI finds it already delivered;
# - a host whose enrollment file names no bundle key (desk2, enrolled as
#   before the key existed) is skipped with a line saying so;
# - desk1 comes back through a registry, oci://ghcr.io/example-org/fleet-delivery,
#   whose stand-in (deliver-registry.py) fleetmgr reaches through
#   HTTPS_PROXY: the maintainer with FLEETMGR_REGISTRY_* pushes version 1;
#   CI, with GITHUB_ACTOR and GITHUB_TOKEN and no OIDC, pushes alice's next
#   commit as version 2, then nothing; the maintainer without credentials
#   signs a manifest for a new secrets commit, finds the registry wants
#   credentials, and starts the inventory's workflow (a stub gh), which CI
#   then is, pushing version 3. Each version is exactly the artifact, its
#   annotations content-id, manifest-time and seq.
# Every file is checked as a host takes it: the padding (deliver-unpad.py),
# then the bundle.
# Run it with `nix build .#checks.x86_64-linux.fleet-deliver`.
{ pkgs, fleetmgr }:
pkgs.runCommand "fleet-deliver"
  {
    nativeBuildInputs = with pkgs; [
      git
      openssh
      coreutils
      diffutils
      gnugrep
      gnused
      age
      sops
      jq
      python3
      openssl
      curl
    ];
  }
  ''
    set -euo pipefail
    export HOME=$PWD/home XDG_STATE_HOME=$PWD/state XDG_DATA_HOME=$PWD/data
    export GIT_TERMINAL_PROMPT=0 LC_ALL=C
    mkdir -p "$HOME" bin state/fleet store
    git config --global user.name test
    git config --global user.email test@example.com
    git config --global init.defaultBranch main
    ssh-keygen -q -t ed25519 -N "" -f signing
    echo "test namespaces=\"git\" $(cut -d' ' -f1,2 signing.pub)" > signers
    git config --global gpg.format ssh
    git config --global user.signingKey "$PWD/signing"
    git config --global commit.gpgSign true
    git config --global gpg.ssh.allowedSignersFile "$PWD/signers"

    # The maintainer's recovery identity, desk1's identity, and alice's keys.
    age-keygen -o maint.key 2> /dev/null
    age-keygen -y maint.key > state/fleet/recovery.pub
    export SOPS_AGE_KEY_FILE=$PWD/maint.key
    # desk1's age.key, and its bundle key: a delivery is sealed to the bundle
    # key alone, which is not the key the secrets are.
    age-keygen -pq -o desk1.key 2> /dev/null
    age-keygen -pq -o desk1.bundle.key 2> /dev/null
    ssh-keygen -q -t ed25519 -N "" -f desk1.deploy
    printf 'version: 1\nhost: desk1\nage_recipient: %s\nbundle_recipient: %s\nsecrets_deploy_pubkey: %s fleet-deploy@desk1\n' \
      "$(age-keygen -y desk1.key)" "$(age-keygen -y desk1.bundle.key)" "$(cut -d' ' -f1,2 desk1.deploy.pub)" > desk1.enroll
    # desk2: enrolled as before the bundle key, with no bundle_recipient.
    age-keygen -pq -o desk2.key 2> /dev/null
    ssh-keygen -q -t ed25519 -N "" -f desk2.deploy
    printf 'version: 1\nhost: desk2\nage_recipient: %s\nsecrets_deploy_pubkey: %s fleet-deploy@desk2\n' \
      "$(age-keygen -y desk2.key)" "$(cut -d' ' -f1,2 desk2.deploy.pub)" > desk2.enroll
    age-keygen -pq -o alice.key 2> /dev/null
    ssh-keygen -q -t ed25519 -N "" -f alice.sign
    printf 'version: 1\nuser: alice\nage_recipient: %s\nsigning_key: %s alice@laptop3\n' \
      "$(age-keygen -y alice.key)" "$(cut -d' ' -f1,2 alice.sign.pub)" > alice.uenroll

    # The store, and the address and id desk1 delivers through.
    ID=0123456789abcdef0123456789abcdef
    openssl req -x509 -newkey rsa:2048 -nodes -keyout store.key -out store.crt -days 2 \
      -subj /CN=localhost -addext "subjectAltName=DNS:localhost" 2> /dev/null
    # As the store's module derives it: fleet/allowed_signers, in the
    # namespace fleet-store.
    sed 's/namespaces="git"/namespaces="fleet-store"/' signers > store_signers
    python3 ${./deliver-store.py} store.crt store.key store.port store.log store store_signers localhost 2> store.err &
    storepid=$!
    # The registry, posing as ghcr.io: reached through HTTPS_PROXY, which it
    # answers for ghcr.io and registry.example.org alone.
    openssl req -x509 -newkey rsa:2048 -nodes -keyout registry.key -out registry.crt -days 2 \
      -subj /CN=ghcr.io -addext "subjectAltName=DNS:ghcr.io,DNS:registry.example.org" 2> /dev/null
    mkdir registry
    python3 ${./deliver-registry.py} registry.crt registry.key registry.port registry.log registry example-org/fleet-delivery \
      maintainer:maintainer-password:maintainer ci-bot:ghs-test-job-token:ci 2> registry.err &
    registrypid=$!
    trap 'rc=$?; [ $rc = 0 ] || { echo "== what the store saw:"; cat store.log store.err; echo "== what the registry saw:"; cat registry.log registry.err; }; kill $storepid $registrypid 2> /dev/null || true' EXIT
    timeout 30 sh -c 'until [ -s store.port ]; do sleep 0.2; done' || { echo "the store did not start"; cat store.err; exit 1; }
    timeout 30 sh -c 'until [ -s registry.port ]; do sleep 0.2; done' || { echo "the registry did not start"; cat registry.err; exit 1; }
    STORE=https://localhost:$(cat store.port)
    RPROXY=http://127.0.0.1:$(cat registry.port)
    cat store.crt registry.crt > ca.crt
    export SSL_CERT_FILE=$PWD/ca.crt STORE_URL=$STORE GH_LOG=$PWD/gh.log

    cat > bin/nix <<'EOF'
    #!/bin/sh
    case "$*" in
      # host secret looks up the secret: a module declares it, as a module
      # that reads a secret does, so the inventory is left as it is.
      *"flake metadata --json"*) echo '{"path":"/nix/store/00000000000000000000000000000000-source"}' ;;
      *".options --apply"*sops*secrets*)
        echo '[{"exists":true,"rest":["wifi/home"],"type":"attrsOf","entry":true,"prio":100,"defined":true,"files":["/nix/store/11111111111111111111111111111111-source/modules/secrets.nix"]}]' ;;
      *"#fleetLayout"*) echo '{"hostBranches":true,"hosts":"config/hosts","users":null,"shared":[]}' ;;
      # Once desk1 moves back to the forge, its definition sets no store.
      *"conf.fleet.delivery"*) if [ -n "''${DESK2:-}" ]; then
        printf '{"desk1":null,"desk2":{"url":"%s","id":"fedcba9876543210fedcba9876543210","windowDays":14,"secretsUrl":null}}\n' "$STORE_URL"
      elif [ -n "''${DESK1_LEFT:-}" ]; then echo '{"desk1":null}';
      elif [ -n "''${DESK1_OCI:-}" ]; then
        echo '{"desk1":{"url":"oci://ghcr.io/example-org/fleet-delivery","id":"0123456789abcdef0123456789abcdef","windowDays":14,"secretsUrl":null}}'
      else
        printf '{"desk1":{"url":"%s","id":"0123456789abcdef0123456789abcdef","windowDays":14,"secretsUrl":null}}\n' "$STORE_URL"; fi ;;
      *"#nixosConfigurations --apply"*) if [ -n "''${DESK2:-}" ]; then echo '{"desk1":["alice"],"desk2":[]}'; else echo '{"desk1":["alice"]}'; fi ;;
      *"#darwinConfigurations --apply"*) echo '{}' ;;
      *) echo "stub nix: not expected: $*" >&2; exit 1 ;;
    esac
    EOF
    chmod +x bin/nix
    # gh notes what it was asked: the workflow is CI's run below.
    cat > bin/gh <<'EOF'
    #!/bin/sh
    echo "$*" >> "$GH_LOG"
    EOF
    chmod +x bin/gh
    # fleetmgr reads desk1's folder with nix-instantiate --parse.
    ln -s ${pkgs.nix}/bin/nix-instantiate bin/nix-instantiate
    export NIX_STATE_DIR=$PWD/nix-state
    export PATH=$PWD/bin:${fleetmgr}/bin:$PATH

    # The inventory, with desk1, and the keys you trust for it.
    git init -q --bare origin.git
    git clone -q "file://$PWD/origin.git" inv 2> /dev/null
    (
      cd inv
      mkdir -p fleet config/hosts/desk1 config/hosts/desk2
      cp ../signers fleet/allowed_signers
      echo '{ }' > flake.nix
      echo '{ }' > flake.lock
      echo '{ }' > config/hosts/desk1/default.nix
      echo '{ }' > config/hosts/desk2/default.nix
      git add -A
      git commit -q -m inventory
      git push -q origin main
    )
    fleetmgr trust signers --flake inv --yes > trust.out 2>&1 || { cat trust.out; exit 1; }

    # The secrets repository: desk1 enrolled, alice listed on it.
    git init -q --bare secrets-origin.git
    git clone -q "file://$PWD/secrets-origin.git" secrets 2> /dev/null
    (cd secrets && echo "# Secrets" > README.md && git add -A && git commit -q -m init && git push -q origin main)
    fleetmgr secrets host-enroll desk1 --from desk1.enroll --enroll-sha256 "$(sha256sum desk1.enroll | cut -d" " -f1)" --repo secrets --yes > enroll.out 2>&1 || { cat enroll.out; exit 1; }
    git -C secrets push -q origin host/desk1
    fleetmgr secrets host-enroll desk2 --from desk2.enroll --enroll-sha256 "$(sha256sum desk2.enroll | cut -d" " -f1)" --repo secrets --yes > enroll2.out 2>&1 || { cat enroll2.out; exit 1; }
    git -C secrets push -q origin host/desk2
    fleetmgr secrets user-enroll alice --from alice.uenroll --host desk1 --repo secrets --yes > uenroll.out 2>&1 || { cat uenroll.out; exit 1; }
    grep -q "no inventory is known to tell whether desk1 fetches from a store" uenroll.out \
      || { echo "user-enroll does not say why it delivers nothing"; cat uenroll.out; exit 1; }

    rev() { git -C "$1" rev-parse "$2"; }
    versions() { jq -r --arg id $ID '.[$id] | length' store/versions.json; }
    newest() { jq -r --arg id $ID ".[\$id][-1].$1" store/versions.json; }
    # manifest REF: the message of the tag in origin.git, without the signature.
    manifest() { git -C origin.git cat-file tag "$1" | sed '1,/^$/d' | sed '/^-----BEGIN SSH SIGNATURE-----$/,$d'; }
    # check_newest: fetch the newest version as a host does, and check it.
    check_newest() {
      rm -rf got && mkdir got
      curl -sf --cacert store.crt -o got/file.age -D got/headers "$STORE/v1/bundles/$ID" || { echo "the store serves no version"; exit 1; }
      grep -qi "^etag: \"$(sha256sum < got/file.age | cut -d' ' -f1)\"" got/headers || { echo "the ETag is not the file's hash"; cat got/headers; exit 1; }
      check_file "$(newest content_id)"
    }
    # check_file CONTENT_ID: open got/file.age with desk1's identity, take the
    # bundle out of its padding, and check it holds exactly the tips and the
    # manifest, under the content id its upload named.
    check_file() {
      [ "$(head -1 got/file.age)" = age-encryption.org/v1 ] || { echo "not a binary age file"; exit 1; }
      # desk1's key is post-quantum: its stanza is mlkem768x25519, a classic one's X25519.
      [ "$(grep -acE '^-> (X25519|mlkem768x25519) ' got/file.age)" = 1 ] || { echo "the file is not for exactly one recipient"; exit 1; }
      if age -d -i maint.key -o /dev/null got/file.age 2> /dev/null; then echo "the recovery identity opens the file"; exit 1; fi
      if age -d -i desk1.key -o /dev/null got/file.age 2> /dev/null; then echo "desk1's age.key opens the file"; exit 1; fi
      age -d -i desk1.bundle.key -o got/plain got/file.age || { echo "desk1's bundle key does not open the file"; exit 1; }
      python3 ${./deliver-unpad.py} got/plain got/bundle || { echo "the file is not padded as deliver pads"; exit 1; }
      git init -q --bare got/r.git
      git -C got/r.git bundle list-heads ../bundle | awk '{print $2 " " $1}' | sort > got/refs
      {
        echo "refs/config/host $(rev origin.git host/desk1)"
        echo "refs/secrets/host $(rev secrets-origin.git host/desk1)"
        echo "refs/tags/delivery/desk1 $(rev origin.git refs/tags/delivery/desk1)"
        echo "refs/users/alice $(rev secrets-origin.git user/alice)"
      } | sort > got/want
      diff got/want got/refs || { echo "the bundle does not hold exactly desk1's refs at the tips"; exit 1; }
      cid=$({ cat got/want; echo "recipient $(age-keygen -y desk1.bundle.key)"; } | sha256sum | cut -d' ' -f1)
      [ "$1" = "$cid" ] || { echo "the upload's content id is not the bundle's"; exit 1; }
      # As a host will: fetched with every object checked, the tag verified.
      git -C got/r.git -c fetch.fsckObjects=true fetch -q ../bundle 'refs/*:refs/*'
      git -C got/r.git -c gpg.ssh.allowedSignersFile="$PWD/signers" verify-tag delivery/desk1 2> /dev/null \
        || { echo "the bundle's manifest does not verify"; exit 1; }
    }

    # Publish: host/desk1, its manifest, and its first version, as the maintainer.
    fleetmgr inventory publish --flake inv --repo secrets --yes --no-check > out1 2>&1 || { cat out1; exit 1; }
    git -C origin.git -c gpg.ssh.allowedSignersFile="$PWD/signers" verify-tag delivery/desk1 2> /dev/null \
      || { echo "delivery/desk1 is not signed by the trusted key"; cat out1; exit 1; }
    [ "$(git -C origin.git cat-file -t refs/tags/delivery/desk1)" = tag ] || { echo "delivery/desk1 is not an annotated tag"; exit 1; }
    [ "$(rev origin.git 'refs/tags/delivery/desk1^{commit}')" = "$(rev origin.git host/desk1)" ] \
      || { echo "delivery/desk1 does not point at host/desk1"; exit 1; }
    signed=$(git -C origin.git cat-file tag delivery/desk1 | sed -n 's/^tagger .*> \([0-9]*\) +0000$/\1/p')
    printf 'format: 1\nhost: desk1\nid: %s\nstore: %s\nconfig: %s\nsecrets: %s\nuser: alice %s\nnot-after: %s\n' \
      $ID "$STORE" "$(rev origin.git host/desk1)" "$(rev secrets-origin.git host/desk1)" "$(rev secrets-origin.git user/alice)" \
      "$(date -u -d @$((signed + 14 * 86400)) +%Y-%m-%dT%H:%M:%SZ)" > want.manifest
    manifest delivery/desk1 | diff want.manifest - || { echo "the manifest is not the one expected"; exit 1; }
    grep -qE "^ *desk1: delivered 1 $(newest size)$" out1 || { echo "publish does not report the delivery"; cat out1; exit 1; }
    [ "$(versions)" = 1 ] && [ "$(newest identity)" = maintainer ] || { echo "not one version, by the maintainer"; exit 1; }
    check_newest
    grep -q "^signed by test:" store.log || { echo "the store verified no signed request"; exit 1; }

    # Alice pushes to her branch, signed with her own key.
    git clone -q -b user/alice "file://$PWD/secrets-origin.git" alice 2> /dev/null
    key=$PWD/alice.sign
    (cd alice && echo change >> note && git add note && git -c user.signingKey="$key" commit -q -m "alice's change" && git push -q origin user/alice)
    tag1=$(rev origin.git refs/tags/delivery/desk1)

    # CI: a fresh machine with no state, a token from the stand-in for GitHub.
    ci() {
      XDG_STATE_HOME=$PWD/ci-state ACTIONS_ID_TOKEN_REQUEST_URL="$STORE/token?api-version=2.0" ACTIONS_ID_TOKEN_REQUEST_TOKEN=ask-github \
        fleetmgr deliver --all --ci --flake inv --repo secrets "$@"
    }
    ci > out2 2>&1 || { cat out2; exit 1; }
    grep -qE "^ *desk1: delivered 2 $(newest size)$" out2 || { echo "CI does not report the delivery"; cat out2; exit 1; }
    [ "$(newest identity)" = ci ] || { echo "the second version is not CI's"; exit 1; }
    [ "$(rev origin.git refs/tags/delivery/desk1)" = "$tag1" ] || { echo "CI changed the manifest"; exit 1; }
    check_newest
    lines=$(wc -l < store.log)
    ci > out3 2>&1 || { cat out3; exit 1; }
    grep -qE "^ *desk1: unchanged$" out3 || { echo "a CI run with nothing new does not say so"; cat out3; exit 1; }
    [ "$(versions)" = 2 ] || { echo "a CI run with nothing new uploaded"; exit 1; }
    [ "$(tail -n +$((lines + 1)) store.log | grep -c '^[A-Z]* /')" = 2 ] \
      || { echo "a CI run with nothing new asked more than a token and one check"; tail -n +$((lines + 1)) store.log; exit 1; }

    # A secrets commit the manifest does not name: CI skips desk1, exit 2.
    (cd secrets && git checkout -q host/desk1 && git commit -q --allow-empty -m "a change" && git push -q origin host/desk1 && git checkout -q main)
    rc=0; ci > out4 2>&1 || rc=$?
    [ $rc = 2 ] || { echo "CI exited $rc, not 2, with the manifest behind"; cat out4; exit 1; }
    grep -qE "^ *desk1: skipped: its manifest names secrets" out4 || { cat out4; exit 1; }
    [ "$(versions)" = 2 ] || { echo "CI uploaded a bundle hosts would refuse"; exit 1; }

    # fleetmgr host secret pushes desk1's branch, then delivers it: a manifest
    # signed anew, naming the new commit, and a new version.
    printf 'hunter2' | fleetmgr host secret desk1 wifi/home --value-stdin --repo secrets --inventory inv --yes > out5 2>&1 || { cat out5; exit 1; }
    grep -qE "^ *desk1: delivered 3 $(newest size)$" out5 || { echo "host secret did not deliver desk1"; cat out5; exit 1; }
    grep -qF 'sops.secrets."wifi/home" is declared already: outside config/hosts/desk1' out5 \
      || { echo "host secret did not find the declaration"; cat out5; exit 1; }
    [ -z "$(git -C inv status --porcelain)" ] && [ "$(rev inv HEAD)" = "$(rev inv origin/main)" ] \
      || { echo "host secret changed the inventory"; exit 1; }
    [ "$(rev origin.git refs/tags/delivery/desk1)" != "$tag1" ] || { echo "the manifest was not signed anew"; exit 1; }
    manifest delivery/desk1 | grep -qx "secrets: $(rev secrets-origin.git host/desk1)" \
      || { echo "the new manifest does not name the new secrets commit"; manifest delivery/desk1; exit 1; }
    manifest delivery/desk1 | grep -qx "user: alice $(rev secrets-origin.git user/alice)" \
      || { echo "the new manifest does not raise alice's floor"; exit 1; }
    [ "$(newest identity)" = maintainer ] || { echo "the third version is not the maintainer's"; exit 1; }
    check_newest
    ci > out6 2>&1 || { cat out6; exit 1; }
    grep -qE "^ *desk1: unchanged$" out6 || { echo "CI after the maintainer's delivery is not unchanged"; cat out6; exit 1; }

    # desk1 moves back to the forge: main stops giving it a store, and publish
    # makes it one last delivery, with its manifest's id and store, which it
    # still has, naming the commit that moves it. CI finds that delivery there
    # already, and pushes nothing.
    (cd inv && echo 'desk1, on the forge again' > config/hosts/desk1/default.nix && git commit -qam "desk1: the forge again" && git push -q origin main)
    export DESK1_LEFT=1
    fleetmgr inventory publish --flake inv --repo secrets --yes --no-check > out7 2>&1 || { cat out7; exit 1; }
    grep -qE "^ *desk1: delivered 4 $(newest size), its last: it moves back to the forge$" out7 \
      || { echo "publish does not make desk1 a last delivery"; cat out7; exit 1; }
    manifest delivery/desk1 | grep -qx "config: $(rev origin.git host/desk1)" \
      || { echo "the last manifest does not name the commit that moves desk1"; manifest delivery/desk1; exit 1; }
    { manifest delivery/desk1 | grep -qx "store: $STORE" && manifest delivery/desk1 | grep -qx "id: $ID"; } \
      || { echo "the last manifest does not keep desk1's store and id"; exit 1; }
    check_newest
    ci > out8 2>&1 || { cat out8; exit 1; }
    { grep -qE "^ *desk1: unchanged, its last delivery: it moves back to the forge$" out8 && [ "$(versions)" = 4 ]; } \
      || { echo "CI did not find desk1's last delivery unchanged"; cat out8; exit 1; }

    # A host with no bundle_recipient in its enrollment file is skipped, saying
    # to run host enroll for one; nothing is uploaded for it.
    # Publishing gives desk2 its branch of the inventory, and skips its
    # delivery for the same reason, which stops the run: a host that takes
    # deliveries needs its bundle key.
    export DESK2=1
    fleetmgr inventory publish --flake inv --repo secrets --yes --no-check > out8b 2>&1 \
      && { echo "publish went on past desk2, which names no bundle key"; cat out8b; exit 1; }
    git -C origin.git rev-parse -q --verify host/desk2 > /dev/null || { echo "publish did not push host/desk2"; cat out8b; exit 1; }
    grep -q "desk2:.*names no bundle key" out8b || { echo "publish does not say desk2 names no bundle key"; cat out8b; exit 1; }
    rc=0; ci > out8c 2>&1 || rc=$?
    [ $rc != 1 ] || { echo "CI failed on a host with no bundle key"; cat out8c; exit 1; }
    grep -q "desk2:.*names no bundle key" out8c || { echo "CI does not say desk2 names no bundle key"; cat out8c; exit 1; }
    [ "$(versions)" = 4 ] || { echo "CI uploaded a bundle for a host with no bundle key"; exit 1; }

    echo "deliver: desk1's bundle is what its manifest names, for desk1 alone, from the maintainer and from CI"
    unset DESK2
    # desk1 comes back, through a registry.
    unset DESK1_LEFT
    export DESK1_OCI=1
    REG=oci://ghcr.io/example-org/fleet-delivery
    rversions() { if [ -e registry/versions.json ]; then jq -r --arg id $ID '.[$id] // [] | length' registry/versions.json; else echo 0; fi; }
    rnewest() { jq -r --arg id $ID ".[\$id][-1].$1" registry/versions.json; }
    # check_newest_oci: the newest version's age file, checked as above; its
    # annotations exactly the three, its manifest time the tag's.
    check_newest_oci() {
      rm -rf got && mkdir got
      cp "registry/blobs/$(rnewest layer)" got/file.age
      [ "$(sha256sum < got/file.age | cut -d' ' -f1)" = "$(rnewest layer)" ] || { echo "the layer is not its digest"; exit 1; }
      check_file "$(rnewest content_id)"
      [ "$(jq -r --arg id $ID '.[$id][-1].annotations | keys | join(" ")' registry/versions.json)" = \
        "dev.fleetmgr.content-id dev.fleetmgr.manifest-time dev.fleetmgr.seq" ] || { echo "the annotations are not the three"; exit 1; }
      signed=$(git -C origin.git cat-file tag delivery/desk1 | sed -n 's/^tagger .*> \([0-9]*\) +0000$/\1/p')
      [ "$(rnewest manifest_time)" = "$(date -u -d @"$signed" +%Y-%m-%dT%H:%M:%SZ)" ] || { echo "the manifest time is not the tag's"; exit 1; }
    }
    maint_oci() {
      HTTPS_PROXY=$RPROXY FLEETMGR_REGISTRY_USERNAME=maintainer FLEETMGR_REGISTRY_PASSWORD=maintainer-password \
        fleetmgr deliver desk1 --flake inv --repo secrets --yes
    }
    ci_oci() { HTTPS_PROXY=$RPROXY GITHUB_ACTOR=ci-bot GITHUB_TOKEN=ghs-test-job-token ci; }

    # The maintainer, with registry credentials, signs a manifest naming the
    # registry and pushes version 1.
    maint_oci > out9 2>&1 || { cat out9; exit 1; }
    grep -qE "^ *desk1: delivered 1 $(rnewest size)$" out9 || { echo "the maintainer's push is not reported"; cat out9; exit 1; }
    manifest delivery/desk1 | grep -qx "store: $REG" || { echo "the manifest does not name the registry"; manifest delivery/desk1; exit 1; }
    [ "$(rversions)" = 1 ] && [ "$(rnewest identity)" = maintainer ] && [ "$(rnewest seq)" = 1 ] \
      || { echo "not one version, by the maintainer"; exit 1; }
    check_newest_oci

    # CI pushes alice's next commit, with the job's token, and no OIDC.
    (cd alice && echo again >> note && git add note && git -c user.signingKey="$key" commit -q -m "alice again" && git push -q origin user/alice)
    tag2=$(rev origin.git refs/tags/delivery/desk1)
    ci_oci > out10 2>&1 || { cat out10; exit 1; }
    grep -qE "^ *desk1: delivered 2 $(rnewest size)$" out10 || { echo "CI's push is not reported"; cat out10; exit 1; }
    [ "$(rnewest identity)" = ci ] && [ "$(rnewest seq)" = 2 ] || { echo "the second version is not CI's"; exit 1; }
    [ "$(rev origin.git refs/tags/delivery/desk1)" = "$tag2" ] || { echo "CI changed the manifest"; exit 1; }
    check_newest_oci
    ci_oci > out11 2>&1 || { cat out11; exit 1; }
    grep -qE "^ *desk1: unchanged$" out11 && [ "$(rversions)" = 2 ] || { echo "a CI run with nothing new pushed"; cat out11; exit 1; }

    # The maintainer without credentials: the manifest is signed and pushed,
    # the registry wants credentials to push, and the workflow is started.
    git -C inv remote set-url origin https://github.com/example-org/inventory
    git -C inv config url."file://$PWD/origin.git".insteadOf https://github.com/example-org/inventory
    (cd secrets && git fetch -q origin && git checkout -q -B host/desk1 origin/host/desk1 && git commit -q --allow-empty -m "another change" \
      && git push -q origin host/desk1 && git checkout -q main)
    # The package puts its own gh first on PATH; here the stub must answer, so
    # the unwrapped fleetmgr runs with the package's tools behind the stub.
    HTTPS_PROXY=$RPROXY PATH=$PWD/bin:${pkgs.lib.makeBinPath fleetmgr.tools}:$PATH ${fleetmgr.static}/bin/fleetmgr deliver desk1 --flake inv --repo secrets --yes > out12 2>&1 || { cat out12; exit 1; }
    grep -qE "^ *desk1: left to the inventory's workflow, started on example-org/inventory$" out12 \
      || { echo "deliver does not say the workflow pushes"; cat out12; exit 1; }
    [ "$(cat gh.log)" = "workflow run deliver.yml --repo example-org/inventory --ref main" ] || { echo "gh was asked:"; cat gh.log; exit 1; }
    [ "$(rversions)" = 2 ] || { echo "pushed without credentials"; exit 1; }
    manifest delivery/desk1 | grep -qx "secrets: $(rev secrets-origin.git host/desk1)" \
      || { echo "the new manifest does not name the new secrets commit"; exit 1; }
    # The workflow's run.
    ci_oci > out13 2>&1 || { cat out13; exit 1; }
    grep -qE "^ *desk1: delivered 3 $(rnewest size)$" out13 && [ "$(rnewest identity)" = ci ] && [ "$(rnewest seq)" = 3 ] \
      || { echo "the workflow did not push the new manifest's bundle"; cat out13; exit 1; }
    check_newest_oci
    if grep -lE "maintainer-password|ghs-test-job-token|tok-[0-9a-f]" out9 out10 out11 out12 out13 registry.log; then
      echo "a credential is shown"; exit 1
    fi

    echo "deliver: desk1's bundle is what its manifest names, for desk1 alone, from the maintainer and from CI, to a store and to a registry"
    touch $out
  ''
