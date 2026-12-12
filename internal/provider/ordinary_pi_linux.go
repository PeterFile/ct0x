package provider

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"

	"agentworkspace/internal/domain"
	"golang.org/x/sys/unix"
)

func ordinaryPiIsolationAvailable() bool { return piMachineSandboxAvailable() }

func prepareOrdinaryPi(ctx context.Context, binding *executableBinding, req domain.RunRequest, args []string,
	spec ordinaryPiSpec, options nativePiOptions) (_ *ordinaryPiControl, err error) {
	if !piMachineSandboxAvailable() || !binding.current() {
		return nil, domain.Problem{Code: domain.Unavailable, Message: "普通 Pi 执行需要可核验的 Linux 内核沙箱"}
	}
	cwd := canonicalPath(req.CWD)
	if !nativePiMountRoot(cwd) || nativeControlOverlap(cwd, spec.dir) || nativeControlOverlap(cwd, spec.sessionDir) {
		return nil, domain.Forbidden
	}
	modelEnv, err := ordinaryPiEnvironment(spec.home, spec.model)
	if err != nil {
		return nil, err
	}
	stage, err := os.MkdirTemp("/tmp", "aw-ordinary-pi-")
	if err != nil {
		return nil, err
	}
	var model *nativeModelEgress
	var mcp *nativeControlMCPBridge
	var envPipe *os.File
	closeLaunch := func() {
		if envPipe != nil {
			_ = envPipe.Close()
		}
		if model != nil {
			_ = model.Close()
		}
		if mcp != nil {
			_ = mcp.Close()
		}
		_ = os.RemoveAll(stage)
	}
	defer func() {
		if err != nil {
			closeLaunch()
		}
	}()
	target := &piModelTarget{}
	dial := options.dial
	if dial == nil {
		dial = nativeModelDialer()
	}
	model, err = newNativeModelEgressWithDial(ctx, stage, target.destination, dial)
	if err != nil {
		return nil, err
	}
	plan := nativeControlPlan{Profile: nativePiProfile, PiOrdinary: true, ModelOnly: true, Egress: true, PiEnvironment: len(modelEnv) != 0}
	if err := addLinuxPiMachineRuntime(&plan, binding); err != nil {
		return nil, err
	}
	for _, mount := range []struct {
		path     string
		writable bool
	}{
		{cwd, false}, {spec.dir, true}, {spec.sessionDir, true},
	} {
		access := uint64(nativeControlDirRead)
		if mount.writable {
			access |= nativeControlDirWrite
		}
		if err := plan.add(mount.path, mount.path, unix.S_IFDIR, access, mount.writable); err != nil {
			return nil, err
		}
	}
	if err := plan.add(model.SocketPath, nativeControlEgressSocket, unix.S_IFSOCK, 0, false); err != nil {
		return nil, err
	}
	for _, folder := range []string{"auth.json", "models.json", "settings.json", "mcp.json"} {
		source, err := filepath.EvalSymlinks(filepath.Join(spec.home, folder))
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if err := plan.add(source, filepath.Join(plan.Profile, folder), unix.S_IFREG, nativeControlFileRead, false); err != nil {
			return nil, err
		}
	}
	for _, path := range []string{spec.extension, spec.prompt} {
		if path != "" {
			if err := plan.add(path, path, unix.S_IFREG, nativeControlFileRead, false); err != nil {
				return nil, err
			}
		}
	}
	if spec.bindingFile != "" {
		endpoint, err := nativeControlMCPEndpoint(req.MCPURL)
		if err != nil {
			return nil, err
		}
		dir := filepath.Dir(spec.bindingFile)
		if nativeControlOverlap(cwd, dir) {
			return nil, domain.Forbidden
		}
		if err := plan.add(dir, dir, unix.S_IFDIR, nativeControlDirRead, false); err != nil {
			return nil, err
		}
		socket := filepath.Join(stage, "mcp.sock")
		mcp, err = startNativeControlSessionMCPBridge(ctx, socket, req.MCPURL, req.MCPToken)
		if err != nil {
			return nil, err
		}
		if err := plan.add(socket, nativeControlMCPSocket, unix.S_IFSOCK, 0, false); err != nil {
			return nil, err
		}
		model.piBypass = []string{nativeControlAddress(nativeControlMCPPort)}
		plan.MCP, plan.PiMCPPath, plan.PiBinding = true, endpoint.Path, spec.bindingFile
	}
	if len(options.modelCA) != 0 {
		if err := stageNativePiFile(&plan, stage, "fixture-ca.pem", nativePiModelCA, options.modelCA); err != nil {
			return nil, err
		}
		plan.PiFixtureCA = true
	}
	cmd, err := nativeControlCommand(binding.selection.Path, args, cwd, plan)
	if err != nil {
		return nil, err
	}
	if plan.PiEnvironment {
		envPipe, err = ordinaryPiEnvironmentChannel(modelEnv)
		if err != nil {
			return nil, err
		}
		cmd.ExtraFiles = []*os.File{envPipe}
	}
	return &ordinaryPiControl{command: cmd, target: target.allow, egress: model, close: closeLaunch}, nil
}

func ordinaryPiEnvironmentChannel(env []string) (*os.File, error) {
	payload, err := json.Marshal(env)
	if err != nil || len(payload) > nativePiEnvironmentLimit {
		return nil, domain.Unavailable
	}
	sockets, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_SEQPACKET|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	defer unix.Close(sockets[1])
	n, err := unix.SendmsgN(sockets[1], payload, nil, nil, unix.MSG_NOSIGNAL|unix.MSG_DONTWAIT)
	if err != nil || n != len(payload) {
		_ = unix.Close(sockets[0])
		return nil, domain.Unavailable
	}
	return os.NewFile(uintptr(sockets[0]), "pi-environment"), nil
}
