package workspacefs

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"slices"
	"strings"
	"unicode/utf8"

	"agentworkspace/internal/domain"
)

type OperationRoot struct {
	Prefix   string
	Existing map[string]bool
}

type changeSpan struct {
	from, to      string
	before, after domain.WorkspacePathState
}

type operationFile struct {
	existing *bool
	spans    []changeSpan
}

func (f *operationFile) add(span changeSpan) {
	if n := len(f.spans); n > 0 {
		last := &f.spans[n-1]
		if last.to == span.from && last.after.SHA256 == span.before.SHA256 {
			last.to, last.after = span.to, span.after
			return
		}
	}
	f.spans = append(f.spans, span)
}

func operationFiles(ops []domain.WorkspaceOperation, roots map[string]OperationRoot) ([]*operationFile, map[string]bool) {
	active := make(map[string]*operationFile)
	private := make(map[string]bool)
	var order []*operationFile
	for _, op := range ops {
		root, ok := roots[op.ResourceKey]
		if !ok || op.Outcome != domain.OperationDone {
			continue
		}
		if slices.ContainsFunc(op.Effects, func(e domain.WorkspaceOperationEffect) bool {
			return !validPath(e.Path, false) || privateChangePath(e.Path) || private[root.Prefix+e.Path]
		}) {
			for _, e := range op.Effects {
				path := root.Prefix + e.Path
				private[path] = true
				if f := active[path]; f != nil {
					f.spans = nil
				}
			}
			continue
		}
		for _, e := range op.Effects {
			if e.Before.Kind != "file" && e.After.Kind != "file" {
				continue
			}
			name := root.Prefix + e.Path
			f := active[name]
			if f == nil {
				f = &operationFile{}
				if root.Existing != nil {
					dirty := root.Existing[e.Path]
					f.existing = &dirty
				}
				active[name] = f
				order = append(order, f)
			}
			span := changeSpan{from: name, to: name, before: e.Before, after: e.After}
			if op.Kind == string(FileMutationRename) && len(op.Effects) == 2 && e.Before.Kind == "file" {
				dest := op.Effects[1]
				target := root.Prefix + dest.Path
				if active[target] == nil {
					delete(active, name)
					active[target] = f
					if f.existing != nil && root.Existing[dest.Path] {
						*f.existing = true
					}
					span.to, span.after = target, dest.After
					f.add(span)
					break
				}
			}
			f.add(span)
		}
	}
	return order, private
}

type operationReader struct {
	open      func(string) (io.ReadCloser, error)
	remaining int64
}

func (r *operationReader) content(state domain.WorkspacePathState) ([]byte, bool) {
	if state.Kind == "absent" {
		return nil, true
	}
	if state.Kind != "file" || state.Size < 0 || state.Size > maxSampleBytes || state.Size > r.remaining {
		return nil, false
	}
	r.remaining -= state.Size
	src, err := r.open(state.SHA256)
	if err != nil {
		return nil, false
	}
	defer src.Close()
	data, err := io.ReadAll(io.LimitReader(src, state.Size+1))
	if err != nil || int64(len(data)) != state.Size {
		return nil, false
	}
	digest := sha256.Sum256(data)
	return data, hex.EncodeToString(digest[:]) == state.SHA256
}

func operationMode(state domain.WorkspacePathState) string {
	if state.Kind == "absent" {
		return ""
	}
	if state.Mode&0111 != 0 {
		return "100755"
	}
	return "100644"
}

func (f *operationFile) change(ctx context.Context, reader *operationReader, budget *patchBudget) domain.FileChange {
	var item domain.FileChange
	var patch strings.Builder
	for _, span := range f.spans {
		if ctx.Err() != nil {
			break
		}
		a, b := span.before, span.after
		if a.SHA256 == b.SHA256 && (span.from == span.to || a.Kind == "absent") {
			continue
		}
		w := worktreeChange{code: 'M', path: span.to}
		switch {
		case a.Kind == "absent":
			w.code = 'A'
		case b.Kind == "absent":
			w.path, w.code = span.from, 'D'
		case span.from != span.to:
			w.oldPath, w.code = span.from, 'R'
		}
		part := domain.FileChange{WorktreeDiffFile: w.file()}
		if w.code == 'R' && a.SHA256 == b.SHA256 {
			part.Patch = renamePatch(w.oldPath, w.path, operationMode(a), operationMode(b))
		} else {
			old, okA := reader.content(a)
			next, okB := reader.content(b)
			switch {
			case !okA || !okB:
				part.Partial = true
			case !utf8.Valid(old) || !utf8.Valid(next) || bytes.IndexByte(old, 0) >= 0 || bytes.IndexByte(next, 0) >= 0:
				part.Binary = true
			default:
				budget.textPatch(&part, old, next, operationMode(a), operationMode(b))
			}
		}
		if item.Key == "" || item.Path != part.Path {
			item.WorktreeDiffFile = part.WorktreeDiffFile
		}
		if len(part.Patch) > budget.remaining {
			part.Patch, part.Partial = "", true
		}
		budget.remaining -= len(part.Patch)
		patch.WriteString(part.Patch)
		item.Additions += part.Additions
		item.Deletions += part.Deletions
		item.Partial = item.Partial || part.Partial
		item.Binary = item.Binary || part.Binary
	}
	item.Patch = patch.String()
	item.Preexisting = f.existing
	item.Interleaved = len(f.spans) > 1
	item.Attribution = "confirmed"
	return item
}

func OperationChanges(ctx context.Context, ops []domain.WorkspaceOperation, roots map[string]OperationRoot, open func(string) (io.ReadCloser, error), observed []domain.FileChange) ([]domain.FileChange, bool, error) {
	budget := patchBudget{remaining: maxChangePatch, cells: 16 << 20}
	reader := operationReader{open: open, remaining: 2 * maxSamplesBytes}
	edits, covered := operationFiles(ops, roots)
	byPath := make(map[string]int)
	var files []domain.FileChange
	var partial bool
	for _, f := range edits {
		if len(files) == maxChangeFiles {
			partial = true
			break
		}
		item := f.change(ctx, &reader, &budget)
		if err := ctx.Err(); err != nil {
			return nil, false, err
		}
		if item.Key == "" {
			continue
		}
		for _, span := range f.spans {
			covered[span.from], covered[span.to] = true, true
		}
		partial = partial || item.Partial
		if i, ok := byPath[item.Path]; ok {
			first := &files[i]
			first.Patch += item.Patch
			first.Interleaved = true
			first.Additions += item.Additions
			first.Deletions += item.Deletions
			first.Partial = first.Partial || item.Partial
			first.Binary = first.Binary || item.Binary
			continue
		}
		byPath[item.Path] = len(files)
		files = append(files, item)
	}
	for _, item := range observed {
		if covered[item.Path] || covered[item.OldPath] {
			continue
		}
		if len(files) == maxChangeFiles {
			partial = true
			break
		}
		if len(item.Patch) > budget.remaining {
			item.Patch, item.Partial = "", true
		}
		budget.remaining -= len(item.Patch)
		partial = partial || item.Partial
		files = append(files, item)
	}
	return files, partial, nil
}
