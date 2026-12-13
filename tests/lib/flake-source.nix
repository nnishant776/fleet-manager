# This flake's files that a host's configuration and the flake's outputs are
# built from, as one source: not the book, the README or the other tests, so
# that a change to those leaves the tests that copy the flake as they were.
{ lib }:
lib.fileset.toSource {
  root = ../..;
  fileset = lib.fileset.unions [
    ../../flake.nix
    ../../flake.lock
    ../../bootstrap
    ../../fleet
    ../../hosts
    ../../lib
    ../../modules
    ../../tools
    # The secrets-harness app, in lib/apps.
    ../../tests/secrets/harness.nix
  ];
}
