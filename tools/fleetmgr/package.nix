# fleetmgr, the guided command-line tool (tools/fleetmgr). Two packages:
#   static  the bare binary, built without cgo, so it is fully static on Linux
#           and needs only the system on macOS; for machines without Nix.
#   (main)  that binary wrapped with every tool it runs on its PATH, so it works
#           on any machine with Nix. nix itself is left to the machine, whose
#           daemon it has to talk to.
# The version is fixed here and the source is only tools/fleetmgr, so a host that
# installs fleetmgr rebuilds it when fleetmgr changes, not on every commit.
{
  lib,
  buildGoModule,
  makeWrapper,
  symlinkJoin,
  git,
  openssh,
  sops,
  age,
  mkpasswd,
  gh,
  nixfmt,
  libfido2,
  nix,
  version ? "0.1.0",
}:
let
  static = buildGoModule {
    pname = "fleetmgr-static";
    inherit version;
    src = lib.fileset.toSource {
      root = ./.;
      # runbooks for the test that they are current. internal/store is
      # fleetmgr-store's (cmd/fleetmgr-store), which the CLI does not use.
      fileset = lib.fileset.unions [
        ./go.mod
        ./go.sum
        ./main.go
        ./flows
        ./runbooks
        (lib.fileset.difference ./internal ./internal/store)
      ];
    };
    vendorHash = "sha256-r31Xqg/ER75nAFH1uVXya/ukuHOzZtP+Cd+KqG9GpgE=";
    # The setup test runs git against a temporary repository, the delivery
    # tests sign with ssh-keygen and encrypt with age, and the Nix editing
    # tests check every file with Nix's own parser and nixfmt.
    nativeCheckInputs = [
      git
      openssh
      age
      nix
      nixfmt
    ];
    preCheck = ''
      export HOME=$TMPDIR NIX_STATE_DIR=$TMPDIR/nix-state
    '';
    env.CGO_ENABLED = "0";
    # Only the Nix grammar of the parser (internal/nixedit) is built in.
    tags = [
      "grammar_subset"
      "grammar_subset_nix"
    ];
    ldflags = [
      "-s"
      "-w"
      "-X main.version=${version}"
    ];
    meta = {
      description = "Guided procedures for this fleet: hosts, secrets, users and keys";
      mainProgram = "fleetmgr";
    };
  };

  # Everything a flow may run but nix (see flows/doctor.go). libfido2 is
  # fido2-token, which reads whether a security key has a PIN.
  tools = [
    git
    openssh
    sops
    age
    mkpasswd
    gh
    nixfmt
    libfido2
  ];
in
symlinkJoin {
  name = "fleetmgr-${version}";
  paths = [ static ];
  nativeBuildInputs = [ makeWrapper ];
  postBuild = ''
    wrapProgram $out/bin/fleetmgr --prefix PATH : ${lib.makeBinPath tools}
  '';
  passthru = { inherit static tools; };
  meta = static.meta;
}
