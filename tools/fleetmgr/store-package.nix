# fleetmgr-store, the delivery hosts' store (cmd/fleetmgr-store, internal/store;
# modules/linux/fleet/store.nix runs it). A binary of its own, built from its own
# files only, so it rebuilds when the store changes and not with the CLI, and it
# links the standard library and go-oidc, none of the CLI's dependencies. Its
# unit tests run ssh-keygen, as the service does.
{
  lib,
  buildGoModule,
  openssh,
  version ? "0.1.0",
}:
buildGoModule {
  pname = "fleetmgr-store";
  inherit version;
  src = lib.fileset.toSource {
    root = ./.;
    fileset = lib.fileset.unions [
      ./go.mod
      ./go.sum
      ./cmd/fleetmgr-store
      ./internal/store
    ];
  };
  vendorHash = "sha256-UlQMY+tt0f7B3JrYWDGGdcnm0SXZkh9wZNSn9YO750Q=";
  subPackages = [
    "cmd/fleetmgr-store"
    "internal/store"
  ];
  nativeCheckInputs = [ openssh ];
  env.CGO_ENABLED = "0";
  ldflags = [
    "-s"
    "-w"
  ];
  meta = {
    description = "The store delivery hosts fetch their encrypted bundles from";
    mainProgram = "fleetmgr-store";
  };
}
