package provider

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/localsandbox"
	"agentworkspace/internal/proc"
)

const openCodeRelayPort = 31843
const openCodeModelSocket = "model.sock"

type openCodeLaunch struct {
	command       *exec.Cmd
	work          string
	root          string
	dir           string
	fence         *localsandbox.Attestation
	gate          *workerGate
	broker        func()
	marker        string
	delivered     atomic.Bool
	configuredMCP bool
}

func prepareOpenCodeLaunch(ctx context.Context, d *adapterDriver, req domain.RunRequest) (*openCodeLaunch, domain.RunRequest, error) {
	p := d.production
	if err := os.MkdirAll(p.root, 0700); err != nil {
		return nil, req, err
	}
	dir, err := os.MkdirTemp(p.root, "opencode-")
	if err != nil {
		return nil, req, err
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
		return nil, req, err
	}
	launch.dir = dir
	profile := filepath.Join(dir, "profile")
	work := filepath.Join(dir, "work")
	for _, path := range []string{profile, work} {
		if err := os.Mkdir(path, 0700); err != nil {
			return nil, req, err
		}
	}
	launch.work, err = d.launchDirectory(req, work)
	if err != nil {
		return nil, req, err
	}
	req.CWD = launch.work
	caps := d.Capabilities
	data := profile
	roots := []string{launch.work}
	if req.AccountHome != "" {
		roots = append(roots, req.AccountHome)
	}
	if caps.Resume || caps.Compact {
		data, err = adapterSessionDirectory(filepath.Dir(dir), d.ID, req)
		if err != nil {
			return nil, req, err
		}
		roots = append(roots, data)
	}
	binary := d.Path
	direct := d.direct()
	if !direct {
		binary = filepath.Join(dir, "opencode")
		if err := p.stageExecutable(ctx, d.Path, binary); err != nil {
			return nil, req, err
		}
	}
	tools := openCodeTools{questions: req.OpenQuestion != nil, workspace: caps.Workspace}
	tools.member, tools.network = d.relay(req)
	var secret [32]byte
	if _, err := rand.Read(secret[:]); err != nil {
		return nil, req, err
	}
	token := hex.EncodeToString(secret[:])
	port, err := launch.startModel(ctx, d, token, tools, req)
	if err != nil {
		return nil, req, err
	}
	localURL := "http://127.0.0.1:" + strconv.Itoa(int(port))
	if tools.member {
		if !direct {
			req.MCPURL = localURL + domain.MemberMCPPath
		}
		if supported(d.Version, [3]int{2, 5, 1}) {
			tools.configuredMCP, err = acpLoopbackMCP(req)
			if err != nil {
				return nil, req, err
			}
			launch.configuredMCP = true
		}
	}
	config := filepath.Join(profile, "opencode.json")
	if err := os.WriteFile(config, openCodeModelConfig(p.openCode.id, port, tools), 0400); err != nil {
		return nil, req, err
	}
	args := append([]string{"acp"}, d.Args...)
	var env []string
	if direct {
		env = append(env, "PATH="+proc.UserPath(), "TMPDIR="+profile)
	}
	for _, entry := range d.Env {
		key, _, _ := strings.Cut(entry, "=")
		switch key {
		case "OPENCODE_CONFIG_CONTENT", "OPENCODE_CONFIG_DIR", "OPENCODE_PERMISSION", "OPENCODE_DB":
			continue
		}
		env = append(env, entry)
	}
	env = append(env, "HOME="+profile, "XDG_CONFIG_HOME="+profile, "XDG_CACHE_HOME="+profile, "XDG_DATA_HOME="+data, "XDG_STATE_HOME="+profile)
	env = append(env, d.accountEnvironment(req)...)
	if data != profile {
		env = append(env, "AW_SESSION_DIR="+data)
		if req.AccountHome != "" && d.AccountSpec != nil && d.AccountSpec.HomeEnvVar == "XDG_DATA_HOME" {
			env = append(env, "OPENCODE_DB="+filepath.Join(data, "opencode.db"))
		}
	}
	env = append(env, "OPENCODE_CONFIG="+config, "AW_OPENCODE_RUN_CAPABILITY="+token,
		"NO_PROXY=127.0.0.1,localhost,::1", "no_proxy=127.0.0.1,localhost,::1",
		"OPENCODE_DISABLE_PROJECT_CONFIG=1", "OPENCODE_DISABLE_AUTOUPDATE=true", "OPENCODE_DISABLE_MODELS_FETCH=true", "OPENCODE_DISABLE_DEFAULT_PLUGINS=true",
		"DO_NOT_TRACK=1", "CI=true")
	if direct {
		launch.command = exec.Command(binary, args...)
		launch.command.Dir, launch.command.Env = launch.work, cleanProcessEnv(env, launch.work)
		if req.Boundary != nil {
			boundary, err := wrapBoundaryCommand(launch.command, d.workspaceBoundary(req, launch.work), boundaryLaunch{
				PolicyDir: dir, ExecutableFiles: []executableFile{d.file}, WritableRoots: append(roots, profile),
			})
			if err != nil {
				return nil, req, err
			}
			launch.gate = boundary.gate
		}
		ready = true
		return launch, req, nil
	}
	if tools.network {
		env = append(env, "HTTP_PROXY="+localURL, "HTTPS_PROXY="+localURL, "http_proxy="+localURL, "https_proxy="+localURL)
	}
	contents, err := json.Marshal(env)
	if err != nil {
		return nil, req, err
	}
	envFile := filepath.Join(profile, "relay-env.json")
	if err := os.WriteFile(envFile, contents, 0400); err != nil {
		return nil, req, err
	}
	readOnly, roots, markers := d.workspaceGrants(req, roots)
	launch.command, err = localsandbox.CommandWithPrivateLoopback(binary, args, localsandbox.Spec{
		WorkingDir: launch.work, PrivateDir: profile, ReadOnlyRoots: readOnly, WritableRoots: roots, ReadOnlyFiles: markers,
	}, localsandbox.PrivateLoopback{Socket: filepath.Join(dir, openCodeModelSocket), Port: port, EnvFile: envFile, Tunnel: tools.network || tools.member})
	if err != nil {
		return nil, req, err
	}
	launch.fence, err = localsandbox.Attach(launch.command)
	if err != nil {
		return nil, req, err
	}
	ready = true
	return launch, req, nil
}

