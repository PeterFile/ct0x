package provider

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"sync/atomic"
	"time"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/localsandbox"
)

const openCodeRelayPort = 31843
const openCodeModelSocket = "model.sock"

type openCodeLaunch struct {
	command   *exec.Cmd
	work      string
	root      string
	dir       string
	fence     *localsandbox.Attestation
	broker    func()
	marker    string
	delivered atomic.Bool
}

func prepareOpenCodeLaunch(ctx context.Context, d *adapterDriver, questions bool) (*openCodeLaunch, error) {
	p := d.production
	if err := os.MkdirAll(p.root, 0700); err != nil {
		return nil, err
	}
	dir, err := os.MkdirTemp(p.root, "opencode-")
	if err != nil {
		return nil, err
	}
	launch := &openCodeLaunch{dir: dir, root: p.root}
	ready := false
	defer func() {
		if !ready {
			launch.close()
			launch.remove()
		}
	}()
	dir, err = filepath.EvalSymlinks(dir)
	if err != nil {
		return nil, err
	}
	launch.dir = dir
	profile := filepath.Join(dir, "profile")
	work := filepath.Join(dir, "work")
	for _, path := range []string{profile, work} {
		if err := os.Mkdir(path, 0700); err != nil {
			return nil, err
		}
	}
	config := filepath.Join(profile, "opencode.json")
	if err := os.WriteFile(config, openCodeModelConfig(p.openCode.id, openCodeRelayPort, questions), 0400); err != nil {
		return nil, err
	}
	binary := filepath.Join(dir, "opencode")
	if err := p.stageExecutable(ctx, d.Path, binary); err != nil {
		return nil, err
	}
	socket := filepath.Join(dir, openCodeModelSocket)
	listener, err := listenOpenCodeModelSocket(dir)
	if err != nil {
		problem := domain.Problem{Code: domain.Unavailable, Message: "无法创建 OpenCode 私有模型通道"}
		return nil, errors.Join(problem, err)
	}
	defer func() {
		if !ready {
			_ = listener.Close()
		}
	}()
	if err := os.Chmod(socket, 0600); err != nil {
		return nil, err
	}
	var secret [32]byte
	if _, err := rand.Read(secret[:]); err != nil {
		return nil, err
	}
	token := hex.EncodeToString(secret[:])
	server, transport := p.openCode.broker(token, &launch.delivered)
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = server.Serve(listener)
	}()
	launch.broker = func() {
		_ = server.Close()
		transport.CloseIdleConnections()
		<-done
	}
	env, err := json.Marshal([]string{
		"XDG_CONFIG_HOME=" + profile, "XDG_CACHE_HOME=" + profile, "XDG_DATA_HOME=" + profile, "XDG_STATE_HOME=" + profile,
		"OPENCODE_CONFIG=" + config, "AW_OPENCODE_RUN_CAPABILITY=" + token,
		"OPENCODE_DISABLE_AUTOUPDATE=true", "OPENCODE_DISABLE_MODELS_FETCH=true", "OPENCODE_DISABLE_DEFAULT_PLUGINS=true",
		"DO_NOT_TRACK=1", "CI=true",
	})
	if err != nil {
		return nil, err
	}
	envFile := filepath.Join(profile, "relay-env.json")
	if err := os.WriteFile(envFile, env, 0400); err != nil {
		return nil, err
	}
	launch.command, err = localsandbox.CommandWithPrivateLoopback(binary, []string{"acp"}, localsandbox.Spec{
		WorkingDir: work, PrivateDir: profile, WritableRoots: []string{work},
	}, localsandbox.PrivateLoopback{Socket: socket, Port: openCodeRelayPort, EnvFile: envFile})
	if err != nil {
		return nil, err
	}
	launch.fence, err = localsandbox.Attach(launch.command)
	if err != nil {
		return nil, err
	}
	launch.work = work
	ready = true
	return launch, nil
}

