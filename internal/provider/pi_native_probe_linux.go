package provider

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"debug/elf"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"

	"agentworkspace/internal/domain"
	"golang.org/x/sys/unix"
)

func nativePiCandidate(binding *executableBinding) bool {
	if binding == nil || binding.selection.ID != "pi" {
		return false
	}
	path := binding.selection.Path
	return binding.piNative.candidate || (binding.fromMetadata && filepath.Base(path) == "pi" &&
		len(binding.files) == 2 && binding.files[1].path == filepath.Join(filepath.Dir(path), "package.json"))
}

func linuxPiArch() (elf.Machine, string, bool) {
	switch runtime.GOARCH {
	case "amd64":
		return elf.EM_X86_64, "linux-x64", true
	case "arm64":
		return elf.EM_AARCH64, "linux-arm64", true
	default:
		return 0, "", false
	}
}

func probeNativePiControl(parent context.Context, binding *executableBinding) {
	if binding == nil || binding.contentSHA256 == "" || !binding.current() {
		return
	}
	ctx, cancel := context.WithTimeout(parent, probeTimeout)
	defer cancel()

	machine, arch, ok := linuxPiArch()
	if !ok {
		return
	}
	executable := binding.selection.Path
	binary, err := os.OpenFile(executable, os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return
	}
	var stat unix.Stat_t
	matchingImage := unix.Fstat(int(binary.Fd()), &stat) == nil &&
		executableFileFromStat(executable, stat) == binding.files[0] &&
		isLinuxPiELF(binary, machine, true)
	binary.Close()
	if !matchingImage {
		return
	}
	binding.piNative.candidate = true
	if !privateLinuxPiInstallationFile(stat) {
		return
	}

	dir := filepath.Dir(executable)
	manifest, metadata, err := readLinuxPiAsset(filepath.Join(dir, "package.json"))
	if err != nil {
		return
	}
	var pkg struct{ Name, Version string }
	if json.Unmarshal(metadata, &pkg) != nil || pkg.Name != "@earendil-works/pi-coding-agent" || pkg.Version != binding.version() {
		return
	}
	wasm, image, err := readLinuxPiAsset(filepath.Join(dir, "photon_rs_bg.wasm"))
	if err != nil || !bytes.HasPrefix(image, []byte("\x00asm")) {
		return
	}
	var module piNativeAsset
	prebuild := filepath.Join(dir, "native", "linux", "prebuilds", arch, "linux-platform-x11.node")
	if modAsset, modData, modErr := readLinuxPiAsset(prebuild); modErr == nil {
		if !isLinuxPiELF(bytes.NewReader(modData), machine, false) {
			return
		}
		module = modAsset
	} else if !isLinuxPiMissingAsset(prebuild) {
		return
	}
	binding.piNative.assets = [3]piNativeAsset{manifest, wasm, module}
	binding.piNative.ready = handshakeLinuxPiControl(ctx, binding)
}

func isLinuxPiMissingAsset(path string) bool {
	_, err := os.Lstat(path)
	return errors.Is(err, os.ErrNotExist)
}

func isLinuxPiELF(input io.ReaderAt, machine elf.Machine, executable bool) bool {
	file, err := elf.NewFile(input)
	if err != nil || file.Machine != machine {
		return false
	}
	if executable {
		return file.Type == elf.ET_EXEC || file.Type == elf.ET_DYN
	}
	return file.Type == elf.ET_DYN
}

func readLinuxPiAsset(path string) (piNativeAsset, []byte, error) {
	const maxSize = 8 << 20
	if real, err := filepath.EvalSymlinks(path); err != nil || real != path {
		return piNativeAsset{}, nil, executableChanged
	}
	file, err := os.OpenFile(path, os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return piNativeAsset{}, nil, executableChanged
	}
	defer file.Close()
	var stat unix.Stat_t
	if err := unix.Fstat(int(file.Fd()), &stat); err != nil || !privateLinuxPiInstallationFile(stat) ||
		stat.Size <= 0 || stat.Size > maxSize {
		return piNativeAsset{}, nil, executableChanged
	}
	asset := piNativeAsset{file: executableFileFromStat(path, stat)}
	data, err := io.ReadAll(io.LimitReader(file, stat.Size+1))
	if err != nil || int64(len(data)) != stat.Size || !asset.current() {
		return piNativeAsset{}, nil, executableChanged
	}
	asset.digest = sha256.Sum256(data)
	return asset, data, nil
}

