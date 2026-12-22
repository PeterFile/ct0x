package provider

import (
	"context"
	"crypto/tls"
	"fmt"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	"agentworkspace/internal/domain"
)

func piMachineSandboxAvailable() bool { return offlineSandboxAvailable() }

func preparePiMachineProcess(ctx, lifetime context.Context, plan piMachinePlan, current func() bool,
	req MachineModelRequest, options piMachineOptions) (_ routeLaunch, err error) {
	if !current() || ctx.Err() != nil {
		return routeLaunch{}, domain.Unavailable
	}
	root, err := os.MkdirTemp("/private/tmp", "aw-machine-pi-")
	if err != nil {
		return routeLaunch{}, err
	}
	cleanup := func() { _ = os.RemoveAll(root) }
	defer func() {
		if err != nil {
			cleanup()
		}
	}()
	cwd, tmp := filepath.Join(root, "empty"), filepath.Join(root, "tmp")
	for _, folder := range []string{cwd, tmp} {
		if err := os.Mkdir(folder, 0700); err != nil {
			return routeLaunch{}, err
		}
	}
	home, auth, _, cleanHome, err := prepareDarwinNativePiHome(root, plan.binding.pi().account.source, plan.local != nil)
	if err != nil {
		return routeLaunch{}, err
	}
	defer func() {
		if err != nil {
			cleanHome()
		}
	}()
	if (plan.auth.file.path != "" && auth != plan.auth.file.path) || !current() {
		return routeLaunch{}, domain.Unavailable
	}
	if !plan.builtinCatalog {
		modelConfig, err := piMachineModelConfig(plan, req)
		if err != nil {
			return routeLaunch{}, err
		}
		if err := os.WriteFile(filepath.Join(home, "models.json"), modelConfig, 0400); err != nil {
			return routeLaunch{}, err
		}
	}
	executable := plan.binding.files[0].path
	environment := []string{"PATH=/usr/bin:/bin", "LC_ALL=C", "HOME=" + home, "TMPDIR=" + tmp,
		"PI_CODING_AGENT_DIR=" + home, "PI_OFFLINE=1", "DO_NOT_TRACK=1"}
	probeProfile := filepath.Join(root, "probe.sb")
	if err := writePiMachineProfile(probeProfile, root, home, tmp, plan, ""); err != nil {
		return routeLaunch{}, err
	}
	probeCtx, stopProbe := context.WithTimeout(ctx, probeTimeout)
	probe := exec.CommandContext(probeCtx, routeSandbox, "-f", probeProfile, executable, "auth", "check", "--provider",
		plan.model.Provider, "--model", plan.model.Model, "--json", "--no-refresh")
	probe.Dir, probe.Env = cwd, environment
	probeErr := verifyPiMachineAccount(probe, plan.model)
	stopProbe()
	if probeErr != nil || !current() {
		return routeLaunch{}, fmt.Errorf("Pi 机器推理的本地账户探测未通过: %w", domain.Unavailable)
	}

	cert, ca, err := nativeControlTLS()
	if err != nil {
		return routeLaunch{}, err
	}
	caPath := filepath.Join(root, "proxy-ca.pem")
	if err := os.WriteFile(caPath, append(ca, options.modelCA...), 0400); err != nil {
		return routeLaunch{}, err
	}
	listener, err := newDarwinLoopbackListener()
	if err != nil {
		return routeLaunch{}, err
	}
	if options.dial == nil {
		options.dial = nativeModelDialer()
	}
	proxy := modelEgressOnListener(lifetime, tls.NewListener(listener, &tls.Config{
		Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12,
	}), "", plan.egressDestination, options.dial)
	defer func() {
		if err != nil {
			_ = proxy.Close()
		}
	}()
	address := listener.Addr().String()
	modelProfile := filepath.Join(root, "model.sb")
	if err := writePiMachineProfile(modelProfile, root, home, tmp, plan, address); err != nil {
		return routeLaunch{}, err
	}
	proxy.piLocal.Store(plan.local)
	proxyURL := proxy.piProxy(address)
	command := exec.Command(routeSandbox, append([]string{"-f", modelProfile, executable}, piMachineRPCArgs(plan, req)...)...)
	command.Dir = cwd
	command.Env = append(environment, "HTTPS_PROXY="+proxyURL, "HTTP_PROXY="+proxyURL, "NODE_EXTRA_CA_CERTS="+caPath)
	return routeLaunch{
		command: command, current: current, stop: func() { _ = proxy.Close() },
		cleanup: func() {
			cleanHome()
			cleanup()
		},
		kernel: true,
	}, nil
}

func writePiMachineProfile(path, root, home, tmp string, plan piMachinePlan, proxy string) error {
	policy := strings.Builder{}
	policy.WriteString("(version 1)\n(deny default)\n(allow process-info* (target same-sandbox))\n")
	policy.WriteString("(allow sysctl-read)\n(allow file-read-metadata)\n(allow process-fork)\n")
	files := []string{"/", "/System/Volumes/Data", "/dev/null", "/dev/random", "/dev/urandom"}
	for _, file := range plan.binding.files {
		files = append(files, file.path)
	}
	if plan.auth.file.path != "" {
		files = append(files, plan.auth.file.path)
	}
	darwinFileRule(&policy, "allow", "process-exec", "literal", []string{plan.binding.files[0].path})
	darwinFileRule(&policy, "allow", "file-read*", "subpath", []string{
		root, home, "/System/Library", "/Library/Apple/System/Library", "/usr/lib", "/usr/share/icu", "/private/etc", "/etc",
	})
	darwinFileRule(&policy, "allow", "file-read*", "literal", files)
	darwinFileRule(&policy, "allow", "file-write*", "subpath", []string{home, tmp})
	darwinFileRule(&policy, "allow", "file-write*", "literal", []string{"/dev/null"})
	protected := []string{filepath.Join(home, "auth.json"), filepath.Join(home, "models.json")}
	if plan.auth.file.path != "" {
		protected = append(protected, plan.auth.file.path)
	}
	darwinFileRule(&policy, "deny", "file-write*", "literal", protected)
	if proxy != "" {
		endpoint, err := netip.ParseAddrPort(proxy)
		if err != nil || endpoint.Addr() != netip.AddrFrom4([4]byte{127, 0, 0, 1}) || endpoint.Port() == 0 {
			return domain.Unavailable
		}
		policy.WriteString(`(allow network-outbound (remote ip "localhost:` + strconv.Itoa(int(endpoint.Port())) + `"))` + "\n")
	}
	return os.WriteFile(path, []byte(policy.String()), 0400)
}
