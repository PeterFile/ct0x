package workspacefs

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"golang.org/x/sys/unix"

	"agentworkspace/internal/domain"
)

type BranchCheckout struct {
	Path     string
	GitDir   string
	Identity string
}

var (
	errBranchGit           = errors.New("无法从所选仓库核实并导出固定提交")
	errBranchCheckout      = errors.New("分支工作树或 Git 元数据已改变，已保留原文件")
	errBranchExists        = errors.New("分支工作目录已存在，未覆盖原文件")
	errBranchGitCapability = errors.New("无法创建独立工作树，请确认 Git 支持相对路径工作树")
)

func CreateBranchWorktree(ctx context.Context, privateParent string, repo domain.ProjectRepository, base string) (BranchCheckout, error) {
	var empty BranchCheckout
	if !commitID.MatchString(base) {
		return empty, errBranchGit
	}
	ctx, cancel := context.WithTimeout(ctx, pinnedVerificationTimeout)
	defer cancel()
	parent, err := openPinnedVerificationPrivateRoot(privateParent)
	if err != nil {
		return empty, ErrRootChanged
	}
	defer parent.Close()
	if _, err := parent.Lstat("code"); !errors.Is(err, os.ErrNotExist) {
		return empty, errBranchExists
	}
	objectsKey, err := branchSource(ctx, parent, repo)
	if err != nil {
		return empty, err
	}
	binary, err := publicationBinary("git", repo.RootPath)
	if err != nil {
		return empty, errBranchGitCapability
	}
	name := ".branch-" + rand.Text()
	if err := parent.Mkdir(name, 0700); err != nil {
		return empty, ErrStage
	}
	stage := filepath.Join(privateParent, name)
	owned, err := parent.Lstat(name)
	if err != nil || !privateStageDir(owned) {
		return empty, ErrStage
	}
	published := false
	defer func() {
		if published {
			return
		}
		if current, err := parent.Lstat(name); err == nil && os.SameFile(current, owned) {
			_ = parent.RemoveAll(name)
		}
	}()
	local := (&PublicationGit{gitPath: binary, stage: stage}).LocalContext(ctx)
	if err := buildBranchCheckout(local, stage, filepath.Join(repo.GitCommonPath, "objects"), base); err != nil {
		if ctx.Err() != nil {
			return empty, ctx.Err()
		}
		for _, known := range []error{ErrPinnedVerificationLimit, ErrPinnedVerificationEntry, ErrWorktreeLFS, errBranchGitCapability} {
			if errors.Is(err, known) {
				return empty, known
			}
		}
		return empty, errBranchGit
	}
	if key, err := branchSource(ctx, parent, repo); err != nil || key != objectsKey {
		return empty, ErrRootChanged
	}
	identity, err := branchIdentity(ctx, stage, base)
	if err != nil {
		return empty, errBranchCheckout
	}
	dir, err := parent.Open(".")
	if err != nil {
		return empty, ErrStage
	}
	defer dir.Close()
	if current, err := parent.Lstat(name); err != nil || !os.SameFile(current, owned) {
		return empty, ErrStage
	}
	if err := ctx.Err(); err != nil {
		return empty, err
	}
	if err := renameProjectFile(int(dir.Fd()), name, "code", false); err != nil {
		if errors.Is(err, os.ErrExist) {
			return empty, errBranchExists
		}
		return empty, ErrStage
	}
	published = true
	if err := dir.Sync(); err != nil {
		return empty, errBranchCheckout
	}
	return InspectBranchWorktree(ctx, privateParent, base, identity)
}