func (l *openCodeLaunch) startModel(ctx context.Context, d *adapterDriver, token string, tools openCodeTools, req domain.RunRequest) (uint16, error) {
	direct := d.direct()
	var listener net.Listener
	var err error
	port := uint16(openCodeRelayPort)
	if direct {
		listener, err = net.Listen("tcp4", "127.0.0.1:0")
		if err == nil {
			port = uint16(listener.Addr().(*net.TCPAddr).Port)
		}
	} else {
		listener, err = listenOpenCodeModelSocket(l.dir)
		if err == nil {
			if err = os.Chmod(filepath.Join(l.dir, openCodeModelSocket), 0600); err != nil {
				_ = listener.Close()
			}
		}
	}
	if err != nil {
		problem := domain.Problem{Code: domain.Unavailable, Message: "无法创建 OpenCode 私有模型通道"}
		return 0, errors.Join(problem, err)
	}
	server, transport := d.production.openCode.broker(token, &l.delivered, req.ClaimToken, req.MCPToken)
	if !direct && (tools.member || tools.network) {
		cfg := adapterProxyConfig{modelHandler: server.Handler, allowPublicEgress: tools.network}
		if tools.member {
			cfg.mcpURL, cfg.mcpToken = req.MCPURL, req.MCPToken
		}
		proxy, err := newAdapterProxyOnListener(ctx, listener, cfg)
		if err != nil {
			return 0, err
		}
		l.broker = func() {
			_ = proxy.Close()
			transport.CloseIdleConnections()
		}
		return port, nil
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = server.Serve(listener)
	}()
	l.broker = func() {
		_ = server.Close()
		transport.CloseIdleConnections()
		<-done
	}
	return port, nil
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
