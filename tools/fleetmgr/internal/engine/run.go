package engine

import (
	"context"

	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/run"
)

// The commands a step runs are run by internal/run. These names keep the
// engine's callers as they were.
type (
	Spec       = run.Spec
	Result     = run.Result
	Runner     = run.Runner
	Fake       = run.Fake
	FakeChild  = run.FakeChild
	Child      = run.Child
	Starter    = run.Starter
	StartError = run.StartError
)

// ChildrenEndWithParent says whether the kernel ends a child with fleetmgr.
const ChildrenEndWithParent = run.ChildrenEndWithParent

// Quote leaves plain words alone and single-quotes the rest.
func Quote(s string) string { return run.Quote(s) }

// Exec runs commands for real. A flow runs another fleetmgr command as
// "fleetmgr", which is how it is shown and typed; this binary runs it, and
// SubrunEnv marks it as part of the flow that runs it, which alone keeps the
// answers of an unfinished run and prints the line that goes on.
type Exec struct{}

var realExec = run.Exec{Self: "fleetmgr", SelfEnv: SubrunEnv}

func (self Exec) Run(ctx context.Context, s Spec) (Result, error) { return realExec.Run(ctx, s) }
func (self Exec) Start(s Spec) (Child, error)                     { return realExec.Start(s) }
