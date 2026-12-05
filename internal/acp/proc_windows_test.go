//go:build windows

package acp

import (
	"os/exec"
	"syscall"
	"testing"
)

func TestApplyLowPrioritySetsBelowNormalClass(t *testing.T) {
	cmd := exec.Command("cmd.exe", "/c", "ping -n 3 127.0.0.1 >nul")
	applyLowPriority(cmd)
	if cmd.SysProcAttr == nil || (cmd.SysProcAttr.CreationFlags&belowNormalPriorityClass) == 0 {
		t.Fatalf("expected BELOW_NORMAL_PRIORITY_CLASS flag set on SysProcAttr")
	}
	if err := cmd.Start(); err != nil {
		t.Fatalf("start child with BelowNormal priority: %v", err)
	}
	defer func() {
		_ = cmd.Process.Kill()
		_, _ = cmd.Process.Wait()
	}()

	const processQueryLimitedInfo = 0x1000
	h, err := syscall.OpenProcess(processQueryLimitedInfo, false, uint32(cmd.Process.Pid))
	if err != nil {
		t.Fatalf("OpenProcess: %v", err)
	}
	defer syscall.CloseHandle(h)

	kernel32 := syscall.NewLazyDLL("kernel32.dll")
	getPriorityClass := kernel32.NewProc("GetPriorityClass")
	prio, _, callErr := getPriorityClass.Call(uintptr(h))
	if prio == 0 {
		t.Fatalf("GetPriorityClass failed: %v", callErr)
	}
	if uint32(prio) != belowNormalPriorityClass {
		t.Fatalf("expected process priority class 0x%x (BELOW_NORMAL), got 0x%x", belowNormalPriorityClass, prio)
	}
}

func TestAttachProcessGroupKillsWindowsProcessTree(t *testing.T) {
	cmd := exec.Command("cmd.exe", "/c", "ping -n 30 127.0.0.1 >nul")
	applyLowPriority(cmd)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatalf("start child: %v", err)
	}
	pg := attachProcessGroup(cmd)
	if pg == nil || pg.job == 0 {
		t.Fatalf("expected Windows Job Object handle to be attached")
	}
	pg.Kill()
	// Reading stdout must hit EOF promptly because both cmd.exe and grandchild ping.exe were killed.
	buf := make([]byte, 16)
	_, _ = stdout.Read(buf)
	_ = cmd.Wait()
}
