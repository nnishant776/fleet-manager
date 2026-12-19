{
  config,
  lib,
  inputs,
  ...
}:
let
  oci = import ../../../lib/delivery-oci.nix;
in
{
  imports = [
    (lib.mkRemovedOptionModule [ "conf" "fleet" "repo" "deployKeySecret" ] ''
      A host now fetches an SSH conf.fleet.repo.url with its own configuration
      key, which it makes with its identity; no key goes into its secrets.
    '')
  ];

  options.conf.fleet = {
    repo = {
      url = lib.mkOption {
        type = lib.types.nullOr lib.types.str;
        default = null;
        example = "https://github.com/org/fleet-manager.git";
        description = ''
          Git remote this machine's configuration is deployed from.
          `os-install` clones it to `conf.fleet.localPath` and `autoUpdate`
          syncs from it. `null` means the machine has no upstream, in which case
          the checkout is left empty and automatic updates stay off.

          An `https://` address is fetched with no key, for a public
          repository. An SSH address (`git@host:org/repo.git` or `ssh://…`),
          for a private one, is fetched with the host's own configuration key,
          `<conf.secrets.statePath>/config_deploy_key`, which the host makes with
          the rest of its identity, so it needs `conf.secrets.repo.url`. Its
          enrollment file lists the public half; register that read-only on
          the repository. A host that takes deliveries (`delivery.url`) does
          not fetch this address and has no such key.
        '';
      };
      ref = lib.mkOption {
        type = lib.types.str;
        default = "main";
        description = ''
          Branch or tag to track. Point a canary group of machines at one ref
          and the rest at another to stage a rollout.
        '';
      };
    };

    delivery = {
      url = lib.mkOption {
        type = lib.types.nullOr lib.types.str;
        default = null;
        example = "oci://ghcr.io/example-org/fleet-delivery";
        description = ''
          The registry this host takes its configuration and secrets from: an
          OCI registry's repository, `oci://<registry>/<repository>`, where
          its file is tagged with its `id`. `null`, the default, keeps the
          host on the forge: it fetches `conf.fleet.repo.url` and
          `conf.secrets.repo.url` with its deploy keys.

          Set, the host fetches only from the registry: one file, encrypted to
          its bundle key, holding its branches and a manifest the
          maintainer signed for it. It checks the manifest before it takes
          anything, then syncs as before. It needs no deploy keys: its
          identity is made without them, and a host that has them from the
          forge loses them once `fleetmgr host enroll` has shown that it
          takes its deliveries.
          Unsetting this moves the host back to the forge, which needs its
          deploy keys made and registered first: `fleetmgr host enroll
          <host> --forge` does both. Needs `id`,
          `conf.secrets.repo.url` (the identity) and `conf.fleet.repo.url`
          (still where the configuration lives, and what the host's records
          name). NixOS only.
        '';
      };
      id = lib.mkOption {
        type = lib.types.nullOr lib.types.str;
        default = null;
        example = "0123456789abcdef0123456789abcdef";
        description = ''
          The host's id at the registry, 32 hexadecimal digits, made when the
          host is set up: at a registry, its tag. Required when `url` is set.
          In an inventory whose `lib.mkFleet` sets `deliveryUrl`, a host with
          an id takes that registry as its `url`, unless it sets its own.
        '';
      };
      blobHosts = lib.mkOption {
        type = lib.types.listOf (lib.types.strMatching oci.registry);
        default = oci.blobHostsFor config.conf.fleet.delivery.url;
        defaultText = lib.literalMD ''
          `[ "pkg-containers.githubusercontent.com" ]` when `url`'s registry
          is `ghcr.io`, `[ ]` otherwise (`lib/delivery-oci.nix`)
        '';
        example = [ "blobs.example.org" ];
        description = ''
          For an `oci://` `url`: the hosts, each with an optional port, the
          registry may send the host's file on to with a redirect. The host
          follows one redirect, to `https://` on one of these, and sends no
          token there; any other it refuses. The default is the same list
          the installer takes the first file with, which has no host
          configuration yet.
        '';
      };
      windowDays = lib.mkOption {
        type = lib.types.ints.positive;
        default = 14;
        description = ''
          The fleet's manifest window, in days: how long a signed manifest
          stays good. A host refuses a manifest whose end is more than twice
          this after it was signed.
        '';
      };
      maxBytes = lib.mkOption {
        type = lib.types.ints.positive;
        default = 33554432;
        description = "The largest file the host downloads from the registry, in bytes.";
      };
    };

    forge.sshHostKeys = lib.mkOption {
      type = lib.types.nullOr lib.types.lines;
      default = (import ../../../lib/forge-host-keys.nix { }).github;
      defaultText = lib.literalMD "GitHub's published keys, from `lib/forge-host-keys.nix`";
      example = "forge.example.org ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAA…";
      description = ''
        The forge's SSH host keys, as a known_hosts file has them: host, key
        type, key, one per line. Every fetch over SSH from the forge, of the
        configuration and of the secrets, is checked against them, and the
        host offers ssh only the key types listed, so one in the middle
        cannot offer another. `null` pins none: the key the forge shows the
        first time is taken, and held to after that.

        The fleet's `forge.sshHostKeys` in `lib.mkFleet` sets this for every
        host.
      '';
    };

    localPath = lib.mkOption {
      type = lib.types.str;
      default = "/etc/nixos";
      description = ''
        Where the configuration checkout lives on the machine. The default is
        where `nixos-rebuild` looks when given no flake, so leaving it alone
        means a bare `nixos-rebuild switch` works.

        It is a git checkout rather than a copy, so `git -C <path> rev-parse
        HEAD` states which revision the machine should be running. On NixOS
        it is trusted in /etc/gitconfig (`safe.directory`), so every account
        can use it although root owns it.
      '';
    };

    revision = lib.mkOption {
      type = lib.types.str;
      default = inputs.self.rev or inputs.self.dirtyRev or "unknown";
      defaultText = lib.literalExpression ''inputs.self.rev or inputs.self.dirtyRev or "unknown"'';
      description = ''
        The commit this system is built from, which /etc/org/revision and
        each home's `org/revision` record: the flake's commit, that commit
        with `-dirty` after it when the tree had uncommitted changes, or
        `unknown` when there is no git. The first-boot clone checks out a
        commit, and leaves the checkout at the tip for anything else.

        Leave it alone on a real machine. The VM tests set a constant, so
        that a commit that changes nothing a test builds leaves the test as
        it was, and its result comes from the cache.
      '';
    };

    signing.allowedSignersFile = lib.mkOption {
      type = lib.types.nullOr lib.types.path;
      default = null;
      example = lib.literalExpression "../../fleet/allowed_signers";
      description = ''
        SSH allowed-signers file (`<principal> <key-type> <key>` per line) that
        every commit fetched on `repo.ref` must be signed by. Required when
        `repo.url` is set: the sync verifies `FETCH_HEAD` against it before
        anything is built, so a compromised remote cannot push configuration
        to the fleet. Public keys only; the file is copied into the store.
      '';
    };

    support = {
      enable = lib.mkOption {
        type = lib.types.nullOr lib.types.bool;
        default = null;
        description = ''
          Create an account for the maintainer to reach this host with, so no
          per-host secret is needed for support.

          `null` means on when `conf.secrets.repo.url` is set and off when it
          is not. Set `true` to create the account on a host that has not opted
          in to secrets. NixOS only: no Darwin host gets the account yet.
        '';
      };
      user = lib.mkOption {
        type = lib.types.str;
        default = "support";
        description = "Name of the support account.";
      };
      sshKeys = lib.mkOption {
        type = lib.types.listOf lib.types.str;
        default = [ ];
        description = ''
          The maintainer's public SSH keys, ideally a hardware-backed
          `sk-ssh-ed25519` key, on a host without `conf.secrets.repo.url`,
          where the account needs them when it is enabled. On a host with
          secrets they are a build error: support's keys go in its file there
          (`keysFromSecrets`). The account is privileged and has a sudo rule
          without a password, since its password is locked and the key is the
          authentication factor.
        '';
      };
      keysFromSecrets = lib.mkOption {
        type = lib.types.bool;
        default = false;
        description = ''
          Take the support account's keys from its file on this host's branch
          of the secrets repository (`users/<user>/<host>.yaml`,
          `authorized_keys`), the same way
          `conf.users.accounts.<name>.secrets.authorizedKeys` does, so the keys
          can change without a rebuild. Required on a host with
          `conf.secrets.repo.url` when support is enabled, and only possible
          there; `sshKeys` must then be empty.
        '';
      };
      consolePassword = lib.mkOption {
        type = lib.types.bool;
        default = false;
        description = ''
          Also take a password hash for the account from `hosts/<host>.yaml`
          (`support_password`), for console login when there is no network.
        '';
      };
    };

    autoUpdate = {
      enable = lib.mkOption {
        type = lib.types.nullOr lib.types.bool;
        default = null;
        description = ''
          Periodically sync `conf.fleet.repo` into `localPath` and rebuild from
          it.

          `null` means on when `conf.fleet.repo.url` is set and off when it is
          not, so a machine syncs by virtue of having been given a repository.
          Set `false` to opt a machine out while still pointing it at one.
          Setting `true` without a `repo.url` is an error.
        '';
      };
      rollbackOnFailure = lib.mkOption {
        type = lib.types.bool;
        default = true;
        description = ''
          If activating the new configuration fails, return the system to the
          generation it was running. On by default, so that a machine whose new
          generation breaks networking can still be reached and retried.

          A rolled-back machine no longer matches its checked-out revision until
          upstream is fixed, which is a condition worth reporting. Turn this off
          to leave a failed activation in place instead. A switch that leaves
          the support account unable to log in is rolled back either way.
        '';
      };
      dates = lib.mkOption {
        type = lib.types.nullOr lib.types.str;
        default = "04:00";
        example = null;
        description = ''
          systemd `OnCalendar` expression for the sync timer.

          `null` syncs by hand only: there is no timer, and the sync runs
          only when it is started, by `fleetmgr host sync` or
          `fleetmgr inventory publish --sync` on the maintainer's machine, or
          `fleetmgr-sync-now` on the host. Each run checks and builds what it
          takes as a timed run does. Unlike `enable = false`, which removes
          the sync, this keeps it. What runs at each sync, such as the repair
          of the support account, waits for the next one, and
          `fleetmgr host check` reports the host as synced by hand rather
          than its timer as stopped.
        '';
      };
      randomizedDelaySec = lib.mkOption {
        type = lib.types.int;
        default = 1800;
        description = "Jitter added to each run so that a fleet does not hit the binary cache simultaneously.";
      };
      allowReboot = lib.mkOption {
        type = lib.types.bool;
        default = false;
        description = ''
          Reboot after a switch when the new kernel or initrd differs from the
          running one. Off by default, since the new userspace is active either
          way and an unattended reboot is rarely wanted on a workstation.
        '';
      };
      resetLocalChanges = lib.mkOption {
        type = lib.types.bool;
        default = true;
        description = ''
          Hard-reset `localPath` to the tracked ref before building, discarding
          any local edits. On by default, so that the checked-out revision
          always describes the machine. With it off, a machine that has
          diverged stops converging instead.
        '';
      };
    };

    personal = {
      enable = lib.mkOption {
        type = lib.types.bool;
        default = false;
        description = ''
          A host handed out to one person. At first boot the console asks for a
          username, a name and a password and creates that account; nobody has
          to set it up beforehand. The owner manages their own account and
          their network (Wi-Fi through NetworkManager, its passwords kept on the
          machine), not the host's secrets. The maintainer keeps updating the
          system, through signed commits as on any fleet host, and keeps the
          support account.

          What it gives up: accounts become mutable on this host
          (`users.mutableUsers`), so a password declared in the configuration
          applies only when an account is created, and an account made by hand
          stays. The owner's account is not in the inventory until the
          maintainer adopts it. Needs `conf.networking.backend =
          "networkmanager"`. NixOS only.
        '';
      };
      ownerPrivileged = lib.mkOption {
        type = lib.types.bool;
        default = true;
        description = ''
          Make the owner an administrator: the account can use sudo and change
          the network freely. It then has root and can change anything on the
          machine, support access included, which every sync repairs. With
          `false` the owner gets an ordinary account that can only join and
          switch networks, as an unprivileged `conf.users` account does.
        '';
      };
    };

    killUserProcesses = lib.mkOption {
      type = lib.types.nullOr lib.types.bool;
      default = null;
      description = ''
        End what an account leaves running when it logs out: logind stops
        every process of a session when the session ends, tmux, screen and
        `nohup` included. Root's and the support account's sessions are left
        alone, so maintenance survives a dropped connection.

        It also keeps an account from getting around that with lingering,
        which keeps its systemd, and anything started under it, running with
        no session: only an administrator (`wheel`) can turn lingering on for
        themselves, and for another account with sudo. Lingering a
        configuration declares (`users.users.<name>.linger`) still applies.

        `null` means on for a host the fleet manages (`conf.fleet.repo.url` is
        set), except a personal one (`conf.fleet.personal`), whose owner
        decides about their own sessions. NixOS only.
      '';
    };

    logs.lokiUrl = lib.mkOption {
      type = lib.types.nullOr lib.types.str;
      default = null;
      example = "http://loki.lan:3100/loki/api/v1/push";
      description = ''
        Push URL of a Loki that collects the fleet's logs. When set, Grafana
        Alloy sends the journal there, audit records included, labelled with
        the host, the unit, the priority and the transport (`audit` for the
        audit records). `null` sends nothing.
      '';
    };
  };
}
