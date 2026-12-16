# Runs `fleetmgr inventory publish` on a scratch inventory with real git and
# signing. A stub `nix` answers what publish asks of the flake: its layout
# and each host's accounts. The checks:
# - each host's branch holds flake.nix, flake.lock, fleet/, its own folder,
#   its users' folders and the shared paths, and nothing of the other host;
# - the branches have histories of their own, signed by a trusted key;
# - publishing again changes nothing, and a change to one host moves only
#   its branch, on top of its last commit;
# - a clone of one branch alone never sees the other host's files;
# - a commit someone else pushed to a branch, unsigned, is not built on, and
#   an unsigned main is not published;
# - `fleetmgr inventory pin --publish` pins a newer fleet-manager and publishes
#   the branches in one run, while `pin` alone leaves them as they were; a pin
#   that was never published is published by `pin --publish`, `--sync` is
#   refused without it, and an unsigned fleet-manager commit stops it before
#   anything moves. fleet-manager is a signed stand-in, and the stub nix locks
#   and evaluates.
# Run it with `nix build .#checks.x86_64-linux.inventory-publish`.
{ pkgs, fleetmgr }:
pkgs.runCommand "inventory-publish"
  {
    nativeBuildInputs = with pkgs; [
      git
      openssh
      gnutar
      coreutils
      diffutils
    ];
  }
  ''
    set -euo pipefail
    export HOME=$PWD/home XDG_STATE_HOME=$PWD/state XDG_DATA_HOME=$PWD/data
    mkdir -p "$HOME" bin
    git config --global user.name test
    git config --global user.email test@example.com
    git config --global init.defaultBranch main
    ssh-keygen -q -t ed25519 -N "" -f signing
    echo "test namespaces=\"git\" $(cut -d' ' -f1,2 signing.pub)" > signers
    git config --global gpg.format ssh
    git config --global user.signingKey "$PWD/signing"
    git config --global commit.gpgSign true

    cat > bin/nix <<'EOF'
    #!/bin/sh
    case "$*" in
      # What pin asks: a lock that moves fleet-manager's commit, and hosts whose
      # systems follow the pin in the lock, as on a real evaluation. No Macs.
      "flake lock"*)
        rev=$(echo "$*" | sed 's/.*rev=//')
        sed -i "s/\"rev\":\"[0-9a-f]*\"/\"rev\":\"$rev\"/" flake.lock ;;
      *"#darwinConfigurations --apply cs: builtins.mapAttrs (_: c: c.config.system.build.toplevel"*)
        echo "error: flake does not provide attribute 'darwinConfigurations'" >&2; exit 1 ;;
      *"#nixosConfigurations --apply cs: builtins.mapAttrs (_: c: c.config.system.build.toplevel"*)
        rev=$(sed -n 's/.*"rev":"\([0-9a-f]*\)".*/\1/p' "$(echo "$3" | sed 's/#.*//')/flake.lock")
        echo "{\"alpha\":\"/nix/store/alpha-$rev.drv\",\"beta\":\"/nix/store/beta-$rev.drv\"}" ;;
      # A branch's files alone, which publish evaluates before it publishes them.
      *"path:"*"toplevel.drvPath"*) echo /nix/store/branch.drv ;;
      *"#fleetLayout"*) echo '{"hostBranches":true,"hosts":"config/hosts","users":"config/users","shared":["config/common"]}' ;;
      # Neither host delivers through a registry (conf.fleet.delivery.url unset).
      *"conf.fleet.delivery"*) echo '{"alpha":null,"beta":null}' ;;
      *"#nixosConfigurations --apply"*) echo '{"alpha":["alice","admin"],"beta":["bob"]}' ;;
      *"#darwinConfigurations --apply"*) echo '{}' ;;
      *) echo "stub nix: not expected: $*" >&2; exit 1 ;;
    esac
    EOF
    chmod +x bin/nix
    export PATH=$PWD/bin:$PATH

    git init -q --bare origin.git
    git clone -q "file://$PWD/origin.git" inv 2>/dev/null
    (
      cd inv
      mkdir -p fleet config/hosts/alpha config/hosts/beta config/users/alice config/users/bob config/common
      cp ../signers fleet/allowed_signers
      echo '{ }' > flake.nix
      echo '{ }' > flake.lock
      echo alpha-1 > config/hosts/alpha/default.nix
      echo beta-1 > config/hosts/beta/default.nix
      echo alice > config/users/alice/default.nix
      echo bob > config/users/bob/default.nix
      echo common > config/common/default.nix
      git add -A
      git commit -q -m inventory
      git push -q origin main
    )
    ${fleetmgr}/bin/fleetmgr trust signers --flake inv --yes > trust.out 2>&1 || { cat trust.out; exit 1; }

    publish() { ${fleetmgr}/bin/fleetmgr inventory publish --flake inv --yes --no-check "$@"; }
    files() { git -C origin.git ls-tree -r --name-only "$1"; }
    rev() { git -C origin.git rev-parse "$1"; }

    publish > out 2>&1 || { cat out; exit 1; }
    printf '%s\n' config/common/default.nix config/hosts/alpha/default.nix config/users/alice/default.nix \
      flake.lock flake.nix fleet/allowed_signers | diff - <(files host/alpha) \
      || { echo "host/alpha holds the wrong files"; exit 1; }
    printf '%s\n' config/common/default.nix config/hosts/beta/default.nix config/users/bob/default.nix \
      flake.lock flake.nix fleet/allowed_signers | diff - <(files host/beta) \
      || { echo "host/beta holds the wrong files"; exit 1; }
    for b in host/alpha host/beta; do
      git -C origin.git -c gpg.ssh.allowedSignersFile="$PWD/signers" verify-commit "$b" 2>/dev/null \
        || { echo "$b is not signed by the trusted key"; exit 1; }
      [ "$(git -C origin.git rev-list --count "$b")" = 1 ] || { echo "$b has main's history"; exit 1; }
    done
    git -C origin.git log -1 --format=%B host/alpha | grep -q "Cut from main at $(rev main)"

    a1=$(rev host/alpha) b1=$(rev host/beta)
    publish > out 2>&1 || { cat out; exit 1; }
    grep -q "every branch is up to date" out || { echo "published unchanged branches"; cat out; exit 1; }
    [ "$(rev host/alpha)" = "$a1" ] && [ "$(rev host/beta)" = "$b1" ]

    (cd inv && echo beta-2 > config/hosts/beta/default.nix && git commit -qam beta && git push -q origin main)
    publish > out 2>&1 || { cat out; exit 1; }
    [ "$(rev host/alpha)" = "$a1" ] || { echo "alpha moved with beta's change"; exit 1; }
    [ "$(rev host/beta^)" = "$b1" ] || { echo "host/beta's new commit is not on its last"; exit 1; }

    # The signature is not enough: an old signed main, served again, is signed
    # too, and publish would cut every branch from it as a new commit signed by
    # you. It stops at the commit it trusted last, naming the record; with the
    # record removed, for a history rewritten on purpose, it goes on.
    record() { echo "$XDG_STATE_HOME/fleet/repos/file$PWD/origin/trusted/$1"; }
    m2=$(git -C inv rev-parse HEAD)
    [ "$(cat "$(record main)")" = "$m2" ] || { echo "the record of main is not the commit published from"; exit 1; }
    [ "$(cat "$(record host/beta)")" = "$(rev host/beta)" ] || { echo "the record of host/beta is not what was pushed"; exit 1; }
    [ "$(stat -c %a "$(record main)")" = 600 ] || { echo "the record is not private"; exit 1; }
    (cd inv && git reset -q --hard HEAD~1 && git push -q --force origin main)
    m1=$(git -C inv rev-parse HEAD)
    b2=$(rev host/beta)
    if publish > out 2>&1; then echo "published from an older main served again"; exit 1; fi
    grep -q "main at $m1 does not follow $m2, the commit you trusted last" out || { cat out; exit 1; }
    grep -q "rm $(record main)" out || { echo "the refusal does not name the record"; cat out; exit 1; }
    [ "$(rev host/beta)" = "$b2" ] || { echo "a branch moved though main was refused"; exit 1; }
    rm "$(record main)"
    publish > out 2>&1 || { cat out; exit 1; }
    [ "$(rev host/beta)" != "$b2" ] || { echo "the older main was not published after the record went"; exit 1; }
    (cd inv && git reset -q --hard "$m2" && git push -q origin main)
    publish > out 2>&1 || { cat out; exit 1; }
    # A host's branch served again at an older signed commit is not built on.
    b3=$(rev host/beta)
    git -C origin.git update-ref refs/heads/host/beta "$b1"
    if publish > out 2>&1; then echo "built on a host branch served again at an older commit"; exit 1; fi
    grep -q "host/beta at $b1 does not follow $b3, the commit you trusted last" out || { cat out; exit 1; }
    grep -q "rm $(record host/beta)" out || { echo "the refusal does not name the record"; cat out; exit 1; }
    [ "$(rev host/beta)" = "$b1" ] || { echo "the refused branch was pushed to"; exit 1; }
    rm "$(record host/beta)"
    publish > out 2>&1 || { cat out; exit 1; }
    [ "$(rev host/beta^)" = "$b1" ] || { echo "host/beta did not get a commit on the older tip"; exit 1; }

    # One branch alone: none of the other host's files.
    git clone -q --single-branch --branch host/alpha "file://$PWD/origin.git" alpha-only 2>/dev/null
    for f in config/users/bob/default.nix config/hosts/beta/default.nix; do
      blob=$(git -C origin.git rev-parse "main:$f")
      if git -C alpha-only cat-file -e "$blob" 2>/dev/null; then echo "a clone of host/alpha has $f"; exit 1; fi
    done

    # Someone else pushes an unsigned commit to host/alpha: it is not built on.
    git clone -q --single-branch --branch host/alpha "file://$PWD/origin.git" other 2>/dev/null
    (cd other && echo x > extra && git add extra && git -c commit.gpgSign=false commit -qm extra && git push -q origin host/alpha)
    (cd inv && echo alpha-2 > config/hosts/alpha/default.nix && git commit -qam alpha && git push -q origin main)
    if publish --host alpha > out 2>&1; then echo "published on an unsigned branch commit"; exit 1; fi
    grep -q "is not signed by a key you trust" out || { cat out; exit 1; }

    # Nor is an unsigned main published.
    (cd inv && echo beta-3 > config/hosts/beta/default.nix && git -c commit.gpgSign=false commit -qam unsigned && git push -q origin main)
    if publish --host beta > out 2>&1; then echo "published from an unsigned main"; exit 1; fi
    grep -q "is not signed by a key you trust" out || { cat out; exit 1; }

    # inventory pin --publish. fleet-manager is a stand-in with signed commits,
    # at the address the inventory pins. The tools' own clone of it, which pin
    # takes the new commit from, has its origin on this machine, so the copy of
    # its keys and the commit you trusted last are kept for the pinned address,
    # as repo add and repo sync keep them.
    git init -q --bare fm-origin.git
    git clone -q "file://$PWD/fm-origin.git" fm 2>/dev/null
    fmpush() { git -C fm push -q "file://$PWD/fm-origin.git" HEAD:main; }
    (cd fm && mkdir fleet && cp ../signers fleet/allowed_signers && echo 1 > version && git add -A && git commit -q -m "fleet-manager 1")
    fmpush
    fm1=$(git -C fm rev-parse HEAD)
    (cd fm && echo 2 > version && git commit -qam "fleet-manager 2")
    fmpush
    fm2=$(git -C fm rev-parse HEAD)
    git -C fm remote set-url origin https://github.com/nnishant776/fleet-manager
    git -C fm update-ref refs/remotes/origin/main "$fm2"
    ${fleetmgr}/bin/fleetmgr trust signers --flake fm --yes > trust.out 2>&1 || { cat trust.out; exit 1; }
    fmclone=$XDG_DATA_HOME/fleet/repos/github.com/nnishant776/fleet-manager
    fmstate=$XDG_STATE_HOME/fleet/repos/github.com/nnishant776/fleet-manager
    mkdir -p "$(dirname "$fmclone")" "$fmstate/trusted"
    git clone -q "file://$PWD/fm-origin.git" "$fmclone" 2>/dev/null
    git -C "$fmclone" config gpg.ssh.allowedSignersFile "$PWD/signers"
    echo "fleet-manager github.com/nnishant776/fleet-manager" > "$XDG_STATE_HOME/fleet/names"
    echo "$fm1" > "$fmstate/trusted/main"
    chmod 600 "$fmstate/trusted/main"

    # An inventory of its own that pins fleet-manager's first commit, with no
    # branch yet.
    git init -q --bare pin-origin.git
    git clone -q "file://$PWD/pin-origin.git" pinv 2>/dev/null
    (
      cd pinv
      mkdir -p fleet config/hosts/alpha config/hosts/beta config/users/alice config/users/bob config/common
      cp ../signers fleet/allowed_signers
      echo '{ }' > flake.nix
      printf '{"nodes":{"fleet-manager":{"locked":{"type":"git","url":"https://github.com/nnishant776/fleet-manager","rev":"%s"}},"root":{}},"root":"root","version":7}\n' "$fm1" > flake.lock
      echo alpha > config/hosts/alpha/default.nix
      echo beta > config/hosts/beta/default.nix
      echo alice > config/users/alice/default.nix
      echo bob > config/users/bob/default.nix
      echo common > config/common/default.nix
      git add -A
      git commit -q -m inventory
      git push -q origin main
    )
    ${fleetmgr}/bin/fleetmgr trust signers --flake pinv --yes > trust.out 2>&1 || { cat trust.out; exit 1; }
    pin() { ${fleetmgr}/bin/fleetmgr inventory pin --flake pinv --yes "$@"; }
    prev() { git -C pin-origin.git rev-parse "$1"; }
    locked() { git -C pin-origin.git show "$1:flake.lock" | sed -n 's/.*"rev":"\([0-9a-f]*\)".*/\1/p'; }
    signed() { git -C pin-origin.git -c gpg.ssh.allowedSignersFile="$PWD/signers" verify-commit "$1" 2>/dev/null; }

    # Without --publish, pin moves main and leaves the hosts' branches, as it
    # always did, and says to publish.
    pin > out 2>&1 || { cat out; exit 1; }
    [ "$(locked main)" = "$fm2" ] || { echo "pin did not move the lock on main"; cat out; exit 1; }
    signed main || { echo "the pin commit on main is not signed"; exit 1; }
    if git -C pin-origin.git rev-parse -q --verify refs/heads/host/alpha > /dev/null; then echo "pin alone published a branch"; exit 1; fi
    grep -q "fleetmgr inventory publish --flake pinv" out || { echo "pin alone no longer says to publish"; cat out; exit 1; }

    # The pin is on main and no branch has it: --publish finds nothing to pin,
    # and publishes.
    m1=$(prev main)
    pin --publish > out 2>&1 || { cat out; exit 1; }
    grep -q "nothing to do" out || { echo "did not find the pin made already"; cat out; exit 1; }
    [ "$(prev main)" = "$m1" ] || { echo "main moved though it pinned the commit already"; exit 1; }
    for h in alpha beta; do
      [ "$(locked host/$h)" = "$fm2" ] || { echo "host/$h does not pin what main pins"; exit 1; }
      signed "host/$h" || { echo "host/$h is not signed by the trusted key"; exit 1; }
    done

    # A newer fleet-manager commit: one run pins it, pushes main, then cuts and
    # pushes each branch on top of its last, and no longer tells you to publish.
    (cd fm && echo 3 > version && git commit -qam "fleet-manager 3")
    fmpush
    fm3=$(git -C fm rev-parse HEAD)
    a2=$(prev host/alpha) b2=$(prev host/beta)
    pin --publish > out 2>&1 || { cat out; exit 1; }
    [ "$(locked main)" = "$fm3" ] || { echo "pin --publish did not move the lock on main"; cat out; exit 1; }
    for h in alpha beta; do
      [ "$(locked host/$h)" = "$fm3" ] || { echo "host/$h does not pin the new commit"; cat out; exit 1; }
      signed "host/$h" || { echo "host/$h is not signed by the trusted key"; exit 1; }
    done
    [ "$(prev host/alpha^)" = "$a2" ] && [ "$(prev host/beta^)" = "$b2" ] || { echo "a branch is not on top of its last"; exit 1; }
    git -C pin-origin.git log -1 --format=%B host/alpha | grep -q "Cut from main at $(prev main)" || { echo "a branch was not cut from the pin"; exit 1; }
    if grep -q "Hosts fetch their own branches, not main" out; then echo "pin --publish still says to publish"; cat out; exit 1; fi
    pushed=$(grep -n -m1 "push origin HEAD:refs/heads/main" out | cut -d: -f1 || true)
    branches=$(grep -n -m1 "push --atomic" out | cut -d: -f1 || true)
    [ -n "$pushed" ] && [ -n "$branches" ] && [ "$pushed" -lt "$branches" ] || { echo "the branches were not pushed after main"; cat out; exit 1; }

    # --sync is for a run that publishes.
    if pin --sync > out 2>&1; then echo "--sync was taken without --publish"; exit 1; fi
    grep -q "give --publish as well" out || { cat out; exit 1; }

    # An unsigned fleet-manager commit stops the pin before anything moves.
    (cd fm && echo 4 > version && git -c commit.gpgSign=false commit -qam "fleet-manager unsigned")
    fmpush
    m3=$(prev main) a3=$(prev host/alpha) b3=$(prev host/beta)
    if pin --publish > out 2>&1; then echo "pinned and published an unsigned fleet-manager commit"; exit 1; fi
    grep -q "not signed by a key you trust" out || { cat out; exit 1; }
    [ "$(prev main)" = "$m3" ] && [ "$(prev host/alpha)" = "$a3" ] && [ "$(prev host/beta)" = "$b3" ] \
      || { echo "something moved though the pin was refused"; exit 1; }

    echo "publish: each host's branch holds its own files only, and pin --publish pins and publishes in one run"
    touch $out
  ''
