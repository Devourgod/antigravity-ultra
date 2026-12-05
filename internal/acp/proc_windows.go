//go:build windows

package acp

import (
	"os/exec"
	"syscall"
)

// belowNormalPriorityClass is the Windows BELOW_NORMAL_PRIORITY_CLASS creation flag.
// It lowers only CPU scheduling priority so foreground desktop apps stay responsive
// during heavy builds/Playwright runs, without throttling disk I/O or capping cores
// when the machine is idle. Child processes inherit this priority automatically.
const belowNormalPriorityClass uint32 = 0x00004000

func applyLowPriority(cmd *exec.Cmd) {
	if cmd == nil {
		return
	}
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.CreationFlags |= belowNormalPriorityClass
}
