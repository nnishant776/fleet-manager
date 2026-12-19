package engine

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/appdirs"
	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/fsx"
)

// A run that stops before its end leaves two things for the next one: a
// command line with every answer it was given, as flags, to type or paste;
// and those answers, kept on this machine, which the next run of the same
// command for the same subject offers to use. Only answers are kept, never
// what the run had done: the steps find that out again by looking, as they
// always do. Secret answers, and anything read from standard input, are
// neither printed nor kept.

// runsDir is where unfinished runs' answers are kept: runs in the state
// folder (appdirs.State).
func runsDir() (string, error) {
	dir, err := appdirs.State()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "runs"), nil
}

// RunMaxAge is how long an unfinished run's answers are offered; older ones
// are forgotten.
const RunMaxAge = 14 * 24 * time.Hour

// SubrunEnv is set for a fleetmgr command that a flow runs: it is part of
// that flow's run, which keeps the answers and prints the line to go on.
const SubrunEnv = "FLEETMGR_SUBRUN"

// Unfinished is what an unfinished run kept.
type Unfinished struct {
	Flow    string            `json:"flow"`    // the command, such as "host adopt"
	Subject string            `json:"subject"` // its first argument's value, such as the host
	When    time.Time         `json:"when"`
	Outcome string            `json:"outcome"` // failed, interrupted or stopped
	Step    int               `json:"step"`
	Of      int               `json:"of"`
	Title   string            `json:"title"` // of the step it stopped at
	Answers map[string]string `json:"answers"`

	// Name is the kept run's own name, its file's without .json, such as
	// host-sync-pi1: what fleetmgr unfinished lists and forget takes.
	Name string `json:"-"`
	path string
}

