package workspacefs

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"unicode/utf8"

	"agentworkspace/internal/domain"
)

type CodeTodo struct {
	Path string
	Line int
	Text string
}

type InspectionCode struct {
	Todos   []CodeTodo
	Files   int
	Partial bool
}

const (
	inspectionFileLimit  = 128
	inspectionFileBytes  = 128 << 10
	inspectionTotalBytes = 2 << 20
	inspectionEntryLimit = 2048
)

var codeTodo = regexp.MustCompile(`(?i)^\s*(?://+|#+|/\*+|\*+|--+|<!--)\s*((?:TODO|FIXME)\b.{1,512})$`)
var privateCodeName = regexp.MustCompile(`(?i)(secret|credential|password|private[_-]?key|access[_-]?token|api[_-]?key)`)

func inspectionPath(name string) bool {
	if len(name) > 512 || !referencePath(name) || !validPath(name, false) || privateCodeName.MatchString(name) {
		return false
	}
	for component := range strings.SplitSeq(name, "/") {
		if strings.HasPrefix(component, ".") {
			return false
		}
		switch strings.ToLower(component) {
		case "vendor", "dist", "target", "build", "out", "coverage", "cache", "venv", "private", "keys":
			return false
		}
	}
	return true
}

func sourceCode(name string) bool {
	switch strings.ToLower(path.Ext(name)) {
	case ".go", ".js", ".jsx", ".ts", ".tsx", ".mjs", ".cjs", ".py", ".rs", ".c", ".h", ".cpp", ".hpp", ".cc", ".java", ".kt", ".scala", ".rb", ".php", ".sh", ".swift", ".m", ".mm", ".cs", ".lua", ".dart", ".sql", ".vue", ".svelte", ".css", ".html":
		return true
	}
	return false
}

