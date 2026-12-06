package nodes

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const maxSelfUpdateBytes = 256 << 20 // 256 MiB safety cap

// CleanupOldBinary removes any leftover `<exe>.old` binary from a prior Windows self-update.
// On Windows the previous process may take a fraction of a second to release its handle, so
// removal retries briefly in the background.
func CleanupOldBinary(exePath string) {
	if strings.TrimSpace(exePath) == "" {
		return
	}
	oldPath := exePath + ".old"
	if _, err := os.Stat(oldPath); err != nil {
		return
	}
	if os.Remove(oldPath) == nil {
		return
	}
	go func() {
		for _, delay := range []time.Duration{
			250 * time.Millisecond,
			600 * time.Millisecond,
			1200 * time.Millisecond,
			2500 * time.Millisecond,
		} {
			time.Sleep(delay)
			if err := os.Remove(oldPath); err == nil || os.IsNotExist(err) {
				return
			}
		}
	}()
}

// ValidateBinaryHeader sanity-checks that a downloaded executable begins with the
// expected OS binary magic bytes so a corrupted or HTML proxy error page can never
// replace the running agent.
func ValidateBinaryHeader(path, targetOS string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	var hdr [4]byte
	if _, err := io.ReadFull(f, hdr[:]); err != nil {
		return fmt.Errorf("下载文件过小或损坏: %w", err)
	}
	switch strings.ToLower(strings.TrimSpace(targetOS)) {
	case "windows":
		if hdr[0] != 'M' || hdr[1] != 'Z' {
			return errors.New("下载文件不是有效的 Windows 可执行文件 (缺少 PE MZ 文件头)")
		}
	case "linux":
		if hdr[0] != 0x7f || hdr[1] != 'E' || hdr[2] != 'L' || hdr[3] != 'F' {
			return errors.New("下载文件不是有效的 Linux 可执行文件 (缺少 ELF 文件头)")
		}
	case "darwin":
		// Mach-O 32/64/Fat magic numbers (big or little endian)
		magic := uint32(hdr[0])<<24 | uint32(hdr[1])<<16 | uint32(hdr[2])<<8 | uint32(hdr[3])
		switch magic {
		case 0xfeedface, 0xcefaedfe, 0xfeedfacf, 0xcffaedfe, 0xcafebabe, 0xbebafeca:
		default:
			return errors.New("下载文件不是有效的 macOS 可执行文件 (缺少 Mach-O 文件头)")
		}
	}
	return nil
}

// DownloadAndVerifyBinary streams the Hub's binary for (targetOS, targetArch) into destPath,
// verifies its SHA-256 matches expectedSHA, and checks its executable header.
func DownloadAndVerifyBinary(
	ctx context.Context,
	client *http.Client,
	httpBase, token, targetOS, targetArch, expectedSHA, destPath string,
) error {
	expectedSHA = strings.ToLower(strings.TrimSpace(expectedSHA))
	if len(expectedSHA) != 64 {
		return fmt.Errorf("无效的目标 SHA-256: %q", expectedSHA)
	}
	if client == nil {
		client = &http.Client{Timeout: 3 * time.Minute}
	}
	dlURL := fmt.Sprintf("%s/api/nodes/binary/download?os=%s&arch=%s",
		strings.TrimRight(httpBase, "/"),
		url.QueryEscape(targetOS),
		url.QueryEscape(targetArch),
	)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, dlURL, nil)
	if err != nil {
		return err
	}
	req.Header.Set(NodeTokenHeader, token)

	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("下载新版 agu 失败: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return fmt.Errorf("下载新版 agu 返回 HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}

	if err := os.MkdirAll(filepath.Dir(destPath), 0o755); err != nil {
		return err
	}
	_ = os.Remove(destPath)
	out, err := os.OpenFile(destPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755)
	if err != nil {
		return fmt.Errorf("创建临时更新文件失败: %w", err)
	}

	h := sha256.New()
	limited := io.LimitReader(resp.Body, maxSelfUpdateBytes+1)
	written, copyErr := io.Copy(io.MultiWriter(out, h), limited)
	closeErr := out.Close()
	if copyErr != nil {
		_ = os.Remove(destPath)
		return fmt.Errorf("写入新版 agu 失败: %w", copyErr)
	}
	if closeErr != nil {
		_ = os.Remove(destPath)
		return fmt.Errorf("关闭临时更新文件失败: %w", closeErr)
	}
	if written <= 0 {
		_ = os.Remove(destPath)
		return errors.New("下载的新版 agu 文件为空")
	}
	if written > maxSelfUpdateBytes {
		_ = os.Remove(destPath)
		return fmt.Errorf("下载文件超出安全上限 (%d MiB)", maxSelfUpdateBytes>>20)
	}

	actualSHA := hex.EncodeToString(h.Sum(nil))
	if !strings.EqualFold(actualSHA, expectedSHA) {
		_ = os.Remove(destPath)
		return fmt.Errorf("SHA-256 校验不匹配（期望 %s，实际 %s）", expectedSHA[:12], actualSHA[:12])
	}
	if err := ValidateBinaryHeader(destPath, targetOS); err != nil {
		_ = os.Remove(destPath)
		return err
	}
	return nil
}

func shortSHA(sha string) string {
	s := strings.TrimSpace(sha)
	if len(s) > 10 {
		return s[:10]
	}
	return s
}
