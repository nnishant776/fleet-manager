package run

import (
	"context"
	"strconv"
)

// Fake records commands instead of running them, and answers with Respond.
type Fake struct {
	Ran     []Spec
	Respond func(Spec) (Result, error)
	Started []*FakeChild // see Start
}

func (f *Fake) Run(ctx context.Context, s Spec) (Result, error) {
	// As exec does: a cancelled context starts nothing.
	if err := ctx.Err(); err != nil {
		return Result{Code: -1}, err
	}
	f.Ran = append(f.Ran, s)
	if f.Respond == nil {
		return Result{}, nil
	}
	return f.Respond(s)
}

// Commands lists what the fake ran, one string per command.
func (f *Fake) Commands() []string {
	out := make([]string, len(f.Ran))
	for i, s := range f.Ran {
		out[i] = s.String()
	}
	return out
}

// Start records the child like a command, answers with Respond, and returns
// a fake child, pid 4242 for the first, whose Stop is recorded as kill PID.
func (f *Fake) Start(s Spec) (Child, error) {
	f.Ran = append(f.Ran, s)
	if f.Respond != nil {
		if res, err := f.Respond(s); err != nil {
			return nil, &StartError{res}
		}
	}
	c := &FakeChild{pid: 4242 + len(f.Started), fake: f}
	f.Started = append(f.Started, c)
	return c, nil
}

// FakeChild is a child Fake started.
type FakeChild struct {
	pid     int
	fake    *Fake
	Ended   bool // set by a test: it ended by itself
	Stopped bool
}

func (c *FakeChild) Pid() int     { return c.pid }
func (c *FakeChild) Exited() bool { return c.Ended || c.Stopped }
func (c *FakeChild) Stop() error {
	if !c.Exited() {
		c.fake.Ran = append(c.fake.Ran, Spec{Name: "kill", Args: []string{strconv.Itoa(c.pid)}})
	}
	c.Stopped = true
	return nil
}
