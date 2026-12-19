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

func (self *Fake) Run(ctx context.Context, s Spec) (Result, error) {
	// As exec does: a cancelled context starts nothing.
	if err := ctx.Err(); err != nil {
		return Result{Code: -1}, err
	}
	self.Ran = append(self.Ran, s)
	if self.Respond == nil {
		return Result{}, nil
	}
	return self.Respond(s)
}

// Commands lists what the fake ran, one string per command.
func (self *Fake) Commands() []string {
	out := make([]string, len(self.Ran))
	for i, s := range self.Ran {
		out[i] = s.String()
	}
	return out
}

// Start records the child like a command, answers with Respond, and returns
// a fake child, pid 4242 for the first, whose Stop is recorded as kill PID.
func (self *Fake) Start(s Spec) (Child, error) {
	self.Ran = append(self.Ran, s)
	if self.Respond != nil {
		if res, err := self.Respond(s); err != nil {
			return nil, &StartError{res}
		}
	}
	c := &FakeChild{pid: 4242 + len(self.Started), fake: self}
	self.Started = append(self.Started, c)
	return c, nil
}

// FakeChild is a child Fake started.
type FakeChild struct {
	pid     int
	fake    *Fake
	Ended   bool // set by a test: it ended by itself
	Stopped bool
}

func (self *FakeChild) Pid() int     { return self.pid }
func (self *FakeChild) Exited() bool { return self.Ended || self.Stopped }
func (self *FakeChild) Stop() error {
	if !self.Exited() {
		self.fake.Ran = append(self.fake.Ran, Spec{Name: "kill", Args: []string{strconv.Itoa(self.pid)}})
	}
	self.Stopped = true
	return nil
}
