//go:build unix

package workspacefs

import (
	"bufio"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"agentworkspace/internal/domain"
)

type WorktreeThreeWay struct {
	Repository string
	Target     string
	Tree       string
	Dirty      bool
	Unchanged  bool
	Conflicts  []domain.WorktreeMergePath
}

type WorktreeMergeDiff struct {
	ctx        context.Context
	repository worktreeMergeRepository
	branch     string
	stage      string
	result     WorktreeThreeWay
	diff       WorktreeDiff
}

type worktreeMergeRepository struct {
	identity string
	source   string
	objects  string
	index    string
}

func WorktreeMergeRepository(ctx context.Context, source string) (string, error) {
	repo, err := readWorktreeMergeRepository(ctx, source)
	return repo.identity, err
}

func readWorktreeMergeRepository(ctx context.Context, source string) (worktreeMergeRepository, error) {
	var repo worktreeMergeRepository
	path, err := exactWorktreeRoot(ctx, source)
	if err != nil || path != source {
		return repo, errors.Join(ErrRootChanged, err)
	}
	_, sourceKey, _, err := ResolveRoot(path)
	if err != nil {
		return repo, err
	}
	dir, dirKey, err := worktreeMergeGitDirectory(ctx, path, "--absolute-git-dir")
	if err != nil {
		return repo, err
	}
	common, commonKey, err := worktreeMergeGitDirectory(ctx, path, "--git-common-dir")
	if err != nil {
		return repo, err
	}
	objects, objectsKey, err := worktreeMergeGitDirectory(ctx, path, "--git-path", "objects")
	if err != nil || objects != filepath.Join(common, "objects") {
		return repo, errors.Join(ErrRootChanged, err)
	}
	raw, err := git(ctx, path, "rev-parse", "--path-format=absolute", "--git-path", "index")
	if err != nil {
		return repo, err
	}
	indexDir, _, _, err := ResolveRoot(filepath.Dir(strings.TrimSuffix(raw, "\n")))
	if err != nil || indexDir != dir || filepath.Base(strings.TrimSuffix(raw, "\n")) != "index" {
		return repo, errors.Join(ErrRootChanged, err)
	}
	identity := strings.Join([]string{path, sourceKey, dir, dirKey, common, commonKey, objects, objectsKey}, "\x00")
	return worktreeMergeRepository{
		identity: fmt.Sprintf("%x", sha256.Sum256([]byte(identity))),
		source:   path,
		objects:  objects,
		index:    filepath.Join(indexDir, "index"),
	}, nil
}

func worktreeMergeGitDirectory(ctx context.Context, source string, args ...string) (string, string, error) {
	out, err := git(ctx, source, append([]string{"rev-parse", "--path-format=absolute"}, args...)...)
	if err != nil {
		return "", "", err
	}
	path, key, _, err := ResolveRoot(strings.TrimSuffix(out, "\n"))
	return path, key, err
}

