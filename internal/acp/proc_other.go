//go:build !windows

package acp

import "os/exec"

func applyLowPriority(_ *exec.Cmd) {}
