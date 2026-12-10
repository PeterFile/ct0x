package provider

import (
	"context"
	"debug/elf"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"agentworkspace/internal/domain"
	"golang.org/x/sys/unix"
)

func piMachineSandboxAvailable() bool {
	if _, err := os.Stat("/usr/bin/bwrap"); err != nil {
		return false
	}
	abi, _, errno := unix.Syscall(unix.SYS_LANDLOCK_CREATE_RULESET, 0, 0, unix.LANDLOCK_CREATE_RULESET_VERSION)
	return errno == 0 && abi >= 4
}

func runPiMachineModel(ctx context.Context, plan piMachinePlan, current func() bool, req protectedModelRequest,
	options piMachineOptions) (reply machineModelReply, err error) {
	reply.state = domain.CompactionFailed
	if err := ctx.Err(); err != nil {
		return reply, err
	}
	if !current() {
		return reply, domain.Unavailable
	}
	root, err := os.MkdirTemp("/tmp", "aw-machine-pi-")
	if err != nil {
		return reply, err
	}
	retain := false
	defer func() {
		if !retain {
			_ = os.RemoveAll(root)
		}
	}()
	cwd := filepath.Join(root, "empty")
	if err := os.Mkdir(cwd, 0700); err != nil {
		return reply, err
	}
	launch, err := prepareLinuxPiMachine(plan, root, cwd, req)
	if err != nil {
		return reply, err
	}
	probeArgs := []string{"auth", "check", "--provider", plan.model.Provider, "--model", plan.model.Model, "--json", "--no-refresh"}
	executable := plan.binding.files[0].path
	offline, err := nativeControlCommand(executable, probeArgs, cwd, launch)
	if err != nil {
		return reply, err
	}
	probeCtx, cancelProbe := context.WithTimeout(ctx, probeTimeout)
	probe := exec.CommandContext(probeCtx, offline.Path, offline.Args[1:]...)
	probe.Env = offline.Env
	probeErr := verifyPiMachineAccount(probe, plan.model)
	cancelProbe()
	if probeErr != nil || !current() {
		return reply, fmt.Errorf("Pi 机器推理的本地账户探测未通过: %w", domain.Unavailable)
	}

	dial := options.dial
	if dial == nil {
		dial = nativeModelDialer()
	}
	proxy, err := newNativeModelEgressWithDial(ctx, root, plan.egressDestination, dial)
	if err != nil {
		return reply, err
	}
	defer proxy.Close()
	if err := launch.add(proxy.SocketPath, nativeControlEgressSocket, unix.S_IFSOCK, 0, false); err != nil {
		return reply, err
	}
	launch.Egress = true
	if len(options.modelCA) > 0 {
		if err := stageNativePiFile(&launch, root, "fixture-ca.pem", nativePiModelCA, options.modelCA); err != nil {
			return reply, err
		}
		launch.PiFixtureCA = true
	}
	command, err := nativeControlCommand(executable, piMachineRPCArgs(plan, req), cwd, launch)
	if err != nil {
		return reply, err
	}
	w, err := startWire(ctx, command, plan.binding.launchGate(req.bind))
	if err != nil {
		return reply, err
	}
	defer func() {
		if ctx.Err() != nil {
			killProtectedModelProcess(w)
		}
		if _, absent, _ := w.finish(nil); !absent {
			retain = true
			if reply.provider != "" {
				reply.state = domain.CompactionRequested
			}
			err = protocolError
		} else {
			reply.process = w.identity
		}
	}()
	reply, err = exchangePiMachineModel(w, plan, current, req)
	if err != nil {
		return reply, fmt.Errorf("Pi 机器推理协议未完成: %w", err)
	}
	return reply, nil
}

func prepareLinuxPiMachine(plan piMachinePlan, root, cwd string, req protectedModelRequest) (nativeControlPlan, error) {
	launch := nativeControlPlan{Profile: nativePiProfile, ModelOnly: true, PiMachine: true}
	if err := nativeControlPrivate(cwd, unix.S_IFDIR); err != nil {
		return launch, err
	}
	if children, err := os.ReadDir(cwd); err != nil || len(children) != 0 {
		return launch, domain.Forbidden
	}
	if err := launch.add(cwd, cwd, unix.S_IFDIR, nativeControlDirRead, false); err != nil {
		return launch, err
	}
	auth := plan.auth.file
	var identity unix.Stat_t
	if err := unix.Lstat(auth.path, &identity); err != nil || identity.Nlink != 1 || identity.Ino != auth.inode || uint64(identity.Dev) != auth.device {
		return launch, domain.Unavailable
	}
	if err := launch.add(auth.path, filepath.Join(launch.Profile, "auth.json"), unix.S_IFREG, nativeControlFileRead, false); err != nil {
		return launch, err
	}
	mount := launch.Mounts[len(launch.Mounts)-1]
	if mount.Device != auth.device || mount.Inode != auth.inode {
		return launch, domain.Unavailable
	}
	if err := addLinuxPiMachineRuntime(&launch, plan.binding); err != nil {
		return launch, err
	}
	if !plan.builtinCatalog {
		config, err := piMachineModelConfig(plan, req)
		if err != nil {
			return launch, err
		}
		if err := stageNativePiFile(&launch, root, "models.json", filepath.Join(launch.Profile, "models.json"), config); err != nil {
			return launch, err
		}
	}
	return launch, nil
}

func addLinuxPiMachineRuntime(launch *nativeControlPlan, binding *executableBinding) error {
	program, err := elf.Open(binding.files[0].path)
	if err != nil {
		return domain.Unavailable
	}
	defer program.Close()
	if program.Type != elf.ET_EXEC && program.Type != elf.ET_DYN {
		return domain.Unavailable
	}
	if err := addNativePiSystemFiles(launch); err != nil {
		return err
	}
	for _, segment := range program.Progs {
		if segment.Type == elf.PT_INTERP {
			raw, err := io.ReadAll(io.LimitReader(segment.Open(), 4097))
			interpreter := strings.TrimSuffix(string(raw), "\x00")
			if err != nil || len(raw) > 4096 || len(interpreter) == len(raw) || !filepath.IsAbs(interpreter) {
				return domain.Unavailable
			}
			if err := addNativePiLoader(launch, interpreter); err != nil {
				return err
			}
		}
	}
	for i, file := range binding.files {
		if err := nativeControlCheckCanonical(file.path); err != nil {
			return err
		}
		access := uint64(nativeControlFileRead)
		if i == 0 {
			access = nativeControlFileExec
		}
		if err := launch.add(file.path, file.path, unix.S_IFREG, access, false); err != nil {
			return err
		}
		mount := launch.Mounts[len(launch.Mounts)-1]
		if mount.Device != file.device || mount.Inode != file.inode {
			return *executableChanged
		}
	}
	bundle := filepath.Dir(binding.files[0].path)
	for _, name := range []string{"photon_rs_bg.wasm", "native/linux/prebuilds/linux-x64/linux-platform-x11.node",
		"native/linux/prebuilds/linux-arm64/linux-platform-x11.node"} {
		file := filepath.Join(bundle, name)
		if err := nativeControlCheckCanonical(file); errors.Is(err, os.ErrNotExist) {
			continue
		} else if err != nil {
			return err
		}
		if err := launch.add(file, file, unix.S_IFREG, nativeControlFileRead, false); err != nil {
			return err
		}
	}
	return binding.check()
}