func readInspectionFile(ctx context.Context, dir *os.Root, name string, info os.FileInfo) ([]byte, error) {
	f, err := dir.OpenFile(name, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	same := func(current os.FileInfo) bool {
		return sameFileState(info, current) && current.Sys().(*syscall.Stat_t).Nlink == 1
	}
	before, err := f.Stat()
	if err != nil || !same(before) {
		return nil, ErrConflict
	}
	data, err := io.ReadAll(io.LimitReader(nativeInventoryReader{ctx: ctx, src: f}, info.Size()))
	if err != nil {
		return nil, err
	}
	after, err := f.Stat()
	if err != nil || !same(after) || int64(len(data)) != info.Size() {
		return nil, ErrConflict
	}
	entry, err := dir.Lstat(name)
	if err != nil || !same(entry) {
		return nil, ErrConflict
	}
	return data, nil
}

func codeTodoText(line []byte) string {
	if len(line) > 1024 {
		return ""
	}
	match := codeTodo.FindSubmatch(bytes.TrimSpace(line))
	if match == nil {
		return ""
	}
	return string(match[1])
}

func excludedDirectory(dir *os.Root, name string, excluded []domain.InspectionRoot) bool {
	if len(excluded) == 0 {
		return false
	}
	info, err := dir.Stat(".")
	if err != nil {
		return true
	}
	key, err := directoryResourceKey(info)
	if err != nil {
		return true
	}
	return slices.ContainsFunc(excluded, func(other domain.InspectionRoot) bool {
		return key == other.ResourceKey || strings.EqualFold(name, other.Path)
	})
}

func inspectionParent(root *Root, name string, excluded []domain.InspectionRoot) (*os.Root, error) {
	if !inspectionPath(name) || !sourceCode(name) {
		return nil, ErrPath
	}
	dir := root.root
	absolute := root.path
	for part := range strings.SplitSeq(path.Dir(name), "/") {
		next, err := openDirAt(dir, part)
		if dir != root.root {
			dir.Close()
		}
		if err != nil {
			return nil, err
		}
		absolute = path.Join(absolute, part)
		if part != "." && excludedDirectory(next, absolute, excluded) {
			next.Close()
			return nil, ErrPath
		}
		dir = next
	}
	return dir, nil
}

func CheckInspectionPath(root string, identity os.FileInfo, name string, excluded []domain.InspectionRoot) error {
	pinned, err := Open(root, identity)
	if err != nil {
		return err
	}
	defer pinned.Close()
	dir, err := inspectionParent(pinned, name, excluded)
	if err != nil {
		return err
	}
	defer dir.Close()
	return pinned.checkRoot()
}

func InspectCode(ctx context.Context, root string, identity os.FileInfo, excluded []domain.InspectionRoot, limit int, authorized func() error) (out InspectionCode, err error) {
	pinned, err := Open(root, identity)
	if err != nil {
		return out, err
	}
	defer pinned.Close()
	entries := 0
	remaining := int64(inspectionTotalBytes)
	var visit func(*os.Root, string) error
	visit = func(dir *os.Root, prefix string) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		list, err := dir.Open(".")
		if err != nil {
			return err
		}
		defer list.Close()
		for {
			if err := pinned.checkRoot(); err != nil {
				return err
			}
			if err := authorized(); err != nil {
				return err
			}
			batch, err := list.ReadDir(32)
			if errors.Is(err, io.EOF) {
				return nil
			}
			if err != nil {
				return err
			}
			for _, item := range batch {
				if err := ctx.Err(); err != nil {
					return err
				}
				if entries >= inspectionEntryLimit || out.Files >= inspectionFileLimit || remaining == 0 || len(out.Todos) >= limit {
					out.Partial = true
					return nil
				}
				entries++
				name := path.Join(prefix, item.Name())
				if !inspectionPath(name) || item.Type()&os.ModeSymlink != 0 {
					continue
				}
				if item.IsDir() {
					if strings.Count(name, "/") >= 10 {
						out.Partial = true
						continue
					}
					sub, err := openDirAt(dir, item.Name())
					if err != nil {
						return err
					}
					if excludedDirectory(sub, path.Join(root, name), excluded) {
						sub.Close()
						out.Partial = true
						continue
					}
					err = visit(sub, name)
					held, statErr := sub.Stat(".")
					sub.Close()
					if err != nil {
						return err
					}
					current, lookupErr := dir.Lstat(item.Name())
					if statErr != nil || lookupErr != nil || !os.SameFile(held, current) {
						return ErrConflict
					}
					continue
				}
				if !sourceCode(name) || !item.Type().IsRegular() {
					continue
				}
				info, err := dir.Lstat(item.Name())
				if err != nil {
					return err
				}
				if !info.Mode().IsRegular() || info.Sys().(*syscall.Stat_t).Nlink != 1 {
					continue
				}
				if info.Size() > inspectionFileBytes || info.Size() > remaining {
					out.Partial = true
					continue
				}
				remaining -= info.Size()
				out.Files++
				data, err := readInspectionFile(ctx, dir, item.Name(), info)
				if err != nil {
					return err
				}
				if !utf8.Valid(data) || bytes.IndexByte(data, 0) >= 0 {
					continue
				}
				line := 0
				for text := range bytes.SplitSeq(data, []byte("\n")) {
					line++
					if content := codeTodoText(text); content != "" {
						out.Todos = append(out.Todos, CodeTodo{Path: name, Line: line, Text: content})
						if len(out.Todos) >= limit {
							out.Partial = true
							return nil
						}
					}
				}
			}
		}
	}
	if err := visit(pinned.root, ""); err != nil {
		return out, err
	}
	return out, pinned.checkRoot()
}

type CodeTodoContext struct {
	Text      string
	StartLine int
	Lines     []string
}

func InspectionTodo(ctx context.Context, root string, identity os.FileInfo, name string, line int, excluded []domain.InspectionRoot) (CodeTodoContext, error) {
	if line < 1 {
		return CodeTodoContext{}, ErrPath
	}
	pinned, err := Open(root, identity)
	if err != nil {
		return CodeTodoContext{}, err
	}
	defer pinned.Close()
	dir, err := inspectionParent(pinned, name, excluded)
	if err != nil {
		return CodeTodoContext{}, err
	}
	defer dir.Close()
	base := path.Base(name)
	info, err := dir.Lstat(base)
	if err != nil || !info.Mode().IsRegular() || info.Size() > inspectionFileBytes || info.Sys().(*syscall.Stat_t).Nlink != 1 {
		return CodeTodoContext{}, ErrConflict
	}
	data, err := readInspectionFile(ctx, dir, base, info)
	if err != nil {
		return CodeTodoContext{}, err
	}
	if !utf8.Valid(data) || bytes.IndexByte(data, 0) >= 0 {
		return CodeTodoContext{}, ErrConflict
	}
	out := CodeTodoContext{StartLine: max(1, line-2)}
	num := 0
	for text := range bytes.SplitSeq(data, []byte("\n")) {
		num++
		if num == line {
			out.Text = codeTodoText(text)
		}
		if num >= out.StartLine && num <= line+2 {
			out.Lines = append(out.Lines, string(text))
		}
		if num >= line+2 {
			break
		}
	}
	if out.Text == "" {
		return CodeTodoContext{}, ErrConflict
	}
	return out, pinned.checkRoot()
}
