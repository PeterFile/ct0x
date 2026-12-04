//go:build unix

package workspacefs

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"strings"
	"unicode/utf8"

	"agentworkspace/internal/domain"
)

var (
	ErrWorktreeReviewChanged = errors.New("已审查的工作树版本或目标分支已变化")
	ErrWorktreeFilters       = errors.New("Git 仓库配置了外部过滤器，无法安全处理工作树")
	ErrWorktreePatchTooLarge = errors.New("工作树差异超过预览大小限制")
)

type WorktreePreview struct {
	Branch     string
	BaseCommit string
	Tree       string
	Patch      string
}

func PreviewWorktree(ctx context.Context, source, privateParent string, attemptID domain.ID, worktree domain.Worktree) (WorktreePreview, error) {
	source, path, err := reviewWorktreePath(ctx, source, privateParent, attemptID, worktree)
	if err != nil {
		return WorktreePreview{}, err
	}
	branch, err := worktreeBranch(ctx, source)
	if err != nil {
		return WorktreePreview{}, err
	}
	if err := checkWorktree(ctx, source, path, worktree.BaseCommit); err != nil {
		return WorktreePreview{}, err
	}
	snapshot, tree, err := worktreeSnapshot(ctx, path, worktree.BaseCommit)
	if err != nil {
		return WorktreePreview{}, err
	}
	defer snapshot.close()
	patch, err := snapshot.git(ctx, "diff", "--binary", "--no-ext-diff", "--no-textconv", "--no-color",
		"--src-prefix=a/", "--dst-prefix=b/", "--ignore-submodules=none", worktree.BaseCommit, tree, "--")
	if err != nil {
		return WorktreePreview{}, err
	}
	if !utf8.ValidString(patch) {
		return WorktreePreview{}, ErrUTF8
	}
	return WorktreePreview{Branch: branch, BaseCommit: worktree.BaseCommit, Tree: tree, Patch: patch}, nil
}

func PrepareWorktreeCommit(ctx context.Context, source, privateParent string, attemptID domain.ID, worktree domain.Worktree, branch, expectedTree string) (string, error) {
	if !commitID.MatchString(expectedTree) {
		return "", ErrWorktreeReviewChanged
	}
	source, path, err := reviewWorktreePath(ctx, source, privateParent, attemptID, worktree)
	if err != nil {
		return "", err
	}
	if _, err := checkApplyTarget(ctx, source, branch, worktree.BaseCommit); err != nil {
		return "", err
	}
	if err := checkWorktree(ctx, source, path, worktree.BaseCommit); err != nil {
		return "", err
	}
	snapshot, tree, err := worktreeSnapshot(ctx, path, worktree.BaseCommit)
	if err != nil {
		return "", err
	}
	defer snapshot.close()
	if tree != expectedTree {
		return "", ErrWorktreeReviewChanged
	}
	ref := reviewWorktreeRef(attemptID, tree)
	if commit, err := findPreparedWorktreeCommit(ctx, source, ref, worktree.BaseCommit, tree); err != nil || commit != "" {
		return commit, err
	}
	if err := snapshot.promote(ctx, tree); err != nil {
		return "", err
	}
	commit, err := git(ctx, path, "-c", "user.name=Agent Workspace", "-c", "user.email=agent-workspace@localhost",
		"commit-tree", tree, "--no-gpg-sign", "-p", worktree.BaseCommit, "-m", "Apply reviewed Agent Workspace changes")
	if err != nil {
		return "", err
	}
	commit = strings.TrimSuffix(commit, "\n")
	if !commitID.MatchString(commit) {
		return "", ErrRootChanged
	}
	if _, err := git(ctx, source, "update-ref", ref, commit, ""); err != nil {
		return "", err
	}
	return commit, nil
}

func FindPreparedWorktreeCommit(ctx context.Context, source string, attemptID domain.ID, base, tree string) (string, error) {
	if !worktreeID.MatchString(string(attemptID)) {
		return "", ErrPath
	}
	if !commitID.MatchString(base) || !commitID.MatchString(tree) {
		return "", ErrWorktreeReviewChanged
	}
	source, err := exactWorktreeRoot(ctx, source)
	if err != nil {
		return "", err
	}
	return findPreparedWorktreeCommit(ctx, source, reviewWorktreeRef(attemptID, tree), base, tree)
}

