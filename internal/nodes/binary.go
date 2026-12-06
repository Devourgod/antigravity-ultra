package nodes

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
)

// BinaryMeta describes a distributable AGU executable for a target OS/architecture.
type BinaryMeta struct {
	Available bool   `json:"available"`
	OS        string `json:"os"`
	Arch      string `json:"arch"`
	SHA256    string `json:"sha256,omitempty"`
	Size      int64  `json:"size,omitempty"`
	Path      string `json:"-"`
}

type cachedHash struct {
	modTime time.Time
	size    int64
	sha256  string
}

var (
	hashCacheMu sync.RWMutex
	hashCache   = map[string]cachedHash{}
)

// ValidBinaryPlatform restricts OS and arch parameters to a strict safe allowlist.
func ValidBinaryPlatform(osName, arch string) bool {
	switch strings.ToLower(strings.TrimSpace(osName)) {
	case "windows", "linux", "darwin":
	default:
		return false
	}
	switch strings.ToLower(strings.TrimSpace(arch)) {
	case "amd64", "arm64":
	default:
		return false
	}
	return true
}

// SelfExecutablePath returns the resolved absolute path of the current running binary.
func SelfExecutablePath() (string, error) {
	exe, err := os.Executable()
	if err != nil || strings.TrimSpace(exe) == "" {
		return "", fmt.Errorf("无法定位当前可执行文件: %w", err)
	}
	if realPath, err := filepath.EvalSymlinks(exe); err == nil && strings.TrimSpace(realPath) != "" {
		return realPath, nil
	}
	return exe, nil
}

// FileSHA256 computes (and caches by path+modTime+size) the lowercase hex SHA-256 of a file.
func FileSHA256(path string) (string, int64, error) {
	clean := filepath.Clean(path)
	st, err := os.Stat(clean)
	if err != nil {
		return "", 0, err
	}
	if !st.Mode().IsRegular() {
		return "", 0, fmt.Errorf("路径不是普通文件: %s", clean)
	}

	hashCacheMu.RLock()
	if entry, ok := hashCache[clean]; ok && entry.size == st.Size() && entry.modTime.Equal(st.ModTime()) {
		hashCacheMu.RUnlock()
		return entry.sha256, entry.size, nil
	}
	hashCacheMu.RUnlock()

	f, err := os.Open(clean)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()

	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return "", 0, err
	}
	sum := hex.EncodeToString(h.Sum(nil))

	hashCacheMu.Lock()
	hashCache[clean] = cachedHash{
		modTime: st.ModTime(),
		size:    n,
		sha256:  sum,
	}
	hashCacheMu.Unlock()
	return sum, n, nil
}

// SelfBinarySHA256 returns the SHA-256 hex digest of the current running binary.
func SelfBinarySHA256() (string, error) {
	exe, err := SelfExecutablePath()
	if err != nil {
		return "", err
	}
	sum, _, err := FileSHA256(exe)
	return sum, err
}

func isGoTestBinary(path string) bool {
	base := strings.ToLower(filepath.Base(path))
	return strings.HasSuffix(base, ".test") || strings.HasSuffix(base, ".test.exe")
}

// ResolveHubBinary locates the best distributable AGU binary for (targetOS, targetArch).
// Priority:
//  1. Platform-tagged binary `agu-<os>-<arch>[.exe]` alongside the Hub binary or in extraBinDirs.
//  2. Same-platform fallback: the Hub's own running executable (skipped for `go test` binaries).
func ResolveHubBinary(targetOS, targetArch string, extraBinDirs ...string) BinaryMeta {
	osNorm := strings.ToLower(strings.TrimSpace(targetOS))
	archNorm := strings.ToLower(strings.TrimSpace(targetArch))
	meta := BinaryMeta{
		Available: false,
		OS:        osNorm,
		Arch:      archNorm,
	}
	if !ValidBinaryPlatform(osNorm, archNorm) {
		return meta
	}

	name := fmt.Sprintf("agu-%s-%s", osNorm, archNorm)
	if osNorm == "windows" {
		name += ".exe"
	}

	var dirs []string
	seenDir := map[string]bool{}
	addDir := func(d string) {
		d = strings.TrimSpace(d)
		if d == "" {
			return
		}
		clean := filepath.Clean(d)
		key := strings.ToLower(clean)
		if !seenDir[key] {
			seenDir[key] = true
			dirs = append(dirs, clean)
		}
	}

	selfExe, selfErr := SelfExecutablePath()
	if selfErr == nil && selfExe != "" {
		addDir(filepath.Dir(selfExe))
	}
	for _, d := range extraBinDirs {
		addDir(d)
	}
	if wd, err := os.Getwd(); err == nil && wd != "" {
		addDir(filepath.Join(wd, "bin"))
	}

	for _, d := range dirs {
		cand := filepath.Join(d, name)
		if sum, size, err := FileSHA256(cand); err == nil && size > 0 {
			meta.Available = true
			meta.SHA256 = sum
			meta.Size = size
			meta.Path = cand
			return meta
		}
	}

	// Same-platform fallback: serve the Hub's own running binary directly!
	if selfErr == nil && selfExe != "" && !isGoTestBinary(selfExe) &&
		osNorm == runtime.GOOS && archNorm == runtime.GOARCH {
		if sum, size, err := FileSHA256(selfExe); err == nil && size > 0 {
			meta.Available = true
			meta.SHA256 = sum
			meta.Size = size
			meta.Path = selfExe
			return meta
		}
	}

	return meta
}
