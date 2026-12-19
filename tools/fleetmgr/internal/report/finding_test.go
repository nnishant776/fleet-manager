package report

import (
	"context"
	"strings"
	"testing"
)

// lines is a Frontend that writes what it is shown as "status: text".
type lines struct {
	Frontend
	got []string
}

func (self *lines) OK(s string)          { self.got = append(self.got, "ok: "+s) }
func (self *lines) Fail(s string)        { self.got = append(self.got, "fail: "+s) }
func (self *lines) Skip(s string)        { self.got = append(self.got, "skip: "+s) }
func (self *lines) Note(s string)        { self.got = append(self.got, "note: "+s) }
func (self *lines) Bind(context.Context) {}

func TestShowPutsEachFindingOnItsLine(t *testing.T) {
	f := &lines{}
	findings := []Finding{OK("a"), Fail("b"), Skip("c"), Note("d"), Fail("e")}
	Show(f, findings...)
	if got := strings.Join(f.got, "\n"); got != "ok: a\nfail: b\nskip: c\nnote: d\nfail: e" {
		t.Fatalf("shown:\n%s", got)
	}
	if n := Failures(findings); n != 2 {
		t.Fatalf("failures = %d", n)
	}
}
