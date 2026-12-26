package skills

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

const maxGitBytes = 128 << 20

var (
	gitRef     = regexp.MustCompile(`^[\pL\pN_][\pL\pN_./-]{0,254}$`)
	gitObject  = regexp.MustCompile(`^[0-9a-f]{40}$`)
	gitStorage = regexp.MustCompile(`^(HEAD|packed-refs|refs/(heads|tags)/.+|objects/([0-9a-f]{2}/[0-9a-f]{38}|pack/pack-[0-9a-f]{40}\.(pack|idx)))$`)
	gitDir     = regexp.MustCompile(`^(refs(/(heads|tags)(/.*)?)?|objects(/([0-9a-f]{2}|pack))?)$`)
)

type gitStage struct {
	ctx context.Context
	dir string
}

func (p *ImportPreview) readGit(ctx context.Context, root *os.Root, dataDir string, transport http.RoundTripper) error {
	ref := p.Source.Ref
	if ref == "" {
		ref = "HEAD"
		p.Source.Ref = ref
	}
	if !gitRef.MatchString(ref) || strings.Contains(ref, "..") || strings.Contains(ref, "//") || strings.HasSuffix(ref, "/") {
		return invalid("请输入有效的 Git 分支、标签或提交号")
	}
	if root == nil && !validGitURL(p.Source.Location) {
		return invalid("请输入无凭据的公开 HTTPS 仓库地址或本机 Git 仓库绝对路径")
	}
	dir, err := os.MkdirTemp(dataDir, "skill-git-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	stage := gitStage{ctx, dir}
	if _, err := stage.run("", 4096, "init", "--bare", "--template=", "--quiet"); err != nil {
		return err
	}
	if root != nil {
		if err := stage.copyObjects(root); err != nil {
			return err
		}
	} else {
		if err := stage.fetch(p.Source.Location, ref, transport); err != nil {
			return err
		}
		ref = "FETCH_HEAD"
	}
	out, err := stage.run("", 256, "rev-parse", "--verify", "--end-of-options", ref+"^{commit}")
	if err != nil {
		return err
	}
	p.Commit = strings.TrimSpace(string(out))
	if !gitObject.MatchString(p.Commit) {
		return invalid("Git 提交号无效")
	}
	args := []string{"ls-tree", "-r", "-l", "-z", p.Commit, "--"}
	if p.Source.Subdir != "" {
		args = append(args, p.Source.Subdir+"/")
	}
	listing, err := stage.run("", 4<<20, args...)
	if err != nil {
		return err
	}
	return p.readGitTree(stage, listing)
}

func (s gitStage) copyObjects(root *os.Root) error {
	if _, err := root.Lstat(".git"); err == nil {
		git, err := openImportPath(root, ".git", false)
		if err != nil {
			return err
		}
		defer git.Close()
		root = git
	}
	if _, err := root.Lstat("HEAD"); err != nil {
		return invalid("所选目录不是可读取的 Git 仓库")
	}
	budget := Limits{MaxDirs: 512, MaxEntries: 8192, MaxFiles: 16384, MaxFileBytes: maxGitBytes, MaxTotalBytes: maxGitBytes}
	return walkImport(s.ctx, root, "", &budget, func(name string, dir bool) bool {
		if dir {
			return gitDir.MatchString(name)
		}
		return gitStorage.MatchString(name)
	}, func(name string, file io.Reader) error {
		target := filepath.Join(s.dir, name)
		if err := os.MkdirAll(filepath.Dir(target), 0700); err != nil {
			return err
		}
		dst, err := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0600)
		if err != nil {
			return err
		}
		_, err = io.Copy(dst, file)
		closeErr := dst.Close()
		if err != nil {
			return err
		}
		return closeErr
	})
}

