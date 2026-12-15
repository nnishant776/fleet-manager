{ ... }: {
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
