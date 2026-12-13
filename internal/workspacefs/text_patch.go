package workspacefs

import (
	"bytes"
	"fmt"
	"strings"
	"unicode"

	"agentworkspace/internal/domain"
)

type patchBudget struct {
	remaining, cells int
}

func quotedPatchName(name string) string {
	if !strings.ContainsAny(name, "\\\"") && strings.IndexFunc(name, unicode.IsControl) < 0 {
		return name
	}
	var buf strings.Builder
	buf.WriteByte('"')
	for i := 0; i < len(name); i++ {
		if c := name[i]; c < 32 || c == 127 || c == '\\' || c == '"' {
			fmt.Fprintf(&buf, "\\%03o", c)
		} else {
			buf.WriteByte(c)
		}
	}
	buf.WriteByte('"')
	return buf.String()
}

func renamePatch(oldPath, path, oldMode, newMode string) string {
	var mode string
	if oldMode != newMode {
		mode = fmt.Sprintf("old mode %s\nnew mode %s\n", oldMode, newMode)
	}
	return fmt.Sprintf("diff --git %s %s\n%ssimilarity index 100%%\nrename from %s\nrename to %s\n",
		quotedPatchName("a/"+oldPath), quotedPatchName("b/"+path), mode, quotedPatchName(oldPath), quotedPatchName(path))
}

func (b *patchBudget) textPatch(file *domain.FileChange, before, after []byte, oldMode, newMode string) {
	if b.remaining == 0 || bytes.Count(before, []byte("\n"))+bytes.Count(after, []byte("\n")) > 65532 {
		file.Partial = true
		return
	}
	lines := func(body []byte) []string {
		var out []string
		for s := range strings.SplitAfterSeq(string(body), "\n") {
			if s != "" {
				out = append(out, s)
			}
		}
		return out
	}
	old, newLines := lines(before), lines(after)
	ops, ok := b.lineEdits(old, newLines)
	if !ok {
		file.Partial = true
		return
	}
	a, z := quotedPatchName("a/"+file.Path), quotedPatchName("b/"+file.Path)
	if file.Type == "rename" {
		a = quotedPatchName("a/" + file.OldPath)
	}
	var buf strings.Builder
	fmt.Fprintf(&buf, "diff --git %s %s\n", a, z)
	if file.Type == "rename" {
		fmt.Fprintf(&buf, "rename from %s\nrename to %s\n", quotedPatchName(file.OldPath), quotedPatchName(file.Path))
	}
	switch {
	case oldMode == "":
		fmt.Fprintf(&buf, "new file mode %s\n", newMode)
		a = "/dev/null"
	case newMode == "":
		fmt.Fprintf(&buf, "deleted file mode %s\n", oldMode)
		z = "/dev/null"
	case oldMode != newMode:
		fmt.Fprintf(&buf, "old mode %s\nnew mode %s\n", oldMode, newMode)
	}
	file.Additions, file.Deletions = bytes.Count(ops, []byte("+")), bytes.Count(ops, []byte("-"))
	if file.Additions+file.Deletions > 0 {
		fmt.Fprintf(&buf, "--- %s\n+++ %s\n", a, z)
		writePatchHunks(&buf, old, newLines, ops)
	}
	file.Patch = buf.String()
}

func (b *patchBudget) lineEdits(old, next []string) ([]byte, bool) {
	ops := make([]byte, 0, len(old)+len(next))
	for len(old) > 0 && len(next) > 0 && old[0] == next[0] {
		ops = append(ops, ' ')
		old, next = old[1:], next[1:]
	}
	n, m := len(old), len(next)
	for n > 0 && m > 0 && old[n-1] == next[m-1] {
		n--
		m--
	}
	cells := (n + 1) * (m + 1)
	if cells > b.cells || cells > 4<<20 {
		return nil, false
	}
	b.cells -= cells
	lcs := make([]uint16, cells)
	for i := n - 1; i >= 0; i-- {
		for j := m - 1; j >= 0; j-- {
			k := i*(m+1) + j
			if old[i] == next[j] {
				lcs[k] = 1 + lcs[k+m+2]
			} else {
				lcs[k] = max(lcs[k+1], lcs[k+m+1])
			}
		}
	}
	for i, j := 0, 0; i < n || j < m; {
		k := i*(m+1) + j
		switch {
		case i < n && j < m && old[i] == next[j]:
			ops = append(ops, ' ')
			i++
			j++
		case j == m || i < n && lcs[k+m+1] >= lcs[k+1]:
			ops = append(ops, '-')
			i++
		default:
			ops = append(ops, '+')
			j++
		}
	}
	for range len(old) - n {
		ops = append(ops, ' ')
	}
	return ops, true
}

func writePatchHunks(buf *strings.Builder, old, next []string, ops []byte) {
	i, j := 0, 0
	for len(ops) > 0 {
		first := bytes.IndexAny(ops, "+-")
		if first < 0 {
			return
		}
		skip := max(0, first-3)
		ops = ops[skip:]
		i, j = i+skip, j+skip
		end := first - skip
		for k := end + 1; k < len(ops) && k-end <= 7; k++ {
			if ops[k] != ' ' {
				end = k
			}
		}
		hunk := ops[:min(end+4, len(ops))]
		before := len(hunk) - bytes.Count(hunk, []byte("+"))
		after := len(hunk) - bytes.Count(hunk, []byte("-"))
		fmt.Fprintf(buf, "@@ -%d,%d +%d,%d @@\n", i+min(1, before), before, j+min(1, after), after)
		for _, op := range hunk {
			var line string
			if op != '+' {
				line = old[i]
				i++
			}
			if op != '-' {
				line = next[j]
				j++
			}
			buf.WriteByte(op)
			buf.WriteString(line)
			if !strings.HasSuffix(line, "\n") {
				buf.WriteString("\n\\ No newline at end of file\n")
			}
		}
		ops = ops[len(hunk):]
	}
}