func branchSource(ctx context.Context, parent *os.Root, repo domain.ProjectRepository) (string, error) {
	parentInfo, err := parent.Stat(".")
	if err != nil || nativeInventoryStoreUnchanged(parent.Name(), parentInfo) != nil {
		return "", ErrRootChanged
	}
	for path, key := range map[string]string{repo.RootPath: repo.ResourceKey, repo.GitCommonPath: repo.GitCommonKey} {
		physical, current, info, err := ResolveRoot(path)
		if err != nil || physical != path || current != key || path == parent.Name() ||
			separateViewDirectories(map[string]os.FileInfo{path: info, parent.Name(): parentInfo}) != nil {
			return "", ErrRootChanged
		}
	}
	common := repo.GitCommonPath
	if _, err := os.Lstat(filepath.Join(common, "commondir")); !errors.Is(err, os.ErrNotExist) {
		return "", ErrRootChanged
	}
	admin := common
	if common != filepath.Join(repo.RootPath, ".git") {
		work, _, err := openNativeGitRoot(repo.RootPath)
		if err != nil {
			return "", ErrRootChanged
		}
		defer work.Close()
		admin = branchGitTarget(work, ".git", "gitdir: ")
		if filepath.Dir(admin) != filepath.Join(common, "worktrees") {
			return "", ErrRootChanged
		}
	}
	gitDir, adminKey, err := openNativeGitRoot(admin)
	if err != nil {
		return "", ErrRootChanged
	}
	defer gitDir.Close()
	if admin != common && (branchGitTarget(gitDir, "commondir", "") != common ||
		branchGitTarget(gitDir, "gitdir", "") != filepath.Join(repo.RootPath, ".git")) {
		return "", ErrRootChanged
	}
	head, err := readNativeGitLine(gitDir, "HEAD", "")
	if err != nil || !commitID.MatchString(head) && !strings.HasPrefix(head, "ref: refs/") {
		return "", ErrRootChanged
	}
	objects, key, err := openNativeGitRoot(filepath.Join(common, "objects"))
	if err != nil {
		return "", ErrRootChanged
	}
	defer objects.Close()
	err = fs.WalkDir(objects.FS(), ".", func(path string, entry fs.DirEntry, err error) error {
		if err != nil || !entry.IsDir() && !entry.Type().IsRegular() ||
			strings.EqualFold(path, "info/alternates") || strings.EqualFold(path, "info/http-alternates") || strings.HasSuffix(path, ".promisor") {
			return errBranchGit
		}
		return ctx.Err()
	})
	return adminKey + "\x00" + key, err
}

func branchGitTarget(root *os.Root, name, prefix string) string {
	value, err := readNativeGitLine(root, name, prefix)
	if err != nil || filepath.Clean(value) != value {
		return ""
	}
	if filepath.IsAbs(value) {
		return value
	}
	return filepath.Join(root.Name(), value)
}

func buildBranchCheckout(ctx context.Context, stage, objects, base string) error {
	repository, checkout := filepath.Join(stage, "repository.git"), filepath.Join(stage, "checkout")
	init := pinnedVerificationGit(ctx, stage, "init", "-q", "--bare", "--template=", "--object-format="+pinnedVerificationObjectFormat(base), repository)
	if err := runWorktreeGit(init, io.Discard); err != nil {
		return errBranchGitCapability
	}
	source := func(args ...string) *exec.Cmd {
		cmd := pinnedVerificationGit(ctx, repository, args...)
		cmd.Env = append(cmd.Env, "GIT_OBJECT_DIRECTORY="+objects)
		return cmd
	}
	commit, err := worktreeGitResult(source("cat-file", "commit", base))
	if err != nil {
		return err
	}
	first, _, _ := strings.Cut(commit, "\n")
	tree, ok := strings.CutPrefix(first, "tree ")
	if !ok || len(tree) != len(base) || !commitID.MatchString(tree) {
		return errBranchGit
	}
	hash := pinnedVerificationGit(ctx, repository, "hash-object", "-w", "-t", "commit", "--stdin")
	hash.Stdin = strings.NewReader(commit)
	if oid, err := worktreeGitResult(hash); err != nil || oid != base+"\n" {
		return errBranchGit
	}
	if kind, err := worktreeGitResult(source("cat-file", "-t", tree)); err != nil || kind != "tree\n" {
		return errBranchGit
	}
	if _, err := readPinnedVerificationEntries(source, tree); err != nil {
		return err
	}
	pack, err := os.CreateTemp(stage, ".pack-")
	if err != nil {
		return err
	}
	defer pack.Close()
	if err := os.Remove(pack.Name()); err != nil {
		return err
	}
	writer := pinnedVerificationPackWriter{file: pack}
	export := source("pack-objects", "--stdout", "--revs", "--local", "--no-reuse-delta", "--no-sparse", "--threads=2", "--quiet")
	export.Stdin = strings.NewReader(tree + "\n")
	if err := runWorktreeGit(export, &writer); err != nil {
		if writer.overLimit {
			return ErrPinnedVerificationLimit
		}
		return err
	}
	if _, err := pack.Seek(0, io.SeekStart); err != nil {
		return err
	}
	if err := importPinnedVerificationPack(ctx, repository, pinnedVerificationManifest{Tree: tree, PackSize: writer.written}, pack); err != nil {
		return err
	}
	for _, name := range []string{"HEAD", "shallow"} {
		if err := os.WriteFile(filepath.Join(repository, name), []byte(base+"\n"), 0600); err != nil {
			return err
		}
	}
	local := func(args ...string) *exec.Cmd { return pinnedVerificationGit(ctx, repository, args...) }
	if out, err := worktreeGitResult(local("fsck", "--strict", "--unreachable")); err != nil || out != "" {
		return errBranchGit
	}
	if err := checkWorktreeLFS(local, tree); err != nil {
		return err
	}
	if err := os.Mkdir(checkout, 0700); err != nil {
		return err
	}
	add := local("worktree", "add", "--relative-paths", "--detach", "--no-checkout", "-q", "--", checkout, base)
	if err := runWorktreeGit(add, io.Discard); err != nil {
		return errBranchGitCapability
	}
	if err := populatePinnedVerificationTree(ctx, repository, checkout, tree); err != nil {
		return err
	}
	return runWorktreeGit(pinnedVerificationGit(ctx, checkout, "read-tree", tree), io.Discard)
}

