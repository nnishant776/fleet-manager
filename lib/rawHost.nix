# A host's platform and branch, read as plain values before the host is
# evaluated: lib/mkHost.nix needs both to know how to build it. Each comes
# from the host's default.nix or conf.nix, whichever sets it:
#   platform  nixpkgs.hostPlatform, or conf.host.platform
#   channel   conf.host.channel, "stable" when neither file sets it
# as a plain value, or one inside lib.mkDefault or lib.mkForce; not in another
# file, and not inside lib.mkIf or lib.mkMerge.
{ lib }:
hostName: hostDir:
let
  plainOf =
    file:
    let
      f = import file;
    in
    if builtins.isFunction f then
      f {
        config = { };
        pkgs = { };
        inherit lib;
      }
    else
      f;
  files = builtins.filter builtins.pathExists [
    (hostDir + "/default.nix")
    (hostDir + "/conf.nix")
  ];
  plains = map plainOf files;

  # lib.mkDefault and lib.mkForce wrap the value in a set; it is inside.
  unwrap = v: if builtins.isAttrs v && (v._type or null) == "override" then unwrap v.content else v;
  plainValue =
    what: v:
    let
      u = unwrap v;
    in
    if builtins.isAttrs u && u ? _type then
      throw "hosts/${hostName}: ${what} must be a plain value in default.nix or conf.nix, not inside lib.mkIf or lib.mkMerge: lib/mkHost.nix reads it before it evaluates the host."
    else
      u;
  firstOf =
    what: paths:
    let
      found = lib.concatMap (
        path: builtins.filter (v: v != null) (map (p: lib.attrByPath path null p) plains)
      ) paths;
    in
    if found == [ ] then null else plainValue what (builtins.head found);

  platform = firstOf "the platform" [
    [
      "nixpkgs"
      "hostPlatform"
    ]
    [
      "conf"
      "host"
      "platform"
    ]
  ];
  channel = firstOf "conf.host.channel" [
    [
      "conf"
      "host"
      "channel"
    ]
  ];
in
{
  platform =
    if platform == null then
      throw "hosts/${hostName}: no platform. Set conf.host.platform in its conf.nix (or nixpkgs.hostPlatform in its default.nix) as a plain value, such as \"x86_64-linux\"."
    else
      platform;
  channel = if channel == null then "stable" else channel;
}
