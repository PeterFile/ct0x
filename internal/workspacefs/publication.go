package workspacefs

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"agentworkspace/internal/domain"
)

var (
	ErrPublicationOrigin = errors.New("请为仓库配置唯一的 GitHub.com origin，移除嵌入的凭据、地址改写和额外的推送地址")
	ErrPublicationRemote = errors.New("无法核对 GitHub 状态，请检查本机 gh 登录、仓库权限和网络")
	githubName           = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9-]{0,38}/[A-Za-z0-9._-]{1,100}$`)
)

type PublicationGit struct {
	Repository, Key string
	repo            worktreeMergeRepository
	stage           string
	gitPath         string
}

type publicationContextKey struct{}

func (g *PublicationGit) LocalContext(ctx context.Context) context.Context {
	return context.WithValue(ctx, publicationContextKey{}, g)
}

func publicationBinary(name, source string) (string, error) {
	path, err := exec.LookPath(name)
	if err != nil || !filepath.IsAbs(path) {
		return "", ErrPublicationRemote
	}
	path, err = filepath.EvalSymlinks(path)
	if err != nil {
		return "", ErrPublicationRemote
	}
	rel, err := filepath.Rel(source, path)
	if err != nil || filepath.IsLocal(rel) {
		return "", ErrPublicationRemote
	}
	return path, nil
}

func OpenPublicationGit(ctx context.Context, parent, source string) (*PublicationGit, error) {
	gitPath, err := publicationBinary("git", source)
	if err != nil {
		return nil, ErrWorktreeUnavailable
	}
	stage, err := os.MkdirTemp(parent, ".publication-")
	if err != nil {
		return nil, err
	}
	g := &PublicationGit{stage: stage, gitPath: gitPath}
	g.repo, err = readWorktreeMergeRepository(g.LocalContext(ctx), source)
	if err != nil {
		g.Close()
		return nil, ErrRootChanged
	}
	g.Key = g.repo.identity
	if _, err := worktreeGitResult(g.git(ctx, "init", "--quiet", "--bare", "--template=", "--object-format=sha1")); err != nil {
		g.Close()
		return nil, ErrRootChanged
	}
	g.Repository, err = g.origin(ctx)
	if err != nil {
		g.Close()
		return nil, ErrPublicationOrigin
	}
	return g, nil
}

func (g *PublicationGit) Close() {
	os.RemoveAll(g.stage)
}

func (g *PublicationGit) localEnv() []string {
	return []string{
		"PATH=/usr/bin:/bin", "LC_ALL=C", "HOME=" + g.stage, "TMPDIR=" + g.stage,
		"GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_ATTR_NOSYSTEM=1",
		"GIT_TERMINAL_PROMPT=0", "GIT_NO_LAZY_FETCH=1", "GIT_OPTIONAL_LOCKS=0",
		"GIT_GRAFT_FILE=/dev/null", "GIT_ALLOW_PROTOCOL=", "GIT_CEILING_DIRECTORIES=" + filepath.Dir(g.stage),
	}
}

func (g *PublicationGit) git(ctx context.Context, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, g.gitPath, append([]string{
		"--no-replace-objects", "-c", "core.hooksPath=/dev/null", "-c", "core.fsmonitor=false",
		"-c", "submodule.recurse=false", "-c", "maintenance.auto=false", "-c", "gc.auto=0",
		"-c", "core.attributesFile=/dev/null", "-c", "core.excludesFile=/dev/null",
	}, args...)...)
	cmd.Dir = g.stage
	cmd.Env = append(g.localEnv(), "GIT_ALTERNATE_OBJECT_DIRECTORIES=\""+gitAlternatePathEscapes.Replace(g.repo.objects)+"\"")
	cmd.WaitDelay = 2 * time.Second
	return cmd
}

func (g *PublicationGit) origin(ctx context.Context) (string, error) {
	config := filepath.Join(filepath.Dir(g.repo.objects), "config")
	info, err := os.Lstat(config)
	if err != nil || !info.Mode().IsRegular() || info.Size() > 1<<20 {
		return "", ErrPublicationOrigin
	}
	for _, path := range []string{filepath.Join(filepath.Dir(g.repo.index), "config.worktree"), filepath.Join(g.repo.objects, "info", "alternates")} {
		if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
			return "", ErrPublicationOrigin
		}
	}
	keys, err := worktreeGitResult(g.git(ctx, "config", "--file", config, "--no-includes", "--null", "--name-only", "--list"))
	if err != nil {
		return "", ErrPublicationOrigin
	}
	for key := range strings.SplitSeq(keys, "\x00") {
		key = strings.ToLower(key)
		if strings.HasPrefix(key, "include.") || strings.HasPrefix(key, "includeif.") ||
			strings.HasPrefix(key, "url.") || strings.HasPrefix(key, "filter.") ||
			key == "remote.origin.pushurl" || key == "remote.origin.mirror" ||
			key == "remote.origin.receivepack" || key == "remote.origin.vcs" {
			return "", ErrPublicationOrigin
		}
	}
	value, err := worktreeGitResult(g.git(ctx, "config", "--file", config, "--no-includes", "--null", "--get-all", "remote.origin.url"))
	if err != nil {
		return "", ErrPublicationOrigin
	}
	return githubOrigin(strings.TrimSuffix(value, "\x00"))
}

func githubOrigin(value string) (string, error) {
	for _, prefix := range []string{"https://github.com/", "git@github.com:", "ssh://git@github.com/"} {
		if path, ok := strings.CutPrefix(value, prefix); ok {
			path = strings.TrimSuffix(strings.TrimSuffix(path, "/"), ".git")
			_, name, _ := strings.Cut(path, "/")
			if githubName.MatchString(path) && name != "." && name != ".." {
				return path, nil
			}
		}
	}
	return "", ErrPublicationOrigin
}

func (g *PublicationGit) SourceBranch(ctx context.Context) (string, error) {
	return worktreeBranch(g.LocalContext(ctx), g.repo.source)
}

func (g *PublicationGit) CheckOrigin(ctx context.Context) error {
	actual, err := readWorktreeMergeRepository(g.LocalContext(ctx), g.repo.source)
	if err != nil || actual != g.repo {
		return ErrRootChanged
	}
	name, err := g.origin(ctx)
	if err != nil || name != g.Repository {
		return ErrPublicationOrigin
	}
	return nil
}

func (g *PublicationGit) Prepare(ctx context.Context, diff WorktreeDiff, at time.Time, title string) (string, error) {
	if len(diff.base) != 40 || len(diff.tree) != 40 || !commitID.MatchString(diff.base) || !commitID.MatchString(diff.tree) {
		return "", ErrWorktreeReviewChanged
	}
	if err := transferThreeWayPack(threeWayPack(diff.command, diff.tree), g.git(ctx, "index-pack", "--stdin", "--strict", "--threads=2")); err != nil {
		return "", ErrWorktreeReviewChanged
	}
	cmd := g.git(ctx, "commit-tree", diff.tree, "--no-gpg-sign", "-p", diff.base, "-F", "-")
	cmd.Stdin = strings.NewReader(title + "\n")
	for _, role := range []string{"GIT_COMMITTER_", "GIT_AUTHOR_"} {
		cmd.Env = append(cmd.Env, role+"NAME=Agent Workspace", role+"EMAIL=workspace@agent-workspace.invalid", role+"DATE="+at.UTC().Format(time.RFC3339))
	}
	raw, err := worktreeGitResult(cmd)
	head := strings.TrimSpace(raw)
	if err != nil || len(head) != 40 || !commitID.MatchString(head) {
		return "", ErrWorktreeReviewChanged
	}
	return head, nil
}

func (g *PublicationGit) VerifyCommit(ctx context.Context, p domain.WorktreePublication) error {
	for _, id := range []string{p.Head, p.Parent, p.Tree} {
		if len(id) != 40 || !commitID.MatchString(id) {
			return ErrWorktreeReviewChanged
		}
	}
	raw, err := worktreeGitResult(g.git(ctx, "cat-file", "commit", p.Head))
	if err != nil || !strings.HasPrefix(raw, "tree "+p.Tree+"\nparent "+p.Parent+"\nauthor ") {
		return ErrWorktreeReviewChanged
	}
	return nil
}

func (g *PublicationGit) Contains(ctx context.Context, base, head string) bool {
	if !commitID.MatchString(base) || !commitID.MatchString(head) {
		return false
	}
	return g.git(ctx, "merge-base", "--is-ancestor", base, head).Run() == nil
}

func publicationRef(p domain.WorktreePublication) string {
	return "refs/agent-workspace/publications/" + string(p.TaskID) + "/" + p.Head
}

func (g *PublicationGit) hasPin(ctx context.Context, p domain.WorktreePublication) bool {
	ref := publicationRef(p)
	raw, err := worktreeGitResult(g.git(ctx, "--git-dir="+filepath.Dir(g.repo.objects),
		"for-each-ref", "--format=%(refname) %(objectname) %(symref)", ref))
	return err == nil && raw == ref+" "+p.Head+" \n"
}

func (g *PublicationGit) Pin(ctx context.Context, p domain.WorktreePublication) error {
	if g.VerifyCommit(ctx, p) != nil || !worktreeID.MatchString(string(p.TaskID)) || g.CheckOrigin(ctx) != nil {
		return ErrWorktreeReviewChanged
	}
	dir := filepath.Dir(g.repo.objects)
	if g.hasPin(ctx, p) {
		return nil
	}
	pack := threeWayPack(func(args ...string) *exec.Cmd { return g.git(ctx, args...) }, p.Head)
	unpack := g.git(ctx, "unpack-objects", "--strict", "-q")
	unpack.Env = append(g.localEnv(), "GIT_OBJECT_DIRECTORY="+g.repo.objects)
	if err := transferThreeWayPack(pack, unpack); err != nil {
		return ErrWorktreeReviewChanged
	}
	update := g.git(ctx, "--git-dir="+dir, "update-ref", "--no-deref", publicationRef(p), p.Head, "")
	update.Env = g.localEnv()
	if err := update.Run(); err != nil && !g.hasPin(ctx, p) {
		return ErrWorktreeReviewChanged
	}
	return nil
}

func (g *PublicationGit) VerifiedSource(ctx context.Context, p domain.WorktreePublication) (string, error) {
	if g.Repository != p.Repository || g.Key != p.RepositoryKey || !worktreeID.MatchString(string(p.TaskID)) ||
		g.VerifyCommit(ctx, p) != nil || !g.hasPin(ctx, p) || g.CheckOrigin(ctx) != nil {
		return "", ErrWorktreeReviewChanged
	}
	if p.SourceHead == "" {
		p.SourceHead = p.Parent
	}
	return checkApplyTarget(g.LocalContext(ctx), g.repo.source, "refs/heads/"+p.Base, p.SourceHead, p.Head)
}

func (g *PublicationGit) Continuation(ctx context.Context, scratch string, p domain.WorktreePublication, diff WorktreeDiff) (*WorktreeContinuation, error) {
	source, err := g.VerifiedSource(ctx, p)
	if err != nil {
		return nil, err
	}
	if diff.tree == "" || diff.tree == p.Tree {
		diff = WorktreeDiff{base: p.Head, tree: p.Tree, command: func(args ...string) *exec.Cmd { return g.git(ctx, args...) }}
	} else if diff.base != p.Head {
		return nil, ErrWorktreeReviewChanged
	}
	next, err := diff.Continuation(scratch, "refs/heads/"+p.Base)
	if err != nil {
		return nil, err
	}
	next.sourceHead = source
	return next, nil
}

type publicationGitHub struct {
	binary string
	home   string
	env    []string
}

func (g *PublicationGit) githubEnv() (publicationGitHub, error) {
	var cli publicationGitHub
	gh, err := publicationBinary("gh", g.repo.source)
	if err != nil {
		return cli, err
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return cli, ErrPublicationRemote
	}
	config := os.Getenv("GH_CONFIG_DIR")
	if config == "" {
		root := os.Getenv("XDG_CONFIG_HOME")
		if root == "" {
			root = filepath.Join(home, ".config")
		}
		config = filepath.Join(root, "gh")
	}
	for _, path := range []string{home, config} {
		resolved, err := filepath.EvalSymlinks(path)
		if err != nil || !filepath.IsAbs(resolved) {
			return cli, ErrPublicationRemote
		}
		rel, err := filepath.Rel(g.repo.source, resolved)
		if err != nil || filepath.IsLocal(rel) {
			return cli, ErrPublicationRemote
		}
	}
	cli.binary, cli.home = gh, home
	cli.env = []string{"GH_CONFIG_DIR=" + config, "GH_PROMPT_DISABLED=1", "GH_NO_UPDATE_NOTIFIER=1", "GH_NO_EXTENSION_UPDATE_NOTIFIER=1", "GH_HOST=github.com", "GH_PAGER=cat"}
	return cli, nil
}

func (g *PublicationGit) GraphQL(ctx context.Context, request io.Reader) ([]byte, error) {
	cli, err := g.githubEnv()
	if err != nil {
		return nil, err
	}
	cmd := exec.CommandContext(ctx, cli.binary, "api", "graphql", "--hostname", "github.com", "--method", "POST", "--input", "-")
	cmd.Dir = g.stage
	cmd.Env = append(g.localEnv(), cli.env...)
	cmd.Env = append(cmd.Env, "HOME="+cli.home)
	cmd.WaitDelay = 2 * time.Second
	stdout := gitOutput{limit: 4 << 20}
	cmd.Stdin = request
	cmd.Stdout = &stdout
	if err := cmd.Run(); err != nil || stdout.truncated {
		return nil, ErrPublicationRemote
	}
	return stdout.buffer.Bytes(), nil
}

func (g *PublicationGit) authenticatedGit(ctx context.Context, cli publicationGitHub, args ...string) *exec.Cmd {
	cmd := g.git(ctx, append([]string{"-c", `credential.helper=!HOME="$AW_GH_HOME" "$AW_GH" auth git-credential`, "-c", "http.followRedirects=false"}, args...)...)
	cmd.Env = append(cmd.Env, cli.env...)
	cmd.Env = append(cmd.Env, "GIT_ALLOW_PROTOCOL=https", "AW_GH="+cli.binary, "AW_GH_HOME="+cli.home)
	return cmd
}

func (g *PublicationGit) Push(ctx context.Context, p domain.WorktreePublication) error {
	cli, err := g.githubEnv()
	if err != nil {
		return err
	}
	if g.Key != p.RepositoryKey || p.Repository != g.Repository || !worktreeID.MatchString(string(p.TaskID)) ||
		p.Branch != "worktree/"+string(p.TaskID) || p.Branch == p.Base || g.VerifyCommit(ctx, p) != nil || g.CheckOrigin(ctx) != nil {
		return ErrWorktreeReviewChanged
	}
	cmd := g.authenticatedGit(ctx, cli,
		"push", "--no-verify", "--no-follow-tags", "--no-recurse-submodules", "--porcelain", "--",
		"https://github.com/"+g.Repository+".git", p.Head+":refs/heads/"+p.Branch)
	if err := cmd.Run(); err != nil {
		return ErrPublicationRemote
	}
	return nil
}
