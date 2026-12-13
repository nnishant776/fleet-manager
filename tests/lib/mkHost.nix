# lib/mkHost.nix as the VM tests use it: every host built from the revision
# in ./revision.nix.
{ inputs }:
import ../../lib/mkHost.nix {
  inherit inputs;
  extraModules = [ ./revision.nix ];
}
