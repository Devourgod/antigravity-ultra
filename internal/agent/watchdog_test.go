package agent

import (
	"context"
	"testing"
	"time"
)

func TestActivityWatchdogIdleAndKeepAlive(t *testing.T) {
	// 1. Active touches keep the context alive well past idleTimeout.
	ctx, w := startActivityWatchdog(context.Background(), 80*time.Millisecond, 2*time.Second)
	defer w.Stop()
	defer w.Cancel()

	for i := 0; i < 6; i++ {
		time.Sleep(30 * time.Millisecond)
		w.Touch()
		if ctx.Err() != nil {
			t.Fatalf("watchdog cancelled active session prematurely at iter %d (reason=%d)", i, w.Reason())
		}
	}

	// 2. Stopping touches triggers idle timeout cleanly.
	select {
	case <-ctx.Done():
	case <-time.After(500 * time.Millisecond):
		t.Fatal("expected idle timeout to cancel context")
	}
	if w.Reason() != watchdogReasonIdle {
		t.Fatalf("expected reason=%d (idle), got %d", watchdogReasonIdle, w.Reason())
	}
}

func TestActivityWatchdogPausesDuringHumanPermission(t *testing.T) {
	ctx, w := startActivityWatchdog(context.Background(), 60*time.Millisecond, 2*time.Second)
	defer w.Stop()
	defer w.Cancel()

	w.Pause()
	time.Sleep(150 * time.Millisecond)
	if ctx.Err() != nil {
		t.Fatalf("watchdog must not fire idle timeout while paused for human permission (reason=%d)", w.Reason())
	}
	w.Resume()

	// After resuming with no touches, idle timeout should fire.
	select {
	case <-ctx.Done():
	case <-time.After(500 * time.Millisecond):
		t.Fatal("expected idle timeout after resume")
	}
	if w.Reason() != watchdogReasonIdle {
		t.Fatalf("expected reason=%d (idle), got %d", watchdogReasonIdle, w.Reason())
	}
}

func TestActivityWatchdogMaxCeiling(t *testing.T) {
	ctx, w := startActivityWatchdog(context.Background(), 500*time.Millisecond, 90*time.Millisecond)
	defer w.Stop()
	defer w.Cancel()

	select {
	case <-ctx.Done():
	case <-time.After(500 * time.Millisecond):
		t.Fatal("expected max ceiling to cancel context")
	}
	if w.Reason() != watchdogReasonMax {
		t.Fatalf("expected reason=%d (max), got %d", watchdogReasonMax, w.Reason())
	}
}

func TestActivityWatchdogManualCancelLeavesReasonZero(t *testing.T) {
	ctx, w := startActivityWatchdog(context.Background(), 500*time.Millisecond, 2*time.Second)
	defer w.Stop()

	w.Cancel()
	<-ctx.Done()
	if w.Reason() != watchdogReasonNone {
		t.Fatalf("manual cancel should leave reason=0, got %d", w.Reason())
	}
}
