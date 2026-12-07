package nodes

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"agu/internal/executor"
)

func sha256HexBytes(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func TestResolveHubBinaryAndValidation(t *testing.T) {
	if !ValidBinaryPlatform("windows", "amd64") || !ValidBinaryPlatform("linux", "arm64") {
		t.Fatal("expected valid platforms accepted")
	}
	if ValidBinaryPlatform("../windows", "amd64") || ValidBinaryPlatform("plan9", "amd64") || ValidBinaryPlatform("linux", "386") {
		t.Fatal("expected invalid platforms rejected")
	}

	binDir := t.TempDir()
	fakeLinux := append([]byte{0x7f, 'E', 'L', 'F'}, []byte("fake-agu-linux-binary-v2")...)
	linuxPath := filepath.Join(binDir, "agu-linux-amd64")
	if err := os.WriteFile(linuxPath, fakeLinux, 0o755); err != nil {
		t.Fatal(err)
	}

	meta := ResolveHubBinary("linux", "amd64", binDir)
	if !meta.Available || meta.Path != linuxPath || meta.Size != int64(len(fakeLinux)) {
		t.Fatalf("unexpected resolved meta: %+v", meta)
	}
	if meta.SHA256 != sha256HexBytes(fakeLinux) {
		t.Fatalf("unexpected sha256: got %q want %q", meta.SHA256, sha256HexBytes(fakeLinux))
	}

	// Missing platform returns Available=false cleanly
	missing := ResolveHubBinary("darwin", "arm64", binDir)
	if missing.Available {
		t.Fatalf("expected missing darwin/arm64 unavailable, got %+v", missing)
	}
}

func TestDownloadAndVerifyBinaryChecksHashAndHeader(t *testing.T) {
	goodWin := append([]byte{'M', 'Z', 0x90, 0x00}, []byte("valid-pe-payload")...)
	goodSHA := sha256HexBytes(goodWin)
	htmlPage := []byte("<html>502 Bad Gateway</html>")
	htmlSHA := sha256HexBytes(htmlPage)

	var mode atomic.Value
	mode.Store("good")

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get(NodeTokenHeader) != "tok_dl" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		if r.URL.Path != "/api/nodes/binary/download" {
			http.NotFound(w, r)
			return
		}
		switch mode.Load().(string) {
		case "good":
			w.Header().Set("Content-Type", "application/octet-stream")
			_, _ = w.Write(goodWin)
		case "html":
			_, _ = w.Write(htmlPage)
		}
	}))
	defer srv.Close()

	dst := filepath.Join(t.TempDir(), "agu.exe.new")
	// 1. Valid PE + matching SHA-256 passes
	if err := DownloadAndVerifyBinary(context.Background(), srv.Client(), srv.URL, "tok_dl", "windows", "amd64", goodSHA, dst); err != nil {
		t.Fatalf("expected valid download to succeed: %v", err)
	}
	got, err := os.ReadFile(dst)
	if err != nil || !bytes.Equal(got, goodWin) {
		t.Fatalf("downloaded bytes mismatch: err=%v", err)
	}

	// 2. Wrong SHA-256 fails and removes dst
	wrongSHA := strings.Repeat("a", 64)
	if err := DownloadAndVerifyBinary(context.Background(), srv.Client(), srv.URL, "tok_dl", "windows", "amd64", wrongSHA, dst); err == nil {
		t.Fatal("expected SHA mismatch to fail")
	}
	if _, err := os.Stat(dst); !os.IsNotExist(err) {
		t.Fatal("expected corrupt download file to be deleted")
	}

	// 3. HTML error body even with matching SHA fails PE magic check and removes dst
	mode.Store("html")
	if err := DownloadAndVerifyBinary(context.Background(), srv.Client(), srv.URL, "tok_dl", "windows", "amd64", htmlSHA, dst); err == nil {
		t.Fatal("expected invalid PE header to fail")
	}
	if _, err := os.Stat(dst); !os.IsNotExist(err) {
		t.Fatal("expected invalid header file to be deleted")
	}
}