func findPreparedWorktreeCommit(ctx context.Context, source, ref, base, tree string) (string, error) {
	if _, err := git(ctx, source, "show-ref", "--exists", ref); err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) && exit.ExitCode() == 2 {
			return "", nil
		}
		return "", errors.Join(ErrWorktreeReviewChanged, err)
	}
	commit, err := readWorktreeRef(ctx, source, ref)
	if err != nil || commit == "" {
		return "", errors.Join(ErrWorktreeReviewChanged, err)
	}
	checked, err := preparedWorktreeTree(ctx, source, base, commit)
	if err != nil || checked != tree {
		return "", errors.Join(ErrWorktreeReviewChanged, err)
	}
	return commit, nil
}

func ApplyWorktreeCommit(ctx context.Context, source, branch, base, commit string) error {
	source, err := exactWorktreeRoot(ctx, source)
	if err != nil {
		return err
	}
	tree, err := preparedWorktreeTree(ctx, source, base, commit)
	if err != nil {
		return err
	}
	return applyWorktreeTransaction(ctx, source, branch, base, commit, tree)
}

func WorktreeCommitApplied(ctx context.Context, source, branch, commit string) (bool, error) {
	if !strings.HasPrefix(branch, "refs/heads/") || !commitID.MatchString(commit) {
		return false, ErrWorktreeReviewChanged
	}
	source, err := exactWorktreeRoot(ctx, source)
	if err != nil {
		return false, err
	}
	if _, err := git(ctx, source, "check-ref-format", branch); err != nil {
		return false, errors.Join(ErrWorktreeReviewChanged, err)
	}
	tip, err := readWorktreeRef(ctx, source, branch)
	if err != nil || tip == "" {
		return false, err
	}
	if !commitID.MatchString(tip) {
		return false, ErrRootChanged
	}
	if err := checkExactWorktreeCommit(ctx, source, commit); err != nil {
		return false, err
	}
	if _, err := git(ctx, source, "merge-base", "--is-ancestor", commit, tip); err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) && exit.ExitCode() == 1 {
			return false, nil
		}
		return false, err
	}
	return true, nil
}

