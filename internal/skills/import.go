package skills

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"agentworkspace/internal/domain"
)

type ImportedSkill struct {
	Source      domain.SkillImportSource
	Snapshot    *Snapshot
	DirectoryID string
}

type ImportPreview struct {
	Source domain.SkillImportSource
	Commit string
	Items  []ImportedSkill
}

func Preview(ctx context.Context, source domain.SkillImportSource, dataDir string, transport http.RoundTripper) (ImportPreview, error) {
	return previewSource(ctx, source, dataDir, transport, nil)
}

func CheckLocal(ctx context.Context, source domain.SkillImportSource, dataDir, directory string) (ImportPreview, error) {
	if source.Kind != domain.LocalSkillImport {
		return ImportPreview{}, invalid("只能监听本地技能")
	}
	return previewSource(ctx, source, dataDir, nil, &directory)
}

func previewSource(ctx context.Context, source domain.SkillImportSource, dataDir string, transport http.RoundTripper, expected *string) (ImportPreview, error) {
	var preview ImportPreview
	if !supportedPlatform || !sizedText(source.Location, 2048) || strings.IndexFunc(source.Location, unicode.IsControl) >= 0 ||
		source.Subdir != "" && !importPath(source.Subdir) {
		return preview, invalid("请检查技能来源和相对目录")
	}
	ctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	var root *os.Root
	if filepath.IsAbs(source.Location) {
		location := strings.TrimSuffix(source.Location, "/")
		if location == "" || filepath.Clean(location) != location || !importPath(strings.TrimPrefix(location, "/")) {
			return preview, invalid("请选择可读取的技能目录")
		}
		if runtime.GOOS == "darwin" && (strings.HasPrefix(location, "/var/") || strings.HasPrefix(location, "/tmp/")) {
			location = "/private" + location
		}
		source.Location = location
		home, _ := os.UserHomeDir()
		if location == home || overlaps(strings.ToLower(location), strings.ToLower(dataDir)) {
			return preview, invalid("请避开用户主目录和工作区私有数据目录")
		}
		start, err := os.OpenRoot("/")
		if err != nil {
			return preview, invalid("无法打开所选目录")
		}
		defer start.Close()
		root, err = openImportPath(start, location[1:], true)
		if err != nil {
			return preview, err
		}
		defer root.Close()
	}

	preview.Source = source
	var err error
	switch source.Kind {
	case domain.LocalSkillImport:
		if root == nil || source.Ref != "" {
			return preview, invalid("本地技能需要绝对目录路径，不能指定 Git 引用")
		}
		err = preview.readDirectory(ctx, root, expected)
	case domain.GitSkillImport:
		err = preview.readGit(ctx, root, dataDir, transport)
	default:
		return preview, invalid("请选择本地目录或 Git 仓库")
	}
	if err != nil {
		return ImportPreview{}, err
	}
	if len(preview.Items) == 0 {
		return ImportPreview{}, invalid("所选目录及其直接子目录中没有可导入的 SKILL.md")
	}
	return preview, nil
}

func overlaps(a, b string) bool {
	return a == b || strings.HasPrefix(a, b+"/") || strings.HasPrefix(b, a+"/")
}

func importPath(name string) bool {
	if !safeResourcePath(name) || strings.IndexFunc(name, unicode.IsControl) >= 0 {
		return false
	}
	for part := range strings.SplitSeq(strings.ToLower(name), "/") {
		switch part {
		case ".git", ".ssh", ".gnupg", ".env", ".netrc", ".git-credentials":
			return false
		}
		if strings.HasPrefix(part, ".env.") && part != ".env.example" {
			return false
		}
	}
	return true
}

func snapshotFromFiles(dir string, files map[string]string) (*Snapshot, error) {
	raw := files["SKILL.md"]
	header, offset, err := splitHeader([]byte(raw), DefaultLimits().MaxHeaderBytes)
	if err != nil || !utf8.ValidString(raw) {
		return nil, invalid("SKILL.md 必须使用 UTF-8 并包含有效的 YAML 头部")
	}
	metadata, err := readMetadata(header)
	if err != nil {
		return nil, err
	}
	if dir != "" && metadata.Name != dir {
		return nil, invalid("技能名称与父目录不符")
	}
	snapshot := &Snapshot{
		entry: Entry{ID: Identity{Name: metadata.Name, SkillSHA256: contentHash(raw)}, Metadata: metadata},
		files: files, body: raw[offset:],
	}
	snapshot.seal()
	return snapshot, nil
}

func (p *ImportPreview) add(dir string, files map[string]string, directory string) error {
	snapshot, err := snapshotFromFiles(dir, files)
	if err != nil {
		return err
	}
	for _, item := range p.Items {
		if item.Snapshot.entry.ID.Name == snapshot.entry.ID.Name {
			return invalid("来源包含重名技能")
		}
	}
	source := p.Source
	if dir != "" {
		source.Subdir = path.Join(source.Subdir, dir)
	}
	p.Items = append(p.Items, ImportedSkill{Source: source, Snapshot: snapshot, DirectoryID: directory})
	return nil
}

