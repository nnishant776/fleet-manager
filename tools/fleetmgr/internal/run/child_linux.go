//go:build linux

package run

import "syscall"

// childAttrs: the kernel sends the child SIGTERM when the thread that
// started it ends, which it does with the process, however that ends; and
// the child has a process group of its own, out of the terminal's reach.
func childAttrs() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{Pdeathsig: syscall.SIGTERM, Setpgid: true}
}

// ChildrenEndWithParent: here a child ends with this program, however it ends.
const ChildrenEndWithParent = true
