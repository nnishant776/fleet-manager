# Runs `fleetmgr secrets …` through every command on one scratch repository, and
# checks after each that the repository holds what the command must have left,
# and nothing else. The test keeps a model of that, and verify checks the
# repository against it:
# - the branches: main, with the README and nothing else, one host/<name> per
#   enrolled host, and user/<name> for each user a host lists, none left over;
#   every one holding exactly the files it should and the enrollment file it
#   should, with the commit messages it should, the tip signed, no registry or
#   rules file; the checkout still on main, clean, with no worktree left
#   behind;
# - every encrypted file decrypting to the values it should, for its
#   recipients, which are the host's (and the user's, for a listed user) and
#   the recovery key's and no others: every other identity the test made must
#   fail to decrypt it.
# Password hashes and SSH keys are random, so those are checked for what they
# must be instead: the hash verifies the password, and the key pair matches,
# with the comment user@host.
# Around the commands it checks the rest: what a run that stops at the commit
# puts back, what the commands refuse (a branch tip no trusted key signed, the
# repository's own hook, a signers file inside a checkout, a missing recovery
# recipient, a second identity for a host or a user), enrolling again with the
# same identity, a branch that only origin has, the record of the commit
# trusted last on each branch, and a branch reset to an older commit.
# The old name, fleetmgr-secrets, with its options before the command, runs the
# same tool: it enrolls and retires a host, takes the recovery file along, and
# prints the help of fleetmgr secrets.
# Run it with `nix build .#checks.x86_64-linux.fleetmgr-secrets-e2e`.
{ pkgs, fleetmgr }:
let
  # nix run .#fleetmgr-secrets, the name the tool had as a shell script.
  oldName = import ../../lib/apps/fleetmgr-secrets.nix { inherit pkgs fleetmgr; };