// Forget drops what the run kept; one already gone is forgotten too.
func (self Unfinished) Forget() error {
	if err := os.Remove(self.path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

var unsafeKey = regexp.MustCompile(`[^A-Za-z0-9._-]+`)

// runFile is the file that keeps a command's unfinished run for a subject.
func runFile(flow []string, subject string) (string, error) {
	dir, err := runsDir()
	if err != nil {
		return "", err
	}
	name := strings.Join(flow, "-")
	if subject != "" {
		name += "-" + unsafeKey.ReplaceAllString(subject, "_")
	}
	return filepath.Join(dir, name+".json"), nil
}

// subject is the value of the flow's first argument, which tells its runs
// apart: the host of fleetmgr host adopt.
func (self *Flow) subject(values map[string]string) string {
	if len(self.Args) == 0 {
		return ""
	}
	v, _, _ := strings.Cut(values[self.Args[0]], "\n")
	return v
}

// answer notes a value the person gave, from a flag or a prompt, for the
// line that goes on and the kept answers. Secrets and standard input are
// left out.
func (self *Ctx) answer(in Input, value string) {
	if in.Secret || value == "-" {
		return
	}
	if self.answers == nil {
		self.answers = map[string]string{}
	}
	self.answers[in.Name] = value
}

// KeepAnswer sets one of the flow's inputs to a value the run found itself,
// and keeps it as an answer: for the line that goes on and the kept answers,
// so that a run that stops after this point carries on from it instead of
// doing again what it has done. fleetmgr host reboot keeps the boot id it is
// waiting to see go, once the host is rebooting. Never for a secret.
func (self *Ctx) KeepAnswer(name, value string) {
	self.Values[name] = value
	if self.answers == nil {
		self.answers = map[string]string{}
	}
	self.answers[name] = value
}

// GoOnLine is the command line that runs the flow again with the answers
// given: its arguments first, then the other answers as flags, in the order
// of its inputs.
func GoOnLine(f *Flow, answers map[string]string, opts Options) string {
	words := append([]string{"fleetmgr"}, f.Path...)
	// Arguments go first, in order, as long as each has an answer that reads
	// as one; only the last, when it takes every word that remains, may hold
	// several. The rest are flags.
	positional := map[string]bool{}
	for _, a := range f.Args {
		v, ok := answers[a]
		if !ok || v == "" || strings.HasPrefix(v, "-") || strings.Contains(v, "\n") && a != f.RestArg() {
			break
		}
		positional[a] = true
		for _, part := range strings.Split(v, "\n") {
			words = append(words, Quote(part))
		}
	}
	for _, in := range f.Inputs {
		v, ok := answers[in.Name]
		if !ok || positional[in.Name] {
			continue
		}
		switch {
		case in.Bool && v == "true":
			words = append(words, "--"+in.Name)
		case in.Bool:
			words = append(words, "--"+in.Name+"=false")
		case in.Many:
			for _, part := range strings.Split(v, "\n") {
				words = append(words, flagWord(in.Name, part)...)
			}
		default:
			words = append(words, flagWord(in.Name, v)...)
		}
	}
	if opts.Yes {
		words = append(words, "--yes")
	}
	if opts.Verbose {
		words = append(words, "--verbose")
	}
	if opts.DryRun {
		words = append(words, "--dry-run")
	}
	return strings.Join(words, " ")
}

// flagWord is a flag with its value: --name value, or --name=value for a
// value that could be read as a flag of its own.
func flagWord(name, v string) []string {
	if strings.HasPrefix(v, "-") {
		return []string{Quote("--" + name + "=" + v)}
	}
	return []string{"--" + name, Quote(v)}
}

// loadUnfinished reads a kept run; one too old is removed and not offered.
func loadUnfinished(path string, now time.Time) (*Unfinished, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var u Unfinished
	if err := json.Unmarshal(b, &u); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if now.Sub(u.When) > RunMaxAge {
		_ = os.Remove(path)
		return nil, os.ErrNotExist
	}
	u.Name, u.path = strings.TrimSuffix(filepath.Base(path), ".json"), path
	return &u, nil
}

// saveUnfinished keeps a run's answers, readable by this account alone.
func saveUnfinished(path string, u Unfinished) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	b, err := json.MarshalIndent(u, "", "  ")
	if err != nil {
		return err
	}
	return fsx.WriteFile(path, append(b, '\n'), 0o600)
}

// ListUnfinished are the kept runs, newest first, for the menu.
func ListUnfinished(now time.Time) []Unfinished {
	dir, err := runsDir()
	if err != nil {
		return nil
	}
	paths, _ := filepath.Glob(filepath.Join(dir, "*.json"))
	var out []Unfinished
	for _, p := range paths {
		if u, err := loadUnfinished(p, now); err == nil {
			out = append(out, *u)
		}
	}
	slices.SortFunc(out, func(a, b Unfinished) int { return b.When.Compare(a.When) })
	return out
}

// offerUnfinished takes the answers of an earlier run of the flow for the
// same subject, when there is one, and the person wants them: asked on a
// terminal, or with --resume. Flags given now win over them. --forget drops
// them instead.
func (self *Ctx) offerUnfinished(f *Flow) error {
	subject := f.subject(self.flags)
	path, err := runFile(f.Path, subject)
	if err != nil {
		return nil
	}
	if self.Options.Forget {
		if err := os.Remove(path); err == nil {
			self.UI.Note("Forgot the answers kept from an earlier run.")
		}
		return nil
	}
	u, err := loadUnfinished(path, time.Now())
	if errors.Is(err, os.ErrNotExist) {
		if self.Options.Resume {
			self.UI.Note("No earlier run of this to go on from: running it afresh.")
		}
		return nil
	}
	if err != nil {
		return err
	}
	shown := GoOnLine(f, u.Answers, Options{})
	what := fmt.Sprintf("An earlier run %s at step %d of %d, %s, on %s, with the answers:\n  %s",
		u.Outcome, u.Step, u.Of, u.Title, u.When.Local().Format("2006-01-02 15:04"), shown)
	// Kept answers are for running the same thing again without typing it
	// again. A run given flags of its own is a new one: an answer it leaves out
	// is left out on purpose, so nothing kept fills it in unless asked.
	if !self.Options.Resume && givesFlags(f, self.flags) {
		self.UI.Note(what + "\nThis run gives flags of its own, so they are not used: --resume adds them, --forget drops them.")
		return nil
	}
	use := self.Options.Resume
	if !use {
		if !self.UI.Interactive() {
			self.UI.Note(what + "\n--resume takes them, --forget drops them.")
			return nil
		}
		self.UI.Note(what)
		if use, err = self.UI.Confirm("Go on with these answers?", true); err != nil {
			return err
		}
	}
	if !use {
		return nil
	}
	if self.flags == nil {
		self.flags = map[string]string{}
	}
	for k, v := range u.Answers {
		if _, given := self.flags[k]; !given {
			self.flags[k] = v
		}
	}
	self.UI.OK("going on with the answers the run of " + u.When.Local().Format("2006-01-02 15:04") + " kept; flags given now win over them")
	return nil
}

// givesFlags says whether a run was given anything besides its subject, the
// flow's first argument.
func givesFlags(f *Flow, flags map[string]string) bool {
	for k := range flags {
		if len(f.Args) == 0 || k != f.Args[0] {
			return true
		}
	}
	return false
}

// endRun keeps the answers of a run that stopped before its end and prints
// the line that goes on; a run that finished drops what was kept for it.
func (self *Ctx) endRun(f *Flow, err error) {
	if !self.Resumable || self.total == 0 {
		// Nothing to go on from: a run that stopped before its first step
		// says itself what it needs.
		return
	}
	path, perr := runFile(f.Path, f.subject(self.Values))
	if err == nil {
		if perr == nil {
			_ = os.Remove(path)
		}
		return
	}
	if len(self.answers) == 0 {
		return
	}
	self.UI.Blank()
	// A run that agreed to every change goes on the same way.
	opts := self.Options
	opts.Yes = self.AgreesToAll()
	self.UI.Text("To go on from here, run:\n  " + GoOnLine(f, self.answers, opts))
	if self.Options.DryRun || perr != nil {
		return
	}
	u := Unfinished{Flow: strings.Join(f.Path, " "), Subject: f.subject(self.Values), When: time.Now(),
		Outcome: outcomeOf(err), Answers: self.answers}
	var se *StepError
	if errors.As(err, &se) {
		u.Step, u.Of, u.Title = se.N, self.total, se.Title
	}
	if serr := saveUnfinished(path, u); serr == nil {
		self.UI.Text("These answers are kept too: running it again offers them, --forget drops them.")
	}
}
