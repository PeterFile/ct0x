package provider

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"path/filepath"
	"strings"
)

const (
	piNativeToolPath         = "/v1/pi-native/operation"
	piNativeVersion          = 1
	piNativeFileLimit        = 8 << 20
	piNativeFrameLimit       = 16 << 20
	piNativeCommandLimit     = 64 << 10
	piNativeChunkSize        = 32 << 10
	piNativeShellOutputLimit = 4 << 20
	piNativeMaxTimeoutMs     = 2_147_483_647
)

var errPiNativeProtocol = errors.New("Pi 工具通信回执不完整或不匹配")

type piNativeInput struct {
	Op        string  `json:"op"`
	Path      *string `json:"path,omitempty"`
	Data      *string `json:"data,omitempty"`
	Command   *string `json:"command,omitempty"`
	CWD       *string `json:"cwd,omitempty"`
	TimeoutMs *int64  `json:"timeoutMs,omitempty"`
}

type piNativeRequest struct {
	Version int    `json:"v"`
	ID      uint64 `json:"id"`
	piNativeInput
}

type piNativeEvent struct {
	Version   int    `json:"v"`
	ID        uint64 `json:"id"`
	Kind      string `json:"kind"`
	Sequence  uint64 `json:"seq,omitempty"`
	Data      string `json:"data,omitempty"`
	MIME      string `json:"mime,omitempty"`
	Exit      *int   `json:"exitCode,omitempty"`
	Error     string `json:"error,omitempty"`
	Truncated bool   `json:"truncated,omitempty"`
}

const piNativeInputFields = "op path data command cwd timeoutMs"

func decodePiNativeObject(data []byte, value any, fields string) error {
	decoder := json.NewDecoder(bytes.NewReader(data))
	first, err := decoder.Token()
	if err != nil || first != json.Delim('{') {
		return errPiNativeProtocol
	}
	seen := make(map[string]bool)
	for decoder.More() {
		keyToken, err := decoder.Token()
		key, ok := keyToken.(string)
		if err != nil || !ok || seen[key] || !strings.Contains(" "+fields+" ", " "+key+" ") || strings.Contains(key, " ") {
			return errPiNativeProtocol
		}
		seen[key] = true
		var field json.RawMessage
		if err := decoder.Decode(&field); err != nil || bytes.Equal(field, []byte("null")) {
			return errPiNativeProtocol
		}
	}
	last, err := decoder.Token()
	if err != nil || last != json.Delim('}') {
		return errPiNativeProtocol
	}
	if _, err := decoder.Token(); err != io.EOF {
		return errPiNativeProtocol
	}
	if err := json.Unmarshal(data, value); err != nil {
		return errPiNativeProtocol
	}
	return nil
}

func validPiNativePath(value *string) bool {
	return value != nil && len(*value) <= 4096 && filepath.IsAbs(*value) &&
		filepath.Clean(*value) == *value && !strings.ContainsRune(*value, 0)
}

func (in piNativeInput) valid() bool {
	if in.Op == "bash" {
		return in.Path == nil && in.Data == nil && validPiNativePath(in.CWD) &&
			in.Command != nil && len(*in.Command) > 0 && len(*in.Command) <= piNativeCommandLimit &&
			!strings.ContainsRune(*in.Command, 0) &&
			(in.TimeoutMs == nil || *in.TimeoutMs > 0 && *in.TimeoutMs <= piNativeMaxTimeoutMs)
	}
	if !validPiNativePath(in.Path) || in.Command != nil || in.CWD != nil || in.TimeoutMs != nil {
		return false
	}
	switch in.Op {
	case "read", "read-access", "edit-access", "mkdir", "mime":
		return in.Data == nil
	case "write":
		return in.Data != nil && len(*in.Data) <= 4*((piNativeFileLimit+2)/3)
	default:
		return false
	}
}

func (e piNativeEvent) valid(id, sequence uint64, shell bool) bool {
	if e.Version != piNativeVersion || e.ID != id {
		return false
	}
	if e.Kind == "chunk" {
		return shell && e.Sequence == sequence && e.Data != "" && len(e.Data) <= 4*((piNativeChunkSize+2)/3) &&
			e.Error == "" && e.MIME == "" && e.Exit == nil && !e.Truncated
	}
	if e.Kind != "end" || e.Sequence != 0 {
		return false
	}
	if shell {
		return e.Data == "" && e.MIME == "" && (e.Exit != nil) != (e.Error != "")
	}
	return e.Exit == nil && !e.Truncated && (e.Error == "" || e.Data == "" && e.MIME == "")
}
