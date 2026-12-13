//go:build unix

package workspacefs

import (
	"cmp"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	nativeInventoryVersion = 1
	nativeInventoryEntries = 100_000
	nativeInventoryBytes   = 2 << 30
	nativeInventoryFile    = 512 << 20
	nativeInventoryPaths   = 8 << 20
	nativeInventoryDepth   = 64
	nativeInventoryTimeout = 20 * time.Second
	nativeInventoryStorage = 64 << 20
)

var (
	ErrNativeInventoryIncomplete  = errors.New("原生写入的目录证据不完整")
	ErrNativeInventoryBootChanged = errors.New("主机已重启，无法验证原生写入目录的挂载身份")
	ErrNativeInventoryLimit       = errors.New("原生写入的目录证据超过采集上限")
	ErrNativeInventoryUnsupported = errors.New("此目录或文件系统无法证明原生写入对账范围")
)

type NativeInventoryBinding struct {
	TurnID           string `json:"turn_id"`
	GenerationSHA256 string `json:"generation_sha256"`
	ScopeSHA256      string `json:"scope_sha256"`
}

type NativeInventoryRoot struct {
	Path        string   `json:"path"`
	ResourceKey string   `json:"resource_key"`
	Protected   []string `json:"protected,omitempty"`
}

type NativeInventoryRef struct {
	SHA256 string `json:"sha256"`
	Size   int64  `json:"size"`
}

type NativeInventoryEntry struct {
	Path           string `json:"path"`
	Kind           string `json:"kind"`
	Mode           uint32 `json:"mode,omitempty"`
	UID            uint32 `json:"uid,omitempty"`
	GID            uint32 `json:"gid,omitempty"`
	Flags          uint64 `json:"flags,omitempty"`
	ModSec         int64  `json:"mod_sec,omitempty"`
	ModNSec        uint32 `json:"mod_nsec,omitempty"`
	Size           int64  `json:"size,omitempty"`
	SHA256         string `json:"sha256,omitempty"`
	MetadataSHA256 string `json:"metadata_sha256,omitempty"`
}

type NativeInventoryChange struct {
	ResourceKey string
	Path        string
	Before      *NativeInventoryEntry
	After       *NativeInventoryEntry
}

type NativeInventory struct {
	data *nativeInventoryData
}

type nativeInventoryData struct {
	Version int                    `json:"version"`
	BootID  string                 `json:"boot_id"`
	Binding NativeInventoryBinding `json:"binding"`
	Roots   []nativeInventoryTree  `json:"roots"`
}

type nativeInventoryTree struct {
	Root    NativeInventoryRoot    `json:"root"`
	Mount   uint64                 `json:"mount"`
	Entries []NativeInventoryEntry `json:"entries"`
}

type nativeInventoryBudget struct {
	samples *NativeSamples
	entries int
	paths   int
	bytes   int64
}

func CaptureNativeInventory(ctx context.Context, binding NativeInventoryBinding, roots []NativeInventoryRoot) (NativeInventory, error) {
	return CaptureNativeInventoryWithSamples(ctx, binding, roots, nil)
}

func CaptureNativeInventoryWithSamples(ctx context.Context, binding NativeInventoryBinding, roots []NativeInventoryRoot, samples *NativeSamples) (NativeInventory, error) {
	if !validNativeBinding(binding) || len(roots) == 0 || len(roots) > nativeInventoryEntries {
		return NativeInventory{}, ErrNativeInventoryIncomplete
	}
	ctx, cancel := context.WithTimeout(ctx, nativeInventoryTimeout)
	defer cancel()

	boot, err := nativeInventoryBootID()
	if err != nil {
		return NativeInventory{}, errors.Join(ErrNativeInventoryIncomplete, err)
	}
	roots = slices.Clone(roots)
	slices.SortFunc(roots, func(a, b NativeInventoryRoot) int { return cmp.Compare(a.ResourceKey, b.ResourceKey) })
	data := nativeInventoryData{Version: nativeInventoryVersion, BootID: boot, Binding: binding}
	budget := nativeInventoryBudget{samples: samples}
	for i, root := range roots {
		if err := ctx.Err(); err != nil {
			return NativeInventory{}, errors.Join(ErrNativeInventoryIncomplete, err)
		}
		if !validNativeRoot(root) || (i > 0 && roots[i-1].ResourceKey == root.ResourceKey) {
			return NativeInventory{}, ErrNativeInventoryIncomplete
		}
		root.Protected = slices.Clone(root.Protected)
		slices.Sort(root.Protected)
		root.Protected = slices.Compact(root.Protected)
		if err := budget.entry(root.Path); err != nil {
			return NativeInventory{}, errors.Join(ErrNativeInventoryIncomplete, err)
		}
		for _, name := range root.Protected {
			if err := budget.entry(name); err != nil {
				return NativeInventory{}, errors.Join(ErrNativeInventoryIncomplete, err)
			}
		}
		tree, err := captureNativeInventoryRoot(ctx, root, &budget)
		if err != nil {
			return NativeInventory{}, errors.Join(ErrNativeInventoryIncomplete, err)
		}
		slices.SortFunc(tree.Entries, func(a, b NativeInventoryEntry) int { return cmp.Compare(a.Path, b.Path) })
		data.Roots = append(data.Roots, tree)
	}
	if err := ctx.Err(); err != nil {
		return NativeInventory{}, errors.Join(ErrNativeInventoryIncomplete, err)
	}
	return NativeInventory{data: &data}, nil
}

