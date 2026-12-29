//go:build unix

// Package artifactfs stores immutable, SHA256-addressed copies on Unix filesystems.
// Platform callers authorize access by supplying trusted os.Root handles, not paths.
// Roots do not prevent mounts, hardlinks, or device access and are not OS isolation.
package artifactfs

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
)

var (
	ErrPath       = errors.New("源文件路径无效")
	ErrHash       = errors.New("文件哈希无效")
	ErrTooLarge   = errors.New("文件超过大小上限")
	ErrNotRegular = errors.New("源文件不是普通文件")
	ErrCorrupt    = errors.New("文件内容已损坏")
	ErrClosed     = errors.New("文件库已关闭")
)

// Blob describes bytes only; it carries no business identity or metadata version.
type Blob struct {
	Hash string
	Size int64
}

// Store supports concurrent operations. Its zero value is not usable.
type Store struct {
	mu       sync.RWMutex
	root     *os.Root
	dir      *os.File
	maxBytes int64
	closed   bool
}

// New creates/opens a private blobs directory (0700) under a platform-owned root.
// It syncs the parent directory to persist the blobs entry before returning success.
// The caller must exclude untrusted writers and keep this root outside source grants.
// Root handles passed to New and Publish remain caller-owned. Store owns new handles.
// maxBytes is inclusive, in [0, MaxInt64); reads also enforce this configured limit.
// Reopen with the same limit to avoid treating older, larger blobs as corrupt.
func New(privateRoot *os.Root, maxBytes int64) (*Store, error) {
	if privateRoot == nil || maxBytes < 0 || maxBytes == 1<<63-1 {
		return nil, errors.New("文件库配置无效：需要私有根目录和有效大小上限")
	}
	if err := privateRoot.MkdirAll("blobs", 0700); err != nil {
		return nil, fmt.Errorf("创建文件库目录失败: %w", err)
	}
	parent, err := privateRoot.Open(".")
	if err != nil {
		return nil, fmt.Errorf("打开文件库父目录失败: %w", err)
	}
	if err := errors.Join(parent.Sync(), parent.Close()); err != nil {
		return nil, fmt.Errorf("同步或关闭文件库父目录失败: %w", err)
	}
	root, err := privateRoot.OpenRoot("blobs")
	if err != nil {
		return nil, fmt.Errorf("打开文件库目录失败: %w", err)
	}
	dir, err := root.Open(".")
	if err != nil {
		root.Close()
		return nil, fmt.Errorf("打开文件库目录句柄失败: %w", err)
	}
	if err := dir.Chmod(0700); err != nil {
		dir.Close()
		root.Close()
		return nil, fmt.Errorf("设置文件库目录权限失败: %w", err)
	}
	return &Store{root: root, dir: dir, maxBytes: maxBytes}, nil
}

// MaxBytes returns the immutable configured publication and verified-read limit.
func (s *Store) MaxBytes() int64 {
	return s.maxBytes
}

// Publish copies at most maxBytes+1 bytes once, hashing the stream into private staging.
// Paths must be relative without any '..' component. Contained relative symlinks
// are allowed. The source root must stay open until Publish returns. Concurrent
// source writes may produce a mixed stream, not a point-in-time source snapshot.
// Published files are 0400. No source hardlink or overwrite rename is used.
// File data and directory changes are synced, but a crash can leave staging files;
// an error after linking may leave a valid blob. Retrying is safe, not a transaction.
func (s *Store) Publish(source *os.Root, name string) (Blob, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.closed {
		return Blob{}, ErrClosed
	}
	if source == nil || !filepath.IsLocal(name) {
		return Blob{}, ErrPath
	}
	for _, part := range strings.Split(filepath.ToSlash(name), "/") {
		if part == ".." {
			return Blob{}, ErrPath
		}
	}
	info, err := source.Stat(name)
	if err != nil {
		return Blob{}, fmt.Errorf("检查源文件失败: %w", err)
	}
	if !info.Mode().IsRegular() {
		return Blob{}, ErrNotRegular
	}
	// Nonblocking open also prevents a raced-in FIFO from blocking before fstat.
	in, err := source.OpenFile(name, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return Blob{}, fmt.Errorf("打开源文件失败: %w", err)
	}
	defer in.Close()
	info, err = in.Stat()
	if err != nil {
		return Blob{}, fmt.Errorf("检查源文件句柄失败: %w", err)
	}
	if !info.Mode().IsRegular() {
		return Blob{}, ErrNotRegular
	}
	return s.put(in)
}

