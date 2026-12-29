package workspacefs

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"strconv"
	"strings"
	"unicode/utf8"

	"agentworkspace/internal/domain"
)

const (
	maxSampleBytes  = 1 << 20
	maxSamplesBytes = 16 << 20
	maxChangeFiles  = 512
	maxChangePatch  = 4 << 20
)

type nativeFileID struct {
	root, path string
}

type nativeIdentity struct {
	device, inode uint64
	modified      int64
}

type nativeSample struct {
	identity nativeIdentity
	body     *bytes.Buffer
}

type NativeSamples struct {
	files map[nativeFileID]nativeSample
	size  int64
}

func privateChangePath(path string) bool {
	for part := range strings.SplitSeq(strings.ToLower(path), "/") {
		switch part {
		case ".git", ".ssh", ".config", ".aws", ".gnupg", ".kube", ".netrc", ".git-credentials", ".gitconfig", ".codex", ".pi", ".npmrc", ".env", ".claude", ".opencode", "auth.json", "credentials.json", ".credentials.json":
			return true
		}
		if strings.HasPrefix(part, ".env.") {
			return true
		}
	}
	return false
}

func (s *NativeSamples) capture(digest io.Writer, root, path string, size int64, identity nativeIdentity) io.Writer {
	if s == nil || privateChangePath(path) {
		return digest
	}
	if s.files == nil {
		s.files = make(map[nativeFileID]nativeSample)
	}
	key := nativeFileID{root, path}
	if size > maxSampleBytes || size > maxSamplesBytes-s.size {
		s.files[key] = nativeSample{identity: identity}
		return digest
	}
	body := bytes.NewBuffer(make([]byte, 0, size))
	s.files[key] = nativeSample{identity: identity, body: body}
	s.size += size
	return io.MultiWriter(digest, body)
}

func (s *NativeSamples) content(root string, e *NativeInventoryEntry) ([]byte, bool) {
	if e == nil {
		return nil, true
	}
	if s == nil {
		return nil, false
	}
	b := s.files[nativeFileID{root, e.Path}].body
	if b == nil || int64(b.Len()) != e.Size {
		return nil, false
	}
	digest := sha256.Sum256(b.Bytes())
	return b.Bytes(), hex.EncodeToString(digest[:]) == e.SHA256
}

func NativeFileChanges(ctx context.Context, before, after NativeInventory, prior, current *NativeSamples) ([]domain.FileChange, bool, []ArtifactFiles, error) {
	changes, err := CompareNativeInventory(before, after)
	if err != nil {
		return nil, false, nil, err
	}
	prefix := make(map[string]string)
	if len(before.data.Roots) > 1 {
		for i, tree := range before.data.Roots {
			prefix[tree.Root.ResourceKey] = "目录 " + strconv.Itoa(i+1) + "/"
		}
	}
	sources := make([]ArtifactFiles, 0, len(after.data.Roots))
	byKey := make(map[string]*ArtifactFiles)
	for _, tree := range after.data.Roots {
		sources = append(sources, ArtifactFiles{Root: tree.Root, entries: tree.Entries, samples: current})
		byKey[tree.Root.ResourceKey] = &sources[len(sources)-1]
	}
	files, partial, err := nativePatches(ctx, changes, prefix, prior, current, byKey)
	return files, partial, sources, err
}

func sameNativeFile(prior, current *NativeSamples, root string, a, b *NativeInventoryEntry) bool {
	if prior == nil || current == nil || a.Size == 0 {
		return false
	}
	before := prior.files[nativeFileID{root, a.Path}].identity
	after := current.files[nativeFileID{root, b.Path}].identity
	return before.inode != 0 && before == after
}

func nativePatches(ctx context.Context, changes []NativeInventoryChange, prefix map[string]string, prior, current *NativeSamples, sources map[string]*ArtifactFiles) ([]domain.FileChange, bool, error) {
	type move struct {
		removed, added *NativeInventoryEntry
		adds, deletes  int
	}
	moves := make(map[nativeFileID]move)
	files := changes[:0]
	for _, change := range changes {
		if change.Before != nil && change.Before.Kind == "directory" {
			change.Before = nil
		}
		if change.After != nil && change.After.Kind == "directory" {
			change.After = nil
		}
		a, b := change.Before, change.After
		if a == nil && b == nil || a != nil && a.Kind != "file" || b != nil && b.Kind != "file" || privateChangePath(change.Path) {
			continue
		}
		if a != nil && b != nil {
			if a.SHA256 == b.SHA256 && gitFileMode(a) == gitFileMode(b) {
				continue
			}
		} else {
			key := nativeFileID{change.ResourceKey, firstHash(a, b)}
			m := moves[key]
			if a != nil {
				m.removed = a
				m.deletes++
			} else {
				m.added = b
				m.adds++
			}
			moves[key] = m
		}
		files = append(files, change)
	}
	var out []domain.FileChange
	var partial bool
	budget := patchBudget{remaining: maxChangePatch, cells: 16 << 20}
	for _, change := range files {
		if err := ctx.Err(); err != nil {
			return nil, false, err
		}
		a, b := change.Before, change.After
		w := worktreeChange{code: 'M', path: prefix[change.ResourceKey] + change.Path}
		if a == nil || b == nil {
			m := moves[nativeFileID{change.ResourceKey, firstHash(a, b)}]
			switch {
			case m.adds == 1 && m.deletes == 1 && sameNativeFile(prior, current, change.ResourceKey, m.removed, m.added):
				if b == nil {
					continue
				}
				a = m.removed
				w.code, w.oldPath = 'R', prefix[change.ResourceKey]+a.Path
			case a == nil:
				w.code = 'A'
			default:
				w.code = 'D'
			}
		}
		item := domain.FileChange{WorktreeDiffFile: w.file()}
		if source := sources[change.ResourceKey]; source != nil {
			artifact := ArtifactChange{WorktreeDiffFile: item.WorktreeDiffFile}
			artifact.Path = change.Path
			if a != nil {
				artifact.PreviousDigest = a.SHA256
				if w.code == 'R' {
					artifact.OldPath = a.Path
				}
			}

			source.Changes = append(source.Changes, artifact)
		}
		if len(out) == maxChangeFiles {
			partial = true
			if sources == nil {
				break
			}
			continue
		}
		old, oldOK := prior.content(change.ResourceKey, a)
		next, newOK := current.content(change.ResourceKey, b)
		switch {
		case w.code == 'R':
			item.Patch = renamePatch(w.oldPath, w.path, gitFileMode(a), gitFileMode(b))
		case !oldOK || !newOK:
			item.Partial = true
		case !utf8.Valid(old) || !utf8.Valid(next) || bytes.IndexByte(old, 0) >= 0 || bytes.IndexByte(next, 0) >= 0:
			item.Binary = true
		default:
			budget.textPatch(&item, old, next, gitFileMode(a), gitFileMode(b))
		}
		if len(item.Patch) > budget.remaining {
			item.Patch, item.Partial = "", true
		}
		budget.remaining -= len(item.Patch)
		partial = partial || item.Partial
		out = append(out, item)
	}
	return out, partial, nil
}

func gitFileMode(e *NativeInventoryEntry) string {
	if e == nil {
		return ""
	}
	if e.Mode&0111 != 0 {
		return "100755"
	}
	return "100644"
}

func firstHash(a, b *NativeInventoryEntry) string {
	if a != nil {
		return a.SHA256
	}
	return b.SHA256
}
