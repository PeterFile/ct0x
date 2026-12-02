package proc

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"os"
	"os/exec"
	"regexp"
	"runtime"
	"strings"
	"syscall"
	"time"
)

type VersionPolicy uint8

const (
	MetadataOnly VersionPolicy = iota
	AllowNativeVersion
)

const versionTimeout = 3 * time.Second

var semver = regexp.MustCompile(`^v?([0-9]+\.[0-9]+\.[0-9]+(?:-[0-9A-Za-z.-]+)?(?:\+[0-9A-Za-z.-]+)?)$`)

func normalizedVersion(value string) string {
	if match := semver.FindStringSubmatch(strings.TrimSpace(value)); len(match) > 0 {
		return match[1]
	}
	return ""
}

type probeKey struct {
	name, path string
}

type probeAttempt struct {
	info    os.FileInfo
	done    chan struct{}
	version string
}

func Version(ctx context.Context, name, path string, policy VersionPolicy) string {
	return host.version(ctx, name, path, policy)
}

func ProbeBoundNativeVersion(ctx context.Context, path string, unchanged func() bool) string {
	ctx, cancel := context.WithTimeout(ctx, versionTimeout)
	defer cancel()
	if !hasNativeExecutableHeader(path) || !unchanged() {
		return ""
	}
	out, err := runVersion(ctx, path)
	return reportedVersion(ctx, out, err)
}

func (f *finder) version(ctx context.Context, name, path string, policy VersionPolicy) string {
	if ctx.Err() != nil {
		return ""
	}
	explicit := policy == AllowNativeVersion
	id, owned := inspectTool(name, f.resolveWrapper(name, path, explicit), explicit)
	if !owned {
		return ""
	}
	if id.version != "" || !explicit || !nativeTool(name) {
		return id.version
	}
	return f.probeVersion(ctx, probeKey{name, id.real}, id.info)
}

func (f *finder) probeVersion(ctx context.Context, key probeKey, info os.FileInfo) string {
	f.mu.Lock()
	if attempt := f.probes[key]; attempt != nil && sameExecutable(attempt.info, info) {
		f.mu.Unlock()
		select {
		case <-attempt.done:
			return attempt.version
		case <-ctx.Done():
			return ""
		}
	}
	attempt := &probeAttempt{info: info, done: make(chan struct{})}
	if f.probes == nil {
		f.probes = make(map[probeKey]*probeAttempt)
	}
	f.probes[key] = attempt
	f.mu.Unlock()

	ctx, cancel := context.WithTimeout(ctx, versionTimeout)
	defer cancel()
	out, err := f.probe(ctx, key.path)
	version := reportedVersion(ctx, out, err)
	retry := version != "" || ctx.Err() != nil || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled)
	f.mu.Lock()
	attempt.version = version
	if retry && f.probes[key] == attempt {
		delete(f.probes, key)
	}
	close(attempt.done)
	f.mu.Unlock()
	return version
}

func reportedVersion(ctx context.Context, out string, err error) string {
	if err == nil && ctx.Err() == nil {
		for line := range strings.SplitSeq(out, "\n") {
			if version := normalizedVersion(strings.TrimPrefix(strings.TrimSpace(line), "codex-cli ")); version != "" {
				return version
			}
		}
	}
	return ""
}

func sameExecutable(a, b os.FileInfo) bool {
	return os.SameFile(a, b) && a.ModTime().Equal(b.ModTime()) && a.Size() == b.Size() && a.Mode() == b.Mode()
}

func probeNativeVersion(ctx context.Context, path string) (string, error) {
	if !hasNativeExecutableHeader(path) {
		return "", os.ErrInvalid
	}
	return runVersion(ctx, path)
}

func hasNativeExecutableHeader(path string) bool {
	file, _ := openRegular(path)
	if file == nil {
		return false
	}
	defer file.Close()
	var header [4]byte
	_, err := file.ReadAt(header[:], 0)
	return err == nil && nativeExecutable(header)
}

func nativeExecutable(header [4]byte) bool {
	magic := binary.BigEndian.Uint32(header[:])
	switch runtime.GOOS {
	case "linux":
		return magic == 0x7f454c46
	case "darwin":
		switch magic {
		case 0xfeedface, 0xfeedfacf, 0xcefaedfe, 0xcffaedfe, 0xcafebabe, 0xcafebabf:
			return true
		}
	}
	return false
}

type versionOutput struct{ bytes.Buffer }

func (o *versionOutput) Write(data []byte) (int, error) {
	if room := wrapperMax - o.Len(); room > 0 {
		o.Buffer.Write(data[:min(len(data), room)])
	}
	return len(data), nil
}

func runVersion(ctx context.Context, path string) (string, error) {
	cmd := exec.CommandContext(ctx, path, "--version")
	cmd.Dir = "/"
	cmd.Env = []string{"PATH=/usr/bin:/bin", "HOME=/dev/null", "CODEX_HOME=/dev/null", "PI_CODING_AGENT_DIR=/dev/null", "NO_COLOR=1"}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	killGroup := func() error {
		err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		if errors.Is(err, syscall.ESRCH) {
			return os.ErrProcessDone
		}
		return err
	}
	cmd.Cancel = killGroup
	cmd.WaitDelay = 250 * time.Millisecond
	var out versionOutput
	cmd.Stdout, cmd.Stderr = &out, &out
	err := cmd.Run()
	if cmd.Process != nil && (errors.Is(err, exec.ErrWaitDelay) || ctx.Err() != nil) {
		_ = killGroup()
	}
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	if errors.Is(err, exec.ErrWaitDelay) {
		return "", err
	}
	return out.String(), err
}
