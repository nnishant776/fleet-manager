# usersDir is the fleet's folder of per-user configuration, or null; modules get it
# as fleetUsersDir, for the homes the system builds. extraModules go to every
# host, as lib.mkFleet's hostBranches does.
{
  inputs,
  usersDir ? null,
  extraModules ? [ ],
}:
let
  lib = inputs.nixpkgs.lib;
  flakeLib = import ./flakeLib.nix { inherit lib; };
  channels = import ./channels.nix { inherit inputs; };

  # The host's default.nix as plain values, read before the host is evaluated:
  # mkHost needs the host's platform and branch to know how to build it, so
  # both must be plain values in default.nix itself.
  rawHostOf =
    hostDir:
    let
      hostFile = import (hostDir + "/default.nix");
    in
    if builtins.isFunction hostFile then
      hostFile {
        config = { };
        pkgs = { };
        lib = lib;
      }
    else
      hostFile;

  # The host's branch, by conf.host.channel, and that branch's inputs.
  channelOf =
    { hostName, hostDir }:
    let
      name = (rawHostOf hostDir).conf.host.channel or "stable";
    in
    {
      inherit name;
      inputs =
        channels.${name}
          or (throw "hosts/${hostName}: conf.host.channel must be \"stable\" or \"unstable\", not \"${name}\".");
    };

  # Every .nix file in the host directory is a module: default.nix,
  # hardware-configuration.nix, disko-config.nix, network.nix and whatever else
  # a host keeps there. default.nix never has to import its siblings.
  hostModulesOf =
    hostDir:
    let
      entries = builtins.readDir hostDir;
    in
    map (f: hostDir + "/${f}") (
      builtins.filter (f: entries.${f} == "regular" && lib.hasSuffix ".nix" f) (
        builtins.attrNames entries
      )
    );

  # The hosts/ directory name and conf.host.name must match: both
  # `nixos-rebuild switch` (resolving #$(hostname)) and the <user>@<host-dir>
  # home configuration keys depend on it.
  hostIdentity = hostName: { config, ... }: {
    assertions = [
      {
        assertion = config.conf.host.name == hostName;
        message =
          "hosts/${hostName} declares conf.host.name = \"${config.conf.host.name}\"."
          + " The host directory name and conf.host.name must be identical:"
          + " `nixos-rebuild switch` resolves #$(hostname) and home"
          + " configurations are keyed <user>@${hostName}."
          + " Either rename the directory to hosts/${config.conf.host.name}"
          + " or set conf.host.name = \"${hostName}\".";
      }
    ];
  };

  # mkHost took the host's inputs from the conf.host.channel it read in
  # default.nix. The evaluated value must be the same, or the host would be
  # built on the other branch without a word.
  hostChannel = hostName: channel: { config, ... }: {
    assertions = [
      {
        assertion = config.conf.host.channel == channel;
        message =
          "hosts/${hostName}: conf.host.channel is \"${config.conf.host.channel}\","
          + " but lib/mkHost.nix read \"${channel}\" in default.nix and built the host on that branch."
          + " Set conf.host.channel in the host's default.nix as a plain value:"
          + " not in another file, and not inside mkIf or mkMerge.";
      }
    ];
  };

  # Home Manager is wired in here for organisation-managed homes. Users with
  # conf.users.accounts.<name>.selfManagedHome are excluded and get a published
  # homeConfigurations entry instead.
  commonModulesFor =
    { hostName, hostDir }:
    hostModulesOf hostDir
    ++ [
      (hostIdentity hostName)
      (hostChannel hostName (channelOf { inherit hostName hostDir; }).name)
      ../modules/conf
      ../modules/common
      ../modules/user/home-manager.nix
    ]
    ++ extraModules;

  # The module list and specialArgs of a Linux host, split out of mkHost so a
  # NixOS VM test can build a node from a host directory.
  modulesFor =
    args:
    let
      pick = (channelOf args).inputs;
    in
    {
      modules = commonModulesFor args ++ [
        ({ config, ... }: {
          # From conf.host.stateVersion, as a default: a machine brought in
          # with its own configuration keeps the system.stateVersion it sets.
          system.stateVersion = lib.mkDefault config.conf.host.stateVersion;
          conf.platform = "nixos";
        })
        ../modules/linux
        pick.home-manager.nixosModules.home-manager
        inputs.disko.nixosModules.disko
        inputs.sops-nix.nixosModules.sops
        inputs.dms.nixosModules.dank-material-shell
      ];
      specialArgs = {
        inherit inputs flakeLib;
        fleetUsersDir = usersDir;
      };
    };

  mkHost =
    { hostName, hostDir }:
    let
      rawHost = rawHostOf hostDir;
      pick = (channelOf { inherit hostName hostDir; }).inputs;
      system = rawHost.nixpkgs.hostPlatform;
      sysElaborate = lib.systems.elaborate system;
      isLinux = sysElaborate.isLinux;
      isDarwin = sysElaborate.isDarwin;
    in
    if isLinux then
      pick.nixpkgs.lib.nixosSystem (modulesFor {
        inherit hostName hostDir;
      })
    else if isDarwin then
      pick.nix-darwin.lib.darwinSystem {
        modules = commonModulesFor { inherit hostName hostDir; } ++ [
          { conf.platform = "darwin"; }
          ../modules/darwin
          pick.home-manager.darwinModules.home-manager
          inputs.sops-nix.darwinModules.sops
        ];
        specialArgs = {
          inherit inputs flakeLib;
          fleetUsersDir = usersDir;
        };
      }
    else
      builtins.throw "mkHost: unsupported system '${system}' for host '${hostName}'";
in
{
  inherit modulesFor;
  __functor = self: mkHost;
}
