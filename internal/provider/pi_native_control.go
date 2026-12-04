//go:build linux || darwin

package provider

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"time"

	"golang.org/x/sys/unix"
)

const (
	nativePiVersion       = "1.5.2"
	nativePiProvider      = "openai-codex"
	nativePiToolExtension = "pi_native_tools.ts"
	nativePiToolToken     = "pi-native-token"
	nativePiToolAck       = "pi-native-tools.ack"
	nativePiToolCommand   = "aw-pi-native-tools"
)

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
