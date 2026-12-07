package provider

import (
	"bufio"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"sync"
	"syscall"

	"golang.org/x/sys/unix"
)

func runPiNativeWorker(input io.Reader, output io.Writer) error {
	scan := bufio.NewScanner(input)
	scan.Buffer(make([]byte, 64<<10), piNativeFrameLimit)
	writer := json.NewEncoder(output)
	var last uint64
	for scan.Scan() {
		var req piNativeRequest
		err := decodePiNativeObject(scan.Bytes(), &req, "v id "+piNativeInputFields)
		if err != nil || !req.valid() || req.Version != piNativeVersion || req.ID != last+1 {
			return errPiNativeProtocol
		}
		last = req.ID
		var end piNativeEvent
		if req.Op == "bash" {
			end = piNativeBash(req, writer)
		} else {
			end = piNativeFile(req.piNativeInput)
		}
		end.ID, end.Version, end.Kind = req.ID, piNativeVersion, "end"
		if err := writer.Encode(end); err != nil {
			return err
		}
	}
	return scan.Err()
}

func piNativeFile(in piNativeInput) (out piNativeEvent) {
	path := *in.Path
	var err error
	switch in.Op {
	case "mkdir":
		err = os.MkdirAll(path, 0755)
	case "write":
		var data []byte
		data, err = decodePiNativeData(*in.Data)
		if err != nil || len(data) > piNativeFileLimit {
			out.Error = "文件内容无效或超过 Pi 工具上限"
			return out
		}
		f, openErr := piNativeRegular(path, os.O_WRONLY|os.O_CREATE, 0644)
		if openErr != nil {
			err = openErr
			break
		}
		err = f.Truncate(0)
		if err == nil {
			_, err = f.Write(data)
		}
		err = errors.Join(err, f.Close())
	case "read", "read-access", "edit-access", "mime":
		flags := os.O_RDONLY
		if in.Op == "edit-access" {
			flags = os.O_RDWR
		}
		f, openErr := piNativeRegular(path, flags, 0)
		if openErr != nil {
			err = openErr
			break
		}
		switch in.Op {
		case "read":
			var data []byte
			data, err = io.ReadAll(io.LimitReader(f, piNativeFileLimit+1))
			if len(data) > piNativeFileLimit {
				out.Error = "文件超过 Pi 工具读取上限"
			} else if err == nil {
				out.Data = base64.StdEncoding.EncodeToString(data)
			}
		case "mime":
			const sniffBytes = 512
			var prefix [sniffBytes]byte
			var n int
			n, err = io.ReadFull(f, prefix[:])
			if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
				err = nil
			}
			if err == nil {
				mime := http.DetectContentType(prefix[:n])
				switch mime {
				case "image/png", "image/jpeg", "image/gif", "image/webp":
					out.MIME = mime
				}
			}
		}
		err = errors.Join(err, f.Close())
	default:
		err = errPiNativeProtocol
	}
	if err != nil {
		return piNativeEvent{Error: piNativeFailure(err)}
	}
	return out
}

func piNativeRegular(path string, flags int, mode os.FileMode) (*os.File, error) {
	f, err := os.OpenFile(path, flags|unix.O_NONBLOCK, mode)
	if err != nil {
		return nil, err
	}
	info, err := f.Stat()
	if err == nil && !info.Mode().IsRegular() {
		err = errors.New("文件类型未获支持")
	}
	if err != nil {
		return nil, errors.Join(err, f.Close())
	}
	return f, nil
}

func piNativeFailure(err error) string {
	switch {
	case errors.Is(err, os.ErrPermission), errors.Is(err, syscall.EROFS):
		return "操作系统拒绝访问该路径"
	case errors.Is(err, os.ErrNotExist):
		return "文件或目录不存在"
	default:
		return "Pi 工具未能完成该文件操作"
	}
}

type piNativeShellWriter struct {
	mu        sync.Mutex
	encoder   *json.Encoder
	id        uint64
	sequence  uint64
	remaining int
	truncated bool
}

func (w *piNativeShellWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	fullLength := len(p)
	if len(p) > w.remaining {
		w.truncated = true
		p = p[:w.remaining]
	}
	for len(p) > 0 {
		n := min(len(p), piNativeChunkSize)
		w.sequence++
		if err := w.encoder.Encode(piNativeEvent{Version: piNativeVersion, ID: w.id, Kind: "chunk", Sequence: w.sequence,
			Data: base64.StdEncoding.EncodeToString(p[:n])}); err != nil {
			return 0, err
		}
		w.remaining -= n
		p = p[n:]
	}
	return fullLength, nil
}

func piNativeBash(req piNativeRequest, writer *json.Encoder) piNativeEvent {
	shell := "/bin/bash"
	if _, err := os.Stat(shell); errors.Is(err, os.ErrNotExist) {
		shell = "/bin/sh"
	}
	cmd := exec.Command(shell, "-c", *req.Command)
	cmd.Dir = *req.CWD
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + os.Getenv("HOME"), "TMPDIR=" + os.Getenv("TMPDIR"),
		"LC_ALL=C", "GOTOOLCHAIN=local", "GIT_OPTIONAL_LOCKS=0"}
	if cache := os.Getenv("GOCACHE"); cache != "" {
		cmd.Env = append(cmd.Env, "GOCACHE="+cache)
	}
	if os.Getenv("HTTPS_PROXY") != "" {
		for _, key := range []string{"HTTPS_PROXY", "HTTP_PROXY", "https_proxy", "http_proxy", "AW_PUBLIC_EGRESS_CA", "NODE_EXTRA_CA_CERTS", "GIT_PROXY_SSL_CAINFO"} {
			if value := os.Getenv(key); value != "" {
				cmd.Env = append(cmd.Env, key+"="+value)
			}
		}
	} else {
		cmd.Env = append(cmd.Env, "GOPROXY=off", "GOSUMDB=off")
	}
	output := &piNativeShellWriter{encoder: writer, id: req.ID, sequence: 0, remaining: piNativeShellOutputLimit}
	cmd.Stdout, cmd.Stderr = output, output
	err := cmd.Run()
	code := 0
	if err != nil {
		var exit *exec.ExitError
		if !errors.As(err, &exit) {
			return piNativeEvent{Error: "无法在内核沙箱内启动命令", Truncated: output.truncated}
		}
		code = exit.ExitCode()
		if status, ok := exit.Sys().(syscall.WaitStatus); ok && status.Signaled() {
			code = 128 + int(status.Signal())
		}
	}
	return piNativeEvent{Exit: &code, Truncated: output.truncated}
}

func decodePiNativeData(data string) ([]byte, error) {
	if strings.ContainsAny(data, "\r\n\t ") {
		return nil, errPiNativeProtocol
	}
	return base64.StdEncoding.Strict().DecodeString(data)
}
