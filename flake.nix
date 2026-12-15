{
  description = "Multi-platform NixOS / Darwin configuration flake";

  inputs = {
    nixpkgs.url = "github:nixos/nixpkgs?ref=nixos-26.11";
    nixpkgs-unstable.url = "github:nixos/nixpkgs?ref=nixos-unstable";

    nix-darwin = {
      url = "github:nix-darwin/nix-darwin/nix-darwin-26.11";
      inputs.nixpkgs.follows = "nixpkgs";
    };

    # Hosts on the unstable branch take nix-darwin and Home Manager from their
    # master branches: a release branch works only with its own nixpkgs release.
    nix-darwin-unstable = {
      url = "github:nix-darwin/nix-darwin";
      inputs.nixpkgs.follows = "nixpkgs-unstable";
    };
    home-manager-unstable = {
      url = "github:nix-community/home-manager";
      inputs.nixpkgs.follows = "nixpkgs-unstable";
    };

    # Follows ours: its own nixpkgs only unpacks the fonts, and was a whole
    # second, months-old nixpkgs in the lock.
    apple-fonts = {
      url = "github:Lyndeno/apple-fonts.nix";
      inputs.nixpkgs.follows = "nixpkgs";
    };

    home-manager = {
      url = "github:nix-community/home-manager/release-26.11";
      inputs.nixpkgs.follows = "nixpkgs";
    };

    disko = {
      url = "github:nix-community/disko";
      inputs.nixpkgs.follows = "nixpkgs";
    };

    sops-nix = {
      url = "github:Mic92/sops-nix";
      inputs.nixpkgs.follows = "nixpkgs";
    };

    # Raspberry Pi board support, for the rpi-image app and the Pi hosts
    # (hosts/pi-gw). Deliberately not following this flake's nixpkgs, so its
    # vendor kernel matches its binary cache; fetched only when one of them is
    # evaluated.
    nixos-raspberrypi.url = "github:nvmd/nixos-raspberrypi";

    # Declarative VMs (microvm.nix); the host module is imported by hosts/pi-gw/guests.nix.
    microvm = {
      url = "github:microvm-nix/microvm.nix";
      inputs.nixpkgs.follows = "nixpkgs";
    };

    caelestia-shell = {
      url = "github:caelestia-dots/shell";
      inputs.nixpkgs.follows = "nixpkgs";
    };

    dms = {
      url = "github:nnishant776/dux-shell/stable";
      inputs.nixpkgs.follows = "nixpkgs";
    };
  };

  outputs =
    inputs@{ self, nixpkgs, ... }:
    let
      lib = nixpkgs.lib;
      # The library a private fleet builds on: lib.mkFleet (lib/mkFleet.nix).
      mkFleet = import ./lib/mkFleet.nix { inherit inputs; };

      # This repository's own fleet, the example and test hosts under hosts/,
      # built exactly as a private fleet's hosts are.
      ownFleet = mkFleet {
        inherit self;
        hosts = ./hosts;
        users = ./users;
        libraryApps = true;
      };
      inherit (ownFleet)
        nixosConfigurations
        darwinConfigurations
        homeConfigurations
        apps
        ;

      # One set of packages per system any host uses, as for the apps.
      systems = builtins.attrNames apps;

      # fleetmgr, the guided tool (tools/fleetmgr): `fleetmgr` brings the tools it runs,
      # `fleetmgr-static` is the bare static binary for machines without Nix.
      packages = lib.genAttrs systems (
        system:
        let
          fleetmgr = nixpkgs.legacyPackages.${system}.callPackage ./tools/fleetmgr/package.nix { };
        in
        {
          inherit fleetmgr;
          fleetmgr-static = fleetmgr.static;
          # The delivery hosts' store (modules/linux/fleet/store.nix runs it).
          fleetmgr-store =
            nixpkgs.legacyPackages.${system}.callPackage ./tools/fleetmgr/store-package.nix
              { };
          default = fleetmgr;
          # For fleetmgr host enroll to make a host's identity before the host runs a
          # fleet configuration, from a commit checked on the maintainer's machine.
          fleetmgr-secrets-sync =
            (import ./lib/secrets-sync.nix { pkgs = nixpkgs.legacyPackages.${system}; }).sync;
        }
      );

      checks.x86_64-linux = {
        # Every .nix file is as nixfmt lays it out, but fleetmgr's test
        # fixtures (testdata), which keep the shapes they test. Only the .nix
        # files go in, so a change to anything else leaves the check cached.
        nixfmt =
          nixpkgs.legacyPackages.x86_64-linux.runCommand "nixfmt"
            {
              nativeBuildInputs = [ nixpkgs.legacyPackages.x86_64-linux.nixfmt ];
            }
            ''
              cd ${
                lib.fileset.toSource {
                  root = ./.;
                  fileset = lib.fileset.fileFilter (f: f.hasExt "nix") ./.;
                }
              }
              find . -name '*.nix' -not -path '*/testdata/*' -print0 | xargs -0 nixfmt --check
              touch $out
            '';
        # lib/rawHost.nix: a host's platform and branch, from default.nix or conf.nix.
        lib-raw-host = import ./tests/lib/raw-host.nix { pkgs = nixpkgs.legacyPackages.x86_64-linux; };
        # Builds fleetmgr, which runs its unit tests.
        fleetmgr = self.packages.x86_64-linux.fleetmgr;
        # Builds fleetmgr-store, which runs its unit tests.
        fleetmgr-store = self.packages.x86_64-linux.fleetmgr-store;
        # The runbooks and the book in docs/ are what fleetmgr docs writes, and every link leads somewhere.
        docs =
          nixpkgs.legacyPackages.x86_64-linux.runCommand "docs"
            {
              nativeBuildInputs = [ self.packages.x86_64-linux.fleetmgr ];
            }
            ''
              cp -r ${self} src
              chmod -R u+w src
              cd src
              fleetmgr docs --check --out tools/fleetmgr/runbooks --guide docs
              touch $out
            '';
        # fleetmgr secrets, command by command, on a scratch repository.
        fleetmgr-secrets-e2e = import ./tests/fleet/secrets-e2e.nix {
          pkgs = nixpkgs.legacyPackages.x86_64-linux;
          fleetmgr = self.packages.x86_64-linux.fleetmgr;
        };
        inventory-import = import ./tests/fleet/import.nix {
          pkgs = nixpkgs.legacyPackages.x86_64-linux;
          fleetmgr = self.packages.x86_64-linux.fleetmgr;
        };
        fleet-host-new = import ./tests/fleet/host-new.nix {
          pkgs = nixpkgs.legacyPackages.x86_64-linux;
          fleetmgr = self.packages.x86_64-linux.fleetmgr;
          secretsSync = self.packages.x86_64-linux.fleetmgr-secrets-sync;
        };
        inventory-publish = import ./tests/fleet/publish.nix {
          pkgs = nixpkgs.legacyPackages.x86_64-linux;
          fleetmgr = self.packages.x86_64-linux.fleetmgr;
        };
        # fleetmgr deliver and publish, end to end, against a stand-in for the store.
        fleet-deliver = import ./tests/fleet/deliver.nix {
          pkgs = nixpkgs.legacyPackages.x86_64-linux;
          fleetmgr = self.packages.x86_64-linux.fleetmgr;
        };
        secrets-sync = import ./tests/secrets/vm-test.nix {
          inherit inputs self;
          pkgs = nixpkgs.legacyPackages.x86_64-linux;
        };
        pi-gw-vm-users = import ./tests/pi-gw/vm-users.nix {
          inherit inputs;
          pkgs = nixpkgs.legacyPackages.x86_64-linux;
        };
        rpi-image-config = import ./tests/rpi-image/config.nix {
          inherit inputs;
          pkgs = nixpkgs.legacyPackages.x86_64-linux;
        };
        rpi-image-firstboot = import ./tests/rpi-image/firstboot.nix { inherit inputs; };
        networking-networkd = import ./tests/networking/networkd.nix {
          inherit inputs;
          pkgs = nixpkgs.legacyPackages.x86_64-linux;
        };
        networking-hotspot = import ./tests/networking/hotspot.nix {
          inherit inputs;
          pkgs = nixpkgs.legacyPackages.x86_64-linux;
        };
        networking-forwarding = import ./tests/networking/forwarding.nix {
          inherit inputs;
          pkgs = nixpkgs.legacyPackages.x86_64-linux;
        };
        networking-names = import ./tests/networking/names.nix {
          inherit inputs;
          pkgs = nixpkgs.legacyPackages.x86_64-linux;
        };
        users-ssh-key-sudo = import ./tests/users/ssh-key-sudo.nix {
          inherit inputs;
          pkgs = nixpkgs.legacyPackages.x86_64-linux;
        };
        fleet-safe-directory = import ./tests/fleet/safe-directory.nix {
          inherit inputs;
          pkgs = nixpkgs.legacyPackages.x86_64-linux;
        };
        fleet-logout = import ./tests/fleet/logout.nix {
          inherit inputs;
          pkgs = nixpkgs.legacyPackages.x86_64-linux;
        };
        # fleetmgr-store behind a stand-in for cloudflared, with a stand-in for
        # GitHub's OIDC issuer: the plan's cases for the store, and its sandbox.
        fleet-store = import ./tests/fleet/store.nix {
          pkgs = nixpkgs.legacyPackages.x86_64-linux;
        };
        boot-uboot = import ./tests/boot/uboot.nix {
          inherit inputs;
          pkgs = nixpkgs.legacyPackages.x86_64-linux;
        };
        secrets-user-owner-only = import ./tests/secrets/user-secrets.nix {
          inherit inputs;
          pkgs = nixpkgs.legacyPackages.x86_64-linux;
        };
        fleet-enroll = import ./tests/fleet/enroll.nix {
          inherit inputs self;
          pkgs = nixpkgs.legacyPackages.x86_64-linux;
        };
        # fleetmgr host rekey moves a host enrolled with a classic key to a
        # post-quantum one over SSH, and secrets user-remove refuses a file in use.
        fleet-host-rekey = import ./tests/fleet/rekey.nix {
          inherit inputs self;
          pkgs = nixpkgs.legacyPackages.x86_64-linux;
        };
        # fleetmgr support-key add and remove on a host that takes support's
        # keys from its secrets, with a post-quantum key, checking which key
        # each login got in with.
        fleet-support-keys = import ./tests/fleet/support-keys.nix {
          inherit inputs self;
          pkgs = nixpkgs.legacyPackages.x86_64-linux;
        };
        # fleetmgr signing-key add, use and remove, with a post-quantum key,
        # on a host that checks each commit against the list of the
        # configuration it runs.
        fleet-signing-keys = import ./tests/fleet/signing-keys.nix {
          inherit inputs self;
          pkgs = nixpkgs.legacyPackages.x86_64-linux;
        };
        fleetmgr-sync-status = import ./tests/fleet/sync-status.nix {
          inherit inputs;
          pkgs = nixpkgs.legacyPackages.x86_64-linux;
        };
        # A host that takes its configuration and secrets from the store, and
        # every kind of file it must refuse.
        fleet-delivery = import ./tests/fleet/delivery.nix {
          inherit inputs;
          pkgs = nixpkgs.legacyPackages.x86_64-linux;
        };
        fleet-personal = import ./tests/fleet/personal.nix {
          inherit inputs;
          pkgs = nixpkgs.legacyPackages.x86_64-linux;
        };
        # The journal, audit records included, sent to Loki.
        fleet-logs = import ./tests/fleet/logs.nix {
          inherit inputs;
          pkgs = nixpkgs.legacyPackages.x86_64-linux;
        };
        # What fleetmgr host adopt writes for a machine, from the skeleton
        # (laptop1, and server1 for BIOS with GRUB) and with its configuration
        # copied (laptop2), evaluates
        # through mkHost; the Go tests keep the files what the generator writes.
        adopt-golden =
          let
            mk = import ./tests/lib/mkHost.nix { inherit inputs; };
            hosts = ./tools/fleetmgr/flows/testdata/adopt/config/hosts;
            drv =
              h:
              builtins.unsafeDiscardStringContext
                (mk {
                  hostName = h;
                  hostDir = hosts + "/${h}";
                }).config.system.build.toplevel.drvPath;
          in
          nixpkgs.legacyPackages.x86_64-linux.writeText "adopt-golden" (
            drv "laptop1" + "\n" + drv "laptop2" + "\n" + drv "server1" + "\n" + drv "desk1" + "\n"
          );
        # fleetmgr host adopt takes in a NixOS machine the inventory does not have.
        fleet-adopt-machine = import ./tests/fleet/adopt-machine.nix {
          inherit self inputs;
          pkgs = nixpkgs.legacyPackages.x86_64-linux;
        };
        # A host set up by fleetmgr host new is installed with os-install,
        # boots from its encrypted disk, and comes up as a fleet host.
        fleet-install = import ./tests/fleet/install.nix {
          inherit self inputs;
          pkgs = nixpkgs.legacyPackages.x86_64-linux;
        };
        # The same, for a host that takes its configuration from a store: the
        # installer takes its file from a registry (Distribution), checked
        # against the install line, and its first boot takes it as a sync does.
        fleet-install-delivery = import ./tests/fleet/install-delivery.nix {
          inherit self inputs;
          pkgs = nixpkgs.legacyPackages.x86_64-linux;
        };
        # conf.host.stateVersion sets the system's stateVersion and its homes',
        # and defaults to lib/state-version.nix. A system.stateVersion the host
        # sets directly wins, and its homes follow that.
        mkhost-state-version =
          let
            host = (import ./lib/mkHost.nix { inherit inputs; }) {
              hostName = "checkout";
              hostDir = ./tests/fleet/host;
            };
            declared = host.extendModules { modules = [ { conf.host.stateVersion = "25.11"; } ]; };
            own = host.extendModules { modules = [ { system.stateVersion = "24.11"; } ]; };
            both = h: [
              h.config.system.stateVersion
              h.config.home-manager.users.bob.home.stateVersion
            ];
          in
          assert
            both host == [
              "26.11"
              "26.11"
            ];
          assert
            both declared == [
              "25.11"
              "25.11"
            ];
          assert
            both own == [
              "24.11"
              "24.11"
            ];
          nixpkgs.legacyPackages.x86_64-linux.emptyFile;
        # A host builds on its own branch (conf.host.channel), with nixpkgs and
        # Home Manager both from it. Set anywhere but default.nix, the value
        # cannot reach mkHost, and the build stops. Noctalia is the host's own
        # pkgs.noctalia on either branch, so it brings no second package set.
        mkhost-channel =
          let
            mk = import ./lib/mkHost.nix { inherit inputs; };
            stable = mk {
              hostName = "checkout";
              hostDir = ./tests/fleet/host;
            };
            unstable = mk {
              hostName = "checkout";
              hostDir = ./tests/fleet/host-unstable;
            };
            release = h: h.config.system.nixos.release;
            hmFrom =
              h: input:
              lib.hasPrefix "${input}/" (builtins.head h.options.home-manager.useGlobalPkgs.declarations);
            moved = stable.extendModules { modules = [ { conf.host.channel = "unstable"; } ]; };
            stopped =
              h:
              builtins.any (a: !a.assertion && lib.hasInfix "lib/mkHost.nix read" a.message) h.config.assertions;
            noctaliaOn =
              h:
              let
                withShell = h.extendModules {
                  modules = [
                    {
                      conf.desktop = {
                        enable = true;
                        environments.hyprland = {
                          enable = true;
                          shell = "noctalia";
                        };
                      };
                    }
                  ];
                };
              in
              map (p: p.outPath) (
                builtins.filter (p: (p.pname or "") == "noctalia") withShell.config.environment.systemPackages
              );
          in
          assert release stable == inputs.nixpkgs.lib.trivial.release;
          assert release unstable == inputs.nixpkgs-unstable.lib.trivial.release;
          assert hmFrom stable inputs.home-manager;
          assert hmFrom unstable inputs.home-manager-unstable;
          assert !stopped stable && !stopped unstable;
          assert stopped moved;
          assert noctaliaOn stable == [ stable.pkgs.noctalia.outPath ];
          assert noctaliaOn unstable == [ unstable.pkgs.noctalia.outPath ];
          nixpkgs.legacyPackages.x86_64-linux.emptyFile;
        # The store machine is never a delivery host: services.fleetmgr-store
        # refuses a host with conf.fleet.delivery.url, and takes one without.
        store-not-a-delivery-host =
          let
            lib = nixpkgs.lib;
            host = (import ./lib/mkHost.nix { inherit inputs; }) {
              hostName = "checkout";
              hostDir = ./tests/fleet/host;
            };
            store = host.extendModules {
              modules = [
                ./modules/linux/fleet/store.nix
                {
                  services.fleetmgr-store = {
                    enable = true;
                    hostname = "store.example.org";
                    allowedSignersFile = ./tools/fleetmgr/flows/testdata/install/fleet/allowed_signers;
                  };
                }
              ];
            };
            delivering = store.extendModules {
              modules = [
                {
                  conf.fleet.delivery = {
                    url = "https://store.example.org";
                    id = "0123456789abcdef0123456789abcdef";
                  };
                }
              ];
            };
            refused =
              c:
              builtins.any (
                a:
                !a.assertion
                && lib.hasInfix "services.fleetmgr-store is on a host that takes its configuration from a store" a.message
              ) c.config.assertions;
          in
          assert !refused store;
          assert refused delivering;
          nixpkgs.legacyPackages.x86_64-linux.emptyFile;
      }
      # One `<host>-hotspot-ready` per host that has declared a hotspot but not
      # turned it on, so turning it on stays a one-line change.
      //
        lib.mapAttrs'
          (
            name: host:
            lib.nameValuePair "${name}-hotspot-ready" (
              import ./tests/networking/hotspot-ready.nix {
                inherit name host;
                pkgs = nixpkgs.legacyPackages.x86_64-linux;
              }
            )
          )
          (
            lib.filterAttrs (
              _: host: lib.any (h: !h.enable) (lib.attrValues host.config.conf.networking.wireless.hotspots)
            ) nixosConfigurations
          );
    in
    {
      inherit
        nixosConfigurations
        darwinConfigurations
        homeConfigurations
        apps
        packages
        checks
        ;
      # nix fmt: the nixfmt the nixfmt check and fleetmgr use.
      formatter = lib.genAttrs systems (system: nixpkgs.legacyPackages.${system}.nixfmt);
      # The store delivery hosts fetch their bundles from, for the machine that
      # runs it to import; no host gets it otherwise.
      nixosModules.fleetmgr-store = ./modules/linux/fleet/store.nix;
      lib = {
        inherit mkFleet;
        # GitHub's pinned SSH host keys (lib/forge-host-keys.nix), as text.
        forgeHostKeys = { inherit (import ./lib/forge-host-keys.nix) text algorithms; };
        # The system.stateVersion a host gets when its folder sets none (lib/state-version.nix).
        defaultStateVersion = import ./lib/state-version.nix;
      };
    };
}
