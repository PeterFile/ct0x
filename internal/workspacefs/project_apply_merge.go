package workspacefs

import (
	"bytes"
	"errors"
	"os"
	"slices"
	"strings"
	"unicode/utf8"
)

type ProjectFile struct {
	Data []byte
	Mode os.FileMode
}

type ProjectEdit struct {
	Path          string
	Before, After *ProjectFile
}

type ProjectApplyResult struct {
	Current, Result *ProjectFile
	Applied         bool
}

func sameProjectFile(a, b *ProjectFile) bool {
	return a == b || a != nil && b != nil && a.Mode == b.Mode && bytes.Equal(a.Data, b.Data)
}

func mergeProjectEdit(edit ProjectEdit, current *ProjectFile) (*ProjectFile, error) {
	before, own := edit.Before, edit.After
	switch {
	case sameProjectFile(current, own), sameProjectFile(before, own):
		return current, nil
	case sameProjectFile(current, before):
		return own, nil
	case before == nil:
		return nil, errors.Join(ErrConflict, errors.New("同名文件已存在"))
	case current == nil || own == nil:
		return nil, errors.Join(ErrConflict, errors.New("删除和修改发生冲突"))
	}
	mode := current.Mode
	if own.Mode != before.Mode {
		if mode != before.Mode && mode != own.Mode {
			return nil, errors.Join(ErrConflict, errors.New("文件权限发生冲突"))
		}
		mode = own.Mode
	}
	switch {
	case bytes.Equal(current.Data, before.Data):
		return &ProjectFile{own.Data, mode}, nil
	case bytes.Equal(own.Data, before.Data), bytes.Equal(own.Data, current.Data):
		return &ProjectFile{current.Data, mode}, nil
	}
	for _, version := range []*ProjectFile{before, own, current} {
		if !utf8.Valid(version.Data) || bytes.IndexByte(version.Data, 0) >= 0 || bytes.Count(version.Data, []byte("\n")) > 32765 {
			return nil, errors.Join(ErrConflict, errors.New("二进制或大文件无法自动合并"))
		}
	}
	base := projectLines(before.Data)
	edits, err := projectHunks(base, own.Data)
	if err != nil {
		return nil, err
	}
	merged, err := mergeProjectLines(base, edits, current.Data)
	if err != nil {
		return nil, err
	}
	if replay, err := mergeProjectLines(base, edits, merged); err == nil && !bytes.Equal(replay, merged) {
		return nil, errors.Join(ErrConflict, errors.New("重复行使写入位置不明确"))
	}
	return &ProjectFile{merged, mode}, nil
}

type projectHunk struct {
	start, end int
	text       string
}

func projectLines(data []byte) []string {
	lines := strings.SplitAfter(string(data), "\n")
	if lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	return lines
}

func projectHunks(base []string, data []byte) ([]projectHunk, error) {
	next := projectLines(data)
	budget := patchBudget{cells: 4 << 20}
	ops, ok := budget.lineEdits(base, next)
	if !ok {
		return nil, errors.Join(ErrConflict, errors.New("差异过大，无法安全合并"))
	}
	var edits []projectHunk
	i, j := 0, 0
	for len(ops) > 0 {
		if ops[0] == ' ' {
			i++
			j++
			ops = ops[1:]
			continue
		}
		start, from := i, j
		for len(ops) > 0 && ops[0] != ' ' {
			if ops[0] == '-' {
				i++
			} else {
				j++
			}
			ops = ops[1:]
		}
		edits = append(edits, projectHunk{start, i, strings.Join(next[from:j], "")})
	}
	return edits, nil
}

func mergeProjectLines(base []string, own []projectHunk, current []byte) ([]byte, error) {
	hunks, err := projectHunks(base, current)
	if err != nil {
		return nil, err
	}
	hunks = append(hunks, own...)
	slices.SortFunc(hunks, func(a, b projectHunk) int {
		if a.start != b.start {
			return a.start - b.start
		}
		return a.end - b.end
	})
	parts := make([]string, 0, len(base))
	pos := 0
	for i, h := range hunks {
		if i > 0 && h == hunks[i-1] {
			continue
		}
		if h.start < pos || i > 0 && h.start == h.end && h.start == hunks[i-1].start {
			return nil, errors.Join(ErrConflict, errors.New("同一位置的修改重叠"))
		}
		parts = append(parts, base[pos:h.start]...)
		if h.text != "" {
			parts = append(parts, h.text)
		}
		pos = h.end
	}
	parts = append(parts, base[pos:]...)
	var merged bytes.Buffer
	for i, part := range parts {
		if i+1 < len(parts) && !strings.HasSuffix(part, "\n") {
			return nil, errors.Join(ErrConflict, errors.New("删除行末换行与追加内容发生冲突"))
		}
		if merged.Len()+len(part) > maxSamplesBytes {
			return nil, ErrNativeInventoryLimit
		}
		merged.WriteString(part)
	}
	return merged.Bytes(), nil
}