func (l *openCodeLaunch) stage(process domain.ProcessIdentity) error {
	if err := syncOpenCodeDirectory(filepath.Dir(filepath.Dir(l.root))); err != nil {
		return err
	}
	if err := syncOpenCodeDirectory(filepath.Dir(l.root)); err != nil {
		return err
	}
	err := writeSandboxProcessMarker(l.root, "opencode", sandboxProcessRecord{Process: process})
	if err == nil {
		l.marker = sandboxProcessMarker(l.root, "opencode", process)
	}
	return err
}

func (l *openCodeLaunch) arm(ctx context.Context, process domain.ProcessIdentity) error {
	startup, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	ready, err := l.fence.Ready(startup)
	if err != nil {
		return err
	}
	start, err := processStart(ready.PID)
	if err != nil {
		return err
	}
	worker := domain.NativeWorkerIdentity{PID: ready.PID, StartedAt: start, BootID: process.BootID,
		PIDNamespace: strconv.FormatUint(ready.PIDNamespace, 10), NetworkNamespace: strconv.FormatUint(ready.NetworkNamespace, 10),
		LandlockABI: ready.LandlockABI}
	return writeSandboxProcessMarker(l.root, "opencode", sandboxProcessRecord{Process: process, Worker: &worker})
}

func (l *openCodeLaunch) drained() bool {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if alive, err := l.fence.Alive(); err != nil || alive && l.fence.Stop() != nil {
		return false
	}
	return l.fence.Drained(ctx) == nil
}

func (l *openCodeLaunch) close() {
	if l.fence != nil {
		_ = l.fence.Close()
	}
	if l.broker != nil {
		l.broker()
	}
}

func (l *openCodeLaunch) remove() {
	if l.marker != "" {
		_ = os.Remove(l.marker)
	}
	_ = os.RemoveAll(l.dir)
}

type sandboxProcessRecord struct {
	Process domain.ProcessIdentity       `json:"process"`
	Worker  *domain.NativeWorkerIdentity `json:"worker,omitempty"`
}

func sandboxProcessMarker(root, transport string, process domain.ProcessIdentity) string {
	data, _ := json.Marshal(process)
	hash := sha256.Sum256(data)
	return filepath.Join(root, transport+"-process-"+hex.EncodeToString(hash[:])+".json")
}

func writeSandboxProcessMarker(root, transport string, record sandboxProcessRecord) error {
	file, err := os.CreateTemp(root, "."+transport+"-process-")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	err = json.NewEncoder(file).Encode(record)
	if err == nil {
		err = file.Sync()
	}
	if err := errors.Join(err, file.Close()); err != nil {
		return err
	}
	if err := os.Rename(file.Name(), sandboxProcessMarker(root, transport, record.Process)); err != nil {
		return err
	}
	return syncOpenCodeDirectory(root)
}

func syncOpenCodeDirectory(path string) error {
	dir, err := os.Open(path)
	if err != nil {
		return err
	}
	return errors.Join(dir.Sync(), dir.Close())
}

func inspectSandboxMarkers(ctx context.Context, root string, process domain.ProcessIdentity) (domain.ProcessState, error) {
	state, err := inspectSandboxProcess(ctx, root, process, "opencode")
	if err != nil || state != domain.ProcessAbsent {
		return state, err
	}
	return inspectSandboxProcess(ctx, root, process, "pty")
}

func inspectSandboxProcess(ctx context.Context, root string, process domain.ProcessIdentity, transport string) (domain.ProcessState, error) {
	if root == "" {
		return domain.ProcessAbsent, nil
	}
	path := sandboxProcessMarker(root, transport, process)
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return domain.ProcessAbsent, nil
	}
	if err != nil {
		return "", err
	}
	var record sandboxProcessRecord
	if json.Unmarshal(data, &record) != nil || record.Process != process {
		return domain.ProcessMismatch, nil
	}
	if record.Worker == nil {
		return domain.ProcessAbsent, nil
	}
	return inspectNativeWorker(ctx, *record.Worker)
}