func (d WorktreeDiff) VisitThreeWay(ctx context.Context, source, branch string, visit func(WorktreeThreeWay, WorktreeMergeDiff) error) error {
	repo, err := readWorktreeMergeRepository(ctx, source)
	if err != nil {
		return err
	}
	currentBranch, err := worktreeBranch(ctx, source)
	if err != nil || branch != currentBranch {
		return errors.Join(ErrWorktreeReviewChanged, err)
	}
	target, err := git(ctx, source, "rev-parse", "--verify", "HEAD^{commit}")
	target = strings.TrimSpace(target)
	if err != nil || !commitID.MatchString(target) || !commitID.MatchString(d.base) || !commitID.MatchString(d.tree) {
		return errors.Join(ErrWorktreeReviewChanged, err)
	}
	pack := threeWayPack(d.command, d.tree)
	stage, err := threeWayStage(pack)
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	command := func(args ...string) *exec.Cmd {
		cmd := pinnedVerificationGit(ctx, stage, append([]string{
			"-c", "core.attributesFile=/dev/null", "-c", "core.excludesFile=/dev/null",
			"-c", "merge.renormalize=false", "-c", "merge.conflictStyle=merge",
		}, args...)...)
		cmd.Env = append(cmd.Env, "GIT_ALTERNATE_OBJECT_DIRECTORIES=\""+gitAlternatePathEscapes.Replace(repo.objects)+"\"")
		return cmd
	}
	if _, err := worktreeGitResult(command("init", "--bare", "--quiet", "--template=", "--object-format="+pinnedVerificationObjectFormat(target))); err != nil {
		return err
	}
	if _, err := worktreeGitResult(command("merge-base", "--is-ancestor", d.base, target)); err != nil {
		return errors.Join(ErrWorktreeReviewChanged, err)
	}
	if err := transferThreeWayPack(pack, command("index-pack", "--stdin", "--strict", "--threads=2")); err != nil {
		return err
	}
	candidate, err := threeWayCandidate(command, d.base, d.tree)
	if err != nil {
		return err
	}
	tree, conflicts, err := threeWayResult(command("merge-tree", "--write-tree", "-z", "--name-only", target, candidate))
	if err != nil {
		return err
	}
	targetTree, err := worktreeGitResult(command("rev-parse", target+"^{tree}"))
	if err != nil {
		return err
	}
	merged := WorktreeMergeDiff{
		ctx: ctx, repository: repo, branch: branch, stage: stage,
		result: WorktreeThreeWay{Repository: repo.identity, Target: target, Tree: tree,
			Unchanged: tree == strings.TrimSpace(targetTree), Conflicts: conflicts},
		diff: WorktreeDiff{base: target, tree: tree, command: command},
	}
	merged.result.Dirty, err = merged.checkoutDirty()
	if err != nil {
		return err
	}
	if err := merged.checkSource(); err != nil {
		return err
	}
	return visit(merged.result, merged)
}

func threeWayStage(pack *exec.Cmd) (string, error) {
	var objects string
	for _, value := range pack.Env {
		if path, found := strings.CutPrefix(value, "GIT_OBJECT_DIRECTORY="); found {
			objects = path
		}
	}
	parent := filepath.Dir(objects)
	if !filepath.IsAbs(objects) {
		return "", ErrRootChanged
	}
	info, err := os.Lstat(parent)
	if err != nil || !privateStageDir(info) {
		return "", errors.Join(ErrRootChanged, err)
	}
	return os.MkdirTemp(parent, ".three-way-")
}

func threeWayPack(command func(...string) *exec.Cmd, tree string) *exec.Cmd {
	pack := command("pack-objects", "--stdout", "--revs", "--local", "--no-sparse", "--quiet")
	pack.Stdin = strings.NewReader(tree + "\n")
	return pack
}

func transferThreeWayPack(pack, receive *exec.Cmd) error {
	stderr := gitOutput{limit: 16 * 1024}
	pack.Stderr = &stderr
	input, err := pack.StdoutPipe()
	if err != nil {
		return err
	}
	if err := pack.Start(); err != nil {
		input.Close()
		return err
	}
	receive.Stdin = input
	readErr := runWorktreeGit(receive, io.Discard)
	input.Close()
	if err := pack.Wait(); err != nil {
		return errors.Join(readErr, fmt.Errorf("Git 工作树打包失败：%s：%w", strings.TrimSpace(stderr.buffer.String()), err))
	}
	return readErr
}

func threeWayCandidate(command func(...string) *exec.Cmd, base, tree string) (string, error) {
	cmd := command("commit-tree", tree, "--no-gpg-sign", "-p", base, "-m", "Reviewed worktree")
	cmd.Env = append(cmd.Env, "GIT_AUTHOR_NAME=Worktree Review", "GIT_AUTHOR_EMAIL=review@workspace.invalid",
		"GIT_COMMITTER_NAME=Worktree Review", "GIT_COMMITTER_EMAIL=review@workspace.invalid",
		"GIT_AUTHOR_DATE=2000-01-01T00:00:00Z", "GIT_COMMITTER_DATE=2000-01-01T00:00:00Z")
	raw, err := worktreeGitResult(cmd)
	oid := strings.TrimSpace(raw)
	if err != nil || !commitID.MatchString(oid) {
		return "", errors.Join(ErrRootChanged, err)
	}
	return oid, nil
}

