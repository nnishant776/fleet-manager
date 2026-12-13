# lib/rawHost.nix reads a host's platform and branch from its default.nix or
# conf.nix, before the host is evaluated. Evaluation-only: the check fails to
# evaluate, naming the cases, when one goes wrong.
{ pkgs }:
let
  inherit (pkgs) lib;
  rawHostOf = import ../../lib/rawHost.nix { inherit lib; };
  host = name: rawHostOf name (./raw-host + "/${name}");
  fails = v: !(builtins.tryEval (builtins.deepSeq v v)).success;
  cases = {
    "platform from default.nix" = (host "default-platform").platform == "x86_64-linux";
    "channel from default.nix" = (host "default-platform").channel == "unstable";
    "platform from conf.nix" = (host "conf-platform").platform == "aarch64-linux";
    "channel from conf.nix" = (host "conf-platform").channel == "unstable";
    "conf.nix alone, a plain set" = (host "conf-only").platform == "x86_64-linux";
    "channel stable when unset" = (host "conf-only").channel == "stable";
    "platform inside lib.mkForce" = (host "forced").platform == "aarch64-linux";
    "no platform fails" = fails (host "none").platform;
    "platform inside lib.mkIf fails" = fails (host "conditional").platform;
  };
  failed = builtins.attrNames (lib.filterAttrs (_: ok: !ok) cases);
in
if failed == [ ] then
  pkgs.runCommand "lib-raw-host" { } "touch $out"
else
  throw "lib/rawHost.nix: ${lib.concatStringsSep "; " failed}"
