package provider

import (
	"context"
	"debug/elf"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"golang.org/x/sys/unix"
)

type linuxCodexInstallation struct {
	main, manifest, helper executableFile
}

func linuxCodexModeFiles(ctx context.Context, binary, version string) (linuxCodexInstallation, error) {
	var empty linuxCodexInstallation
	if err := ctx.Err(); err != nil {
		return empty, err
	}
	bin := filepath.Dir(binary)
	bundle := filepath.Dir(bin)
	if filepath.Base(binary) != "codex" || filepath.Base(bin) != "bin" {
		return empty, linuxCodexModeUnavailable
	}
	helperPath := filepath.Join(bin, linuxCodexModeName)
	if _, err := os.Lstat(helperPath); errors.Is(err, os.ErrNotExist) {
		helperPath = filepath.Join(bundle, "codex-resources", linuxCodexModeName)
	}
	for _, path := range []string{bundle, bin, filepath.Dir(helperPath)} {
		var st unix.Stat_t
		if err := unix.Lstat(path, &st); err != nil || st.Mode&unix.S_IFMT != unix.S_IFDIR ||
			st.Mode&0022 != 0 || (st.Uid != 0 && st.Uid != uint32(os.Geteuid())) {
			return empty, linuxCodexModeUnavailable
		}
	}
	main, err := linuxCodexModeArtifact(binary, true)
	if err != nil || !linuxCodexModeELF(main) {
		return empty, linuxCodexModeUnavailable
	}
	helper, err := linuxCodexModeArtifact(helperPath, true)
	if err != nil || !linuxCodexModeELF(helper) || (helper.device == main.device && helper.inode == main.inode) {
		return empty, linuxCodexModeUnavailable
	}
	manifest, err := linuxCodexModeArtifact(filepath.Join(bundle, "codex-package.json"), false)
	if err != nil || !linuxCodexModeManifest(manifest, version) {
		return empty, linuxCodexModeUnavailable
	}
	installation := linuxCodexInstallation{main: main, manifest: manifest, helper: helper}
	if !installation.current() {
		return empty, executableChanged
	}
	return installation, ctx.Err()
}

func (install linuxCodexInstallation) current() bool {
	for _, prior := range []executableFile{install.main, install.manifest, install.helper} {
		current, err := linuxCodexModeArtifact(prior.path, prior.mode&0111 != 0)
		if err != nil || current != prior {
			return false
		}
	}
	return true
}

func linuxCodexModeManifest(stamp executableFile, version string) bool {
	file, err := openLinuxCodexModeArtifact(stamp)
	if err != nil {
		return false
	}
	defer file.Close()
	const manifestLimit = 64 << 10
	data, err := io.ReadAll(io.LimitReader(file, manifestLimit+1))
	if err != nil || len(data) > manifestLimit {
		return false
	}
	var manifest struct {
		LayoutVersion                                               int
		Version, Variant, Target, Entrypoint, PathDir, ResourcesDir string
	}
	version = strings.TrimPrefix(version, "codex-cli ")
	machine := map[string]string{"amd64": "x86_64", "arm64": "aarch64"}[runtime.GOARCH]
	return machine != "" && version != "" && json.Unmarshal(data, &manifest) == nil &&
		manifest.Version == version && manifest.LayoutVersion == 1 && manifest.Variant == "codex" &&
		manifest.Entrypoint == "bin/codex" && manifest.PathDir == "codex-path" && manifest.ResourcesDir == "codex-resources" &&
		(manifest.Target == machine+"-unknown-linux-musl" || manifest.Target == machine+"-unknown-linux-gnu")
}

func linuxCodexModeELF(stamp executableFile) bool {
	machine := map[string]elf.Machine{"amd64": elf.EM_X86_64, "arm64": elf.EM_AARCH64}[runtime.GOARCH]
	actual, err := openLinuxCodexModeArtifact(stamp)
	if err != nil {
		return false
	}
	defer actual.Close()
	file, err := elf.NewFile(actual)
	if err != nil || machine == elf.EM_NONE || file.Machine != machine || file.Class != elf.ELFCLASS64 ||
		file.Data != elf.ELFDATA2LSB || (file.Type != elf.ET_EXEC && file.Type != elf.ET_DYN) {
		return false
	}
	hasCode := false
	for _, program := range file.Progs {
		if program.Type == elf.PT_INTERP {
			return false
		}
		if program.Type == elf.PT_LOAD && program.Flags&elf.PF_X != 0 && program.Filesz != 0 {
			hasCode = true
		}
	}
	return hasCode
}

func linuxCodexModeArtifact(path string, executable bool) (executableFile, error) {
	if err := nativeControlCheckCanonical(path); err != nil {
		return executableFile{}, err
	}
	var st unix.Stat_t
	if err := unix.Lstat(path, &st); err != nil || st.Mode&unix.S_IFMT != unix.S_IFREG ||
		(executable && st.Mode&0111 == 0) || st.Mode&0022 != 0 ||
		(st.Uid != 0 && st.Uid != uint32(os.Geteuid())) {
		return executableFile{}, linuxCodexModeUnavailable
	}
	return executableFileFromStat(path, st), nil
}

func openLinuxCodexModeArtifact(stamp executableFile) (*os.File, error) {
	fd, err := unix.Open(stamp.path, unix.O_RDONLY|unix.O_CLOEXEC|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil || executableFileFromStat(stamp.path, st) != stamp {
		_ = unix.Close(fd)
		return nil, executableChanged
	}
	return os.NewFile(uintptr(fd), stamp.path), nil
}