func CompareNativeInventory(before, after NativeInventory) ([]NativeInventoryChange, error) {
	if before.data == nil || after.data == nil || before.data.Binding != after.data.Binding || len(before.data.Roots) != len(after.data.Roots) {
		return nil, ErrNativeInventoryIncomplete
	}
	if !validNativeInventoryBootID(before.data.BootID) || !validNativeInventoryBootID(after.data.BootID) {
		return nil, ErrNativeInventoryIncomplete
	}
	if before.data.BootID != after.data.BootID {
		return nil, errors.Join(ErrNativeInventoryIncomplete, ErrNativeInventoryBootChanged)
	}
	var changed []NativeInventoryChange
	for i, prior := range before.data.Roots {
		current := after.data.Roots[i]
		if prior.Root.Path != current.Root.Path || prior.Root.ResourceKey != current.Root.ResourceKey ||
			!slices.Equal(prior.Root.Protected, current.Root.Protected) || prior.Mount != current.Mount {
			return nil, errors.Join(ErrNativeInventoryIncomplete, ErrRootChanged)
		}
		changed = append(changed, compareNativeEntries(prior.Root.ResourceKey, prior.Entries, current.Entries)...)
	}
	return changed, nil
}

func compareNativeEntries(key string, before, after []NativeInventoryEntry) []NativeInventoryChange {
	var changed []NativeInventoryChange
	for i, j := 0, 0; i < len(before) || j < len(after); {
		switch {
		case i == len(before) || (j < len(after) && after[j].Path < before[i].Path):
			entry := after[j]
			changed = append(changed, NativeInventoryChange{ResourceKey: key, Path: entry.Path, After: &entry})
			j++
		case j == len(after) || before[i].Path < after[j].Path:
			entry := before[i]
			changed = append(changed, NativeInventoryChange{ResourceKey: key, Path: entry.Path, Before: &entry})
			i++
		default:
			prior, current := before[i], after[j]
			if prior != current {
				changed = append(changed, NativeInventoryChange{ResourceKey: key, Path: prior.Path, Before: &prior, After: &current})
			}
			i++
			j++
		}
	}
	return changed
}

func validNativeBinding(binding NativeInventoryBinding) bool {
	return binding.TurnID != "" && len(binding.TurnID) <= 128 && utf8.ValidString(binding.TurnID) &&
		nativeSHA256(binding.GenerationSHA256) && nativeSHA256(binding.ScopeSHA256)
}

func validNativeInventoryBootID(value string) bool {
	if len(value) != 36 || value[8] != '-' || value[13] != '-' || value[18] != '-' || value[23] != '-' ||
		strings.ToLower(value) != value {
		return false
	}
	raw, err := hex.DecodeString(strings.ReplaceAll(value, "-", ""))
	return err == nil && len(raw) == 16 && value != "00000000-0000-0000-0000-000000000000"
}

func nativeSHA256(value string) bool {
	if len(value) != 64 || strings.ToLower(value) != value {
		return false
	}
	_, err := hex.DecodeString(value)
	return err == nil
}

func validNativeRoot(root NativeInventoryRoot) bool {
	if !filepath.IsAbs(root.Path) || filepath.Clean(root.Path) != root.Path || !utf8.ValidString(root.Path) ||
		!strings.HasPrefix(root.ResourceKey, "workspace:") || len(root.ResourceKey) > 128 || len(root.Protected) > nativeInventoryEntries {
		return false
	}
	for _, path := range root.Protected {
		if path == "." || !fs.ValidPath(path) || strings.ContainsAny(path, "\x00\\") || len(path) > 4096 {
			return false
		}
	}
	return true
}

func (b *nativeInventoryBudget) entry(path string) error {
	if b.entries >= nativeInventoryEntries || len(path) > nativeInventoryPaths-b.paths {
		return ErrNativeInventoryLimit
	}
	b.entries++
	b.paths += len(path)
	return nil
}

func (b *nativeInventoryBudget) charge(n int64) error {
	if n < 0 || n > nativeInventoryBytes-b.bytes {
		return ErrNativeInventoryLimit
	}
	b.bytes += n
	return nil
}

type nativeInventoryReader struct {
	ctx context.Context
	src io.Reader
}

func (r nativeInventoryReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.src.Read(p)
}

type nativeInventoryWriter struct {
	ctx   context.Context
	dst   io.Writer
	count int64
}

func (w *nativeInventoryWriter) Write(p []byte) (int, error) {
	if err := w.ctx.Err(); err != nil {
		return 0, err
	}
	if int64(len(p)) > nativeInventoryStorage-w.count {
		return 0, ErrNativeInventoryLimit
	}
	n, err := w.dst.Write(p)
	w.count += int64(n)
	return n, err
}

func openNativeInventoryRoot(root NativeInventoryRoot) (*os.File, error) {
	canonical, key, expected, err := ResolveRoot(root.Path)
	if err != nil || canonical != root.Path || key != root.ResourceKey {
		return nil, errors.Join(ErrRootChanged, err)
	}
	handle, err := os.OpenRoot(root.Path)
	if err != nil {
		return nil, err
	}
	defer handle.Close()
	dir, err := handle.Open(".")
	if err != nil {
		return nil, err
	}
	current, err := dir.Stat()
	if err != nil || !os.SameFile(expected, current) {
		return nil, errors.Join(ErrRootChanged, err, dir.Close())
	}
	return dir, nil
}

func nativeAttributeNames(raw string) ([]string, error) {
	raw, ok := strings.CutSuffix(raw, "\x00")
	if !ok {
		return nil, ErrNativeInventoryUnsupported
	}
	items := strings.Split(raw, "\x00")
	slices.Sort(items)
	for i, name := range items {
		if name == "" || (i > 0 && items[i-1] == name) {
			return nil, fmt.Errorf("%w: 扩展属性的名称无效", ErrNativeInventoryUnsupported)
		}
	}
	return items, nil
}
