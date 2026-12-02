{ ... }: {
  # store.nix (services.fleetmgr-store) is not imported here: only the store
  # machine imports it, as the flake's nixosModules.fleetmgr-store.
  imports = [
    ./sync.nix
    ./delivery.nix
    ./support.nix
    ./home-drift.nix
    ./bootstrap.nix
    ./secrets-sync.nix
    ./sync-status.nix
    ./sync-now.nix
    ./safe-directory.nix
    ./personal.nix
    ./logout.nix
  ];
}
