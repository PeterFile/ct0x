package provider

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/subtle"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/localsandbox"
)

//go:embed pi_native_tools.ts
var piNativeExtension []byte

var errPiNativeInterrupted = errors.New("Pi 原生执行通信中断，文件结果需核对")

type piNativeTools struct {
	SocketPath string
	Token      string
	worker     *nativeWorker
	requests   *os.File
	responses  *os.File
	workerIn   *os.File
	workerOut  *os.File
	decoder    *bufio.Scanner
	server     *http.Server
	listener   *net.UnixListener
	slot       chan struct{}
	halted     chan struct{}
	haltOnce   sync.Once
	closeOnce  sync.Once
	inFlight   atomic.Bool
	fault      atomic.Bool
	next       uint64
	receipt    *domain.NativeWorkerReceipt
	closeErr   error
}

func startPiNativeTools(ctx context.Context, req domain.RunRequest, brokerDir string, spec localsandbox.Spec,
	diagnostics *os.File, notify func(domain.ProviderEvent) error) (*piNativeTools, error) {
	tools, err := newPiNativeTools(brokerDir)
	if err != nil {
		return nil, err
	}
	err = tools.start(ctx, req, spec, diagnostics, notify)
	if err != nil {
		_, closeErr := tools.Close()
		return tools, errors.Join(err, closeErr)
	}
	return tools, nil
}

func newPiNativeTools(brokerDir string) (_ *piNativeTools, err error) {
	if !filepath.IsAbs(brokerDir) {
		return nil, domain.Invalid
	}
	info, err := os.Lstat(brokerDir)
	mount, ok := fileHostOwner(info)
	resolved, resolveErr := filepath.EvalSymlinks(brokerDir)
	if err != nil || !ok || mount != uint32(os.Geteuid()) || resolved != brokerDir || resolveErr != nil || !info.IsDir() || info.Mode().Perm() != 0700 {
		return nil, domain.Invalid
	}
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
	tools := &piNativeTools{SocketPath: filepath.Join(brokerDir, "pi-tools.sock"), Token: hex.EncodeToString(token[:]),
		requests: requestOutput, responses: responseInput, workerIn: requestInput, workerOut: responseOutput,
		decoder: bufio.NewScanner(responseInput), slot: make(chan struct{}, 1), halted: make(chan struct{})}
	defer func() {
		if err != nil {
			_, closeErr := tools.Close()
			err = errors.Join(err, closeErr)
		}
	}()
	tools.decoder.Buffer(make([]byte, 64<<10), piNativeFrameLimit)
	tools.listener, err = net.ListenUnix("unix", &net.UnixAddr{Name: tools.SocketPath, Net: "unix"})
	if err != nil {
		return nil, err
	}
	if err := os.Chmod(tools.SocketPath, 0600); err != nil {
		return nil, err
	}
	return tools, nil
}

func (tools *piNativeTools) start(ctx context.Context, req domain.RunRequest, spec localsandbox.Spec,
	diagnostics *os.File, notify func(domain.ProviderEvent) error) error {
	if req.NativeScope == nil || req.CWD != req.NativeScope.WorkingDir || notify == nil {
		return domain.Invalid
	}
	binary, err := os.Executable()
	if err != nil {
		return err
	}
	spec.ProtectedPaths = append(spec.ProtectedPaths, filepath.Dir(tools.SocketPath))
	tools.worker, err = startNativeWorker(ctx, req, binary, []string{piNativeWorkerArg}, spec, tools.workerIn, tools.workerOut, diagnostics, notify)
	_ = tools.workerIn.Close()
	_ = tools.workerOut.Close()
	if err != nil {
		return err
	}
	if err := tools.RequireWorker(); err != nil {
		return err
	}
	tools.server = &http.Server{Handler: tools, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second,
		IdleTimeout: 15 * time.Second, MaxHeaderBytes: 4 << 10, BaseContext: func(net.Listener) context.Context { return ctx }}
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
	return nil
}

func fileHostOwner(info os.FileInfo) (uint32, bool) {
	if info == nil {
		return 0, false
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, false
	}
	return stat.Uid, true
}

func (tools *piNativeTools) RequireWorker() error {
	if tools.fault.Load() {
		return errPiNativeInterrupted
	}
	select {
	case <-tools.halted:
		return errPiNativeInterrupted
	default:
	}
	if tools.worker == nil {
		return errPiNativeInterrupted
	}
	alive, err := tools.worker.attestation.Alive()
	if err != nil || !alive {
		return errPiNativeInterrupted
	}
	return nil
}

func (tools *piNativeTools) halt() {
	tools.haltOnce.Do(func() {
		close(tools.halted)
		if tools.worker != nil {
			_ = tools.worker.attestation.Stop()
		}
		_ = tools.requests.Close()
		_ = tools.responses.Close()
		_ = tools.workerIn.Close()
		_ = tools.workerOut.Close()
	})
}

func (tools *piNativeTools) interrupt() {
	tools.fault.Store(true)
	tools.halt()
}

func (tools *piNativeTools) Close() (*domain.NativeWorkerReceipt, error) {
	tools.closeOnce.Do(func() {
		if tools.inFlight.Load() || tools.worker != nil && tools.worker.lease != nil && tools.RequireWorker() != nil {
			tools.fault.Store(true)
		}
		tools.halt()
		if tools.server != nil {
			tools.closeErr = tools.server.Close()
		} else if tools.listener != nil {
			tools.closeErr = tools.listener.Close()
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		var err error
		tools.receipt, err = tools.worker.stop(ctx)
		tools.closeErr = errors.Join(tools.closeErr, err)
		if tools.fault.Load() {
			tools.closeErr = errors.Join(tools.closeErr, errPiNativeInterrupted)
		}
	})
	return tools.receipt, tools.closeErr
}

func (tools *piNativeTools) ServeHTTP(w http.ResponseWriter, r *http.Request) {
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

func (tools *piNativeTools) serveOperation(w http.ResponseWriter, ctx context.Context, req piNativeRequest) {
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