func TestAgentAutoUpdateOnHelloAndIdleDeferral(t *testing.T) {
	newSHA := strings.Repeat("b", 64)
	oldSHA := strings.Repeat("a", 64)

	// Subtest 1: Stale agent connects -> Hub HelloAck triggers auto-update immediately
	t.Run("auto_update_on_hello", func(t *testing.T) {
		hub := NewHub(HubHooks{
			ResolveBinary: func(osName, arch string) BinaryMeta {
				return BinaryMeta{Available: true, OS: osName, Arch: arch, SHA256: newSHA, Size: 1024}
			},
		})
		defer hub.Close()

		srv := startTestNodeServer(t, hub, "nd_upd_1", "AutoWin", "tok_u1", nil)
		gotSHA := make(chan string, 1)
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()

		done := make(chan error, 1)
		go func() {
			done <- RunAgent(ctx, AgentConfig{
				ServerURL:    srv.URL,
				Token:        "tok_u1",
				Name:         "AutoWin",
				BinarySHA256: oldSHA,
				Logger:       func(string, ...any) {},
				DetectEngines: func(context.Context, string, string, string) []executor.EngineStatus {
					return []executor.EngineStatus{{Engine: executor.EngineAgy, Available: true}}
				},
				SelfUpdateHook: func(_ context.Context, targetSHA string) error {
					gotSHA <- targetSHA
					return nil
				},
			})
		}()

		select {
		case sha := <-gotSHA:
			if sha != newSHA {
				t.Fatalf("expected update SHA %q, got %q", newSHA, sha)
			}
		case <-time.After(4 * time.Second):
			t.Fatal("timed out waiting for auto-update hook")
		}
		select {
		case err := <-done:
			if err != nil {
				t.Fatalf("expected clean RunAgent exit after self-update, got %v", err)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("RunAgent did not exit cleanly after self-update")
		}
	})

	// Subtest 2: Manual update while a turn is running MUST wait until turn completes!
	t.Run("defers_update_until_turn_idle", func(t *testing.T) {
		currentHubSHA := atomic.Value{}
		currentHubSHA.Store(oldSHA)

		helloCh := make(chan OnlineNodeInfo, 1)
		hub := NewHub(HubHooks{
			OnNodeHello: func(info OnlineNodeInfo) {
				select {
				case helloCh <- info:
				default:
				}
			},
			ResolveBinary: func(osName, arch string) BinaryMeta {
				return BinaryMeta{Available: true, OS: osName, Arch: arch, SHA256: currentHubSHA.Load().(string), Size: 2048}
			},
		})
		defer hub.Close()

		nodeID := "nd_upd_defer"
		srv := startTestNodeServer(t, hub, nodeID, "BusyWin", "tok_u2", nil)

		turnStarted := make(chan struct{})
		releaseTurn := make(chan struct{})
		var turnFinished atomic.Bool
		updateTriggered := make(chan string, 1)

		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()

		go func() {
			_ = RunAgent(ctx, AgentConfig{
				ServerURL:    srv.URL,
				Token:        "tok_u2",
				Name:         "BusyWin",
				BinarySHA256: oldSHA,
				Logger:       func(string, ...any) {},
				DetectEngines: func(context.Context, string, string, string) []executor.EngineStatus {
					return []executor.EngineStatus{{Engine: executor.EngineAgy, Available: true}}
				},
				Runner: func(rctx context.Context, req executor.TurnRequest, cb executor.Callbacks) (executor.TurnResult, error) {
					close(turnStarted)
					<-releaseTurn
					turnFinished.Store(true)
					return executor.TurnResult{FinalText: "finished_safely"}, nil
				},
				SelfUpdateHook: func(_ context.Context, targetSHA string) error {
					if !turnFinished.Load() {
						t.Errorf("self-update fired BEFORE active turn finished!")
					}
					updateTriggered <- targetSHA
					return nil
				},
			})
		}()

		select {
		case info := <-helloCh:
			if info.OS != runtime.GOOS || info.BinarySHA256 != oldSHA {
				t.Fatalf("unexpected hello info: %+v", info)
			}
		case <-time.After(4 * time.Second):
			t.Fatal("timed out waiting for hello")
		}

		turnDone := make(chan error, 1)
		go func() {
			_, err := hub.RunTurn(context.Background(), nodeID, executor.TurnRequest{TurnID: "t_busy"}, executor.Callbacks{})
			turnDone <- err
		}()

		<-turnStarted

		// Hub publishes a newer binary and requests update while turn is active!
		currentHubSHA.Store(newSHA)
		if _, err := hub.RequestNodeUpdate(nodeID); err != nil {
			t.Fatalf("RequestNodeUpdate failed: %v", err)
		}

		// Update MUST NOT trigger while turn is still active
		select {
		case sha := <-updateTriggered:
			t.Fatalf("update %q triggered prematurely while turn was active!", sha)
		case <-time.After(200 * time.Millisecond):
		}

		// Finish turn -> deferred update must fire immediately!
		close(releaseTurn)
		if err := <-turnDone; err != nil {
			t.Fatalf("active turn failed: %v", err)
		}
		select {
		case sha := <-updateTriggered:
			if sha != newSHA {
				t.Fatalf("expected deferred update SHA %q, got %q", newSHA, sha)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("deferred self-update did not trigger after turn became idle")
		}
	})
}

func TestRunAgentWaitsForSelfUpdateSwapBeforeReturning(t *testing.T) {
	newSHA := strings.Repeat("d", 64)
	oldSHA := strings.Repeat("c", 64)

	hub := NewHub(HubHooks{
		ResolveBinary: func(osName, arch string) BinaryMeta {
			return BinaryMeta{Available: true, OS: osName, Arch: arch, SHA256: newSHA, Size: 1024}
		},
	})
	defer hub.Close()

	srv := startTestNodeServer(t, hub, "nd_wait_swap", "WaitWin", "tok_wait", nil)
	var swapCompleted atomic.Bool

	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()

	err := RunAgent(ctx, AgentConfig{
		ServerURL:    srv.URL,
		Token:        "tok_wait",
		Name:         "WaitWin",
		BinarySHA256: oldSHA,
		Logger:       func(string, ...any) {},
		DetectEngines: func(context.Context, string, string, string) []executor.EngineStatus {
			return []executor.EngineStatus{{Engine: executor.EngineAgy, Available: true}}
		},
		SelfUpdateHook: func(_ context.Context, targetSHA string) error {
			time.Sleep(250 * time.Millisecond)
			swapCompleted.Store(true)
			return nil
		},
	})
	if err != nil {
		t.Fatalf("RunAgent returned error: %v", err)
	}
	if !swapCompleted.Load() {
		t.Fatal("RunAgent returned BEFORE SelfUpdateHook completed — race condition regressed!")
	}
}

// TestHelperSelfUpdateChild is a real subprocess helper invoked by TestApplyBinarySwapAndRestartRealProcess.
func TestHelperSelfUpdateChild(t *testing.T) {
	marker := os.Getenv("AGU_TEST_SELFUPDATE_MARKER")
	if marker == "" {
		return
	}
	exePath, err := SelfExecutablePath()
	if err != nil {
		t.Fatalf("SelfExecutablePath: %v", err)
	}
	if os.Getenv("AGU_AGENT_UPDATED") == "1" {
		CleanupOldBinary(exePath)
		_ = os.WriteFile(marker, []byte("RELAUNCHED:"+strconv.Itoa(os.Getpid())), 0o644)
		return
	}
	newPath := exePath + ".new"
	childPID, err := ApplyBinarySwapAndRestart(exePath, newPath, []string{"-test.run=^TestHelperSelfUpdateChild$"})
	if err != nil {
		t.Fatalf("ApplyBinarySwapAndRestart: %v", err)
	}
	if childPID <= 0 {
		t.Fatalf("expected positive child PID, got %d", childPID)
	}
}

func TestApplyBinarySwapAndRestartRealProcess(t *testing.T) {
	selfExe, err := SelfExecutablePath()
	if err != nil {
		t.Fatalf("SelfExecutablePath: %v", err)
	}
	raw, err := os.ReadFile(selfExe)
	if err != nil {
		t.Fatalf("read test binary: %v", err)
	}

	tmpDir := t.TempDir()
	ext := ""
	if runtime.GOOS == "windows" {
		ext = ".exe"
	}
	exeV1 := filepath.Join(tmpDir, "fake-agu"+ext)
	exeNew := exeV1 + ".new"
	if err := os.WriteFile(exeV1, raw, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(exeNew, raw, 0o755); err != nil {
		t.Fatal(err)
	}

	marker := filepath.Join(tmpDir, "relaunched.txt")
	cmd := exec.Command(exeV1, "-test.run=^TestHelperSelfUpdateChild$")
	cmd.Dir = tmpDir
	cmd.Env = append(os.Environ(), "AGU_TEST_SELFUPDATE_MARKER="+marker)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("v1 helper failed: %v\noutput:\n%s", err, string(out))
	}

	deadline := time.Now().Add(5 * time.Second)
	var content string
	for time.Now().Before(deadline) {
		if b, rerr := os.ReadFile(marker); rerr == nil && strings.HasPrefix(string(b), "RELAUNCHED:") {
			content = strings.TrimSpace(string(b))
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if content == "" {
		t.Fatalf("relaunched v2 child process never wrote marker file! v1 output:\n%s", string(out))
	}
	if _, err := os.Stat(exeNew); !os.IsNotExist(err) {
		t.Fatalf("expected %s to have been moved into %s", exeNew, exeV1)
	}
}