func (p *ImportPreview) readDirectory(ctx context.Context, root *os.Root, expected *string) error {
	base := directoryID(root)
	if p.Source.Subdir != "" {
		child, err := openImportPath(root, p.Source.Subdir, false)
		if err != nil {
			return err
		}
		defer child.Close()
		root = child
	}
	budget := DefaultLimits()
	capture := func(dir string, source *os.Root) error {
		identity := base
		if p.Source.Subdir != "" || dir != "" {
			child := directoryID(source)
			if base == "" || child == "" {
				identity = ""
			} else {
				identity += "/" + child
			}
		}
		if expected != nil && *expected != "" && identity != *expected {
			return ErrChanged
		}
		files := map[string]string{}
		err := walkImport(ctx, source, "", &budget, func(name string, dir bool) bool { return name != ".git" }, func(name string, file io.Reader) error {
			if !importPath(name) {
				return invalid("资源路径不安全，或包含私有配置")
			}
			data, err := io.ReadAll(file)
			if err != nil {
				return invalid("无法读取技能文件")
			}
			files[name] = string(data)
			return nil
		})
		if err != nil {
			return err
		}
		return p.add(dir, files, identity)
	}
	if _, err := root.Lstat("SKILL.md"); err == nil {
		return capture("", root)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return invalid("无法检查所选目录")
	}
	if expected != nil {
		return ErrChanged
	}
	entries, err := readDir(root, ".", budget.MaxEntries)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if !entry.IsDir() || !skillName.MatchString(entry.Name()) {
			continue
		}
		child, err := openImportPath(root, entry.Name(), false)
		if err != nil {
			return err
		}
		_, err = child.Lstat("SKILL.md")
		if err == nil {
			err = capture(entry.Name(), child)
		} else if errors.Is(err, fs.ErrNotExist) {
			err = nil
		}
		child.Close()
		if err != nil {
			return err
		}
	}
	return nil
}

func openImportPath(start *os.Root, relative string, allowMount bool) (*os.Root, error) {
	parent, err := start.Stat(".")
	if err != nil {
		return nil, ErrChanged
	}
	root := start
	for name := range strings.SplitSeq(relative, "/") {
		info, err := root.Lstat(name)
		if err != nil || !info.IsDir() || !allowMount && !safeImportEntry(parent, info) {
			if root != start {
				root.Close()
			}
			return nil, invalid("目录不存在或包含链接、挂载点")
		}
		child, err := root.OpenRoot(name + "/.")
		if root != start {
			root.Close()
		}
		if err != nil {
			return nil, invalid("无法打开技能目录")
		}
		actual, err := child.Stat(".")
		if err != nil || !os.SameFile(info, actual) {
			child.Close()
			return nil, ErrChanged
		}
		root = child
	}
	return root, nil
}

func walkImport(ctx context.Context, root *os.Root, dir string, budget *Limits, include func(string, bool) bool, visit func(string, io.Reader) error) error {
	budget.MaxDirs--
	if budget.MaxDirs < 0 {
		return ErrLimit
	}
	parent, err := root.Stat(".")
	if err != nil {
		return ErrChanged
	}
	entries, err := readDir(root, ".", budget.MaxEntries)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return err
		}
		name := path.Join(dir, entry.Name())
		if !include(name, entry.IsDir()) {
			continue
		}
		if entry.IsDir() {
			child, err := openImportPath(root, entry.Name(), false)
			if err != nil {
				return err
			}
			err = walkImport(ctx, child, name, budget, include, visit)
			child.Close()
			if err != nil {
				return err
			}
			continue
		}
		budget.MaxFiles--
		if budget.MaxFiles < 0 || len(name) > maxResourcePath {
			return ErrLimit
		}
		info, err := root.Lstat(entry.Name())
		if err != nil || !info.Mode().IsRegular() || !safeImportEntry(parent, info) {
			return invalid("技能资源只能是普通文件，不支持符号链接、硬链接或跨设备文件")
		}
		maxBytes := min(budget.MaxFileBytes, budget.MaxTotalBytes)
		file, err := openRegular(root, entry.Name(), maxBytes)
		if err != nil {
			return err
		}
		actual, err := file.Stat()
		if err != nil || !os.SameFile(info, actual) || !safeImportEntry(parent, actual) || actual.Size() > maxBytes {
			file.Close()
			return ErrChanged
		}
		limited := &io.LimitedReader{R: file, N: actual.Size() + 1}
		err = visit(name, limited)
		file.Close()
		if err != nil {
			return err
		}
		if limited.N != 1 {
			return ErrChanged
		}
		budget.MaxTotalBytes -= actual.Size()
	}
	return nil
}
