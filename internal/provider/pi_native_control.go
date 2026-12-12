//go:build linux || darwin

package provider

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"agentworkspace/internal/domain"
	"golang.org/x/sys/unix"
)

const (
	nativePiToolExtension = "pi_native_tools.ts"
	nativePiToolToken     = "pi-native-token"
	nativePiToolAck       = "pi-native-tools.ack"
	nativePiToolCommand   = "aw-pi-native-tools"
)

type piModelTarget struct {
	mu   sync.RWMutex
	dest string
}

func (t *piModelTarget) allow(dest string) {
	t.mu.Lock()
	t.dest = dest
	t.mu.Unlock()
}

func (t *piModelTarget) destination(req *http.Request) string {
	t.mu.RLock()
	dest := t.dest
	t.mu.RUnlock()
	if dest != "" && strings.EqualFold(nativeModelTunnelAddress(req), dest) {
		return dest
	}
	return ""
}

func piModelEgressDestination(baseURL string) (string, error) {
	uri, err := url.Parse(strings.TrimSpace(baseURL))
	if err != nil || uri.Scheme != "https" || uri.Hostname() == "" || uri.User != nil ||
		uri.RawQuery != "" || uri.ForceQuery || uri.Fragment != "" {
		return "", piModelMismatch
	}
	port := uri.Port()
	if port != "" && port != "443" {
		return "", piModelMismatch
	}
	host := strings.ToLower(uri.Hostname())
	if host == "localhost" || strings.HasSuffix(host, ".localhost") || host == "auth.openai.com" || host == "oauth2.googleapis.com" {
		return "", piModelMismatch
	}
	dest := net.JoinHostPort(host, "443")
	if _, err := netip.ParseAddr(host); err == nil && !nativeModelPublicAddress(dest) {
		return "", piModelMismatch
	}
	return dest, nil
}

func piOptionalModelsJSON(source string) (string, error) {
	const maxModelsJSONBytes = 4 << 20
	if source == "" {
		return "", nil
	}
	candidate := filepath.Join(source, "models.json")
	if _, err := os.Lstat(candidate); os.IsNotExist(err) {
		return "", nil
	} else if err != nil {
		return "", err
	}
	canonical, err := filepath.EvalSymlinks(candidate)
	if err != nil {
		return "", err
	}
	var st unix.Stat_t
	if err := unix.Lstat(canonical, &st); err != nil {
		return "", err
	}
	if st.Mode&unix.S_IFMT != unix.S_IFREG || st.Mode&0077 != 0 || st.Nlink != 1 ||
		st.Uid != uint32(os.Geteuid()) || st.Size < 0 || st.Size > maxModelsJSONBytes {
		return "", domain.Forbidden
	}
	return canonical, nil
}

func hasWritableNativeRoot(scope *domain.NativeExecutionScope) bool {
	return scope != nil && slices.ContainsFunc(scope.Roots, func(r domain.NativeExecutionRoot) bool { return r.Writable })
}

func activatePiNativeTools(w *wire, extension, bindingDir, activationHash string, requireWorker func() error) error {
	if err := requireWorker(); err != nil {
		return err
	}
	parent := w.ctx
	ctx, cancel := context.WithTimeout(parent, 6*time.Second)
	defer cancel()
	w.ctx = ctx
	defer func() { w.ctx = parent }()
	data, err := piResponse(w, "get_commands", map[string]any{})
	if err != nil {
		return err
	}
	var catalog struct {
		Commands []struct {
			Name, Source string
			SourceInfo   struct{ Path, Source, Scope, Origin string }
		}
	}
	if err := json.Unmarshal(data, &catalog); err != nil {
		return protocolError
	}
	matches := 0
	for _, item := range catalog.Commands {
		if item.Name != nativePiToolCommand {
			continue
		}
		if item.Source != "extension" || item.SourceInfo.Path != extension ||
			item.SourceInfo.Source != "cli" || item.SourceInfo.Scope != "temporary" || item.SourceInfo.Origin != "top-level" {
			return protocolError
		}
		matches++
	}
	if matches != 1 {
		return protocolError
	}
	data, err = piResponse(w, "prompt", map[string]any{"message": "/" + nativePiToolCommand})
	var reply struct{ Disposition string }
	if err != nil || json.Unmarshal(data, &reply) != nil || reply.Disposition != "handled" {
		return protocolError
	}
	path := filepath.Join(bindingDir, nativePiToolAck)
	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_CLOEXEC|unix.O_NONBLOCK, 0)
	if err != nil {
		return protocolError
	}
	file := os.NewFile(uintptr(fd), path)
	defer file.Close()
	var stat unix.Stat_t
	if err := unix.Fstat(fd, &stat); err != nil || stat.Mode&unix.S_IFMT != unix.S_IFREG || stat.Size != int64(len(activationHash)) {
		return protocolError
	}
	var record [64]byte
	if _, err := io.ReadFull(file, record[:]); err != nil || string(record[:]) != activationHash {
		return protocolError
	}
	return requireWorker()
}