func threeWayResult(cmd *exec.Cmd) (string, []domain.WorktreeMergePath, error) {
	stderr := gitOutput{limit: 16 * 1024}
	cmd.Stderr = &stderr
	output, err := cmd.StdoutPipe()
	if err != nil {
		return "", nil, err
	}
	if err := cmd.Start(); err != nil {
		output.Close()
		return "", nil, err
	}
	tree, conflicts, parseErr := readThreeWayResult(bufio.NewReader(output))
	output.Close()
	runErr := cmd.Wait()
	var exit *exec.ExitError
	mergeConflict := errors.As(runErr, &exit) && exit.ExitCode() == 1
	if runErr != nil && !mergeConflict {
		return "", nil, fmt.Errorf("Git 三方合并失败：%s：%w", strings.TrimSpace(stderr.buffer.String()), runErr)
	}
	if parseErr != nil || mergeConflict != (len(conflicts) != 0) {
		return "", nil, errors.Join(ErrWorktreeReviewChanged, parseErr)
	}
	return tree, conflicts, nil
}

func readThreeWayResult(in *bufio.Reader) (string, []domain.WorktreeMergePath, error) {
	read := func() (string, error) {
		value, err := in.ReadString(0)
		if err == io.EOF && value != "" {
			err = io.ErrUnexpectedEOF
		}
		return strings.TrimSuffix(value, "\x00"), err
	}
	tree, err := read()
	if err != nil || !commitID.MatchString(tree) {
		return "", nil, errors.Join(ErrRootChanged, err)
	}
	paths := make(map[string]string)
	for {
		path, err := read()
		if err == io.EOF {
			return tree, sortedThreeWayPaths(paths), nil
		}
		if err != nil {
			return "", nil, err
		}
		if path == "" {
			break
		}
		paths[path] = "conflict"
	}
	for {
		count, err := read()
		if err == io.EOF {
			return tree, sortedThreeWayPaths(paths), nil
		}
		n, numberErr := strconv.Atoi(count)
		if err != nil || numberErr != nil || n < 0 {
			return "", nil, errors.Join(ErrRootChanged, err, numberErr)
		}
		var selected []string
		for i := 0; i < n; i++ {
			path, err := read()
			if err != nil || path == "" {
				return "", nil, errors.Join(ErrRootChanged, err)
			}
			selected = append(selected, path)
		}
		kind, err := read()
		if err != nil {
			return "", nil, err
		}
		if _, err := read(); err != nil {
			return "", nil, err
		}
		if strings.HasPrefix(kind, "CONFLICT") {
			for _, path := range selected {
				if paths[path] == "" || paths[path] == "conflict" {
					paths[path] = threeWayConflictType(kind)
				}
			}
		}
	}
}

func sortedThreeWayPaths(paths map[string]string) []domain.WorktreeMergePath {
	result := make([]domain.WorktreeMergePath, 0, len(paths))
	for path, kind := range paths {
		key := fmt.Sprintf("%x", sha256.Sum256([]byte("conflict\x00"+path)))
		result = append(result, domain.WorktreeMergePath{Key: key, Path: path, Type: kind})
	}
	sort.Slice(result, func(i, j int) bool { return result[i].Path < result[j].Path })
	return result
}

func threeWayConflictType(kind string) string {
	switch {
	case kind == "CONFLICT (contents)" || kind == "CONFLICT (content)" || kind == "CONFLICT (add/add)":
		return "content"
	case strings.Contains(kind, "binary"):
		return "binary"
	case strings.Contains(kind, "modify/delete"):
		return "modify_delete"
	case strings.Contains(kind, "rename/delete"):
		return "rename_delete"
	case strings.Contains(kind, "rename/rename"):
		return "rename_rename"
	case strings.Contains(kind, "directory rename"):
		return "directory_rename"
	case strings.Contains(kind, "file/directory") || strings.Contains(kind, "directory/file"):
		return "file_directory"
	case strings.Contains(kind, "submodule"):
		return "submodule"
	case strings.Contains(kind, "mode"):
		return "mode"
	default:
		return "conflict"
	}
}

