# 17. Changing fleetmgr

<!-- book:top — written by `fleetmgr docs` from SUMMARY.md and the headings; do not edit -->
[← 16. How a flow runs](fleetmgr-flows.md) · [Contents](README.md) · [Appendix A. Configuration reference →](configuration.md)
<!-- /book:top -->

This chapter walks through adding a command, writing its texts and writing
its pages, then gives what a new package needs and the conventions the code
keeps. [How fleetmgr is built](fleetmgr-architecture.md) gives the packages
and their layers, and [How a flow runs](fleetmgr-flows.md) what the engine
does with a flow.

<!-- book:sections -->
In this chapter:

- [Adding a command](#adding-a-command)
- [A command's texts](#a-commands-texts)
- [Adding a package](#adding-a-package)
- [Adding a library](#adding-a-library)
- [The code's conventions](#the-codes-conventions)
- [Checking a change](#checking-a-change)
<!-- /book:sections -->

## Adding a command

A command that logs in to a host and shows how long it has run makes a small
example.

1. **Its file.** A command's file in `flows/` is named after its words, joined
   with `_`: `fleetmgr host uptime` goes in `flows/host_uptime.go`. A few
   commands that belong together share a file, such as the commands of
   `fleetmgr secrets` in `flows/secrets.go`.
2. **The flow.** The file declares the flow as a variable:

   ```go
   package flows

   import (
   	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/engine"
   	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/fleetmgr"
   )

   // HostUptime shows how long a host has run.
   var HostUptime = &engine.Flow{
   	Path:  []string{"host", "uptime"},
   	Title: "Show how long a host has run",
   	Short: "Log in to a host as support and show how long it has run",
   	Long: "Logs in to the host as support and shows how long it has run since it\n" +
   		"started. It changes nothing.",
   	Example: "  fleetmgr host uptime pi1",
   	Args:    []string{"host"},
   	Inputs:  fleetmgr.HostInputs(),
   	Needs:   []string{"ssh"},
   	Steps: []engine.Step{
   		cloneSync,
   		signersCheck,
   		{
   			Title:    "Read how long {{.host}} has run",
   			Why:      "uptime reads it from the running system, as {{.user}}.",
   			Required: true,
   			Do:       fleetmgr.OnHost("uptime").ReadOnly().OK("read how long it has run"),
   		},
   	},
   }
   ```

   `fleetmgr.HostInputs()` gives the inputs every command on one host takes:
   `flake`, the configuration, which may be the name of a repository;
   `host`, offered from the configuration's hosts; `address`, the host's name
   by default; and `user`, `support` by default. `cloneSync` and
   `signersCheck` start every command that reads a checkout. The first brings
   the tool's clone up to date when `--flake` names a repository, and is left
   out of the run when a path is given. The second compares the checkout's
   `fleet/allowed_signers` with your trusted copy, and warns when they
   differ. `OnHost` logs in
   as the flow's user over the run's shared connection, and `ReadOnly` marks
   the command as one that changes nothing, so a dry run runs it and no one is
   asked.
3. **Its place on the menu.** The flow goes into a section of `Menu` in
   [`flows/flows.go`](../tools/fleetmgr/flows/flows.go), here `Hosts`, in the
   place its row takes. A command that stays off the menu, such as
   `fleetmgr docs`, is added in `All` instead. A new word in a path needs an
   entry in `Groups`: a `Title` short enough for the menu's row, and an
   `About`, for `--help` and the menu's guide.
4. **Its pages.** `fleetmgr docs`, run in the checkout, writes the command's
   runbook page, `tools/fleetmgr/runbooks/host-uptime.md`, the runbooks'
   index, the book's index, and the menu's pictures when the menu they show
   changes:

   ```bash
   cd tools/fleetmgr
   go run -tags grammar_subset,grammar_subset_nix ./cmd/fleetmgr docs --yes
   ```

   The pages are committed with the change. `fleetmgr docs --check` writes
   nothing, and fails while a page is out of date or a link leads nowhere;
   CI runs it.

## A command's texts

A flow's texts are its help page, its menu row and guide, and its runbook
page, so they are part of the book, and keep its rules.

- **`Title`** says what the command does, as the menu's row and the run's
  header say it. A step's `Title` says what the step does, in a few words.
- **`Short`** is one line. **`Long`** is the description on the help page,
  written in the Go file itself, in lines of about 100 columns joined with
  `\n`. **`Example`** is one command a line, indented by two spaces.
- **`Why`** says why the step runs and what it checks, in a sentence or two.
  A step that is Go code is `Documented` with the commands it runs, so that
  its page shows them.
- **`Explain`** says what a failure means in plain words, and what to run.
- They say what is, in the present tense: no history of the code, no plans,
  and nothing about tests. A message is quoted exactly as the code prints it.
- Examples name no real host: they use `laptop1`, `desk1`, `pi1`, `laptop3`,
  `example-org` and addresses in `192.0.2.x`.
- The words are "enroll" and "enrollment".

## Adding a package

A new package goes under `internal/`, with a package comment that says what it
is for. It goes into a layer in `layers_test.go`, and imports only from the
layers below that one (see [The layers](fleetmgr-architecture.md#the-layers)).
A library takes plain arguments and returns plain results: strings, argument
lists, structs of its own. What it runs, it runs through a `run.Runner` it is
given.

## Adding a library

The standard library comes first, and a library from outside is added only
for what it would take much code to do well, as with the terminal UI or the
registry's API. A change to `go.mod` or `go.sum`, a new library or a new
version, changes the module's dependencies, and `vendorHash` in
`package.nix` must change with it, or the Nix build fails. To find the new
hash, set `vendorHash = lib.fakeHash;` and build the package
(`nix build .#fleetmgr`): the error names the hash the build got, which
goes in its place.

## The code's conventions

- **Receivers.** Every method's receiver is named `self`.
- **The standard library first.** An address is built and read with
  `net/url` (`url.Parse`, `url.JoinPath`), and a path with `path/filepath`;
  neither is ever made by joining strings.
- **No small wrappers.** A helper of three or four lines, used in two or three
  places, is written out where it is used. A little repeated helper code is
  fine; repeated core logic is not.
- **Help texts inline.** A flow's `Long` is in its Go file, not in a file of
  its own.
- **Changes through the gate.** A command that changes nothing is `ReadOnly`.
  A change is never made outside the run's gate: a step's command passes it,
  Go code asks with `x.Approve`, and a library's own work that changes
  something passes `x.Admit`. Only the tool's own records in its state folder
  are written by the step they belong to, with no question of their own.
- **What a run finds.** A flow's steps keep what they find for the steps after
  them in the flow's own struct (`engine.State`), and in `x.Values` only what
  [Values and templates](fleetmgr-flows.md#values-and-templates) says belongs
  there.
- **The forge and the registry.** A call to the forge goes through
  `forge.Forge`, from `forgeOf` in `flows/forge.go`, with the token in
  `FLEETMGR_FORGE_TOKEN` and from nowhere else. The registry is reached
  through `delivery.Registry`, with `FLEETMGR_REGISTRY_USERNAME` and
  `FLEETMGR_REGISTRY_PASSWORD`, or, in CI, for `ghcr.io` only, `GITHUB_ACTOR`
  and `GITHUB_TOKEN`.
- **Hosts.** A host is reached with the logins of `internal/fleetmgr`, or,
  for a login they do not cover, the command lines of `internal/remote`, and
  no command forwards your own agent. A flow never leaves a host without a
  way in: a step that changes how the host is reached checks the new way
  first.
  `fleetmgr support-key rotate` logs in with the new key alone, and runs
  `sudo`, before it takes any other key out, and `fleetmgr host reboot`
  refuses the machine it runs on.
- **Secrets.** A secret is an input with `Secret`, or output kept with
  `CaptureSecret` or `CaptureHidden`, and never a value a template shows.
- **Format.** The code is formatted with `gofmt`, and `go vet` passes.

## Checking a change

A pull request that changes `tools/fleetmgr` runs `gofmt`, `go vet`, the Go
tests and the tool's Nix build, and the quick checks of every pull request
include the check of this book. See
[A newer fleet-manager, CI and releases](how-it-works.md#a-newer-fleet-manager-ci-and-releases)
in *How it works*.

<!-- book:bottom -->
---

[← 16. How a flow runs](fleetmgr-flows.md) · [Contents](README.md) · [Appendix A. Configuration reference →](configuration.md)
<!-- /book:bottom -->