func (s gitStage) run(input string, limit int, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(s.ctx, "/usr/bin/git", append([]string{"--no-replace-objects", "--literal-pathspecs",
		"-c", "core.hooksPath=/dev/null", "-c", "core.fsmonitor=false", "-c", "protocol.allow=never",
		"-c", "submodule.recurse=false", "-c", "http.followRedirects=false", "-c", "credential.helper="}, args...)...)
	cmd.Dir = s.dir
	cmd.Env = []string{"PATH=/usr/bin:/bin", "HOME=" + s.dir, "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_ATTR_NOSYSTEM=1", "GIT_OPTIONAL_LOCKS=0", "GIT_TERMINAL_PROMPT=0", "GIT_NO_LAZY_FETCH=1",
		"GIT_GRAFT_FILE=/dev/null", "GIT_ALLOC_LIMIT=256m", "LC_ALL=C"}
	cmd.Stdin = strings.NewReader(input)
	cmd.WaitDelay = time.Second
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, invalid("无法启动 Git，请检查本机安装")
	}
	data, readErr := io.ReadAll(io.LimitReader(stdout, int64(limit)+1))
	if len(data) > limit || readErr != nil {
		_ = cmd.Process.Kill()
	}
	err = cmd.Wait()
	if len(data) > limit {
		return nil, ErrLimit
	}
	if s.ctx.Err() != nil {
		return nil, s.ctx.Err()
	}
	if err != nil || readErr != nil {
		return nil, invalid("无法读取 Git 仓库，请检查来源、引用及访问限制")
	}
	return data, nil
}

type gitFile struct {
	dir, name, id string
	size          int
}

func (p *ImportPreview) readGitTree(stage gitStage, listing []byte) error {
	var files []gitFile
	dirs := make(map[string]bool)
	prefix := ""
	if p.Source.Subdir != "" {
		prefix = p.Source.Subdir + "/"
	}
	for row := range bytes.SplitSeq(listing, []byte{0}) {
		if len(row) == 0 {
			continue
		}
		head, full, ok := strings.Cut(string(row), "\t")
		fields := strings.Fields(head)
		name, under := strings.CutPrefix(full, prefix)
		if !ok || !under || len(fields) != 4 || !importPath(name) || !gitObject.MatchString(fields[2]) {
			return invalid("Git 文件路径无效或超出所选目录")
		}
		if fields[0] != "100644" && fields[0] != "100755" || fields[1] != "blob" {
			return invalid("不能导入 Git 链接或子模块")
		}
		size, err := strconv.Atoi(fields[3])
		if err != nil || size < 0 {
			return ErrLimit
		}
		if name == "SKILL.md" {
			dirs[""] = true
		}
		if dir, tail, ok := strings.Cut(name, "/"); ok && tail == "SKILL.md" && skillName.MatchString(dir) {
			dirs[dir] = true
		}
		files = append(files, gitFile{name: name, id: fields[2], size: size})
	}
	budget := DefaultLimits()
	var ids strings.Builder
	var selected []gitFile
	for _, file := range files {
		if !dirs[""] {
			dir, name, ok := strings.Cut(file.name, "/")
			if !ok || !dirs[dir] {
				continue
			}
			file.dir, file.name = dir, name
		}
		budget.MaxTotalBytes -= int64(file.size)
		if len(selected) >= budget.MaxFiles || budget.MaxTotalBytes < 0 || int64(file.size) > budget.MaxFileBytes {
			return ErrLimit
		}
		ids.WriteString(file.id + "\n")
		selected = append(selected, file)
	}
	if len(selected) == 0 {
		return nil
	}
	data, err := stage.run(ids.String(), int(DefaultLimits().MaxTotalBytes)+len(selected)*128, "cat-file", "--batch")
	if err != nil {
		return err
	}
	groups := map[string]map[string]string{}
	var order []string
	for _, file := range selected {
		head, rest, ok := bytes.Cut(data, []byte{'\n'})
		if !ok || string(head) != fmt.Sprintf("%s blob %d", file.id, file.size) || len(rest) <= file.size || rest[file.size] != '\n' {
			return ErrChanged
		}
		if groups[file.dir] == nil {
			groups[file.dir] = map[string]string{}
			order = append(order, file.dir)
		}
		if _, exists := groups[file.dir][file.name]; exists {
			return invalid("Git 目录内资源重名")
		}
		groups[file.dir][file.name] = string(rest[:file.size])
		data = rest[file.size+1:]
	}
	if len(data) > 0 {
		return ErrChanged
	}
	slices.Sort(order)
	for _, dir := range order {
		if err := p.add(dir, groups[dir], ""); err != nil {
			return err
		}
	}
	return nil
}