func (merged WorktreeMergeDiff) File(key string, offset int64, expected string) (domain.WorktreeDiffPage, error) {
	for _, conflict := range merged.result.Conflicts {
		if conflict.Key != key {
			continue
		}
		var entry worktreeChange
		err := merged.diff.walkChanges(true, func(change worktreeChange) {
			if change.path == conflict.Path || (entry.path == "" && change.oldPath == conflict.Path) {
				entry = change
			}
		})
		if err != nil {
			return domain.WorktreeDiffPage{}, err
		}
		if entry.path == "" {
			if offset != 0 || expected != "" {
				return domain.WorktreeDiffPage{}, ErrWorktreeReviewChanged
			}
			return domain.WorktreeDiffPage{}, nil
		}
		return merged.diff.File(entry.key(), offset, expected)
	}
	return domain.WorktreeDiffPage{}, domain.NotFound
}

func (merged WorktreeMergeDiff) checkSource() error {
	repo, err := readWorktreeMergeRepository(merged.ctx, merged.repository.source)
	if err != nil || repo.identity != merged.repository.identity {
		return errors.Join(ErrWorktreeReviewChanged, err)
	}
	_, err = checkApplyTarget(merged.ctx, repo.source, merged.branch, merged.result.Target)
	return err
}

func (merged WorktreeMergeDiff) checkClean() error {
	if len(merged.result.Conflicts) != 0 {
		return ErrWorktreeReviewChanged
	}
	if err := merged.checkSource(); err != nil {
		return err
	}
	dirty, err := merged.checkoutDirty()
	if err != nil {
		return err
	}
	if dirty || merged.result.Dirty {
		return ErrWorktreeDirty
	}
	return nil
}

func (merged WorktreeMergeDiff) Promote() error {
	if merged.result.Unchanged {
		return ErrWorktreeReviewChanged
	}
	if err := merged.checkClean(); err != nil {
		return err
	}
	source := func(args ...string) *exec.Cmd {
		return pinnedVerificationGit(merged.ctx, merged.repository.source, args...)
	}
	if err := transferThreeWayPack(threeWayPack(merged.diff.command, merged.result.Tree), source("unpack-objects", "-q")); err != nil {
		return err
	}
	return runWorktreeGit(source("rev-list", "--quiet", "--objects", "--no-object-names", "--missing=error", merged.result.Tree), io.Discard)
}

func (merged WorktreeMergeDiff) checkoutDirty() (bool, error) {
	ctx, source := merged.ctx, merged.repository.source
	if err := checkWorktreeFilters(ctx, source); err != nil {
		if errors.Is(err, ErrWorktreeFilters) {
			return true, nil
		}
		return false, err
	}
	ignoreCase, err := mergeCheckoutConfig(ctx, source, "core.ignorecase", false)
	if err != nil {
		return false, err
	}
	fileMode, err := mergeCheckoutConfig(ctx, source, "core.filemode", true)
	if err != nil {
		return false, err
	}
	scratch, err := os.MkdirTemp(merged.stage, "checkout-")
	if err != nil {
		return false, err
	}
	defer os.RemoveAll(scratch)
	if err := merged.copyCheckoutIndex(scratch); err != nil {
		return false, err
	}
	command := func(args ...string) *exec.Cmd {
		cmd := merged.diff.command(append([]string{"--git-dir=" + scratch, "--work-tree=" + source,
			"-c", "core.bare=false", "-c", "core.ignorecase=" + strconv.FormatBool(ignoreCase),
			"-c", "core.filemode=" + strconv.FormatBool(fileMode),
		}, args...)...)
		cmd.Env = append(cmd.Env, "LC_ALL=C", "GIT_ALTERNATE_OBJECT_DIRECTORIES="+
			strconv.Quote(filepath.Join(merged.stage, "objects"))+":"+strconv.Quote(merged.repository.objects))
		return cmd
	}
	flags := gitIndexFlags{start: true}
	if err := runWorktreeGit(command("ls-files", "-v", "-z"), &flags); err != nil || flags.hidden {
		return flags.hidden, err
	}
	var status worktreeStatus
	if err := runWorktreeGit(command("status", "--porcelain=v1", "-z", "--untracked-files=no", "--ignore-submodules=dirty"), &status); err != nil || status.changed {
		return status.changed, err
	}
	err = runWorktreeGit(command("read-tree", "--dry-run", "-m", "-u", "--no-sparse-checkout", merged.result.Target, merged.result.Tree), io.Discard)
	var exit *exec.ExitError
	if err != nil {
		if errors.As(err, &exit) && exit.ExitCode() == 128 {
			for _, collision := range []string{"would be overwritten by merge", "would be removed by merge", "not uptodate. Cannot merge."} {
				if strings.Contains(err.Error(), collision) {
					return true, nil
				}
			}
		}
		return false, err
	}
	return merged.ignoredCollision(command, ignoreCase)
}