func InspectBranchWorktree(ctx context.Context, privateParent, base, expectedIdentity string) (BranchCheckout, error) {
	var empty BranchCheckout
	if filepath.Clean(privateParent) != privateParent || !commitID.MatchString(base) || !nativeSHA256(expectedIdentity) {
		return empty, errBranchCheckout
	}
	ctx, cancel := context.WithTimeout(ctx, pinnedVerificationTimeout)
	defer cancel()
	code := filepath.Join(privateParent, "code")
	identity, err := branchIdentity(ctx, code, base)
	if err != nil || identity != expectedIdentity {
		return empty, errBranchCheckout
	}
	work := BranchCheckout{Path: filepath.Join(code, "checkout"), GitDir: filepath.Join(code, "repository.git"), Identity: identity}
	binary, err := publicationBinary("git", privateParent)
	if err != nil {
		return empty, errBranchGitCapability
	}
	local := (&PublicationGit{gitPath: binary, stage: code}).LocalContext(ctx)
	if err := checkWorktreeIndex(local, work.Path); err != nil {
		return empty, errBranchCheckout
	}
	if ok, err := worktreeIndexMatches(local, work.Path, base); err != nil || !ok {
		return empty, errBranchCheckout
	}
	return work, nil
}

func branchIdentity(ctx context.Context, code, base string) (string, error) {
	digest := sha256.New()
	discardHashField(digest, filepath.Dir(code))
	discardHashField(digest, base)
	for _, path := range []string{filepath.Dir(code), code, filepath.Join(code, "checkout")} {
		canonical, key, info, err := ResolveRoot(path)
		if err != nil || canonical != path || !privateStageDir(info) {
			return "", ErrRootChanged
		}
		discardHashField(digest, key)
	}
	root, err := os.OpenRoot(code)
	if err != nil {
		return "", err
	}
	defer root.Close()
	for path, expected := range map[string]string{
		"checkout/.git":                               "gitdir: ../repository.git/worktrees/checkout",
		"repository.git/HEAD":                         base,
		"repository.git/shallow":                      base,
		"repository.git/worktrees/checkout/HEAD":      base,
		"repository.git/worktrees/checkout/commondir": "../..",
		"repository.git/worktrees/checkout/gitdir":    "../../../checkout/.git",
	} {
		if value, err := readNativeGitLine(root, path, ""); err != nil || value != expected {
			return "", errBranchCheckout
		}
	}
	for _, name := range []string{"checkout/.git", "repository.git"} {
		err := fs.WalkDir(root.FS(), name, func(path string, entry fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if err := ctx.Err(); err != nil {
				return err
			}
			var stat unix.Stat_t
			if err := unix.Lstat(filepath.Join(code, path), &stat); err != nil {
				return err
			}
			dir := stat.Mode&unix.S_IFMT == unix.S_IFDIR
			if !dir && (stat.Mode&unix.S_IFMT != unix.S_IFREG || stat.Nlink != 1) {
				return errBranchCheckout
			}
			if strings.HasPrefix(path, "repository.git/refs/heads/") || strings.HasPrefix(path, "repository.git/refs/tags/") ||
				strings.HasPrefix(path, "repository.git/logs/") || path == "repository.git/logs" {
				return nil
			}
			discardHashField(digest, path)
			if path == "repository.git/worktrees/checkout/index" && !dir {
				return nil
			}
			fmt.Fprintf(digest, "%d:%d:%d:", stat.Dev, stat.Ino, stat.Mode)
			if !dir {
				fmt.Fprintf(digest, "%d:%d:%d:", stat.Size, stat.Ctim.Sec, stat.Ctim.Nsec)
			}
			return nil
		})
		if err != nil {
			return "", err
		}
	}
	return fmt.Sprintf("%x", digest.Sum(nil)), nil
}
