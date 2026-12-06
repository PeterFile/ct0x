package workspacefs

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"agentworkspace/internal/localsandbox"

	"golang.org/x/sys/unix"
)

type NativeWorktreeGitView struct {
	Directory string
	Marker    string
	CommonDir string
	Git       string
	stage     *PinnedVerificationTree
}

type nativeGitSource struct {
	common string
	roots  []string
	keys   map[string]string
}

func (v *NativeWorktreeGitView) Close() error {
	if v == nil || v.stage == nil {
		return nil
	}
	return v.stage.Close()
}

func PrepareNativeWorktreeGit(ctx context.Context, sourceRoot, worktree, base, privateParent string) (_ *NativeWorktreeGitView, err error) {
	format := pinnedVerificationObjectFormat(base)
	if format == "" || nativeGitPathsOverlap(sourceRoot, worktree) ||
		nativeGitPathsOverlap(privateParent, sourceRoot) || nativeGitPathsOverlap(privateParent, worktree) {
		return nil, ErrPath
	}
	ctx, cancel := context.WithTimeout(ctx, pinnedVerificationTimeout)
	defer cancel()
	source, err := bindNativeGitSource(ctx, sourceRoot, worktree, base)
	if err != nil {
		return nil, err
	}
	if nativeGitPathsOverlap(privateParent, source.common) || nativeGitPathsOverlap(worktree, source.common) {
		return nil, ErrPath
	}
	git, err := exec.LookPath("git")
	if err != nil {
		return nil, err
	}
	git, err = filepath.EvalSymlinks(git)
	if err != nil {
		return nil, err
	}

	stage, stageDir, err := makePinnedVerificationTree(privateParent)
	if err != nil {
		return nil, err
	}
	defer func() {
		if err != nil {
			err = errors.Join(err, stage.Close())
		}
	}()
	view := &NativeWorktreeGitView{
		Directory: stage.Path, Marker: filepath.Join(stageDir, "gitfile"), CommonDir: source.common, Git: git, stage: stage,
	}
	if err := runWorktreeGit(pinnedVerificationGit(ctx, stageDir, "init", "--bare", "--template=", "--object-format="+format, view.Directory), io.Discard); err != nil {
		return nil, err
	}
	if err := buildNativeGitView(ctx, view, stageDir, source, worktree, base); err != nil {
		return nil, err
	}
	return view, nil
}

func bindNativeGitSource(ctx context.Context, sourceRoot, worktree, base string) (nativeGitSource, error) {
	common, err := authorizedNativeGitCommon(sourceRoot)
	if err != nil {
		return nativeGitSource{}, err
	}
	work, _, err := openNativeGitRoot(worktree)
	if err != nil {
		return nativeGitSource{}, err
	}
	defer work.Close()
	admin, err := nativeGitTarget(work, ".git", "gitdir: ")
	if err != nil || filepath.Dir(admin) != filepath.Join(common, "worktrees") {
		return nativeGitSource{}, errors.Join(ErrRootChanged, err)
	}
	if err := verifyNativeGitRegistration(admin, common, worktree, base); err != nil {
		return nativeGitSource{}, err
	}

	objects := filepath.Join(common, "objects")
	odb, _, err := openNativeGitRoot(objects)
	if err != nil {
		return nativeGitSource{}, err
	}
	defer odb.Close()
	binding := nativeGitSource{common: common, keys: make(map[string]string)}
	err = fs.WalkDir(odb.FS(), ".", func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if path == "info/alternates" || path == "info/http-alternates" || (!entry.IsDir() && !entry.Type().IsRegular()) {
			return ErrWorktreeUnavailable
		}
		if entry.IsDir() && filepath.Dir(path) == "." && nativeGitObjectDirectory(path) {
			leaf := filepath.Join(objects, path)
			physical, key, _, err := ResolveRoot(leaf)
			if err != nil || physical != leaf {
				return errors.Join(ErrRootChanged, err)
			}
			binding.roots = append(binding.roots, leaf)
			binding.keys[leaf] = key
		}
		return nil
	})
	if err != nil || len(binding.roots) == 0 {
		return nativeGitSource{}, errors.Join(ErrWorktreeUnavailable, err)
	}
	return binding, nil
}

