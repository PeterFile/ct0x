package provider

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"debug/macho"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"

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

func probeNativePiControl(parent context.Context, binding *executableBinding) {
	if binding.contentSHA256 == "" || !binding.current() {
		return
	}
	ctx, cancel := context.WithTimeout(parent, probeTimeout)
	defer cancel()

	var cpu macho.Cpu
	var arch string
	switch runtime.GOARCH {
	case "amd64":
		cpu, arch = macho.CpuAmd64, "darwin-x64"
	case "arm64":
		cpu, arch = macho.CpuArm64, "darwin-arm64"
	default:
		return
	}
	executable := binding.selection.Path
	binary, err := os.OpenFile(executable, os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return
	}
	var stat unix.Stat_t
	matchingImage := unix.Fstat(int(binary.Fd()), &stat) == nil && stat.Mode&unix.S_IFMT == unix.S_IFREG &&
		executableFileFromStat(executable, stat) == binding.files[0] && isDarwinPiImage(binary, cpu, macho.TypeExec)
	binary.Close()
	if !matchingImage {
		return
	}
	binding.piNative.candidate = true
	if !privateDarwinPiInstallationFile(stat) {
		return
	}

	dir := filepath.Dir(executable)
	manifest, metadata, err := readDarwinPiAsset(filepath.Join(dir, "package.json"))
	if err != nil {
		return
	}
	var pkg struct{ Name, Version string }
	if json.Unmarshal(metadata, &pkg) != nil || pkg.Name != "@earendil-works/pi-coding-agent" || pkg.Version != binding.version() {
		return
	}
	wasm, image, err := readDarwinPiAsset(filepath.Join(dir, "photon_rs_bg.wasm"))
	if err != nil || !bytes.HasPrefix(image, []byte("\x00asm")) {
		return
	}
	module, image, err := readDarwinPiAsset(filepath.Join(dir, "native", "darwin", "prebuilds", arch, "darwin-platform.node"))
	if err != nil || !isDarwinPiImage(bytes.NewReader(image), cpu, macho.TypeBundle) {
		return
	}
	binding.piNative.assets = [3]piNativeAsset{manifest, wasm, module}
	binding.piNative.ready = handshakeDarwinPiControl(ctx, binding)
}

func isDarwinPiImage(input io.ReaderAt, cpu macho.Cpu, kind macho.Type) bool {
	fat, err := macho.NewFatFile(input)
	if err == nil {
		for _, arch := range fat.Arches {
			if arch.Cpu == cpu && arch.Type == kind {
				return true
			}
		}
		return false
	}
	if !errors.Is(err, macho.ErrNotFat) {
		return false
	}
	image, err := macho.NewFile(input)
	return err == nil && image.Cpu == cpu && image.Type == kind
}

func readDarwinPiAsset(path string) (piNativeAsset, []byte, error) {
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
	if err := unix.Fstat(int(file.Fd()), &stat); err != nil || !privateDarwinPiInstallationFile(stat) ||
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

func privateDarwinPiInstallationFile(stat unix.Stat_t) bool {
	return stat.Mode&unix.S_IFMT == unix.S_IFREG && stat.Mode&0022 == 0 && stat.Nlink == 1 &&
		(stat.Uid == 0 || stat.Uid == uint32(os.Geteuid()))
}

func handshakeDarwinPiControl(ctx context.Context, binding *executableBinding) bool {
	if ctx.Err() != nil || !offlineSandboxAvailable() || !binding.current() {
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
	home, sessions := filepath.Join(root, "home"), filepath.Join(root, "sessions")
	for _, path := range []string{home, sessions} {
		if err := os.Mkdir(path, 0700); err != nil {
			return false
		}
	}
	token := make([]byte, 32)
	if _, err := rand.Read(token); err != nil {
		return false
	}
	tokenHex := []byte(hex.EncodeToString(token))
	activation := sha256.Sum256(tokenHex)
	tools, thin := filepath.Join(root, nativePiToolExtension), filepath.Join(root, "pi_thin_mcp.mjs")
	tokenFile, ackFile := filepath.Join(root, nativePiToolToken), filepath.Join(root, nativePiToolAck)
	protected := []struct {
		path string
		data []byte
	}{
		{tools, piNativeExtension}, {thin, piExtension}, {tokenFile, tokenHex},
		{filepath.Join(home, "settings.json"), []byte(`{"transport":"sse","retry":{"enabled":false}}`)},
		{filepath.Join(home, "mcp.json"), []byte(`{"mcpServers":{},"autoEnableCodemode":false}`)},
	}
	var denyWrites []string
	for _, file := range protected {
		if err := os.WriteFile(file.path, file.data, 0400); err != nil {
			return false
		}
		denyWrites = append(denyWrites, file.path)
	}
	executable := binding.selection.Path
	readFiles := []string{executable}
	for _, asset := range binding.piNative.assets {
		readFiles = append(readFiles, asset.file.path)
	}
	profile := darwinNativeProfile{
		readTrees: []string{root}, readFiles: readFiles, writeTrees: []string{root},
		denyWrites: denyWrites, execFiles: []string{executable},
	}
	env := []string{
		"PATH=/usr/bin:/bin", "LC_ALL=C", "HOME=" + home, "TMPDIR=" + root,
		"PI_CODING_AGENT_DIR=" + home, "PI_OFFLINE=1", "DO_NOT_TRACK=1",
		"AW_PI_NATIVE_URL=http://127.0.0.1:9" + piNativeToolPath,
		"AW_PI_NATIVE_TOKEN_FILE=" + tokenFile, "AW_PI_NATIVE_ACK_FILE=" + ackFile,
	}
	args := append(piRPCArgs(sessions, thin, false), "-e", tools)
	cmd, err := profile.sandboxedCommand(filepath.Join(root, "probe.sbpl"), executable, root, env, args)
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
		err = activatePiNativeTools(w, tools, root, hex.EncodeToString(activation[:]), binding.check)
	}
	exit, absent, _ := w.finish(nil)
	cleanup = absent
	return err == nil && exit == 0 && absent && binding.current()
}