func ReleaseAppliedWorktree(ctx context.Context, source, privateParent string, attemptID domain.ID, worktree domain.Worktree, commit string) error {
	source, path, err := reviewWorktreePath(ctx, source, privateParent, attemptID, worktree)
	if err != nil {
		return err
	}
	tree, err := preparedWorktreeTree(ctx, source, worktree.BaseCommit, commit)
	if err != nil {
		return err
	}
	branches, err := git(ctx, source, "for-each-ref", "--contains="+commit, "--count=1", "--format=%(refname)", "refs/heads/")
	if err != nil || branches == "" {
		return errors.Join(ErrWorktreeReviewChanged, err)
	}
	if _, err := os.Lstat(path); err == nil {
		head, err := detachedWorktreeHead(ctx, source, path)
		if err != nil {
			return err
		}
		if head != worktree.BaseCommit && head != commit {
			return ErrWorktreeDirty
		}
		if err := cleanAppliedWorktree(ctx, path, worktree.BaseCommit, tree, commit); err != nil {
			return err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	} else if err := removeMissingAppliedWorktree(ctx, source, path, commit); err != nil {
		return err
	}
	worktree.BaseCommit = commit
	if err := ReleaseWorktree(ctx, source, privateParent, attemptID, worktree); err != nil {
		return err
	}
	return dropWorktreeRef(ctx, source, reviewWorktreeRef(attemptID, tree), commit)
}

func removeMissingAppliedWorktree(ctx context.Context, source, path, commit string) error {
	registry, err := git(ctx, source, "worktree", "list", "--porcelain", "-z")
	if err != nil {
		return err
	}
	for record := range strings.SplitSeq(registry, "\x00\x00") {
		fields := strings.Split(record, "\x00")
		if fields[0] != "worktree "+path {
			continue
		}
		if len(fields) < 3 || fields[1] != "HEAD "+commit || fields[2] != "detached" {
			return ErrRootChanged
		}
		_, err := git(ctx, source, "worktree", "remove", "--", path)
		return err
	}
	return nil
}

func cleanAppliedWorktree(ctx context.Context, path, base, tree, commit string) error {
	snapshot, current, err := worktreeSnapshot(ctx, path, base)
	if err != nil {
		return err
	}
	defer snapshot.close()
	if current != tree {
		return ErrWorktreeDirty
	}
	ignored, err := git(ctx, path, "ls-files", "--others", "--ignored", "--exclude-standard", "-z")
	if err != nil {
		return err
	}
	if ignored != "" {
		return ErrWorktreeDirty
	}
	matched, err := worktreeIndexMatches(ctx, path, base, tree)
	if err != nil {
		return err
	}
	if !matched {
		return ErrWorktreeDirty
	}
	_, err = git(ctx, path, "reset", "--mixed", "--no-recurse-submodules", commit)
	return err
}

func reviewWorktreePath(ctx context.Context, source, privateParent string, attemptID domain.ID, worktree domain.Worktree) (string, string, error) {
	source, err := exactWorktreeRoot(ctx, source)
	if err != nil {
		return "", "", err
	}
	source, path, err := worktreePath(ctx, source, privateParent, attemptID)
	if err != nil {
		return "", "", err
	}
	if path != worktree.Path || worktree.State != domain.WorktreeActive || !commitID.MatchString(worktree.BaseCommit) {
		return "", "", ErrPath
	}
	return source, path, nil
}

func worktreeBranch(ctx context.Context, path string) (string, error) {
	branch, err := git(ctx, path, "symbolic-ref", "--quiet", "--no-recurse", "HEAD")
	branch = strings.TrimSuffix(branch, "\n")
	if err != nil || !strings.HasPrefix(branch, "refs/heads/") {
		return "", errors.Join(ErrWorktreeReviewChanged, err)
	}
	return branch, nil
}

func checkApplyTarget(ctx context.Context, source, branch string, expectedHeads ...string) (string, error) {
	actual, err := worktreeBranch(ctx, source)
	if err != nil || actual != branch {
		return "", errors.Join(ErrWorktreeReviewChanged, err)
	}
	head, err := git(ctx, source, "rev-parse", "--verify", "HEAD^{commit}")
	if err != nil {
		return "", err
	}
	head = strings.TrimSuffix(head, "\n")
	for _, expected := range expectedHeads {
		if head == expected {
			return head, nil
		}
	}
	return "", ErrWorktreeReviewChanged
}

func worktreeSnapshot(ctx context.Context, path, base string) (*worktreeObjectStage, string, error) {
	if err := checkWorktreeFilters(ctx, path); err != nil {
		return nil, "", err
	}
	if err := checkWorktreeIndex(ctx, path); err != nil {
		return nil, "", err
	}
	stage, err := newWorktreeObjectStage(ctx, path)
	if err != nil {
		return nil, "", err
	}
	tree, err := stage.capture(ctx, base)
	if err != nil {
		return nil, "", errors.Join(err, stage.close())
	}
	return stage, tree, nil
}

func (s *worktreeObjectStage) capture(ctx context.Context, base string) (string, error) {
	if _, err := s.git(ctx, "read-tree", base); err != nil {
		return "", err
	}
	command := func(args ...string) *exec.Cmd { return s.command(ctx, args...) }
	if err := checkWorktreeLFS(command, ""); err != nil {
		return "", err
	}
	if _, err := s.git(ctx, "add", "-A", "--", "."); err != nil {
		return "", err
	}
	tree, err := s.git(ctx, "write-tree")
	if err != nil {
		return "", err
	}
	tree = strings.TrimSuffix(tree, "\n")
	if !commitID.MatchString(tree) {
		return "", ErrRootChanged
	}
	if err := checkWorktreeLFS(command, tree); err != nil {
		return "", err
	}
	raw, err := s.git(ctx, "diff", "--raw", "-z", "--no-renames", "--no-ext-diff", "--no-textconv", "--ignore-submodules=none", base, tree, "--")
	if err != nil {
		return "", err
	}
	records := strings.Split(strings.TrimSuffix(raw, "\x00"), "\x00")
	for i := 0; raw != "" && i < len(records); i += 2 {
		fields := strings.Fields(records[i])
		if len(fields) != 5 || i+1 == len(records) {
			return "", ErrRootChanged
		}
		if fields[0] == ":160000" || fields[1] == "160000" {
			return "", errors.New("工作树差异包含子模块引用，无法审查该变更")
		}
	}
	return tree, nil
}

func checkWorktreeFilters(ctx context.Context, path string) error {
	keys, err := git(ctx, path, "config", "--includes", "--null", "--name-only", "--list")
	if err != nil {
		return err
	}
	if hasWorktreeFilters(keys) {
		return ErrWorktreeFilters
	}
	return nil
}

func hasWorktreeFilters(keys string) bool {
	for key := range strings.SplitSeq(keys, "\x00") {
		switch key {
		case "filter.lfs.clean", "filter.lfs.smudge", "filter.lfs.process":
			continue
		}
		if strings.HasPrefix(key, "filter.") && (strings.HasSuffix(key, ".clean") ||
			strings.HasSuffix(key, ".smudge") || strings.HasSuffix(key, ".process")) {
			return true
		}
	}
	return false
}

func checkWorktreeIndex(ctx context.Context, path string) error {
	flags := gitIndexFlags{start: true}
	if err := gitWithOutput(ctx, path, "", &flags, "ls-files", "-v", "-z"); err != nil {
		return err
	}
	if flags.hidden {
		return ErrWorktreeDirty
	}
	return nil
}

func worktreeIndexMatches(ctx context.Context, path string, revisions ...string) (bool, error) {
	for _, revision := range revisions {
		_, err := git(ctx, path, "diff", "--cached", "--quiet", "--no-ext-diff", "--no-textconv", "--ignore-submodules=none", revision, "--")
		if err == nil {
			return true, nil
		}
		var exit *exec.ExitError
		if !errors.As(err, &exit) || exit.ExitCode() != 1 {
			return false, err
		}
	}
	return false, nil
}

type gitIndexFlags struct {
	start  bool
	hidden bool
}

func (flags *gitIndexFlags) Write(p []byte) (int, error) {
	for _, b := range p {
		if flags.start && (b == 'S' || (b >= 'a' && b <= 'z')) {
			flags.hidden = true
			break
		}
		flags.start = b == 0
	}
	return len(p), nil
}

func preparedWorktreeTree(ctx context.Context, source, base, commit string) (string, error) {
	if !commitID.MatchString(base) || !commitID.MatchString(commit) {
		return "", ErrWorktreeReviewChanged
	}
	if err := checkExactWorktreeCommit(ctx, source, commit); err != nil {
		return "", err
	}
	object, err := git(ctx, source, "cat-file", "commit", commit)
	if err != nil {
		return "", err
	}
	var tree string
	var parents []string
	head, _, _ := strings.Cut(object, "\n\n")
	for line := range strings.SplitSeq(head, "\n") {
		if value, ok := strings.CutPrefix(line, "tree "); ok {
			tree = value
		}
		if value, ok := strings.CutPrefix(line, "parent "); ok {
			parents = append(parents, value)
		}
	}
	if !commitID.MatchString(tree) || len(parents) != 1 || parents[0] != base {
		return "", ErrWorktreeReviewChanged
	}
	return tree, nil
}

func checkExactWorktreeCommit(ctx context.Context, source, commit string) error {
	id, err := git(ctx, source, "rev-parse", "--verify", commit+"^{commit}")
	if err != nil || strings.TrimSuffix(id, "\n") != commit {
		return errors.Join(ErrWorktreeReviewChanged, err)
	}
	return nil
}

func reviewWorktreeRef(attemptID domain.ID, tree string) string {
	return "refs/agent-workspace/worktree-review/" + string(attemptID) + "/" + tree
}

func DropPreparedWorktreeCommit(ctx context.Context, source string, attemptID domain.ID, commit string) error {
	if !worktreeID.MatchString(string(attemptID)) || !commitID.MatchString(commit) {
		return ErrPath
	}
	source, err := exactWorktreeRoot(ctx, source)
	if err != nil {
		return err
	}
	tree, err := readWorktreeRef(ctx, source, commit+"^{tree}")
	if err != nil || tree == "" {
		return err
	}
	if !commitID.MatchString(tree) {
		return ErrRootChanged
	}
	if err := checkExactWorktreeCommit(ctx, source, commit); err != nil {
		return err
	}
	return dropWorktreeRef(ctx, source, reviewWorktreeRef(attemptID, tree), commit)
}

func dropWorktreeRef(ctx context.Context, source, ref, commit string) error {
	pinned, err := readWorktreeRef(ctx, source, ref)
	if err != nil || pinned == "" {
		return err
	}
	if pinned != commit {
		return ErrWorktreeReviewChanged
	}
	_, err = git(ctx, source, "update-ref", "--no-deref", "-d", ref, commit)
	return err
}

func readWorktreeRef(ctx context.Context, source, ref string) (string, error) {
	commit, err := git(ctx, source, "rev-parse", "--verify", "--quiet", ref)
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) && exit.ExitCode() == 1 {
			return "", nil
		}
		return "", err
	}
	return strings.TrimSuffix(commit, "\n"), nil
}