func authorizedNativeGitCommon(sourceRoot string) (string, error) {
	source, _, err := openNativeGitRoot(sourceRoot)
	if err != nil {
		return "", err
	}
	defer source.Close()
	marker, err := source.Lstat(".git")
	if err != nil {
		return "", errors.Join(ErrRootChanged, err)
	}
	if marker.IsDir() {
		return filepath.Join(sourceRoot, ".git"), nil
	}
	sourceGit, err := nativeGitTarget(source, ".git", "gitdir: ")
	if err != nil {
		return "", err
	}
	admin, _, err := openNativeGitRoot(sourceGit)
	if err != nil {
		return "", err
	}
	defer admin.Close()
	common, err := nativeGitTarget(admin, "commondir", "")
	if errors.Is(err, os.ErrNotExist) {
		return sourceGit, nil
	}
	if err != nil || filepath.Dir(sourceGit) != filepath.Join(common, "worktrees") {
		return "", errors.Join(ErrRootChanged, err)
	}
	target, err := nativeGitTarget(admin, "gitdir", "")
	if err != nil || target != filepath.Join(sourceRoot, ".git") {
		return "", errors.Join(ErrRootChanged, err)
	}
	return common, nil
}

func nativeGitObjectDirectory(name string) bool {
	if name == "pack" {
		return true
	}
	if len(name) != 2 || name != strings.ToLower(name) {
		return false
	}
	_, err := hex.DecodeString(name)
	return err == nil
}

func verifyNativeGitRegistration(path, common, worktree, base string) error {
	admin, _, err := openNativeGitRoot(path)
	if err != nil {
		return err
	}
	defer admin.Close()
	target, err := nativeGitTarget(admin, "gitdir", "")
	if err != nil || target != filepath.Join(worktree, ".git") {
		return errors.Join(ErrRootChanged, err)
	}
	target, err = nativeGitTarget(admin, "commondir", "")
	if err != nil || target != common {
		return errors.Join(ErrRootChanged, err)
	}
	if base != "" {
		head, err := readNativeGitLine(admin, "HEAD", "")
		if err != nil || head != base {
			return errors.Join(ErrWorktreeDirty, err)
		}
	}
	return nil
}

func openNativeGitRoot(path string) (*os.Root, string, error) {
	canonical, key, expected, err := ResolveRoot(path)
	if err != nil || canonical != path {
		return nil, "", errors.Join(ErrRootChanged, err)
	}
	root, err := os.OpenRoot(path)
	if err != nil {
		return nil, "", err
	}
	actual, err := root.Stat(".")
	if err != nil || !os.SameFile(expected, actual) {
		return nil, "", errors.Join(ErrRootChanged, err, root.Close())
	}
	return root, key, nil
}

func nativeGitTarget(root *os.Root, name, prefix string) (string, error) {
	value, err := readNativeGitLine(root, name, prefix)
	if err != nil {
		return "", err
	}
	if !filepath.IsAbs(value) {
		value = filepath.Join(root.Name(), value)
	}
	return filepath.Clean(value), nil
}

func readNativeGitLine(root *os.Root, name, prefix string) (string, error) {
	file, err := root.OpenFile(name, os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return "", err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return "", errors.Join(ErrRootChanged, err)
	}
	const lineLimit = pinnedVerificationPathMax + len("gitdir: ") + 2
	data, err := io.ReadAll(io.LimitReader(file, int64(lineLimit+1)))
	if err != nil {
		return "", err
	}
	value, found := strings.CutPrefix(strings.TrimSuffix(strings.TrimSuffix(string(data), "\n"), "\r"), prefix)
	if len(data) > lineLimit || !found || value == "" || strings.ContainsAny(value, "\x00\r\n") {
		return "", ErrRootChanged
	}
	return value, nil
}

func nativeGitPathsOverlap(left, right string) bool {
	for _, pair := range [][2]string{{left, right}, {right, left}} {
		relative, err := filepath.Rel(pair[0], pair[1])
		if err != nil || filepath.IsLocal(relative) {
			return true
		}
	}
	return false
}

