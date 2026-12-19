# lib.mkFleet's forge and lib/forge-host-keys.nix: GitHub by default, a
# declared forge's keys reach every host, a forge declared wrong is refused,
# and the algorithms ssh is offered are those of the keys pinned.
# Evaluation-only: the check fails to evaluate, naming the cases, when one goes
# wrong. The hosts are lib-fleet-delivery's.
{ pkgs, mkFleet }:
let
  inherit (pkgs) lib;
  keysOf = import ../../lib/forge-host-keys.nix;
  github = keysOf { };
  giteaKeys = ''
    [forge.example.org]:2222 ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIExampleExampleExampleExampleExampleExample
    # a comment
    [forge.example.org]:2222 ssh-rsa AAAAB3NzaC1yc2EAAAADAQABAAABAQExample
  '';
  fleet =
    forge:
    mkFleet {
      self = {
        outPath = ./fleet-delivery;
        rev = "0123456789abcdef0123456789abcdef01234567";
        shortRev = "0123456";
      };
      hosts = ./fleet-delivery/hosts;
      inherit forge;
    };
  byDefault = fleet { };
  gitea = fleet {
    kind = "gitea";
    url = "https://forge.example.org/";
    sshHostKeys = giteaKeys;
  };
  firstUse = fleet {
    kind = "gitea";
    url = "https://forge.example.org";
  };
  keys = f: f.nixosConfigurations.none.config.conf.fleet.forge.sshHostKeys;
  refused =
    forge: !(builtins.tryEval (builtins.deepSeq (fleet forge).fleetLayout.forge null)).success;
  refusedKeys = text: !(builtins.tryEval (keysOf { inherit text; }).options).success;
  cases = {
    "GitHub by default" =
      byDefault.fleetLayout.forge == {
        kind = "github";
        url = "https://github.com";
        sshHostKeys = github.github;
      };
    "a host pins GitHub's keys by default" = keys byDefault == github.github;
    "GitHub's algorithms" =
      github.algorithms == "ssh-ed25519,ecdsa-sha2-nistp256,rsa-sha2-512,rsa-sha2-256";
    "a gitea forge in fleetLayout" =
      gitea.fleetLayout.forge == {
        kind = "gitea";
        url = "https://forge.example.org";
        sshHostKeys = giteaKeys;
      };
    "a host pins the declared keys" = keys gitea == giteaKeys;
    "the declared keys' algorithms" =
      (keysOf { text = giteaKeys; }).algorithms == "ssh-ed25519,rsa-sha2-512,rsa-sha2-256";
    "a gitea forge with no keys learns them" = keys firstUse == null;
    "no keys, no ssh options" = (keysOf { text = null; }).options == "";
    "an unknown kind is refused" = refused { kind = "gitlab"; };
    "a gitea forge needs its url" = refused { kind = "gitea"; };
    "an http url is refused" = refused {
      kind = "gitea";
      url = "http://forge.example.org";
    };
    "a github forge is github.com" = refused { url = "https://github.example.org"; };
    "an unknown attribute is refused" = refused { host = "forge.example.org"; };
    "a github forge takes no keys" = refused { sshHostKeys = giteaKeys; };
    "a gitea forge's keys are checked" = refused {
      kind = "gitea";
      url = "https://forge.example.org";
      sshHostKeys = "forge.example.org ssh-ed25519\n";
    };
    "a line with a marker is refused" = refusedKeys "@revoked forge.example.org ssh-ed25519 AAAA\n";
    "a line with no key is refused" = refusedKeys "forge.example.org ssh-ed25519\n";
    "keys with no line are refused" = refusedKeys "# nothing\n";
  };
  failed = builtins.attrNames (lib.filterAttrs (_: ok: !ok) cases);
in
if failed == [ ] then
  pkgs.runCommand "lib-fleet-forge" { } "touch $out"
else
  throw "lib.mkFleet forge: ${lib.concatStringsSep "; " failed}"
