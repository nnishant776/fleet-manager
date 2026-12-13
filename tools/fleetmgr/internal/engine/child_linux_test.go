//go:build linux

package engine

import (
	"syscall"
	"testing"
)

func TestChildrenEndWithFleetmgr(t *testing.T) {
	if a := childAttrs(); a == nil || a.Pdeathsig != syscall.SIGTERM {
		t.Errorf("children do not end with fleetmgr: %+v", a)
	}
	if !ChildrenEndWithParent {
		t.Error("ChildrenEndWithParent is false on Linux")
	}
}