func buildNativeGitView(ctx context.Context, view *NativeWorktreeGitView, stageDir string, source nativeGitSource, worktree, base string) error {
	protected, err := NativeHostCredentialPaths()
	if err != nil {
		return err
	}
	objects := filepath.Join(stageDir, "source-objects")
	if err := os.Mkdir(objects, 0700); err != nil {
		return err
	}
	defer os.RemoveAll(objects)
	for _, root := range source.roots {
		if err := os.Symlink(root, filepath.Join(objects, filepath.Base(root))); err != nil {
			return err
		}
	}
	spec := localsandbox.Spec{
		WorkingDir: source.roots[0], ReadOnlyRoots: source.roots, PrivateDir: stageDir,
		ProtectedPaths: protected, ExpectedRootKeys: source.keys,
	}
	commit, err := os.CreateTemp(stageDir, ".commit-")
	if err != nil {
		return err
	}
	defer os.Remove(commit.Name())
	defer commit.Close()
	commitWriter := &pinnedVerificationPackWriter{file: commit}
	if err := exportNativeGitObjects(ctx, view.Directory, objects, spec, nil, commitWriter, "cat-file", "commit", base); err != nil {
		return err
	}
	if _, err := commit.Seek(0, io.SeekStart); err != nil {
		return err
	}
	first := make([]byte, len("tree ")+len(base)+1)
	if _, err := io.ReadFull(commit, first); err != nil {
		return errors.Join(ErrWorktreeUnavailable, err)
	}
	tree, match := strings.CutPrefix(strings.TrimSuffix(string(first), "\n"), "tree ")
	if !match || len(tree) != len(base) || !commitID.MatchString(tree) {
		return ErrWorktreeUnavailable
	}

	pack, err := os.CreateTemp(stageDir, ".pack-")
	if err != nil {
		return err
	}
	defer os.Remove(pack.Name())
	defer pack.Close()
	packWriter := &pinnedVerificationPackWriter{file: pack}
	if err := exportNativeGitObjects(ctx, view.Directory, objects, spec, strings.NewReader(tree+"\n"), packWriter,
		"pack-objects", "--stdout", "--revs", "--local", "--no-reuse-delta", "--no-sparse", "--quiet", "--threads=2"); err != nil {
		return err
	}
	if _, err := pack.Seek(0, io.SeekStart); err != nil {
		return err
	}
	if err := importPinnedVerificationPack(ctx, view.Directory, pinnedVerificationManifest{Tree: tree, PackSize: packWriter.written}, pack); err != nil {
		return err
	}

	if _, err := commit.Seek(0, io.SeekStart); err != nil {
		return err
	}
	hash := pinnedVerificationGit(ctx, view.Directory, "hash-object", "-w", "-t", "commit", "--stdin")
	hash.Stdin = commit
	oid, err := worktreeGitResult(hash)
	if err != nil || strings.TrimSuffix(oid, "\n") != base {
		return errors.Join(ErrWorktreeUnavailable, err)
	}
	for _, name := range []string{"HEAD", "shallow"} {
		if err := os.WriteFile(filepath.Join(view.Directory, name), []byte(base+"\n"), 0600); err != nil {
			return err
		}
	}
	for _, setting := range [][2]string{{"core.bare", "false"}, {"core.autocrlf", "false"}, {"core.hooksPath", "/dev/null"}, {"core.fsmonitor", "false"}, {"protocol.allow", "never"}} {
		if err := runWorktreeGit(pinnedVerificationGit(ctx, view.Directory, "config", setting[0], setting[1]), io.Discard); err != nil {
			return err
		}
	}
	if err := runWorktreeGit(pinnedVerificationGit(ctx, view.Directory, "--work-tree="+worktree, "read-tree", tree), io.Discard); err != nil {
		return err
	}
	return os.WriteFile(view.Marker, []byte("gitdir: "+view.Directory+"\n"), 0400)
}

func exportNativeGitObjects(ctx context.Context, view, objects string, spec localsandbox.Spec, input io.Reader, output *pinnedVerificationPackWriter, args ...string) error {
	git := pinnedVerificationGit(ctx, view, args...)
	if git.Err != nil {
		return git.Err
	}
	gitPath, err := filepath.EvalSymlinks(git.Path)
	if err != nil {
		return err
	}
	env, err := exec.LookPath("env")
	if err != nil {
		return err
	}
	env, err = filepath.EvalSymlinks(env)
	if err != nil {
		return err
	}
	spec.AuxiliaryExecutables = []string{gitPath}
	command := []string{
		"GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_ATTR_NOSYSTEM=1", "GIT_NO_LAZY_FETCH=1",
		"GIT_GRAFT_FILE=/dev/null", "GIT_OPTIONAL_LOCKS=0", "GIT_TERMINAL_PROMPT=0", "GIT_OBJECT_DIRECTORY=" + objects,
		gitPath,
	}
	cmd, err := localsandbox.Command(env, append(command, git.Args[1:]...), spec)
	if err != nil {
		return err
	}
	stderr := &gitOutput{limit: 16 << 10}
	cmd.Stdin, cmd.Stdout, cmd.Stderr = input, output, stderr
	fence, err := localsandbox.Attach(cmd)
	if err != nil {
		return err
	}
	defer fence.Close()
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	ready, cancel := context.WithTimeout(ctx, 5*time.Second)
	_, err = fence.Ready(ready)
	cancel()
	if err == nil {
		err = fence.Permit()
	}
	if err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return err
	}
	wait := make(chan error, 1)
	go func() { wait <- cmd.Wait() }()
	select {
	case err = <-wait:
	case <-ctx.Done():
		if fence.Stop() != nil {
			_ = cmd.Process.Kill()
		}
		_ = <-wait
		return ctx.Err()
	}
	if output.overLimit {
		return ErrPinnedVerificationLimit
	}
	if err != nil {
		return fmt.Errorf("无法从授权 Git 对象库导出基准快照: %w", err)
	}
	return nil
}
