package provider

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"time"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/proc"
)

var versionPattern = regexp.MustCompile(`^([0-9]+)\.([0-9]+)\.([0-9]+)(-[A-Za-z0-9.-]+)?(?:\+[A-Za-z0-9.-]+)?$`)

const probeTimeout = 12 * time.Second
const openCodeProbeTimeout = 25 * time.Second
const openCodeBatchProbeTimeout = 8 * time.Second

func supported(version string, min [3]int) bool {
	match := versionPattern.FindStringSubmatch(version)
	if match == nil {
		return false
	}
	for i, expected := range min {
		n, err := strconv.Atoi(match[i+1])
		if err != nil {
			return false
		}
		if n != expected {
			return n > expected
		}
	}
	return match[4] == ""
}

type cliProbe struct {
	status                domain.ProviderStatus
	handshake             func(context.Context, string, *executableBinding, *domain.ProviderStatus)
	prepareBinding        func(context.Context, *executableBinding)
	verifiedBeforeTimeout bool
}

func (p *codexDriver) Probe(ctx context.Context) (domain.ProviderStatus, error) {
	probe := &cliProbe{}
	probe.handshake = probe.probeCodex
	return p.probeOne(ctx, probeTimeout, probe), ctx.Err()
}

func (p *piDriver) Probe(ctx context.Context) (domain.ProviderStatus, error) {
	probe := &cliProbe{handshake: p.probePi, prepareBinding: probeNativePiControl}
	probe.status.Connection.SelectedModel = p.piModelChoice()
	return p.probeOne(ctx, probeTimeout, probe), ctx.Err()
}

func (p *claudeDriver) Probe(ctx context.Context) (domain.ProviderStatus, error) {
	return p.probeOne(ctx, probeTimeout, &cliProbe{handshake: p.probeClaude}), ctx.Err()
}

func (p *openCodeDriver) Probe(ctx context.Context) (domain.ProviderStatus, error) {
	return p.probeOne(ctx, openCodeProbeTimeout, &cliProbe{handshake: p.probeOpenCode}), ctx.Err()
}

func (p *openCodeDriver) probeBatch(ctx context.Context) (domain.ProviderStatus, error) {
	timeout := openCodeBatchProbeTimeout
	if deadline, ok := ctx.Deadline(); ok {
		timeout = min(timeout, time.Until(deadline)*4/5)
	}
	return p.probeOne(ctx, timeout, &cliProbe{handshake: p.probeOpenCode}), ctx.Err()
}