func (s *Store) Put(in io.Reader) (Blob, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.closed {
		return Blob{}, ErrClosed
	}
	return s.put(in)
}

func (s *Store) put(in io.Reader) (blob Blob, err error) {
	stage := ".tmp-" + rand.Text()
	out, err := s.root.OpenFile(stage, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return Blob{}, fmt.Errorf("创建临时文件失败: %w", err)
	}
	defer func() {
		if out != nil {
			err = errors.Join(err, out.Close())
		}
		err = errors.Join(err, s.root.Remove(stage), s.dir.Sync())
		if err != nil {
			blob = Blob{}
			err = fmt.Errorf("保存文件失败: %w", err)
		}
	}()
	hash := sha256.New()
	var source io.Reader = io.LimitReader(in, s.maxBytes+1)
	if b, ok := in.(*bytes.Reader); ok && int64(b.Len()) <= s.maxBytes {
		source = b
	}
	size, err := io.Copy(io.MultiWriter(out, hash), source)
	if err != nil {
		return Blob{}, err
	}
	if size > s.maxBytes {
		return Blob{}, ErrTooLarge
	}
	if err = out.Chmod(0400); err != nil {
		return Blob{}, err
	}
	if err = out.Sync(); err != nil {
		return Blob{}, err
	}
	err = out.Close()
	out = nil
	if err != nil {
		return Blob{}, err
	}
	digest := fmt.Sprintf("%x", hash.Sum(nil))
	if err = s.root.Link(stage, digest); errors.Is(err, os.ErrExist) {
		var existing *os.File
		existing, err = s.openVerified(context.Background(), digest, nil)
		if err == nil {
			err = existing.Close()
		}
	}
	if err != nil {
		return Blob{}, err
	}
	return Blob{Hash: digest, Size: size}, nil
}

// Open accepts only canonical lowercase SHA256 hex. It verifies the complete blob
// before returning a read-only handle positioned at zero. Corruption (including
// non-regular digest entries or bytes exceeding maxBytes) matches ErrCorrupt;
// missing entries match os.ErrNotExist. Private-root mutation after verification
// is outside the trust contract. The caller must close every successful reader.
func (s *Store) Open(hash string) (io.ReadCloser, error) {
	file, err := s.openBlob(context.Background(), hash, nil)
	if err != nil {
		return nil, err
	}
	return file, nil
}

func (s *Store) openBlob(ctx context.Context, hash string, observer io.Writer) (*os.File, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.closed {
		return nil, ErrClosed
	}
	if len(hash) != sha256.Size*2 {
		return nil, ErrHash
	}
	for _, c := range hash {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return nil, ErrHash
		}
	}
	return s.openVerified(ctx, hash, observer)
}

func (s *Store) openVerified(ctx context.Context, hash string, observer io.Writer) (*os.File, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	info, err := s.root.Lstat(hash)
	if err != nil {
		return nil, fmt.Errorf("读取文件失败: %w", err)
	}
	if !info.Mode().IsRegular() {
		return nil, ErrCorrupt
	}
	file, err := s.root.OpenFile(hash, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, fmt.Errorf("打开文件失败: %w", err)
	}
	info, statErr := file.Stat()
	if statErr == nil && info.Mode().IsRegular() {
		digest := sha256.New()
		var output io.Writer = digest
		if observer != nil {
			output = io.MultiWriter(digest, observer)
		}
		var size int64
		size, err = io.Copy(output, io.LimitReader(blobReader{ctx, file}, s.maxBytes+1))
		if canceled := ctx.Err(); canceled != nil {
			return nil, errors.Join(canceled, file.Close())
		}
		if err == nil && size <= s.maxBytes && fmt.Sprintf("%x", digest.Sum(nil)) == hash {
			if _, err = file.Seek(0, io.SeekStart); err == nil {
				return file, nil
			}
		}
	}
	return nil, errors.Join(ErrCorrupt, err, statErr, file.Close())
}

type blobReader struct {
	ctx  context.Context
	file *os.File
}

func (r blobReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.file.Read(p)
}

// Close waits for in-flight operations and is idempotent. Already opened readers
// remain usable; it neither closes caller-owned source roots nor removes blobs.
func (s *Store) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil
	}
	s.closed = true
	if err := errors.Join(s.dir.Close(), s.root.Close()); err != nil {
		return fmt.Errorf("关闭文件库失败: %w", err)
	}
	return nil
}
