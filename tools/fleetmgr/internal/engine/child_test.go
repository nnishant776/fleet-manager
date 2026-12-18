package engine

import (
	"errors"
	"strings"
	"testing"
)

func TestFakeChildrenAreRecorded(t *testing.T) {
	x, fake, _ := newCtx(Options{}, nil)
	c, err := x.Start(Spec{Name: "ssh-agent", Args: []string{"-D", "-a", "/tmp/a.sock"}})
	if err != nil {
		t.Fatal(err)
	}
	if c.Pid() != 4242 || c.Exited() {
		t.Errorf("pid %d, exited %v", c.Pid(), c.Exited())
	}
	_ = c.Stop()
	_ = c.Stop()
	if got := fake.Commands(); len(got) != 2 || got[0] != "ssh-agent -D -a /tmp/a.sock" || got[1] != "kill 4242" {
		t.Errorf("recorded %q", got)
	}
	failing, _, _ := newCtx(Options{}, func(Spec) (Result, error) {
		return Result{Code: 255, Stderr: "refused"}, errors.New("exited with code 255")
	})
	if _, err := failing.Start(Spec{Name: "ssh"}); err == nil || !strings.Contains(err.Error(), "refused") {
		t.Errorf("err = %v", err)
	}
}

func TestBeforeHooksAddUp(t *testing.T) {
	x, _, _ := newCtx(Options{Yes: true}, nil)
	var order []string
	c := Cmd("true").Before(func(*Ctx) error { order = append(order, "first"); return nil }).
		Before(func(*Ctx) error { order = append(order, "second"); return nil })
	if _, err := c.Run(x); err != nil {
		t.Fatal(err)
	}
	if strings.Join(order, " ") != "first second" {
		t.Errorf("ran %q", order)
	}
}
