//go:build !windows

package nodes

import (
	"fmt"
	"os"
	"syscall"
)

// ApplyBinarySwapAndRestart atomically replaces exePath on Unix/macOS and
// re-execs the updated binary in-place (preserving PID, terminal, and supervisor).
func ApplyBinarySwapAndRestart(exePath, newPath string, args []string) (int, error) {
	if err := os.Chmod(newPath, 0o755); err != nil {
		return 0, fmt.Errorf("设置新版可执行权限失败: %w", err)
	}
	if err := os.Rename(newPath, exePath); err != nil {
		return 0, fmt.Errorf("替换新版可执行文件失败: %w", err)
	}
	argv := append([]string{exePath}, args...)
	env := append(os.Environ(), "AGU_AGENT_UPDATED=1")
	if err := syscall.Exec(exePath, argv, env); err != nil {
		return 0, fmt.Errorf("原地重启新版 agu agent 失败: %w", err)
	}
	return os.Getpid(), nil
}
