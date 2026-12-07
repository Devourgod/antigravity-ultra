//go:build windows

package nodes

import (
	"fmt"
	"os"
	"os/exec"
	"syscall"
)

// ApplyBinarySwapAndRestart atomically swaps a running Windows executable by
// renaming it to `<exe>.old` (permitted on Windows while running), moving
// `newPath` into `exePath`, and launching the updated binary with the original
// arguments and inherited stdio. If launching fails, the swap is rolled back.
// Returns the spawned child PID on success.
func ApplyBinarySwapAndRestart(exePath, newPath string, args []string) (int, error) {
	oldPath := exePath + ".old"
	_ = os.Remove(oldPath)

	if err := os.Rename(exePath, oldPath); err != nil {
		return 0, fmt.Errorf("重命名旧版可执行文件失败: %w", err)
	}
	if err := os.Rename(newPath, exePath); err != nil {
		// Roll back so the machine is never left without agu.exe.
		_ = os.Rename(oldPath, exePath)
		return 0, fmt.Errorf("替换新版可执行文件失败: %w", err)
	}

	cmd := exec.Command(exePath, args...)
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	cmd.Env = append(os.Environ(), "AGU_AGENT_UPDATED=1")
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CreationFlags: syscall.CREATE_NEW_PROCESS_GROUP,
	}
	if wd, err := os.Getwd(); err == nil {
		cmd.Dir = wd
	}
	if err := cmd.Start(); err != nil {
		// Roll back if the new binary fails to start.
		_ = os.Rename(exePath, newPath)
		_ = os.Rename(oldPath, exePath)
		return 0, fmt.Errorf("启动新版 agu agent 失败（已回滚旧版）: %w", err)
	}
	pid := 0
	if cmd.Process != nil {
		pid = cmd.Process.Pid
		_ = cmd.Process.Release()
	}
	return pid, nil
}
