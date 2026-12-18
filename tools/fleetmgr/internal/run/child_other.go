//go:build !unix

package run

import "syscall"

func childAttrs() *syscall.SysProcAttr { return nil }

// ChildrenEndWithParent: not here; each child needs a time limit of its own.
const ChildrenEndWithParent = false