in
pkgs.runCommand "fleetmgr-secrets-e2e"
  {
    # yq reads the recipients out of a file's sops metadata, which sops itself
    # does not print without the secrets.
    nativeBuildInputs = with pkgs; [
      git
      sops
      age
      yq-go
      openssh
      mkpasswd
      perl
      jq
      diffutils
    ];
  }
  ''
    set -euo pipefail
    export HOME=$PWD/home
    mkdir -p "$HOME"
    git config --global user.name test
    git config --global user.email test@example.com
    git config --global init.defaultBranch main
    # Every commit is signed, as in the real repository: the tool refuses to
    # build on one that is not.
    ssh-keygen -q -t ed25519 -N "" -f signing
    echo "test namespaces=\"git\" $(cut -d' ' -f1,2 signing.pub)" > allowed_signers
    git config --global gpg.format ssh
    git config --global user.signingKey "$PWD/signing"
    git config --global commit.gpgSign true
    git config --global gpg.ssh.allowedSignersFile "$PWD/allowed_signers"

    fail() { echo "$*"; exit 1; }

    # The maintainer, two hosts, and a second identity for the first host.
    age-keygen -pq=false -o maint.key 2>/dev/null
    for id in alpha beta alpha2 gamma; do
      age-keygen -pq -o $id.key 2>/dev/null
      ssh-keygen -q -t ed25519 -N "" -f $id.deploy
    done
    # FIELD is secrets_deploy_pubkey, or deploy_pubkey as files written before
    # the keys were renamed say; the tool takes either.
    enrollment() {  # enrollment ID HOST [FIELD]
      printf 'version: 1\nhost: %s\ncreated: 2026-10-18T00:00:00Z\nage_recipient: %s\n%s: %s fleet-deploy@%s\n' \
        "$2" "$(age-keygen -y $1.key)" "''${3:-secrets_deploy_pubkey}" "$(cut -d' ' -f1,2 $1.deploy.pub)" "$2" > $1.enroll
    }
    enrollment alpha alpha deploy_pubkey
    enrollment beta beta
    enrollment alpha2 alpha
    enrollment gamma gamma
    export SOPS_AGE_KEY_FILE=$PWD/maint.key
    # What fleetmgr setup leaves: the maintainer's recovery recipient, cached.
    export XDG_STATE_HOME=$PWD/state
    mkdir -p state/fleet
    age-keygen -y maint.key > state/fleet/recovery.pub

    # The repository as the real one starts: main holds a README and nothing
    # else. It has an origin, as a clone does: the tool keeps the commit it
    # trusted last on every branch, per repository, named after its address.
    mkdir repo
    (
      cd repo
      git init -q
      echo "# Secrets" > README.md
      git add -A
      git commit -q -m init
    )
    git init -q --bare origin.git
    git -C repo remote add origin "file://$PWD/origin.git"

    tool() { ${fleetmgr}/bin/fleetmgr secrets "$@" --repo repo --yes; }

    # Unpacks a branch into out/, to read its files.
    unpack() {  # unpack BRANCH
      rm -rf out
      mkdir out
      git -C repo archive $1 | tar -x -C out
    }

    # The model: what each branch holds. A branch is named by its full name
    # (host/alpha), a file by its path on it, and the two together (BRANCH:FILE)
    # name what is known of the file.
    declare -A want_enroll want_log want_files want_ids want_random want_json
    branch() {  # branch BRANCH ENROLLFILE SUBJECT: a new branch, with its first commit
      want_enroll[$1]=$2
      want_log[$1]=$3
      want_files[$1]=""
    }
    gone() {  # gone BRANCH: the branch is deleted
      unset "want_enroll[$1]" "want_log[$1]" "want_files[$1]"
    }
    commit() {  # commit BRANCH SUBJECT: a commit on top
      want_log[$1]="$2"$'\n'"''${want_log[$1]}"
    }
    file() {  # file BRANCH FILE IDENTITIES [RANDOM [JSON]]: a file the branch holds
      # IDENTITIES are the ids whose NAME.key the file is encrypted to, besides
      # the maintainer's. RANDOM names the keys of it that hold random values
      # (password, ssh_key ssh_key_pub); JSON is the rest of what it decrypts
      # to, {} when it is empty.
      local json=''${5:-}
      case " ''${want_files[$1]} " in
        *" $2 "*) ;;
        *) want_files[$1]="''${want_files[$1]} $2" ;;
      esac
      want_ids[$1:$2]=$3
      want_random[$1:$2]=''${4:-}
      want_json[$1:$2]=''${json:-'{}'}
    }
    ids() {  # ids BRANCH FILE IDENTITIES: the same file, encrypted to others
      want_ids[$1:$2]=$3
    }
    unfile() {  # unfile BRANCH FILE: the file is gone from the branch
      local f rest=""
      for f in ''${want_files[$1]}; do
        if [ "$f" != "$2" ]; then rest="$rest $f"; fi
      done
      want_files[$1]=$rest
      unset "want_ids[$1:$2]" "want_random[$1:$2]" "want_json[$1:$2]"
    }

    # One file of a branch, unpacked in out/, against the model.
    check_file() {  # check_file BRANCH FILE
      local k=$1:$2 f=$2 id user host key
      user=''${f#users/}; user=''${user%%/*}
      host=$(basename $f .yaml)
      sops -d --output-type json out/$f > file.json
      { for id in ''${want_ids[$k]}; do age-keygen -y $id.key; done; age-keygen -y maint.key; } | sort > want.recipients
      yq '.sops.age[].recipient' out/$f | sort | diff want.recipients - \
        || fail "$k: not encrypted to ''${want_ids[$k]} and the recovery key"
      # The recipients can decrypt it, and no other identity there is can.
      for key in *.key; do
        id=''${key%.key}
        [ $id != maint ] || continue
        if SOPS_AGE_KEY_FILE=$PWD/$key sops -d out/$f >/dev/null 2>&1; then
          case " ''${want_ids[$k]} " in
            *" $id "*) ;;
            *) fail "$k: $id can decrypt it" ;;
          esac
        else
          case " ''${want_ids[$k]} " in
            *" $id "*) fail "$k: $id cannot decrypt it" ;;
            *) ;;
          esac
        fi
      done
      diff <(jq -S 'del(.password, .ssh_key, .ssh_key_pub)' file.json) <(jq -S . <<<"''${want_json[$k]}") \
        || fail "$k: not the values expected"
      [ "$(jq -r '[keys[] | select(. == "password" or . == "ssh_key" or . == "ssh_key_pub")] | join(" ")' file.json)" = "''${want_random[$k]}" ] \
        || fail "$k: not the keys expected, ''${want_random[$k]}: $(jq -c keys file.json)"
      if jq -e 'has("password")' file.json >/dev/null; then
        perl -e 'exit(crypt($ARGV[0], $ARGV[1]) eq $ARGV[1] ? 0 : 1)' "pw-$user" "$(jq -r .password file.json)" \
          || fail "$k: the hash does not verify the password"
      fi
      if jq -e 'has("ssh_key")' file.json >/dev/null; then
        jq -r .ssh_key file.json > file.sshkey
        chmod 600 file.sshkey
        [ "$(ssh-keygen -y -f file.sshkey | cut -d' ' -f1,2)" = "$(jq -r .ssh_key_pub file.json | cut -d' ' -f1,2)" ] \
          || fail "$k: the key pair does not match"
        [ "$(jq -r .ssh_key_pub file.json | cut -d' ' -f3)" = "$user@$host" ] \
          || fail "$k: the key's comment is not $user@$host"
      fi
    }

    # The repository against the model.
    verify() {  # verify WHAT-JUST-RAN
      echo "== after: $1"
      local b f
      [ "$(git -C repo symbolic-ref --short HEAD)" = main ] || fail "not on main"
      [ "$(git -C repo worktree list | wc -l)" = 1 ] || { git -C repo worktree list; fail "a worktree is left"; }
      [ -z "$(git -C repo status --porcelain)" ] || fail "main is not clean"
      # The refs are local branches, and what origin has.
      if git -C repo for-each-ref --format='%(refname)' | grep -qvE '^refs/(heads|remotes/origin)/'; then
        git -C repo for-each-ref; fail "a ref that is neither a branch nor origin's"
      fi
      diff <(git -C repo for-each-ref --format='%(refname:short)' refs/heads | sort) \
           <({ echo main; for b in "''${!want_enroll[@]}"; do echo $b; done; } | sort) \
        || fail "the branches are not the ones expected"
      diff <(git -C repo log --format=%s main) <(echo init) || fail "main has more than the README"
      for b in "''${!want_enroll[@]}"; do
        diff <(git -C repo ls-tree -r --name-only $b | sort) \
             <({ echo enroll; for f in ''${want_files[$b]}; do echo $f; done; } | sort) \
          || fail "$b: not the files expected"
        diff <(git -C repo log --format=%s $b) <(echo "''${want_log[$b]}") || fail "$b: not the commits expected"
        diff <(git -C repo show $b:enroll) ''${want_enroll[$b]} || fail "$b: not the enrollment file expected"
        git -C repo verify-commit $b 2>/dev/null || fail "$b: the tip is not signed"
        if git -C repo ls-tree -r --name-only $b | grep -qE '^(fleet|\.sops)\.yaml$'; then
          fail "$b: holds a registry or rules"
        fi
        unpack $b
        for f in ''${want_files[$b]}; do check_file $b $f; done
      done
    }

    # What hosts/alpha.yaml decrypts to when it lists users: their recipients
    # and signing keys, as their enrollment files gave them.
    listing() {  # listing USER...
      local u args=() expr='{users: {'
      for u in "$@"; do
        args+=(--arg r$u "$(age-keygen -y $u.key)" --arg s$u "$(cut -d' ' -f1,2 $u.sign.pub) $u@laptop")
        expr="$expr$u: {age_recipient: \$r$u, signing_key: \$s$u},"
      done
      jq -nc "''${args[@]}" "''${expr%,}}}"
    }

    # --- host-enroll, user-password, user-key ---
    verify "the start"
    tool host-enroll alpha --from alpha.enroll --enroll-sha256 "$(sha256sum alpha.enroll | cut -d" " -f1)"
    branch host/alpha alpha.enroll "host-enroll: alpha"
    file host/alpha hosts/alpha.yaml alpha
    verify "host-enroll alpha"

    printf 'pw-alice' | tool user-password alice alpha --password-stdin
    commit host/alpha "user-password: alice@alpha"
    file host/alpha users/alice/alpha.yaml alpha password
    verify "user-password alice alpha"

    tool user-key alice alpha
    commit host/alpha "user-key: alice@alpha"
    file host/alpha users/alice/alpha.yaml alpha "password ssh_key ssh_key_pub"
    verify "user-key alice alpha"

    tool host-enroll beta --from beta.enroll --enroll-sha256 "$(sha256sum beta.enroll | cut -d" " -f1)"
    branch host/beta beta.enroll "host-enroll: beta"
    file host/beta hosts/beta.yaml beta
    printf 'pw-bob' | tool user-password bob beta --password-stdin
    commit host/beta "user-password: bob@beta"
    file host/beta users/bob/beta.yaml beta password
    verify "host-enroll beta, user-password bob beta"

    # --- host-rekey, host-retire ---
    # The new identity decrypts the host's files and the old one does not, which
    # verify checks of every identity there is; beta's branch is not touched.
    tool host-rekey alpha --from alpha2.enroll --enroll-sha256 "$(sha256sum alpha2.enroll | cut -d" " -f1)"
    want_enroll[host/alpha]=alpha2.enroll
    commit host/alpha "host-rekey: alpha"
    ids host/alpha hosts/alpha.yaml alpha2
    ids host/alpha users/alice/alpha.yaml alpha2
    verify "host-rekey alpha"

    tool host-retire beta
    gone host/beta
    verify "host-retire beta"

    # --- the old name ---
    # fleetmgr-secrets takes its options before the command, where fleetmgr
    # secrets takes them after, and runs it. host-retire has no --recovery: the
    # option is left out for it, as it decrypts nothing.
    # The recovery file reaches the tool: one that is not there is named, and
    # nothing is changed.
    if ${oldName}/bin/fleetmgr-secrets --recovery no-such.age --repo=repo host-enroll gamma --from gamma.enroll --enroll-sha256 "$(sha256sum gamma.enroll | cut -d" " -f1)" --yes \
      > old.out 2>&1; then fail "the recovery file was not passed on"; fi
    grep -q "no-such.age" old.out || { cat old.out; fail "the missing recovery file is not named"; }
    verify "fleetmgr-secrets --recovery no-such.age host-enroll gamma, which stopped"
    ${oldName}/bin/fleetmgr-secrets --repo repo host-enroll gamma --from gamma.enroll --enroll-sha256 "$(sha256sum gamma.enroll | cut -d" " -f1)" --yes 2> old.err
    [ "$(grep -c "^fleetmgr-secrets is now 'fleetmgr secrets \.\.\.'" old.err)" = 1 ] || { cat old.err; fail "the old name does not say once what it is now"; }
    branch host/gamma gamma.enroll "host-enroll: gamma"
    file host/gamma hosts/gamma.yaml gamma
    verify "fleetmgr-secrets --repo repo host-enroll gamma"
    ${oldName}/bin/fleetmgr-secrets --repo=repo --recovery no-such.age host-retire gamma --yes 2> /dev/null
    gone host/gamma
    verify "fleetmgr-secrets --repo=repo host-retire gamma"
    ${oldName}/bin/fleetmgr-secrets --help > old.out 2> old.err
    [ "$(grep -c "^fleetmgr-secrets is now 'fleetmgr secrets \.\.\.'" old.err)" = 1 ] || { cat old.err; fail "--help does not say once what the name is now"; }
    grep -q "fleetmgr secrets \[command\]" old.out || { cat old.out; fail "--help is not that of fleetmgr secrets"; }
    ${oldName}/bin/fleetmgr-secrets > old.out2 2> /dev/null
    diff old.out old.out2 || fail "no arguments is not --help"

    # --- a run that does not finish ---
    # With commits that cannot be signed, each command below writes its files,
    # then fails at the commit, and must put everything back: a new host's
    # branch, a re-key of committed files, a new user's file, a key in an
    # existing one.
    state() {
      git -C repo for-each-ref
      git -C repo worktree list
      git -C repo status --porcelain --untracked-files=all
      (cd repo && find . -path ./.git -prune -o -type f -print | sort | xargs sha256sum)
      (cd repo && find . -path ./.git -prune -o -type d -print | sort)
    }
    state > before.state
    git -C repo config user.signingKey "$PWD/no-such-key.pub"
    unfinished() {  # unfinished WHAT: the last command must have failed at its commit and put everything back
      grep -q "stopped at step [0-9]*, Commit" tool.out || { echo "$1: did not stop at the commit"; cat tool.out; exit 1; }
      grep -q "Put back what this run changed" tool.out || { echo "$1: nothing was put back"; cat tool.out; exit 1; }
      state | diff before.state - || fail "$1: the repository is not as it was"
    }
    if tool host-enroll beta --from beta.enroll --enroll-sha256 "$(sha256sum beta.enroll | cut -d" " -f1)" > tool.out 2>&1; then fail "committed unsigned"; fi
    unfinished "host-enroll beta"
    if tool host-rekey alpha --from alpha.enroll --enroll-sha256 "$(sha256sum alpha.enroll | cut -d" " -f1)" > tool.out 2>&1; then fail "committed unsigned"; fi
    unfinished "host-rekey alpha"
    if printf 'pw-carol' | tool user-password carol alpha --password-stdin > tool.out 2>&1; then fail "committed unsigned"; fi
    unfinished "user-password carol alpha"
    if tool user-key alice alpha > tool.out 2>&1; then fail "committed unsigned"; fi
    unfinished "user-key alice alpha"
    git -C repo config --unset user.signingKey
    verify "the runs that stopped at the commit"

    # --- what it refuses ---
    # It does not build on a branch tip that no trusted key signed, such as a
    # commit someone else pushed, nor run while git runs the repository's own
    # hook.
    refused() {  # refused WHAT MESSAGE: host-rekey must fail, saying MESSAGE
      if tool host-rekey alpha --from alpha.enroll --enroll-sha256 "$(sha256sum alpha.enroll | cut -d" " -f1)" > tool.err 2>&1; then fail "$1"; fi
      grep -q "$2" tool.err || { echo "$1, without saying so"; cat tool.err; exit 1; }
    }
    git -C repo checkout -q host/alpha
    git -C repo -c commit.gpgSign=false commit -q --allow-empty -m "pushed by someone else"
    git -C repo checkout -q main
    commit host/alpha "pushed by someone else"
    refused "built on an unsigned tip" "not signed by a key in gpg.ssh.allowedSignersFile"
    git -C repo checkout -q host/alpha
    git -C repo commit -q --allow-empty -m "signed again"
    git -C repo checkout -q main
    commit host/alpha "signed again"
    git -C repo config core.hooksPath .githooks
    refused "ran the repository's own hook" "core.hooksPath is .githooks"
    git -C repo config --unset core.hooksPath
    # Nor while git checks signatures against a file inside a checkout, as
    # fleetmgr setup used to set it: a pushed commit could add the key it is
    # signed with. An untracked copy of the keys stands for one.
    cp allowed_signers repo/allowed_signers.here
    git -C repo config gpg.ssh.allowedSignersFile "$PWD/repo/allowed_signers.here"
    refused "checked signatures against a file in a checkout" "which is inside a checkout"
    git -C repo config --unset gpg.ssh.allowedSignersFile
    rm repo/allowed_signers.here
    # Nor without the recovery recipient fleetmgr setup caches.
    XDG_STATE_HOME=$PWD/no-state refused "ran without the recovery recipient" "run fleetmgr setup"

    # It refuses the same mistakes always, and enrolling a host again with the
    # identity it holds changes nothing.
    git -C repo rev-parse host/alpha > alpha.tip
    if tool host-enroll alpha --from alpha.enroll --enroll-sha256 "$(sha256sum alpha.enroll | cut -d" " -f1)" 2>&1 | tee tool.err; then fail "enrolled alpha twice"; fi
    grep -q "already enrolled with another identity; use host-rekey" tool.err
    tool host-enroll alpha --from alpha2.enroll --enroll-sha256 "$(sha256sum alpha2.enroll | cut -d" " -f1)"
    [ "$(git -C repo rev-parse host/alpha)" = "$(cat alpha.tip)" ] \
      || fail "enrolling alpha again with its identity changed its branch"
    if tool host-enroll gamma --from alpha.enroll --enroll-sha256 "$(sha256sum alpha.enroll | cut -d" " -f1)" 2>&1 | tee tool.err; then fail "accepted another host's file"; fi
    grep -q "enrollment file is for host 'alpha', not 'gamma'" tool.err
    # A file that is not the one the installer showed the hash of is refused.
    if tool host-enroll alpha --from alpha.enroll --enroll-sha256 "$(sha256sum alpha2.enroll | cut -d" " -f1)" 2>&1 | tee tool.err; then fail "accepted a file with the wrong hash"; fi
    grep -q "not the file the host made" tool.err
    if tool host-retire gamma 2>&1 | tee tool.err; then fail "retired a host that is not enrolled"; fi
    grep -q "host 'gamma' is not enrolled" tool.err
    verify "the refused commands"

    # --- a branch only origin has ---
    # As in a fresh clone: the command makes the local branch from it and commits
    # there, and the branch, with the commit, is still there afterwards to be
    # pushed.
    git -C repo push -q origin 'refs/heads/*:refs/heads/*'
    git -C repo fetch -q origin
    git -C repo branch -q -D host/alpha
    printf 'pw-alice' | tool user-password alice alpha --password-stdin
    commit host/alpha "user-password: alice@alpha"
    git -C repo rev-parse -q --verify refs/heads/host/alpha > /dev/null \
      || fail "the branch made from origin's, and its commit, are gone"
    [ "$(git -C repo rev-parse host/alpha~1)" = "$(git -C repo rev-parse origin/host/alpha)" ] \
      || fail "the commit is not on the branch made from origin's"
    verify "user-password alice alpha, on a branch only origin had"

    # --- a listed user ---
    # fleetmgr secrets user-enroll lists alice on alpha and moves her file to
    # user/alice; from then on the commands work on that branch for her. A second
    # user, dave, has no file yet and gets an empty one. user-enroll and
    # user-retire push, to the origin the repository got above.
    for u in alice dave alice2; do
      age-keygen -pq -o $u.key 2>/dev/null
      ssh-keygen -q -t ed25519 -N "" -f $u.sign
      printf 'version: 1\nuser: %s\nage_recipient: %s\nsigning_key: %s %s@laptop\n' \
        "$(echo $u | tr -d 2)" "$(age-keygen -y $u.key)" "$(cut -d' ' -f1,2 $u.sign.pub)" $u > $u.uenroll
    done
    # Her file as it is on the host's branch now.
    unpack host/alpha
    sops -d --output-type json out/users/alice/alpha.yaml | jq -S 'del(.password)' > alice.before
    jq -e 'has("ssh_key")' alice.before >/dev/null

    tool user-enroll alice --from alice.uenroll
    branch user/alice alice.uenroll "user-enroll: alice"
    file user/alice users/alice/alpha.yaml "alpha2 alice" "password ssh_key ssh_key_pub"
    unfile host/alpha users/alice/alpha.yaml
    commit host/alpha "user-enroll: alice on alpha"
    file host/alpha hosts/alpha.yaml alpha2 "" "$(listing alice)"
    verify "user-enroll alice"
    for b in user/alice host/alpha; do
      [ "$(git -C repo rev-parse $b)" = "$(git -C origin.git rev-parse $b)" ] || fail "$b was not pushed"
    done
    # The host's file lists her, encrypted; her file keeps what it held.
    unpack host/alpha
    ! grep -q "$(age-keygen -y alice.key)" out/hosts/alpha.yaml || fail "the list is not encrypted"
    unpack user/alice
    sops -d --output-type json out/users/alice/alpha.yaml | jq -S 'del(.password)' | diff alice.before - \
      || fail "her file changed in the move"
    # The host's branch only changes by the move.
    git -C repo rev-parse host/alpha > alpha.tip

    # The commands now write to user/alice for her, and not to host/alpha.
    printf 'pw-alice' | tool user-password alice alpha --password-stdin
    commit user/alice "user-password: alice@alpha"
    verify "user-password alice alpha (listed)"
    # The tip of her branch may be signed by her own key, which the host's list
    # holds, but not by one nobody knows.
    ssh-keygen -q -t ed25519 -N "" -f stranger.sign
    signed_commit() {  # signed_commit KEYFILE MESSAGE: an empty commit on user/alice
      git -C repo checkout -q user/alice
      git -C repo -c user.signingKey=$PWD/$1 commit -q --allow-empty -m "$2"
      git -C repo checkout -q main
    }
    signed_commit stranger.sign "signed by a stranger"
    if tool user-key alice alpha > tool.err 2>&1; then fail "built on a branch signed by a stranger"; fi
    grep -q "not signed by a key in gpg.ssh.allowedSignersFile" tool.err
    git -C repo checkout -q user/alice
    git -C repo reset -q --hard HEAD~1
    git -C repo checkout -q main
    signed_commit alice.sign "signed by alice"
    commit user/alice "signed by alice"
    tool user-key alice alpha
    commit user/alice "user-key: alice@alpha"
    verify "user-key alice alpha (listed, the tip signed by alice)"
    [ "$(git -C repo rev-parse host/alpha)" = "$(cat alpha.tip)" ] || fail "a command for a listed user changed host/alpha"

    # A user with no file gets an empty one, for the host named, and a new file
    # for a listed user is encrypted to the user as well.
    tool user-enroll dave --from dave.uenroll --host alpha
    branch user/dave dave.uenroll "user-enroll: dave"
    file user/dave users/dave/alpha.yaml "alpha2 dave"
    commit host/alpha "user-enroll: dave on alpha"
    file host/alpha hosts/alpha.yaml alpha2 "" "$(listing alice dave)"
    verify "user-enroll dave --host alpha"
    printf 'pw-dave' | tool user-password dave alpha --password-stdin
    commit user/dave "user-password: dave@alpha"
    file user/dave users/dave/alpha.yaml "alpha2 dave" password
    verify "user-password dave alpha (listed)"
    git -C repo rev-parse user/alice host/alpha > tips

    # The same identity again changes nothing; another identity is refused.
    tool user-enroll alice --from alice.uenroll
    if tool user-enroll alice --from alice2.uenroll 2>&1 | tee tool.err; then fail "enrolled alice with another identity"; fi
    grep -q "already enrolled with another identity" tool.err
    [ "$(git -C repo rev-parse user/alice host/alpha)" = "$(cat tips)" ] || fail "enrolling alice again changed a branch"
    verify "user-enroll alice again"
    # A user branch tip no trusted key signed is not built on.
    git -C repo checkout -q user/dave
    git -C repo -c commit.gpgSign=false commit -q --allow-empty -m "pushed by someone else"
    git -C repo checkout -q main
    if tool user-key dave alpha > tool.err 2>&1; then fail "built on an unsigned user branch"; fi
    grep -q "not signed by a key in gpg.ssh.allowedSignersFile" tool.err
    git -C repo checkout -q user/dave
    git -C repo reset -q --hard HEAD~1
    git -C repo checkout -q main
    verify "the refused commands on user/dave"

    # Re-keying the host re-keys its listed users' files on their branches too:
    # the host must still decrypt them, and its old identity must not, which
    # verify checks of every identity there is.
    age-keygen -pq -o alpha3.key 2>/dev/null
    ssh-keygen -q -t ed25519 -N "" -f alpha3.deploy
    enrollment alpha3 alpha
    tool host-rekey alpha --from alpha3.enroll --enroll-sha256 "$(sha256sum alpha3.enroll | cut -d" " -f1)"
    want_enroll[host/alpha]=alpha3.enroll
    commit host/alpha "host-rekey: alpha"
    ids host/alpha hosts/alpha.yaml alpha3
    for u in alice dave; do
      commit user/$u "host-rekey: alpha"
      ids user/$u users/$u/alpha.yaml "alpha3 $u"
    done
    verify "host-rekey alpha (users listed)"

    # user-retire takes dave off the host and deletes his local branch.
    tool user-retire dave | tee tool.out
    grep -q "push origin --delete user/dave" tool.out
    gone user/dave
    commit host/alpha "user-retire: dave on alpha"
    file host/alpha hosts/alpha.yaml alpha3 "" "$(listing alice)"
    verify "user-retire dave"
    [ "$(git -C repo rev-parse host/alpha)" = "$(git -C origin.git rev-parse host/alpha)" ] || fail "the retire commit was not pushed"

    # fleetmgr secrets user-keys writes alice's login and sudo keys on her
    # branch too.
    ssh-keygen -q -t ed25519 -N "" -f alice.login
    cp alice.login.pub alice.keys
    tool user-keys alice alpha --authorized-keys alice.keys --sudo-keys alice.keys
    commit user/alice "user-keys: alice on alpha"
    keys=$(tr -d '\n' < alice.keys)
    file user/alice users/alice/alpha.yaml "alpha3 alice" "password ssh_key ssh_key_pub" \
      "$(jq -nc --arg k "$keys" '{authorized_keys: $k, sudo_keys: $k}')"
    verify "user-keys alice alpha"
    [ "$(git -C repo rev-parse host/alpha)" = "$(git -C origin.git rev-parse host/alpha)" ] || fail "host/alpha is not as it was pushed"
    [ "$(git -C repo rev-parse user/alice)" = "$(git -C origin.git rev-parse user/alice)" ] || fail "user-keys did not push user/alice"

    # --- the commit trusted last on a branch ---
    # fleet/repos/<id>/trusted/<branch> in the state folder; the id comes from
    # the origin's address however it is written. host-rekey with the identity
    # the host holds already stops after the checks of its branch's tip, so it
    # checks and records and changes nothing.
    record_of() {  # record_of BRANCH: the file under the origin's id
      echo "state/fleet/repos/file$PWD/origin/trusted/$1"
    }
    check_alpha() {  # check_alpha: the checks of host/alpha's tip, which stop before any change
      tool host-rekey alpha --from alpha3.enroll --enroll-sha256 "$(sha256sum alpha3.enroll | cut -d" " -f1)" > tool.err 2>&1 || true
    }
    check_alpha
    [ "$(cat "$(record_of host/alpha)")" = "$(git -C repo rev-parse host/alpha)" ] \
      || { echo "the record of host/alpha is not its tip"; cat tool.err; exit 1; }
    [ "$(stat -c %a "$(record_of host/alpha)")" = 600 ] || fail "the record is not private"
    # A listed user's branch is recorded under its own name.
    [ -f "$(record_of user/alice)" ] || fail "no record of user/alice"
    [ ! -e "$(record_of host/beta)" ] || fail "a retired host's record is left"
    [ ! -e "$(record_of user/dave)" ] || fail "a retired user's record is left"
    verify "the check of host/alpha's tip"
    # The same address in every written form gives the same id.
    for form in git@example.test:o/r.git ssh://git@example.test/o/r.git https://example.test/o/r https://EXAMPLE.test/o/r.git/; do
      git -C repo remote set-url origin "$form"
      rm -rf state/fleet/repos/example.test
      check_alpha
      [ "$(cat state/fleet/repos/example.test/o/r/trusted/host/alpha)" = "$(git -C repo rev-parse host/alpha)" ] \
        || { echo "$form is not recorded as example.test/o/r"; cat tool.err; exit 1; }
    done
    rm -rf state/fleet/repos/example.test
    git -C repo remote set-url origin "file://$PWD/origin.git"

    # A branch whose tip was reset to an older signed commit, as a pushed old
    # main would be served again, is refused with the record named; with the
    # record removed it is taken.
    git -C repo rev-parse host/alpha > alpha.newest
    git -C repo branch -q -f host/alpha host/alpha~1
    git -C repo rev-parse host/alpha > alpha.older
    git -C repo verify-commit host/alpha 2>/dev/null
    check_alpha
    grep -q "host/alpha at $(cat alpha.older) does not follow $(cat alpha.newest), the commit you trusted last" tool.err \
      || { echo "took an older signed tip, or without naming the record"; cat tool.err; exit 1; }
    grep -q "rm $PWD/$(record_of host/alpha)" tool.err || { echo "did not say which record to remove"; cat tool.err; exit 1; }
    [ "$(cat "$(record_of host/alpha)")" = "$(cat alpha.newest)" ] || fail "the refusal moved the record"
    [ "$(git -C repo rev-parse host/alpha)" = "$(cat alpha.older)" ] || fail "the refusal moved the branch"
    rm "$(record_of host/alpha)"
    check_alpha
    if grep -q "does not follow" tool.err; then echo "refused after the record was removed"; cat tool.err; exit 1; fi
    [ "$(cat "$(record_of host/alpha)")" = "$(git -C repo rev-parse host/alpha)" ] \
      || fail "the older tip was not recorded afresh"

    echo "e2e: fleetmgr secrets leaves the repository as every command must"
    touch $out
  ''
