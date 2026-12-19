package trust

import (
	"errors"
	"testing"
)

// line is a history a ← b ← c, and x apart from it.
func line(a, b string) (bool, error) {
	order := map[string]int{"a": 1, "b": 2, "c": 3}
	if a == "x" || b == "x" {
		return a == b, nil
	}
	return order[a] <= order[b], nil
}

func TestJudge(t *testing.T) {
	for name, c := range map[string]struct {
		trusted, commit string
		pinned          bool
		want            Verdict
	}{
		"no record":         {"", "b", false, First},
		"no record, pinned": {"", "b", true, First},
		"the record":        {"b", "b", false, Same},
		"ahead":             {"b", "c", false, Ahead},
		"ahead, pinned":     {"b", "c", true, Ahead},
		"behind":            {"b", "a", false, Behind},
		"behind, pinned":    {"b", "a", true, OnLine},
		"apart":             {"b", "x", false, Apart},
		"apart, pinned":     {"b", "x", true, Apart},
	} {
		got, err := Judge(c.trusted, c.commit, c.pinned, line)
		if err != nil || got != c.want {
			t.Errorf("%s: got %v, %v; want %v", name, got, err, c.want)
		}
	}
}

func TestJudgeWhenTheHistoryCannotTell(t *testing.T) {
	cannot := errors.New("a shallow clone")
	aheadFails := func(a, b string) (bool, error) { return false, cannot }
	for _, pinned := range []bool{false, true} {
		if _, err := Judge("b", "c", pinned, aheadFails); err != cannot {
			t.Errorf("pinned %v: whether it is ahead: %v", pinned, err)
		}
	}
	behindFails := func(a, b string) (bool, error) {
		if a == "b" {
			return false, nil
		}
		return false, cannot
	}
	if v, err := Judge("b", "a", false, behindFails); err != nil || v != Apart {
		t.Errorf("a tip: %v, %v; want it refused as apart", v, err)
	}
	if _, err := Judge("b", "a", true, behindFails); err != cannot {
		t.Errorf("a pin: %v", err)
	}
}
