package provider

import (
	"context"
	"crypto/tls"
	"net/http"
	"os"
	"path/filepath"

	"agentworkspace/internal/domain"
)

func ordinaryPiIsolationAvailable() bool { return offlineSandboxAvailable() }

func prepareOrdinaryPi(ctx context.Context, binding *executableBinding, req domain.RunRequest, args []string,
	spec ordinaryPiSpec, options nativePiOptions) (_ *ordinaryPiControl, err error) {
	if !offlineSandboxAvailable() || !binding.current() {
		return nil, domain.Problem{Code: domain.Unavailable, Message: "普通 Pi 执行需要可核验的 macOS 内核沙箱"}
	}
	dir, home, cwd := canonicalPath(spec.dir), canonicalPath(spec.home), canonicalPath(req.CWD)
	sessionDir := canonicalPath(spec.sessionDir)
	if darwinPathsOverlap(cwd, dir) || darwinPathsOverlap(cwd, home) || darwinPathsOverlap(cwd, sessionDir) {
		return nil, domain.Forbidden
	}
	modelEnv, err := ordinaryPiEnvironment(home, spec.model)
	if err != nil {
		return nil, err
	}
	tmp := filepath.Join(dir, "tmp")
	if err := os.Mkdir(tmp, 0700); err != nil {
		return nil, err
	}
	cert, ca, err := nativeControlTLS()
	if err != nil {
		return nil, err
	}
	caPath := filepath.Join(dir, "proxy-ca.pem")
	if err := os.WriteFile(caPath, append(ca, options.modelCA...), 0400); err != nil {
		return nil, err
	}
	listener, err := newDarwinLoopbackListener()
	if err != nil {
		return nil, err
	}
	target := &piModelTarget{}
	dial := options.dial
	if dial == nil {
		dial = nativeModelDialer()
	}
	model := modelEgressOnListener(ctx, tls.NewListener(listener, &tls.Config{
		Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12,
	}), "", target.destination, dial)
	var mcp *http.Server
	closeLaunch := func() {
		_ = model.Close()
		if mcp != nil {
			_ = mcp.Close()
		}
	}
	defer func() {
		if err != nil {
			closeLaunch()
		}
	}()
	proxy := model.piProxy(listener.Addr().String())
	env := []string{"PATH=/usr/bin:/bin", "LC_ALL=C", "HOME=" + home, "TMPDIR=" + tmp,
		"PI_CODING_AGENT_DIR=" + home, "PI_OFFLINE=1", "DO_NOT_TRACK=1",
		"HTTP_PROXY=" + proxy, "HTTPS_PROXY=" + proxy, "NODE_EXTRA_CA_CERTS=" + caPath}
	env = append(env, modelEnv...)
	policyPath := filepath.Join(dir, "ordinary.sb")
	trees, files := isolatedInstallRoots(binding.selection.Path)
	profile := darwinNativeProfile{
		readTrees:  append([]string{dir, home, sessionDir, cwd}, trees...),
		readFiles:  append(append(files, spec.auth), spec.readOnly...),
		writeTrees: []string{dir, home, sessionDir},
		denyWrites: append(spec.protected, caPath, policyPath, spec.extension, filepath.Join(home, "mcp.json")),
		execFiles:  []string{binding.selection.Path, canonicalPath(binding.selection.Path)},
		loopback:   []string{listener.Addr().String()},
	}
	if spec.prompt != "" {
		profile.denyWrites = append(profile.denyWrites, spec.prompt)
	}
	if spec.bindingFile != "" {
		server, endpoint, err := startDarwinMCPBridge(ctx, req.MCPURL, req.MCPToken)
		if err != nil {
			return nil, err
		}
		mcp = server
		model.piBypass = []string{endpoint.Host}
		profile.loopback = append(profile.loopback, endpoint.Host)
		profile.readTrees = append(profile.readTrees, canonicalPath(filepath.Dir(spec.bindingFile)))
		env = append(env, "NO_PROXY="+endpoint.Host, "AW_MEMBER_MCP_URL="+endpoint.String(), "AW_MEMBER_MCP_BINDING_FILE="+spec.bindingFile)
	}
	cmd, err := profile.sandboxedCommand(policyPath, binding.selection.Path, cwd, env, args)
	if err != nil {
		return nil, err
	}
	return &ordinaryPiControl{command: cmd, target: target.allow, egress: model, close: closeLaunch}, nil
}
