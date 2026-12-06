//go:build !windows

package executor

import (
	"os/exec"
	"sync"
	"syscall"
)

type processGroup struct {
	mu   sync.Mutex
	pgid int
	cmd  *exec.Cmd
}

func applyLowPriority(cmd *exec.Cmd) {
	if cmd == nil {
		return
	}
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.Setpgid = true
}

func attachProcessGroup(cmd *exec.Cmd) *processGroup {
	pg := &processGroup{cmd: cmd}
	if cmd != nil && cmd.Process != nil {
		pg.pgid = cmd.Process.Pid
	}
	return pg
}

func (pg *processGroup) Kill() {
	if pg == nil {
		return
	}
	pg.mu.Lock()
	pgid := pg.pgid
	pg.pgid = 0
	cmd := pg.cmd
	pg.mu.Unlock()
	if pgid > 0 {
		_ = syscall.Kill(-pgid, syscall.SIGKILL)
	}
	if cmd != nil && cmd.Process != nil {
		_ = cmd.Process.Kill()
	}
}

func (pg *processGroup) Release() {}
