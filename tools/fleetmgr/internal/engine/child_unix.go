//go:build unix && !linux

package engine

import "syscall"

// childAttrs: there is no signal on the parent's death here, so each child
// fleetmgr starts has a time limit of its own as the backstop. The child has
// a process group of its own, out of the terminal's reach.
func childAttrs() *syscall.SysProcAttr { return &syscall.SysProcAttr{Setpgid: true} }

// ChildrenEndWithParent: not here; each child needs a time limit of its own.
const ChildrenEndWithParent = false