func (merged WorktreeMergeDiff) copyCheckoutIndex(scratch string) error {
	format := pinnedVerificationObjectFormat(merged.result.Target)
	if _, err := worktreeGitResult(merged.diff.command("--git-dir="+scratch, "init", "--bare", "--quiet", "--template=", "--object-format="+format)); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(scratch, "HEAD"), []byte(merged.result.Target+"\n"), 0600); err != nil {
		return err
	}
	if err := copyWorktreeIndex(merged.repository.index, filepath.Join(scratch, "index")); err != nil {
		return err
	}
	gitDir := filepath.Dir(merged.repository.index)
	files, err := os.ReadDir(gitDir)
	if err != nil {
		return err
	}
	for _, file := range files {
		name := file.Name()
		key, shared := strings.CutPrefix(name, "sharedindex.")
		if shared && commitID.MatchString(key) {
			if err := copyWorktreeIndex(filepath.Join(gitDir, name), filepath.Join(scratch, name)); err != nil {
				return err
			}
		}
	}
	return nil
}

func mergeCheckoutConfig(ctx context.Context, source, key string, fallback bool) (bool, error) {
	out, err := git(ctx, source, "config", "--type=bool", "--get", key)
	if err == nil {
		return strings.TrimSpace(out) == "true", nil
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 1 {
		return fallback, nil
	}
	return false, err
}

func (merged WorktreeMergeDiff) ignoredCollision(command func(...string) *exec.Cmd, ignoreCase bool) (bool, error) {
	fold := func(path string) string {
		if ignoreCase {
			return strings.ToLower(path)
		}
		return path
	}
	targets, parents := make(map[string]bool), make(map[string]bool)
	if err := merged.diff.walkChanges(false, func(change worktreeChange) {
		if change.code == 'D' {
			return
		}
		path := fold(change.path)
		targets[path] = true
		for parent := filepath.Dir(path); parent != "."; parent = filepath.Dir(parent) {
			parents[parent] = true
		}
	}); err != nil || len(targets) == 0 {
		return false, err
	}
	scanner := ignoredMergePaths{targets: targets, parents: parents, fold: fold}
	err := runWorktreeGit(command("ls-files", "--others", "--ignored", "--exclude-standard", "-z", "--"), &scanner)
	if err == nil && len(scanner.partial) != 0 {
		err = ErrRootChanged
	}
	return scanner.collision, err
}

type ignoredMergePaths struct {
	targets, parents map[string]bool
	fold             func(string) string
	partial          []byte
	collision        bool
}

func (scanner *ignoredMergePaths) Write(p []byte) (int, error) {
	remaining := string(p)
	for remaining != "" && !scanner.collision {
		part, rest, complete := strings.Cut(remaining, "\x00")
		scanner.partial = append(scanner.partial, part...)
		if !complete {
			break
		}
		path := scanner.fold(strings.TrimSuffix(string(scanner.partial), "/"))
		scanner.partial = scanner.partial[:0]
		if scanner.parents[path] {
			scanner.collision = true
		}
		for at := path; at != "." && !scanner.collision; at = filepath.Dir(at) {
			scanner.collision = scanner.targets[at]
		}
		remaining = rest
	}
	return len(p), nil
}
