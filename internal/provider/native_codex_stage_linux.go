package provider

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"

	"golang.org/x/sys/unix"
)

func (install linuxCodexInstallation) stage(ctx context.Context, dir string, protected []string) (_ linuxCodexInstallation, err error) {
	overlaps := func(path string) bool {
		return slices.ContainsFunc(protected, func(root string) bool { return nativeControlOverlap(path, root) })
	}
	if !overlaps(install.main.path) && !overlaps(install.helper.path) {
		return install, nil
	}
	if overlaps(dir) {
		return linuxCodexInstallation{}, linuxCodexModeUnavailable
	}
	if err := os.Mkdir(dir, 0700); err != nil {
		return linuxCodexInstallation{}, err
	}
	defer func() {
		if err != nil {
			err = errors.Join(err, os.RemoveAll(dir))
		}
	}()
	staged := install
	for _, artifact := range []*executableFile{&staged.main, &staged.helper} {
		path := filepath.Join(dir, filepath.Base(artifact.path))
		if err := stageLinuxCodexArtifact(ctx, *artifact, path); err != nil {
			return linuxCodexInstallation{}, err
		}
		*artifact, err = linuxCodexModeArtifact(path, true)
		if err != nil {
			return linuxCodexInstallation{}, err
		}
	}
	if !install.current() {
		return linuxCodexInstallation{}, executableChanged
	}
	return staged, ctx.Err()
}

func stageLinuxCodexArtifact(ctx context.Context, artifact executableFile, path string) (err error) {
	source, err := openLinuxCodexModeArtifact(artifact)
	if err != nil {
		return err
	}
	defer source.Close()
	dest, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0500)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, dest.Close()) }()
	if err := unix.IoctlFileClone(int(dest.Fd()), int(source.Fd())); err != nil {
		if !errors.Is(err, unix.ENOTTY) && !errors.Is(err, unix.EOPNOTSUPP) &&
			!errors.Is(err, unix.EXDEV) && !errors.Is(err, unix.EINVAL) {
			return err
		}
		reader := linuxCodexArtifactReader{ctx: ctx, source: source}
		if _, err := io.CopyN(dest, reader, artifact.size); err != nil {
			return err
		}
	}
	return ctx.Err()
}

type linuxCodexArtifactReader struct {
	ctx    context.Context
	source *os.File
}

func (r linuxCodexArtifactReader) Read(buf []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.source.Read(buf)
}
