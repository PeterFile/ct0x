package provider

import (
	"bytes"
	"context"
	"crypto/sha256"
	"debug/macho"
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
	if parent.Err() != nil {
		return
	}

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
	binding.piNative.ready = binding.current()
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
