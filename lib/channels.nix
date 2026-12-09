# The inputs a host builds on, by its conf.host.channel. lib/mkHost.nix and
# lib/mkUser.nix take nixpkgs, Home Manager and nix-darwin from the same
# branch, since a release branch of the last two works only with its own
# nixpkgs release.
{ inputs }: {
  stable = { inherit (inputs) nixpkgs home-manager nix-darwin; };
  unstable = {
    nixpkgs = inputs.nixpkgs-unstable;
    home-manager = inputs.home-manager-unstable;
    nix-darwin = inputs.nix-darwin-unstable;
  };
}
