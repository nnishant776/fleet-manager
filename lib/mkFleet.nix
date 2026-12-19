# lib.mkFleet: a fleet's systems, homes and apps, from its folders of host and
# user definitions. fleet-manager calls it on its own example and test hosts.
# A private flake that pins fleet-manager calls it on the real ones:
#
#   inputs.fleet-manager.url = "github:nnishant776/fleet-manager";
#   outputs = { self, fleet-manager }: fleet-manager.lib.mkFleet {
#     inherit self;
#     hosts = ./config/hosts;
#     users = ./config/users;
#     extraSystems = [ "x86_64-linux" ];
#   };
#
# Modules see the calling flake as inputs.self: the revision a machine records
# and its homes are checked against is that flake's commit. Every other input
# (nixpkgs, home-manager, disko, …) is fleet-manager's, as it pins them.
{ inputs }:
{
  self,
  # One folder per host, named after it; see hosts/ in fleet-manager.
  hosts,
  # Per-user configuration, users/<user>/default.nix; null for none.
  users ? null,
  # Systems to offer the apps on besides the hosts', such as the
  # maintainer's machine and CI's: [ "x86_64-linux" ].
  extraSystems ? [ ],
  # fleet-manager's own utilities, which no fleet needs: rpi-image and
  # secrets-harness. Off for a private fleet, which runs them from
  # fleet-manager itself.
  libraryApps ? false,
  # Each host fetches only its own branch, host/<name>, which
  # `fleetmgr inventory publish` makes from main with that host's files alone,
  # so no host gets the others' definitions. Sets conf.fleet.repo.ref by
  # default; a host can still set its own.
  hostBranches ? false,
  # Paths, relative to the flake, that every host's branch gets as well,
  # such as modules the hosts share: [ "config/common" ].
  shared ? [ ],
  # The registry the fleet's hosts take their configuration and secrets
  # from, oci://<registry>/<repository>, or null for none. A host with a
  # delivery id (conf.fleet.delivery.id) takes it as its
  # conf.fleet.delivery.url, unless it sets its own: a move to another
  # registry can go host by host, and then change this. fleetmgr host new,
  # host enroll and host adopt give a host an id, and so this registry, by
  # default.
  deliveryUrl ? null,
  # The forge the fleet's repositories are on:
  #   kind         "github", the default, or "gitea", for a Gitea or a
  #                Forgejo;
  #   url          its address, https://…; GitHub's is https://github.com;
  #   sshHostKeys  a gitea's SSH host keys, as a known_hosts file has them,
  #                which every host's fetch over SSH is checked against
  #                (conf.fleet.forge.sshHostKeys); null, the default, learns
  #                them on first use. A github forge has GitHub's published
  #                ones, which fleet-manager carries.
  # fleetmgr asks the forge through its HTTP API, GitHub's or the gitea's
  # under <url>/api/v1, with the token in FLEETMGR_FORGE_TOKEN: to register
  # and delete deploy keys, to open pull requests and, on GitHub, to start
  # the inventory's deliver workflow.
  forge ? { },
}:
let
  lib = inputs.nixpkgs.lib;
  fleetInputs = inputs // {
    inherit self;
  };
  hostBranch = { config, lib, ... }: {
    conf.fleet.repo.ref = lib.mkDefault "host/${config.conf.host.name}";
  };
  fleetDelivery =
    { config, lib, ... }:
    {
      conf.fleet.delivery.url = lib.mkIf (config.conf.fleet.delivery.id != null) (
        lib.mkDefault deliveryUrl
      );
    };
  mkHost = import ./mkHost.nix {
    inputs = fleetInputs;
    usersDir = users;
    extraModules =
      lib.optional hostBranches hostBranch
      ++ lib.optional (deliveryUrl != null) fleetDelivery
      ++ lib.optional (forge != { }) fleetForge;
  };

  # The forge as declared, with its defaults, checked.
  forgeDeclared =
    let
      kind = forge.kind or "github";
      unknown = builtins.attrNames (
        removeAttrs forge [
          "kind"
          "url"
          "sshHostKeys"
        ]
      );
      https = u: builtins.match "https://[^/@?#]+(/[^?#]*)?" u != null;
    in
    if unknown != [ ] then
      throw "lib.mkFleet: forge has ${lib.concatStringsSep ", " unknown}; it takes kind, url and sshHostKeys"
    else if kind == "github" then
      if (forge.url or "https://github.com") != "https://github.com" then
        throw "lib.mkFleet: a github forge is https://github.com, not ${forge.url}"
      else if forge ? sshHostKeys then
        throw "lib.mkFleet: a github forge's keys are GitHub's published ones, which fleet-manager carries; it takes no sshHostKeys"
      else
        {
          inherit kind;
          url = "https://github.com";
          sshHostKeys = (import ./forge-host-keys.nix { }).github;
        }
    else if kind == "gitea" then
      if !(forge ? url) then
        throw "lib.mkFleet: a gitea forge needs its url, https://…"
      else if !(https forge.url) then
        throw "lib.mkFleet: forge.url is ${forge.url}, not https://host[/path]"
      else
        let
          sshHostKeys = forge.sshHostKeys or null;
        in
        # The keys are checked here, so that a fleetLayout that evaluates has
        # keys the hosts can pin.
        builtins.seq (import ./forge-host-keys.nix { text = sshHostKeys; }).options {
          inherit kind sshHostKeys;
          url = lib.removeSuffix "/" forge.url;
        }
    else
      throw "lib.mkFleet: forge.kind is github or gitea, not ${kind}";
  fleetForge =
    { lib, ... }:
    {
      conf.fleet.forge.sshHostKeys = lib.mkDefault forgeDeclared.sshHostKeys;
    };

  # A path of the flake as fleetmgr inventory publish names it, relative to it.
  relative =
    p:
    let
      s = toString p;
      root = toString self + "/";
    in
    if lib.hasPrefix root s then
      lib.removePrefix root s
    else
      throw "lib.mkFleet: ${s} is not inside the flake";
  mkUser = import ./mkUser.nix { inputs = fleetInputs; };

  hostNames = builtins.attrNames (lib.filterAttrs (_: t: t == "directory") (builtins.readDir hosts));

  # Each host's platform, from its default.nix or conf.nix (lib/rawHost.nix).
  rawHostOf = import ./rawHost.nix { inherit lib; };
  hostPlatforms = lib.genAttrs hostNames (h: (rawHostOf h (hosts + "/${h}")).platform);

  linuxHosts = lib.filterAttrs (_: p: (lib.systems.elaborate p).isLinux) hostPlatforms;
  darwinHosts = lib.filterAttrs (_: p: (lib.systems.elaborate p).isDarwin) hostPlatforms;

  nixosConfigurations = lib.mapAttrs (
    h: _:
    mkHost {
      hostName = h;
      hostDir = hosts + "/${h}";
    }
  ) linuxHosts;
  darwinConfigurations = lib.mapAttrs (
    h: _:
    mkHost {
      hostName = h;
      hostDir = hosts + "/${h}";
    }
  ) darwinHosts;

  # The two sets are keyed by host directory and a directory has one platform,
  # so they cannot overlap; unionOfDisjoint says so and fails loudly if that
  # ever stops being true, where // would silently keep one side.
  allHosts = lib.attrsets.unionOfDisjoint nixosConfigurations darwinConfigurations;

  homeConfigurations = mkUser.mkHomeConfigurations {
    hostConfigs = allHosts;
    usersDir = users;
  };

  # One set of apps per system any host uses; the scripts live in lib/apps.
  systems = lib.unique (
    lib.attrValues (lib.attrsets.unionOfDisjoint linuxHosts darwinHosts) ++ extraSystems
  );
  apps = lib.genAttrs systems (
    system:
    import ./apps {
      inherit self libraryApps;
      inputs = fleetInputs;
      pkgs = inputs.nixpkgs.legacyPackages.${system};
    }
  );
in
{
  inherit
    nixosConfigurations
    darwinConfigurations
    homeConfigurations
    apps
    ;

  # What fleetmgr inventory publish needs to cut each host's branch, and
  # the forge the flows ask.
  fleetLayout = {
    inherit hostBranches shared deliveryUrl;
    forge = forgeDeclared;
    hosts = relative hosts;
    users = if users == null then null else relative users;
  };
}
