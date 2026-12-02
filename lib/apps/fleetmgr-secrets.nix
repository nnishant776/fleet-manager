# `nix run .#fleetmgr-secrets`: the name the maintainer's secrets tool had when
# it was a shell script, kept for what still runs it. The tool is `fleetmgr
# secrets …` (tools/fleetmgr) now, which takes its options after the command, as
# fleetmgr does everywhere; this moves the old leading ones there and runs it.
{ pkgs, fleetmgr }:
pkgs.writeShellApplication {
  name = "fleetmgr-secrets";
  text = ''
    repo=()
    recovery=()
    while [ $# -gt 0 ]; do
      case "$1" in
        --repo|--recovery)
          [ $# -ge 2 ] || { echo "fleetmgr-secrets: $1 needs a value" >&2; exit 1; }
          if [ "$1" = --repo ]; then repo=("$1" "$2"); else recovery=("$1" "$2"); fi
          shift 2 ;;
        --repo=*) repo=("$1"); shift ;;
        --recovery=*) recovery=("$1"); shift ;;
        *) break ;;
      esac
    done

    echo "fleetmgr-secrets is now 'fleetmgr secrets ...'; running that." >&2

    if [ $# -eq 0 ] || [ "$1" = -h ] || [ "$1" = --help ]; then
      exec ${fleetmgr}/bin/fleetmgr secrets --help
    fi
    command="$1"
    shift
    # host-retire decrypts nothing, so it has no --recovery to take.
    if [ "$command" = host-retire ]; then recovery=(); fi
    exec ${fleetmgr}/bin/fleetmgr secrets "$command" "$@" "''${repo[@]}" "''${recovery[@]}"
  '';
}