func (p *cliBinary) probeOne(ctx context.Context, timeout time.Duration, probe *cliProbe) (out domain.ProviderStatus) {
	parent := ctx
	s := probe.status
	s.DriverSpec = p.Spec()
	s.BoundaryEnforcement, s.BoundaryReason = boundaryCapability()
	p.beginExecutableProbe()
	remembered := false
	defer func() {
		if !remembered && parent.Err() == nil {
			p.forgetExecutable(s.Path)
		}
	}()
	s.Install, s.Account, s.Connectivity = domain.InstallMissing, domain.AccountUnknown, domain.ConnectivityUnchecked
	s.CheckedAt, s.Trust = time.Now().UTC(), domain.TrustedLocal
	choice := p.choice()
	path, allowNativeVersion, err := p.installation(choice)
	switch {
	case errors.Is(err, domain.Invalid):
		s.Install, s.Evidence = domain.InstallIncompatible, "无法确认可执行程序属于此提供方"
		return s
	case errors.Is(err, domain.Conflict):
		s.Install, s.Evidence = domain.InstallIncompatible, "所选可执行路径已指向其他安装"
		return s
	case err != nil:
		s.Evidence = "找不到可执行程序"
		if p.configuredPath == "" && choice.Path == "" {
			s.Evidence = "未找到可确认归属的可执行程序，可使用 --provider-path " + s.ID + "=<path> 指定绝对路径"
		}
		return s
	}
	s.Path = path
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	s.Install = domain.InstallIncompatible
	changedExecutable := s
	changedExecutable.Evidence = "探测期间可执行程序发生变化"
	binding := inspectExecutable(s.ID, path)
	if binding == nil || !binding.current() {
		return changedExecutable
	}
	version := binding.version
	selected := choice.Path != ""
	if selected || (version == "" && allowNativeVersion) || (p.nativeCandidate != nil && p.nativeCandidate(binding)) || p.versionFromHandshake {
		binding.contentSHA256 = binding.digest(ctx)
		if binding.contentSHA256 == "" || !binding.current() {
			return changedExecutable
		}
	}
	if selected && binding.contentSHA256 != choice.ContentSHA256 {
		s.Evidence = "无法确认所选可执行文件与已验证内容一致，请恢复原文件或重新选择安装"
		return s
	}
	if version == "" {
		switch {
		case selected && !p.versionFromHandshake:
			version = proc.ProbeBoundNativeVersion(ctx, path, binding.current)
		case allowNativeVersion:
			version = proc.Version(ctx, s.ID, path, proc.AllowNativeVersion)
		}
	}
	s.Version = version
	binding.version = version
	if !binding.current() {
		return changedExecutable
	}
	defer func() {
		if out.Version != "" {
			out.Version = p.versionPrefix + out.Version
		}
		bindingCtx := ctx
		if probe.verifiedBeforeTimeout {
			bindingCtx = parent
		}
		if !binding.current() || (bindingCtx.Err() == nil && !binding.matchesMetadata(bindingCtx)) {
			out = changedExecutable
			return
		}
		if out.Install != domain.InstallPresent {
			return
		}
		remember := bindingCtx.Err() == nil && (binding.fromMetadata || out.Account != domain.AccountUnknown || out.ObservedCapabilities.Resume || p.versionFromHandshake)
		if remember && probe.prepareBinding != nil {
			probe.prepareBinding(parent, binding)
			if !binding.current() {
				out = changedExecutable
				return
			}
		}
		out.ExecutableIdentity = binding.identity(binding.contentSHA256)
		if remember {
			if selected && binding.fromMetadata {
				out.DiscoveredExecutableIdentity = binding.identity("")
			}
			binding.selection = out.Selection()
			binding.capabilities = out.ObservedCapabilities
			binding.accountReady = out.Account == domain.AccountLoggedIn || out.Account == domain.AccountNotRequired
			p.rememberExecutable(binding)
			remembered = true
		}
	}()
	if selected && (!p.versionFromHandshake || version != "") && version != choice.Version {
		s.Evidence = "所选版本已变化或无法确认，请重新选择"
		return s
	}
	if (!p.versionFromHandshake || version != "") && !supported(version, p.minimum) {
		s.Evidence = "无法确认程序版本兼容"
		return s
	}
	if binding.fromMetadata {
		s.Install = domain.InstallPresent
	}
	probe.handshake(ctx, path, binding, &s)
	if p.versionFromHandshake {
		if s.Version == "" {
			s.Install = domain.InstallIncompatible
			if s.Evidence == "" {
				s.Evidence = "无法确认程序版本兼容"
			}
			return s
		}
		if selected && s.Version != choice.Version {
			s.Install = domain.InstallIncompatible
			s.Evidence = "所选版本已变化或无法确认，请重新选择"
			return s
		}
		binding.version = s.Version
		if !supported(s.Version, p.minimum) {
			s.Install = domain.InstallIncompatible
			s.Evidence = "无法确认程序版本兼容"
			return s
		}
	}
	return s
}

func probeDirectory(s *domain.ProviderStatus) (root, dir string, ok bool) {
	root, err := os.MkdirTemp("", "agent-workspace-probe-")
	if err != nil {
		s.Evidence = "无法创建独立探测目录"
		return "", "", false
	}
	dir = filepath.Join(root, "run")
	if os.Mkdir(dir, 0700) != nil {
		_ = os.RemoveAll(root)
		return "", "", false
	}
	return root, dir, true
}

func startProbeWire(ctx context.Context, cmd *exec.Cmd, root string, binding *executableBinding, s *domain.ProviderStatus) *wire {
	cmd.Dir = root
	var launch func(domain.ProviderEvent) error
	if binding.contentSHA256 != "" {
		launch = binding.launchGate(nil)
	}
	w, err := startWire(ctx, cmd, launch)
	if err != nil {
		s.Evidence = "无法启动只读协议探测"
		return nil
	}
	return w
}
