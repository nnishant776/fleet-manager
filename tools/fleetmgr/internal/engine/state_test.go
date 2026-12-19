package engine

import "testing"

type counted struct{ n int }

func (self *counted) step(*Ctx) error {
	self.n++
	return nil
}

type other struct{ n int }

// Every step of a run gets the same state, and a run of its own another.
func TestStateIsTheRunsOwn(t *testing.T) {
	x := &Ctx{}
	step := Method((*counted).step)
	for range 3 {
		if err := step(x); err != nil {
			t.Fatal(err)
		}
	}
	if n := State[counted](x).n; n != 3 {
		t.Fatalf("n = %d after 3 steps, want 3", n)
	}
	if n := State[other](x).n; n != 0 {
		t.Fatalf("another type shares the state: n = %d", n)
	}
	if n := State[counted](&Ctx{}).n; n != 0 {
		t.Fatalf("another run shares the state: n = %d", n)
	}
}
