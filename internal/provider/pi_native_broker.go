//go:build linux || darwin

package provider

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"os"
	"sync"
	"sync/atomic"
	"time"

	"agentworkspace/internal/domain"
)

//go:embed pi_native_tools.ts
var piNativeExtension []byte

var errPiNativeInterrupted = errors.New("Pi 原生执行通信中断，文件结果需核对")

type piNativeBroker struct {
	Token        string
	requests     *os.File
	responses    *os.File
	workerIn     *os.File
	workerOut    *os.File
	decoder      *bufio.Scanner
	server       *http.Server
	listener     net.Listener
	require      func() error
	stop         func()
	slot         chan struct{}
	halted       chan struct{}
	haltOnce     sync.Once
	closeOnce    sync.Once
	serving      atomic.Bool
	inFlight     atomic.Bool
	fault        atomic.Bool
	next         uint64
	closeErr     error
	verification *piNativeVerification
}

type piNativeVerification struct {
	cwd    string
	notify func(domain.ProviderEvent) error
	count  int
}

func newPiNativeBroker(listener net.Listener, require func() error, stop func()) (_ *piNativeBroker, err error) {
	defer func() {
		if err != nil {
			err = errors.Join(err, listener.Close())
		}
	}()
	var token [32]byte
	if _, err := rand.Read(token[:]); err != nil {
		return nil, err
	}
	requestInput, requestOutput, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	responseInput, responseOutput, err := os.Pipe()
	if err != nil {
		return nil, errors.Join(err, requestInput.Close(), requestOutput.Close())
	}
	tools := &piNativeBroker{
		Token:    hex.EncodeToString(token[:]),
		requests: requestOutput, responses: responseInput, workerIn: requestInput, workerOut: responseOutput,
		listener: listener, require: require, stop: stop,
		decoder: bufio.NewScanner(responseInput), slot: make(chan struct{}, 1), halted: make(chan struct{}),
	}
	tools.decoder.Buffer(make([]byte, 64<<10), piNativeFrameLimit)
	tools.server = &http.Server{Handler: tools, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second,
		IdleTimeout: 15 * time.Second, MaxHeaderBytes: 4 << 10}
	return tools, nil
}

func (tools *piNativeBroker) serve(ctx context.Context) {
	tools.server.BaseContext = func(net.Listener) context.Context { return ctx }
	tools.serving.Store(true)
	go func() {
		if err := tools.server.Serve(tools.listener); !errors.Is(err, http.ErrServerClosed) && !errors.Is(err, net.ErrClosed) {
			tools.interrupt()
		}
	}()
	go func() {
		select {
		case <-ctx.Done():
			tools.interrupt()
		case <-tools.halted:
		}
	}()
}

func (tools *piNativeBroker) RequireWorker() error {
	if tools.fault.Load() {
		return errPiNativeInterrupted
	}
	select {
	case <-tools.halted:
		return errPiNativeInterrupted
	default:
	}
	return tools.require()
}

func (tools *piNativeBroker) halt() {
	tools.haltOnce.Do(func() {
		close(tools.halted)
		tools.stop()
		_ = tools.requests.Close()
		_ = tools.responses.Close()
		_ = tools.workerIn.Close()
		_ = tools.workerOut.Close()
	})
}

func (tools *piNativeBroker) interrupt() {
	tools.fault.Store(true)
	tools.halt()
}

func (tools *piNativeBroker) Close() error {
	tools.closeOnce.Do(func() {
		if tools.inFlight.Load() || tools.serving.Load() && tools.RequireWorker() != nil {
			tools.fault.Store(true)
		}
		tools.halt()
		tools.closeErr = tools.server.Close()
		if err := tools.listener.Close(); !errors.Is(err, net.ErrClosed) {
			tools.closeErr = errors.Join(tools.closeErr, err)
		}
		if tools.fault.Load() {
			tools.closeErr = errors.Join(tools.closeErr, errPiNativeInterrupted)
		}
	})
	return tools.closeErr
}