func privateLinuxPiInstallationFile(stat unix.Stat_t) bool {
	return stat.Mode&unix.S_IFMT == unix.S_IFREG && stat.Mode&0022 == 0 && stat.Nlink == 1 &&
		(stat.Uid == 0 || stat.Uid == uint32(os.Geteuid()))
}

func checkedLinuxPiArtifacts(ctx context.Context, binding *executableBinding) ([]piNativeAsset, error) {
	if binding == nil || !binding.piNative.bound() {
		return nil, executableChanged
	}
	assets := make([]piNativeAsset, 0, len(binding.piNative.assets))
	for _, asset := range binding.piNative.assets {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if asset.file.path == "" {
			continue
		}
		current, _, err := readLinuxPiAsset(asset.file.path)
		if err != nil || current != asset {
			return nil, executableChanged
		}
		assets = append(assets, current)
	}
	return assets, nil
}

func addLinuxPiExecutableAndLoader(ctx context.Context, plan *nativeControlPlan, binding *executableBinding) error {
	if binding == nil || len(binding.files) == 0 || binding.contentSHA256 == "" || !binding.current() {
		return *executableChanged
	}
	executable := binding.files[0]
	if err := nativeControlCheckCanonical(executable.path); err != nil {
		return *executableChanged
	}
	file, err := os.OpenFile(executable.path, os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return *executableChanged
	}
	defer file.Close()
	var before, after unix.Stat_t
	if unix.Fstat(int(file.Fd()), &before) != nil || executableFileFromStat(executable.path, before) != executable ||
		!privateLinuxPiInstallationFile(before) {
		return *executableChanged
	}
	program, err := elf.NewFile(file)
	if err != nil || (program.Type != elf.ET_EXEC && program.Type != elf.ET_DYN) {
		return domain.Unavailable
	}
	for _, segment := range program.Progs {
		if segment.Type == elf.PT_INTERP {
			raw, err := io.ReadAll(io.LimitReader(segment.Open(), 4097))
			interpreter := stringsTrimNull(raw)
			if err != nil || len(raw) > 4096 || len(interpreter) == len(raw) || !filepath.IsAbs(interpreter) {
				return domain.Unavailable
			}
			if err := addNativePiLoader(plan, interpreter); err != nil {
				return err
			}
		}
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return *executableChanged
	}
	hash := sha256.New()
	if _, err := io.CopyN(hash, file, before.Size); err != nil || hex.EncodeToString(hash.Sum(nil)) != binding.contentSHA256 ||
		unix.Fstat(int(file.Fd()), &after) != nil || executableFileFromStat(executable.path, after) != executable {
		return *executableChanged
	}
	if err := plan.add(executable.path, executable.path, unix.S_IFREG, nativeControlFileExec, false); err != nil {
		return err
	}
	execMount := plan.Mounts[len(plan.Mounts)-1]
	if execMount.Device != executable.device || execMount.Inode != executable.inode {
		return *executableChanged
	}
	assets, err := checkedLinuxPiArtifacts(ctx, binding)
	if err != nil {
		return err
	}
	for _, asset := range assets {
		if err := plan.add(asset.file.path, asset.file.path, unix.S_IFREG, nativeControlFileRead, false); err != nil {
			return err
		}
		mount := plan.Mounts[len(plan.Mounts)-1]
		if mount.Device != asset.file.device || mount.Inode != asset.file.inode {
			return *executableChanged
		}
	}
	return binding.check()
}

