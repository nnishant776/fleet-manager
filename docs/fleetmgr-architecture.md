# 15. How fleetmgr is built

<!-- book:top — written by `fleetmgr docs` from SUMMARY.md and the headings; do not edit -->
[← 14. Delivery runbook](delivery-runbook.md) · [Contents](README.md) · [16. How a flow runs →](fleetmgr-flows.md)
<!-- /book:top -->

This part of the book is for whoever works on `fleetmgr` itself. This chapter
says where the code lives, how it is built, how its packages are layered, and
the rules the design keeps. [How a flow runs](fleetmgr-flows.md) follows one
command from the line typed to its last step, and
[Changing fleetmgr](fleetmgr-changing.md) says how to add a command or a
package, and the conventions the code follows. What `fleetmgr` does for the
person who runs it is in [The fleetmgr tool](fleetmgr.md).

<!-- book:sections -->
In this chapter:

- [Where it lives](#where-it-lives)
- [How it is built](#how-it-is-built)
- [The layers](#the-layers)
- [The rules the design keeps](#the-rules-the-design-keeps)
- [Where to look](#where-to-look)
<!-- /book:sections -->

## Where it lives

`fleetmgr` is one Go module,
`github.com/nnishant776/fleet-manager/tools/fleetmgr`, in
[`tools/fleetmgr/`](../tools/fleetmgr/):

| Path | What it holds |
|---|---|
| [`cmd/fleetmgr/`](../tools/fleetmgr/cmd/fleetmgr/) | The program. It makes the root command, adds a command for every flow, runs the one typed, and turns the error it ends with into the exit status |
| [`flows/`](../tools/fleetmgr/flows/) | The commands, in files named after them, with one command to a file or a few that belong together, and the steps that several commands share |
| [`internal/`](../tools/fleetmgr/internal/) | The libraries the commands are built from, one package each |
| [`runbooks/`](../tools/fleetmgr/runbooks/README.md) | One page per command, written from the flows by `fleetmgr docs` |
| [`package.nix`](../tools/fleetmgr/package.nix) | The Nix build |
| [`layers_test.go`](../tools/fleetmgr/layers_test.go) | The list of layers, which says which package may import which |

Every command is a *flow*: a declaration of the values the command needs, its
inputs, and of the steps it runs. The engine, `internal/engine`, runs every
flow the same way, so a flow holds only what is its own. The list of flows is
in [`flows/flows.go`](../tools/fleetmgr/flows/flows.go): `Menu` is what the menu
offers, in its order, and `All` adds the commands that stay off it, such as
`fleetmgr docs`.

The program exits with 130 when a signal interrupted the run, such as Ctrl+C
while a command runs; with a flow's own status when the flow ends with a
`flows.ExitError` (`fleetmgr host deliver` exits 2 when it skipped a host);
and with 1 for any other error. It exits with 0 when the run succeeded, and
when the person stopped it at a question: with a "no", or with Ctrl+C there,
which leaves the question.

## How it is built

`package.nix` builds two packages. `static` is the bare binary, built without
cgo, so that it is fully static on Linux and needs only the system on macOS.
The main package wraps that binary with `git`, `openssh`, `sops`, `age`,
`mkpasswd`, `nixfmt` and `libfido2` on its `PATH`. `nix` itself is left to the
machine, since it has to talk to the machine's daemon. The source of both is
`tools/fleetmgr` alone, so a host that installs `fleetmgr` rebuilds it only
when `fleetmgr` changes.

Every build passes the tags `grammar_subset` and `grammar_subset_nix`, which
keep only the Nix grammar in the parser's runtime, and sets the version with
`-X main.version=…`. CI's release binaries are built the same way, with
`go build`, for Linux and macOS on x86_64 and aarch64. A build by hand needs
the same tags:

```bash
cd tools/fleetmgr
CGO_ENABLED=0 go build -tags grammar_subset,grammar_subset_nix ./cmd/fleetmgr
```

The code uses the Go standard library wherever it can. The main other
libraries are these:

| Library | What it is for |
|---|---|
| [Cobra](https://github.com/spf13/cobra) | The command line: the command tree, flags and arguments |
| [Fang](https://github.com/charmbracelet/fang) | The help pages and error messages around Cobra |
| [Bubble Tea](https://github.com/charmbracelet/bubbletea), [Huh](https://github.com/charmbracelet/huh) and [Lip Gloss](https://github.com/charmbracelet/lipgloss) | The terminal UI: the menu, its forms, the drawn run and its colours |
| [gotreesitter](https://github.com/odvcencio/gotreesitter), with [tree-sitter-nix](https://github.com/nix-community/tree-sitter-nix) | Parsing Nix files, in `internal/nixedit` |
| [oras-go](https://github.com/oras-project/oras-go) | The client of an OCI registry, in `internal/delivery` |
| [go-yaml](https://github.com/yaml/go-yaml) | Reading the YAML of the secrets files, in `internal/yamlx` and `internal/secrets` |

With them come Charm's terminal helpers (`x/ansi`, `x/term`),
`golang.org/x/sys`, and the OCI image-spec and go-digest types. The exact
list, with versions, is `go.mod`.

The tools a step works with, `git`, `nix`, `sops`, `age`, `ssh`, `ssh-keygen`,
`mkpasswd` and `fido2-token`, are run as commands, not linked as libraries.
Each step shows the exact command it runs, so a person can read it, and run it
by hand, and the hosts run the same tools.

## The layers

Every package of the module is in a layer, and a package imports only from
the layers below its own. What a package is built on lies lower down, and
nothing low knows what is built on it. The layers are listed in
`layers_test.go`, and a new package goes into one there.

| Layer | Package | What it is |
|---|---|---|
| 0 | `run` | Runs commands: a `Spec` is one command, fully expanded, and a `Runner` runs it. `Gate` keeps the rules of a dry run and of approval |
| 0 | `report` | The line between what a run does and how it is shown: `Frontend` |
| 0 | `appdirs`, `fsx`, `yamlx`, `agekey` | Where the tools keep their files; file operations the standard library lacks; the parts of a YAML file the tool reads; age recipients |
| 0 | `nixedit` | Reading and changing Nix files the way `fleetmgr` writes them |
| 0 | `delivery`, `delivery/ocitest` | The maintainer's side of delivery: the manifest, the content id, the padding and the registry client; and a stand-in for an OCI registry |
| 0 | `book`, `termsvg` | The book's generated parts; a frame of the menu as an SVG picture |
| 1 | `engine` | Flows, steps and runs |
| 1 | `ui` | The terminal UI, one `Frontend` |
| 1 | `remote`, `gitrepo`, `enrollment`, `forge`, `inventory` | Libraries that know the hosts and the repositories, and nothing of the engine: SSH command lines, git and signatures, enrollment files, the forge's API, and what an inventory says of itself |
| 2 | `cli` | The command line and the menu |
| 2 | `trust` | The keys and commits the maintainer trusts, kept outside every checkout |
| 2 | `runbook` | A runbook page for every flow |
| 3 | `fleetmgr` | This fleet's conventions: where the checkouts are, how a host is reached, the tools' clones |
| 4 | `secrets` | The commands behind `fleetmgr secrets …` |
| 5 | `flows` | The commands |
| 6 | `cmd/fleetmgr` | The program |

The engine and the terminal UI share a layer, so neither imports the other. A
run speaks to a `report.Frontend`, and `cli`, above both, gives the run the
terminal UI. The libraries of layer 1 take plain values, and never a run's
values by name.

## The rules the design keeps

### A command is a declaration

A flow says what it needs and what it does: its inputs, its steps, the
commands they run, and why. The engine does the rest: flags, prompts, the
dry run, the questions before a change, what a stop puts back, and the
summary. The same declaration describes itself as data (`engine.Describe`):
its runbook page and the menu's guide beside it are written from that, and its
`--help` from the same fields. So what a command's page says is what the
command does.

### A run speaks through a frontend

The engine and the flows never print. They say what happened and ask what
they need through a `report.Frontend`: a line that something worked, failed
or was skipped, a command and its output, a step's heading, the summary, and
questions, from a yes or no to a pick from a list. `internal/ui` is the
terminal's frontend, the one place that decides how `fleetmgr` looks. On a
terminal it draws the run in colour, under a header bar; otherwise, or with
`NO_COLOR` or `FLEETMGR_PLAIN` set, it writes plain lines. A frontend that
writes plain text, JSON or nothing at all would serve the same runs.

### Every command passes the run's gate

A command that changes something passes the run's gate, `run.Gate`, before it
runs. In a dry run the gate shows the command and does not run it. In a live
run it asks first ("Run it?"), unless `--yes` was given. A command that only
reads runs at once, in a dry run too, so that a dry run shows what would
really happen. A step's command is a change unless it is marked read-only.
Go code that changes something itself, such as writing a file, asks through
the run as well (`x.Approve`). A library that changes something over HTTP,
such as a call to the forge's API that adds a deploy key, describes the call
as a `Spec` and passes it to the gate (`x.Admit`); its calls that only read
are neither asked about nor shown. So the dry run and the question are one
rule, kept in one place. The tool's own records in its state folder, such as
a commit it trusts from then on, are written by the step they belong to,
with no question of their own.

### Libraries take plain arguments

A library knows nothing of the packages above it. `gitrepo` and `remote` build
argument lists from plain strings; a caller may pass templates, such as
`{{.host}}`, which the engine fills in later. `forge` takes a repository and a
context, and returns what the forge says. A library that runs a command runs
it through a `run.Runner` it is given, which is the run's gate when a flow
calls it, and one that changes something through an HTTP API has each such
call admitted by the run's gate first.

### The forge and the registry are clients

The forge is reached through one interface, `forge.Forge`: whether it can be
asked from here, a repository's deploy keys (list, add, delete), a workflow to
start, and a pull request to open. `forge.API` is one REST client for both
GitHub and a Gitea or a Forgejo, with the token in `FLEETMGR_FORGE_TOKEN` and
from nowhere else. [`flows/forge.go`](../tools/fleetmgr/flows/forge.go) picks it
by the repository's host and the forge the inventory declares; when it cannot,
or has no token, the flows show the steps to do on the forge's web pages. The
inventory declares its forge in `lib.mkFleet`; see
[Setting one up](private-fleet.md#setting-one-up) in *A private fleet*.

A registry is any registry that speaks the OCI distribution API.
`delivery.Registry` is oras-go's client, over a transport of `fleetmgr`'s own
that sends requests only over `https://` and only to the registry's host,
tries again after a failure that may pass, and follows no redirect. See
[The upload to a registry](delivery-internals.md#the-upload-to-a-registry) in
*How delivery works inside*.

### What is kept on the machine

`fleetmgr` keeps its files where the XDG rules say, under a folder named
`fleet`, on macOS as on Linux (`internal/appdirs`). The state folder,
`$XDG_STATE_HOME/fleet` (`~/.local/state/fleet`), holds the trust records of
each repository, `repos/<id>/allowed_signers` and `repos/<id>/trusted/<branch>`;
the names of the tools' clones, `names`; the recovery recipient that
`fleetmgr setup` keeps, `recovery.pub`; the answers of unfinished runs, in
`runs/`; and the menu's layout, `menu`. The data folder, `$XDG_DATA_HOME/fleet`
(`~/.local/share/fleet`), holds the tools' clones, in
`repos/<host>/<owner>/<name>`. In a checkout, `fleetmgr setup` writes only
git's settings for signing and checking commits and, in the secrets
repository, the pre-commit hook that refuses files that are not ciphertext.
See [The maintainer's machine](how-it-works.md#the-maintainers-machine) in
*How it works*.

### Reaching a host

A flow logs in to a host with the logins of `internal/fleetmgr` (`OnHost`,
`FreshLogin`, `OnAdmin`), and builds a login they do not cover, such as one
that tests a single key, from the command lines of `internal/remote`. So the
rules are written once: log in as the flow's user, `support` unless another
is given, never forward your own agent, never wait for a password, and share
one connection per host for the length of a run, which the run closes at its
end. `FreshLogin` opens a connection of its own, to test that a login works
with the keys the host has at that moment. `OnAdmin` logs in as a host's
admin account, for a host without a `support` account. A key file goes
into an agent of the run's own that holds that key alone, and only that agent
is forwarded, so that admin's `sudo` can check the key; a key your own agent
holds logs in from it, and nothing is forwarded. Before a command that a
security key has to approve, the run says to touch it. See
[Reaching a host](how-it-works.md#reaching-a-host) in *How it works*.

### Secrets are never shown

A secret input is asked without echo, or read from standard input with
`--NAME-stdin`, and is shown nowhere. A command's output that is secret is kept
with `CaptureSecret`, which `--verbose` does not show either. An identity
unlocked for `sops` is kept with `CaptureHidden`, and passed only to the
commands named for it, never to `git` or `ssh`: on Linux as a sealed file in
memory, named by `/dev/fd/N`, and on macOS in the environment. Secrets are
never kept in the answers of an unfinished run.

## Where to look

| To change | Look in |
|---|---|
| A command's inputs, steps or texts | Its file in `flows/`, named after it or its group: `fleetmgr host reboot` is in `flows/host_reboot.go`, and the commands of `fleetmgr secrets` are in `flows/secrets*.go`. A search of `flows/` for its path, such as `"host", "reboot"`, finds it |
| Steps several commands share | `flows/repo.go` (the tools' clone), `flows/trust.go` (the signers check), `flows/hostnix*.go` (a host's Nix files), `flows/deliver_*.go` and `flows/delivery_*.go` (delivery), `flows/adopt_*.go` (adoption) |
| How a run goes: inputs, steps, questions, putting back, unfinished runs | `internal/engine` |
| How commands run, the dry run and approval | `internal/run` |
| How the output looks | `internal/ui` |
| The command line, the menu and its forms | `internal/cli` |
| SSH to a host | `internal/remote`, and `internal/fleetmgr` (`fleet.go`, `connections.go`, `admin.go`) |
| git, signatures and trusted commits | `internal/gitrepo`, `internal/trust`, and `internal/fleetmgr` (`trusted.go`, `commits.go`, `repos.go`) |
| The inventory's layout and pins | `internal/inventory` |
| Writing a host's Nix files | `internal/nixedit` |
| The secrets repository | `internal/secrets`, and `flows/secrets*.go` |
| Delivery's formats and the registry | `internal/delivery` |
| The forge | `internal/forge`, and `flows/forge.go` |
| The runbooks, the book's generated parts and the menu's pictures | `internal/runbook`, `internal/book`, `internal/termsvg`, and `flows/docs.go` |

<!-- book:bottom -->
---

[← 14. Delivery runbook](delivery-runbook.md) · [Contents](README.md) · [16. How a flow runs →](fleetmgr-flows.md)
<!-- /book:bottom -->
