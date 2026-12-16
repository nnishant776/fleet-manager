# What the install test with delivery adds, beside install-vm.nix, to its
# host, so that desk1 reaches its registry once it runs from its own disk: the
# registry's name, acme.test, on the forge's address; the test CA nixpkgs ships,
# which signed the registry's certificate; and a clock that counts as
# synchronized, which a delivery host waits for before it decides anything:
# the test network has no time server, and the clock is the host machine's.
{
  forge,
  address,
  address6,
}:
{ pkgs, ... }:
{
  imports = [ (import ./install-vm.nix { inherit forge address address6; }) ];

  networking.hosts.${forge} = [ "acme.test" ];
  security.pki.certificateFiles = [ "${pkgs.path}/nixos/tests/common/acme/server/ca.cert.pem" ];
  systemd.services.systemd-time-wait-sync.serviceConfig.ExecStart = [
    ""
    "${pkgs.coreutils}/bin/true"
  ];
}