func stringsTrimNull(raw []byte) string {
	if idx := bytes.IndexByte(raw, 0); idx >= 0 {
		raw = raw[:idx]
	}
	return string(raw)
}

func handshakeLinuxPiControl(ctx context.Context, binding *executableBinding) bool {
	if ctx.Err() != nil || !linuxCodexKernelReadiness().Ready || !binding.current() {
		return false
	}
	stage, err := os.MkdirTemp("", "aw-pi-control-probe-")
	if err != nil {
		return false
	}
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.RemoveAll(stage)
		}
	}()
	root, err := filepath.EvalSymlinks(stage)
	if err != nil {
		return false
	}
	cwd := filepath.Join(root, "cwd")
	stageFiles := filepath.Join(root, "stage")
	workDir := filepath.Join(root, "work")
	mountDir := filepath.Join(root, "mount")
	sessions := filepath.Join(root, "sessions")
	for _, path := range []string{cwd, stageFiles, workDir, mountDir, sessions} {
		if err := os.Mkdir(path, 0700); err != nil {
			return false
		}
	}
	executable := binding.selection.Path
	installation := filepath.Dir(executable)
	for _, path := range []string{cwd, root, installation} {
		if !nativePiMountRoot(path) {
			return false
		}
	}
	token := make([]byte, 32)
	if _, err := rand.Read(token); err != nil {
		return false
	}
	tokenHex := []byte(hex.EncodeToString(token))
	activation := sha256.Sum256(tokenHex)

	tools := filepath.Join(mountDir, nativePiToolExtension)
	thin := filepath.Join(mountDir, "pi_thin_mcp.mjs")
	plan := nativeControlPlan{Profile: nativePiProfile, PiStage: mountDir, PiProbe: true}
	for _, mount := range []struct {
		source, target string
		access         uint64
		writable       bool
	}{
		{cwd, cwd, nativeControlDirRead, false},
		{workDir, mountDir, nativeControlDirRead | nativeControlDirWrite, true},
		{sessions, sessions, nativeControlDirRead | nativeControlDirWrite, true},
	} {
		if err := plan.add(mount.source, mount.target, unix.S_IFDIR, mount.access, mount.writable); err != nil {
			return false
		}
	}
	for _, file := range []struct {
		name, target string
		value        []byte
	}{
		{nativePiToolExtension, tools, piNativeExtension},
		{"pi_thin_mcp.mjs", thin, piExtension},
		{nativePiToolToken, filepath.Join(mountDir, nativePiToolToken), tokenHex},
		{"settings.json", filepath.Join(nativePiProfile, "settings.json"), []byte(`{"transport":"sse","retry":{"enabled":false}}`)},
		{"mcp.json", filepath.Join(nativePiProfile, "mcp.json"), []byte(`{"mcpServers":{},"autoEnableCodemode":false}`)},
	} {
		if err := stageNativePiFile(&plan, stageFiles, file.name, file.target, file.value); err != nil {
			return false
		}
	}
	if err := addNativePiSystemFiles(&plan); err != nil {
		return false
	}
	if err := addLinuxPiExecutableAndLoader(ctx, &plan, binding); err != nil {
		return false
	}
	args := append(piRPCArgs(sessions, thin, false), "-e", tools)
	cmd, err := nativeControlCommand(executable, args, cwd, plan)
	if err != nil {
		return false
	}
	w, err := startWire(ctx, cmd, binding.launchGate(nil))
	if err != nil {
		return false
	}
	state, err := readPiState(w)
	if err == nil && (state.SessionID == "" || filepath.Dir(state.SessionFile) != sessions || state.IsStreaming || state.IsCompacting) {
		err = protocolError
	}
	if err == nil {
		err = activatePiNativeTools(w, tools, workDir, hex.EncodeToString(activation[:]), binding.check)
	}
	exit, absent, _ := w.finish(nil)
	cleanup = absent
	return err == nil && exit == 0 && absent && binding.current()
}