func (tools *piNativeBroker) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost || r.URL.Path != piNativeToolPath || r.URL.RawPath != "" || r.URL.RawQuery != "" {
		http.NotFound(w, r)
		return
	}
	headers := r.Header.Values("Authorization")
	if len(headers) != 1 || subtle.ConstantTimeCompare([]byte(headers[0]), []byte("Bearer "+tools.Token)) != 1 {
		http.Error(w, "工具绑定无效", http.StatusUnauthorized)
		return
	}
	contentType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || contentType != "application/json" {
		http.Error(w, "工具请求格式无效", http.StatusUnsupportedMediaType)
		return
	}
	buffer, err := io.ReadAll(http.MaxBytesReader(w, r.Body, piNativeFrameLimit))
	var in piNativeInput
	if err != nil || decodePiNativeObject(buffer, &in, piNativeInputFields) != nil || !in.valid() {
		http.Error(w, "工具请求参数无效", http.StatusBadRequest)
		return
	}
	if verify := tools.verification; verify != nil {
		switch in.Op {
		case "read", "read-access", "mime":
		case "bash":
			if *in.CWD != verify.cwd {
				http.Error(w, "验证命令必须在固定代码树执行", http.StatusForbidden)
				return
			}
		default:
			http.Error(w, "验证执行端只允许读取代码树", http.StatusForbidden)
			return
		}
	}
	select {
	case tools.slot <- struct{}{}:
		defer func() { <-tools.slot }()
	case <-r.Context().Done():
		return
	case <-tools.halted:
		http.Error(w, "Pi 执行端不可用", http.StatusServiceUnavailable)
		return
	}
	if err := tools.RequireWorker(); err != nil {
		tools.interrupt()
		http.Error(w, "Pi 执行端不可用", http.StatusServiceUnavailable)
		return
	}
	tools.next++
	tools.serveOperation(w, r.Context(), piNativeRequest{Version: piNativeVersion, ID: tools.next, piNativeInput: in})
}

func (tools *piNativeBroker) serveOperation(w http.ResponseWriter, ctx context.Context, req piNativeRequest) {
	if req.TimeoutMs != nil {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, time.Duration(*req.TimeoutMs)*time.Millisecond)
		defer cancel()
	}
	if ctx.Err() != nil {
		return
	}
	tools.inFlight.Store(true)
	stopCancellation := context.AfterFunc(ctx, tools.interrupt)
	defer func() {
		tools.inFlight.Store(false)
		stopCancellation()
	}()
	if err := json.NewEncoder(tools.requests).Encode(req); err != nil {
		tools.interrupt()
		http.Error(w, "Pi 执行端不可用", http.StatusServiceUnavailable)
		return
	}
	w.Header().Set("Content-Type", "application/x-ndjson")
	w.Header().Set("Cache-Control", "no-store")
	writer := json.NewEncoder(w)
	controller := http.NewResponseController(w)
	write := func(frame piNativeEvent, flush bool) error {
		if err := controller.SetWriteDeadline(time.Now().Add(5 * time.Second)); err != nil {
			return err
		}
		defer controller.SetWriteDeadline(time.Time{})
		if err := writer.Encode(frame); err != nil {
			return err
		}
		if flush {
			return controller.Flush()
		}
		return nil
	}
	for seq := uint64(1); tools.decoder.Scan(); seq++ {
		var out piNativeEvent
		if decodePiNativeObject(tools.decoder.Bytes(), &out, "v id kind seq data mime exitCode error truncated") != nil ||
			!out.valid(req.ID, seq, req.Op == "bash") {
			break
		}
		if out.Kind == "end" {
			if tools.RequireWorker() != nil || !stopCancellation() {
				break
			}
			if verify := tools.verification; verify != nil && req.Op == "bash" && out.Error == "" &&
				out.Exit != nil && verify.count < 64 {
				digest := sha256.Sum256([]byte(*req.Command))
				verify.count++
				if err := verify.notify(domain.ProviderEvent{VerificationCommand: &domain.NativeVerificationCommand{
					ItemID: fmt.Sprintf("pi-bash-%d", req.ID), CommandSHA256: hex.EncodeToString(digest[:]), ExitCode: *out.Exit,
				}}); err != nil {
					break
				}
			}
			tools.inFlight.Store(false)
			_ = write(out, false)
			return
		}
		data, err := decodePiNativeData(out.Data)
		if err != nil || len(data) == 0 || len(data) > piNativeChunkSize {
			break
		}
		if err := write(out, true); err != nil {
			break
		}
	}
	tools.interrupt()
	reason := "Pi 执行端没有返回完整结果"
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		reason = "Pi 命令超过执行时限，已停止执行端"
	}
	_ = write(piNativeEvent{Version: piNativeVersion, ID: req.ID, Kind: "end", Error: reason}, false)
}
