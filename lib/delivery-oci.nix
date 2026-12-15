# What delivery through an OCI registry (conf.fleet.delivery.url =
# "oci://…") decides in one place, for everything that needs it: the
# module's assertion (modules/linux/fleet/delivery.nix), the default of
# conf.fleet.delivery.blobHosts (modules/conf/options/fleet.nix), and
# fleetmgr-delivery fetch (lib/delivery.nix), which takes the same default
# when it is given no --blob-hosts, as in the installer
# (lib/apps/os-install.nix), which fetches before it has the host's
# configuration. Pure: no packages.
rec {
  # oci://<registry>/<repository>: a lower-case registry host with an
  # optional port, then the repository's path components as OCI defines
  # them. POSIX extended expressions, for builtins.match, which matches them
  # whole, and for bash's =~, anchored with ^ and $.
  registry = "[a-z0-9]([a-z0-9-]*[a-z0-9])?([.][a-z0-9]([a-z0-9-]*[a-z0-9])?)*(:[0-9]{1,5})?";
  repository = "[a-z0-9]+([._-][a-z0-9]+)*(/[a-z0-9]+([._-][a-z0-9]+)*)*";
  urlPattern = "oci://${registry}/${repository}";

  # The hosts a registry sends its blobs to with a redirect, which a host
  # follows once, sending no token there: GHCR answers a blob with a 307 to
  # pkg-containers.githubusercontent.com. A registry not listed here sends
  # none, as Distribution with its own storage does.
  blobHostsByRegistry = {
    "ghcr.io" = [ "pkg-containers.githubusercontent.com" ];
  };

  # blobHostsFor URL: the default for a delivery URL, its registry's list
  # above; none for any other URL.
  blobHostsFor =
    url:
    let
      m = if builtins.isString url then builtins.match "oci://([^/]+)/.*" url else null;
    in
    if m == null then [ ] else blobHostsByRegistry.${builtins.head m} or [ ];
}
