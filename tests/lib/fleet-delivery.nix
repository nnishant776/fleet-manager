# lib.mkFleet's deliveryUrl: a host with a delivery id takes the fleet's
# registry unless it sets its own url; a host without an id has none; and
# an id with no registry at all is refused. Evaluation-only: the check fails
# to evaluate, naming the cases, when one goes wrong.
{ pkgs, mkFleet }:
let
  inherit (pkgs) lib;
  fleetUrl = "oci://ghcr.io/example-org/fleet";
  fleet =
    deliveryUrl:
    mkFleet {
      self = {
        outPath = ./fleet-delivery;
        rev = "0123456789abcdef0123456789abcdef01234567";
        shortRev = "0123456";
      };
      hosts = ./fleet-delivery/hosts;
      inherit deliveryUrl;
    };
  withUrl = fleet fleetUrl;
  without = fleet null;
  url = f: h: f.nixosConfigurations.${h}.config.conf.fleet.delivery.url;
  failedAssertions =
    f: h:
    map (a: a.message) (lib.filter (a: !a.assertion) f.nixosConfigurations.${h}.config.assertions);
  refusesId = lib.any (lib.hasPrefix "conf.fleet.delivery.id is set but no registry is");
  cases = {
    "a host with an id takes the fleet's registry" = url withUrl "inherits" == fleetUrl;
    "a host's own url wins" =
      url withUrl "own" == "oci://registry.example.org/example-org/fleet-delivery";
    "a host without an id has no registry" = url withUrl "none" == null;
    "fleetLayout names the registry" = withUrl.fleetLayout.deliveryUrl == fleetUrl;
    "no fleet registry: an id alone has none" = url without "inherits" == null;
    "no fleet registry: an id alone is refused" = refusesId (failedAssertions without "inherits");
    "the fleet's registry: an id is not refused" = !refusesId (failedAssertions withUrl "inherits");
    "fleetLayout without a registry" = without.fleetLayout.deliveryUrl == null;
  };
  failed = builtins.attrNames (lib.filterAttrs (_: ok: !ok) cases);
in
if failed == [ ] then
  pkgs.runCommand "lib-fleet-delivery" { } "touch $out"
else
  throw "lib.mkFleet deliveryUrl: ${lib.concatStringsSep "; " failed}"
