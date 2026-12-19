# The forge's SSH host keys, for every fetch a fleet machine makes over SSH:
# its configuration (modules/linux/fleet/config-fetch.nix), its secrets
# (lib/secrets-sync.nix) and the install's clone (lib/apps/os-install.nix).
# Without them a machine trusts whatever key it first sees for the forge, so a
# machine in the middle at that moment, at an install say, would be trusted
# from then on.
#
# text is the keys as a known_hosts file has them, one per line: host, key
# type, key. By default it is GitHub's (github, below). A fleet on another
# forge declares that forge's in lib.mkFleet (forge.sshHostKeys), and its hosts
# get them as conf.fleet.forge.sshHostKeys. null pins nothing: the key is
# learned on first use, and held to after that.
#
# GitHub's are its published ones: the ssh_keys of https://api.github.com/meta,
# as of 2026-10-21. If GitHub ever changes them, fetches from it stop, as they
# do today on a host that has learned the old key, until this file is updated.
let
  github = ''
    github.com ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIOMqqnkVzrm0SdG6UOoqKLsabgH5C9okWi0dh2l9GKJl
    github.com ecdsa-sha2-nistp256 AAAAE2VjZHNhLXNoYTItbmlzdHAyNTYAAAAIbmlzdHAyNTYAAABBBEmKSENjQEezOmxkZMy7opKgwFB9nkt5YRrYMjNuG5N87uRgg6CLrbo5wAdT/y6v0mKV0U2w0WZ2YB/++Tpockg=
    github.com ssh-rsa AAAAB3NzaC1yc2EAAAADAQABAAABgQCj7ndNxQowgcQnjshcLrqPEiiphnt+VTTvDP6mHBL9j1aNUkY4Ue1gvwnGLVlOhGeYrnZaMgRK6+PKCUXaDbC7qtbW8gIkhL7aGCsOr/C56SJMy/BCZfxd1nWzAOxSDPgVsmerOBYfNqltV9/hWCqBywINIR+5dIg6JTJ72pcEpEjcYgXkE2YEFXV1JHnsKgbLWNlhScqb2UmyRkQyytRLtL+38TGxkxCflmO+5Z8CSSNY7GidjMIZ7Q4zMjA2n1nGrlTDkzwDCsw+wqFPGQA179cnfGWOWRVruj16z6XyvxvjJwbz0wQZ75XK5tKSb7FNyeIEs4TT4jk+S4dhPeAUC5y+bDYirYgM4GC7uEnztnZyaVWQ7B381AK4Qdrwt51ZqExKbQpTUNn+EjqoTwvqNj4kqx5QUCI0ThS/YkOxJCXmPUWZbhjpCg56i+2aB6CmK2JGhn57K5mj0MNdBXA4/WnwH6XoPWJzK5Nyu2zB3nAZp+S5hpQs+p1vN1/wsjk=
  '';

  fields = s: builtins.filter (f: builtins.isString f && f != "") (builtins.split "[ \t]+" s);

  # The algorithms ssh may take a key of the type as: an RSA key signs with
  # SHA-2 only.
  algorithmsOf =
    type:
    if type == "ssh-rsa" then
      [
        "rsa-sha2-512"
        "rsa-sha2-256"
      ]
    else
      [ type ];

  unique = builtins.foldl' (seen: a: if builtins.elem a seen then seen else seen ++ [ a ]) [ ];
in
{
  text ? github,
}:
let
  lines = builtins.filter (
    l:
    builtins.isString l && fields l != [ ] && builtins.substring 0 1 (builtins.head (fields l)) != "#"
  ) (builtins.split "\n" text);
  typeOf =
    line:
    let
      f = fields line;
    in
    if builtins.length f < 3 then
      throw "forge.sshHostKeys: '${line}' is not a known_hosts line: host, key type, key"
    else if builtins.substring 0 1 (builtins.head f) == "@" then
      throw "forge.sshHostKeys: '${line}' has a marker; only plain host keys are pinned"
    else
      builtins.elemAt f 1;
  algorithms = builtins.concatStringsSep "," (
    unique (builtins.concatMap (l: algorithmsOf (typeOf l)) lines)
  );
  knownHosts = builtins.toFile "forge-known-hosts" text;
in
if text == null then
  {
    text = "";
    algorithms = "";
    options = "";
    inherit github;
  }
else if lines == [ ] then
  throw "forge.sshHostKeys has no keys; null pins none"
else
  {
    inherit text algorithms github;
    # Options for ssh, before UserKnownHostsFile and StrictHostKeyChecking=
    # accept-new. ssh checks a host against both files. accept-new takes a key
    # of a type the files have no entry of for that host as new, and the server
    # chooses what it offers, so only the types the forge has keys of are
    # allowed: one in the middle cannot offer another.
    options = "-o GlobalKnownHostsFile=${knownHosts} -o HostKeyAlgorithms=${algorithms}";
  }
