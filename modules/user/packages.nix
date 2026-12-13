{ pkgs, lib, ... }: {
  home.packages =
    with pkgs;
    [
    ]
    ++ lib.optionals pkgs.stdenv.hostPlatform.isLinux [
    ]
    ++ lib.optionals pkgs.stdenv.hostPlatform.isDarwin [
    ];
}
