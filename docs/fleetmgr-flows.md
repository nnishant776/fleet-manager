# 16. How a flow runs

<!-- book:top — written by `fleetmgr docs` from SUMMARY.md and the headings; do not edit -->
[← 15. How fleetmgr is built](fleetmgr-architecture.md) · [Contents](README.md) · [17. Changing fleetmgr →](fleetmgr-changing.md)
<!-- /book:top -->

Every `fleetmgr` command is a flow, and the engine, `internal/engine`, runs
every flow the same way. This chapter gives the parts a flow is made of, the
values its steps share, and what a run does from the line typed to its
summary: the dry run, the questions, what a stop puts back, and the answers it
keeps. It ends with what shows a flow: its runbook page, the menu and `--help`.
[How fleetmgr is built](fleetmgr-architecture.md) gives the packages around the
engine, and [Changing fleetmgr](fleetmgr-changing.md) walks through adding a
command.

<!-- book:sections -->
In this chapter:

- [What a flow is made of](#what-a-flow-is-made-of)
- [Values and templates](#values-and-templates)
- [A run, step by step](#a-run-step-by-step)
- [The dry run, --yes and questions](#the-dry-run---yes-and-questions)
- [When a run stops](#when-a-run-stops)
- [Flows inside flows](#flows-inside-flows)
- [What runs beside the steps](#what-runs-beside-the-steps)
- [What shows a flow](#what-shows-a-flow)
<!-- /book:sections -->

## What a flow is made of

A flow is an `engine.Flow`, declared as a variable in its file in `flows/`:

| Field | What it holds |
|---|---|
| `Path` | Its place in the command tree: `{"host", "reboot"}` is `fleetmgr host reboot` |
| `Title` | The header of its run, and its row in the menu |
| `Short`, `Long`, `Example` | The help page: one line, the description, and example lines. They are its runbook page's opening too |
| `Args` | Inputs that may also be given as positional arguments, in order; with `Rest`, the last of them takes every word that remains |
| `Inputs` | The values it needs, in the order they are worked out |
| `Needs` | The tools it cannot work without, looked for on `PATH` before anything else |
| `Steps` | What it does, in order |
| `Report` | A read-only flow: every step runs, and the flow fails at the end if any found a problem |
| `Cleanup` | What runs when the flow ends, however it ends, such as stopping an agent the flow started |
| `KeepsNothing` | Its runs keep no answers to go on from |

An input, an `engine.Input`, is one value. Its `Name` is its flag and the key
its value is kept under. `Prompt` is the question on a terminal, and `Help` the
flag's line. `Default` and `Choices` are functions of the run, so a default can
come from the values before it or from a command that reads the
configuration. `Pattern` and `OneOf` say what a value may be. `Secret` asks
without echo, and takes `--NAME-stdin` instead of a flag; `Twice` asks a new
password twice. `Optional`, `Bool` and `Many` take an empty value, a yes or no
switch, and a flag given more than once. `Skip` leaves the input out when it
does not apply, `Resolve` maps the value given to the one the flow works with,
such as a repository's name to the tool's clone of it, and `Ask` has it asked
on a terminal even though it has a default. `Short` gives it a one-letter
flag as well, and `Other` adds a last row to its `Choices`, for a value typed
instead.

A step, an `engine.Step`, has a `Title` and a `Why`, both templated, and an
action, `Do`. `When` decides at run time whether the step runs, and says why
not when it does not. `Hide` leaves the step out of the run altogether, not
numbered and not shown; it is asked once, after the inputs and before the
first step, so it may look only at them. `Required` marks a step the steps
after it cannot do without, such as reaching the host: when it fails, even a
`Report` flow stops there.

The actions are these:

| Action | What it does |
|---|---|
| `engine.Cmd(name, args...)` | Runs one command, built with the methods below |
| `engine.Func(f)` | Go code, for logic that is not a command. It reports through `x.UI` itself |
| `engine.Documented(f, cmds...)` | Go code whose commands are known ahead: the runbook shows `cmds` as what it runs, which it cannot for a `Func` |
| `engine.Checks(probes...)` | Read-only probes, each reported as ✓ or ✗; the step fails only after all of them ran |
| `engine.Seq(actions...)` | Several actions under one step |
| `engine.Show(text)` | Text to copy, such as configuration lines |
| `engine.Wait(question)` | Asks the person to do something outside `fleetmgr`, such as a click on a web page, and goes on when they say it is done; with `--yes` it does not wait |

A command is built from `engine.Cmd` with methods that each return it. `In`,
`Env`, `Stdin` and `StdinFrom` set its directory, its environment and what it
reads. `ReadOnly` marks a command that changes nothing; any other is a change.
`Capture` keeps its output as a value, and `CaptureSecret` and `CaptureHidden`
keep it out of sight (see [Secrets are never shown](fleetmgr-architecture.md#secrets-are-never-shown)).
`OK` is the line it says when it works, `Expect` checks its output, and
`Explain` says in plain words what a failure means and what to try. `Quiet`
shows its output only when it fails, or under `--verbose`. `Prepare`,
`Before` and `After` run Go code around it: to make a value only a running
command needs, to register how to put back what it is about to change, and
to act on its result.
`Interactive` and `Prompts` mark a command that talks to the terminal itself.
`LiveOnly` marks arguments that matter only to a live run, such as the socket
of the run's shared SSH connection, which the runbooks and a dry run leave
out.

From Go code, `Run` runs a command as a step would, shown and asked about,
and `RunQuiet` runs a read-only one and only returns its result.
`engine.Silently` runs one unseen, for a fact a step decides on, such as
whether it runs at all, and not for a step's own work, which is shown.

## Values and templates

`x.Values` is the run's map of strings. It holds every input's value, under its
name, and the output of every command that `Capture`s. A step's `Title` and
`Why`, a command's arguments and its `OK` line are Go templates over it:
`{{.host}}` is the host's name, and `x.Value("host")` reads it from Go. A
name may have hyphens, as its flag has: `{{.from-host}}`. A template that
names a value the run has not set fails, so a title names only values known
when its step starts. In a dry run a change does not run, so what it would
capture is written as `<name>`.

What a flow's steps find for the steps after them, and nothing else needs by
name, is kept in a struct of the flow's own. `engine.State[T](x)` is the run's
value of `T`: made, zero, the first time a step asks for it, and the same for
every step after, until the run ends. The steps are its methods, and
`engine.Method` makes a method a step's work:

```go
type hostReboot struct {
	bootBefore string // the boot id it is rebooted from
	// …
}

Do: engine.Documented(engine.Method((*hostReboot).checkBefore), fleetmgr.FreshLogin(rebootBeforeScript)),
```

A value stays in `x.Values` when any of these is true: it is an input, or an
answer a run keeps; a template reads it; a command writes it with `Capture`
or reads it with `StdinFrom`; an input's `Default`, `Choices`, `Skip` or
`Resolve`, or a step's `Hide`, writes it, since the menu works those out apart
from a run and plays back what they set; a helper, or a step shared between
flows, reads it by name. `fleetmgr.FlakeInput`'s `Resolve` sets `flake_name`,
for one, which the shared `cloneSync` step's `Hide` reads. Anything
else goes into the struct. A run that stops keeps only its answers, never its
struct: the next run starts again at its first step, and each step looks
again at what it needs.

## A run, step by step

1. **The command line.** `cli.Mount` makes a Cobra command for every flow: a
   flag for each input (a string, a switch for a `Bool`, a flag given more
   than once for `Many`, `--NAME-stdin` for a `Secret`), the positional
   arguments of `Args`, and the switches every command takes: `--yes`,
   `--dry-run`, `--verbose`, `--resume` and `--forget`. `fleetmgr` alone, on a
   terminal, opens the menu instead.
2. **The run's context.** The program's `main` makes a context that Ctrl+C,
   closing the terminal and `kill` cancel. `cli` makes the run's `engine.Ctx`
   around it: the terminal UI as its frontend, the real runner, the options
   and standard input. Then it calls `engine.RunWith` with the flags given.
3. **Before the steps.** The engine looks for the tools in `Needs`, shows the
   header, and offers the answers an unfinished run of the same command kept
   (see [When a run stops](#when-a-run-stops)).
4. **The inputs, in order.** An input that `Skip` leaves out is passed over.
   One given by its flag, or on standard input, is taken. Otherwise its
   `Default` is worked out, and a value that has a default, or may be empty,
   is taken as it is, unless `Ask` says to ask. One with no good answer is
   asked for on a terminal; with none, the run stops and names the flag to
   give. The value is checked against `Pattern` and `OneOf`, kept as an
   answer if the person gave it (a secret never is), mapped by `Resolve`, and
   set in `x.Values`. The values taken are shown under the header.
5. **The plan.** Steps that `Hide` leaves out are dropped, and the titles of
   the rest are given to the frontend, so that the summary can name the steps
   a run never reached.
6. **Each step.** Its title and why are filled in and shown. If `When` says
   no, the step is skipped, with its reason. Otherwise its action runs, and
   the step ends with ✓, or with ✗ and the reason.
7. **A failure.** The run stops at the first step that fails, with
   `stopped at step N`. A `Report` flow goes on to the next step unless the
   failed one is `Required`, and fails at the end with how many steps found a
   problem.
8. **The end.** A run that did not finish puts back what it changed here.
   Then the flow's `Cleanup` runs, and what was registered with `x.AtEnd`;
   then the summary; and, for a run that did not finish, the line that goes
   on. A flow that ends with a status of its own returns a `flows.ExitError`,
   whose `Code` the program exits with.

## The dry run, --yes and questions

Every command a step runs passes the run's gate (see
[Every command passes the run's gate](fleetmgr-architecture.md#every-command-passes-the-runs-gate)).
With `--dry-run` a read-only command runs, and a change is shown with
`dry run: not run`. A run without it asks "Run it?" before each change, unless
it has `--yes`.

Go code that changes something itself asks with `x.Approve(question)`, which
says no in a dry run, after saying so, and yes without asking
under `--yes`. `x.ApproveAll(question, do)` asks once for every change `do`
makes, and `x.AgreeToAll()` takes every change from there on without asking,
for a run that a job makes. `x.Admit(spec)` passes a library's own work
through the gate, such as a call to the forge's API.

A question that is not about a change is an `engine.Question`, a value: what
it asks, the answer it takes, and what happens when no one can answer. On a
terminal it is asked. With no one to ask, it fails with its `Otherwise`, the
error that says how to give the answer instead, such as a flag; one with no
`Otherwise` takes its `Default`. `x.Ask` asks it for a value, and `x.Agree`
for a yes or no, or for a word to be typed. `x.CanAsk` says whether a person
can answer it now, for a step that says something before it asks. Under
`--yes`, a question that
says `SkipWithYes` is not asked, since `--yes` must not answer it, as for
trusting a key.

## When a run stops

A run stops at a failed step, at a "no", or when it is interrupted. A step
registers how to put back a change it is about to make with
`x.Undo(key, action)`: a change made twice under the same key is put back
once, to how it was before the first. `x.Done(key)` drops one undo when its
change is complete, and `x.Settled()` drops them all. When the run does not
finish, it puts back what is registered, the newest first, without asking: it
is what the person agreed to, undone.

What a stop leaves as it is gets a note: `x.Kept(key, text)` says what the run
made that stays, such as a commit it pushed, and how to go on.
`x.Running(key, text)` says what a command started elsewhere that keeps
running, such as a unit on a host, and is shown only after an interruption.

While a command runs, the first Ctrl+C, like closing the terminal or `kill`,
cancels the run's context: the run stops where it is, runs nothing after the
step it was in, puts back what it changed, and exits with 130. A second one
quits at once, and puts nothing back. At a question, Ctrl+C leaves the
question instead: the run stops there, as at a "no", puts back what it
changed, and exits with 0.

A run that does not finish keeps the answers the person gave, in
`$XDG_STATE_HOME/fleet/runs`, for 14 days, and prints the line that goes on,
`engine.GoOnLine`: the command with every answer as a flag. A dry run prints
the line, and keeps nothing. The next run of the same command for the same
subject, given no other flags, offers them, `--resume` takes them without
asking, and `--forget` drops them; the menu lists them first. A value
the run found itself, and that a later run must not find again, can be kept as
an answer with `x.KeepAnswer`, such as the boot id `fleetmgr host reboot` waits
to see go. Secrets, and values read from standard input, are never kept. The
user's side of this is in [A run that stops](fleetmgr.md#a-run-that-stops) in
*The fleetmgr tool*.

## Flows inside flows

A flow can run another in two ways. `x.RunSteps(inputs, flags, steps)` runs the
steps of another flow inside the running step, as a part of it: its inputs are
worked out from the flags given, and put back as they were when its steps
end, so that a name both flows use means one thing in each. Its steps are
shown as headings under the running step, and the undos they register are the
run's.

A step can also run a `fleetmgr` command, as `fleetmgr …`, which is how it is
shown and typed. The runner runs the binary that is running, with
`FLEETMGR_SUBRUN` set, and a run with it set is part of the run that started
it: it keeps no answers and prints no line to go on of its own.

## What runs beside the steps

`x.Start(spec)` starts a child that runs beside the steps, such as an agent
the flow needs, through the run's runner. It is not shown, so the step says
what it started. It is not tied to the run's context, so that an interrupted
run can still use it while it puts back what it changed, and the flow stops
it from its `Cleanup` or with `x.AtEnd`. On Linux the kernel ends such a child
with `fleetmgr`.

A watcher, added with `engine.Watch` from an init function, sees every
command a run starts for real, just before it starts and after any question.
It may say something first, and give a hint to say when the command fails.
`internal/fleetmgr` adds the one that says to touch a security key before a
command that needs it, such as a login with a key the security key holds.

## What shows a flow

`engine.Describe(f)` is what a flow is, as data: its usage line, its texts,
its flags, and its steps with their titles, their reasons and their commands,
with placeholders such as `{{.host}}` left in. Two things are written from
it, and the help page from the same fields of the flow:

- **The runbook page.** `fleetmgr docs` writes one page for every flow into
  [`tools/fleetmgr/runbooks/`](../tools/fleetmgr/runbooks/README.md), through
  `internal/runbook`, with a placeholder written as the name in capitals:
  `{{.host}}` is `HOST`. A `Documented` step shows its commands there; a
  `Func` step shows none.
- **The menu's guide.** Beside the menu's list, `internal/cli` shows the same
  description of the command under the cursor: what it is for, its steps and
  their reasons, and its flags.
- **The help page.** `cli.Mount` makes each Cobra command from the flow's own
  `Long`, `Example` and inputs, so `fleetmgr <command> --help` shows them, and
  `Short` is the command's line in its parent's list.

The menu, `cli.runMenu`, is the command tree made from the flows' paths, with
the titles and descriptions of `flows.Groups` for the words in between, in the
order of `flows.Menu`. Each command opens an options screen with a field for
each input but the secrets, which the run asks for. The screen works the
inputs out as a run would, in a context of its own that shows nothing and
asks nothing, and remembers each `Default`, `Choices`, `Skip`, `Resolve` and
`Hide` for the values it came from, so that one that runs `nix eval` runs
again only when a value it depends on changes. So those functions run outside
any run: they must change nothing, and be quick, and one that panics is shown
as an error. A step's `When` runs only in the run, never on the screen.
Before the run, the confirmation lists the steps it
will show, and the secrets it will ask for; the run then goes as the command
line its options make would, typed.

<!-- book:bottom -->
---

[← 15. How fleetmgr is built](fleetmgr-architecture.md) · [Contents](README.md) · [17. Changing fleetmgr →](fleetmgr-changing.md)
<!-- /book:bottom -->
