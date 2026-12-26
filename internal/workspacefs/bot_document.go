package workspacefs

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"agentworkspace/internal/domain"
	"golang.org/x/sys/unix"
)

type BotDocument struct {
	dir    *os.Root
	handle *os.File
	parent os.FileInfo
	Path   string
}

type DocumentSnapshot struct {
	File    domain.DocumentFile
	Content string
}

func (root *Root) OpenBotDocument(key domain.BotDocumentKey) (*BotDocument, error) {
	return root.openBotDocument(key, true)
}

func (root *Root) OpenExistingBotDocument(key domain.BotDocumentKey) (*BotDocument, error) {
	return root.openBotDocument(key, false)
}

func (root *Root) openBotDocument(key domain.BotDocumentKey, create bool) (*BotDocument, error) {
	relative := key.RelativePath()
	if relative == "" {
		return nil, ErrPath
	}
	root.mu.Lock()
	defer root.mu.Unlock()
	if err := root.checkRoot(); err != nil {
		return nil, err
	}
	if resolved, err := filepath.EvalSymlinks(root.path); err != nil || resolved != root.path {
		return nil, errors.Join(ErrRootChanged, err)
	}
	parent := root.root
	var info os.FileInfo
	for part := range strings.SplitSeq(filepath.Dir(relative), string(filepath.Separator)) {
		if parent != root.root {
			defer parent.Close()
		}
		if create {
			if err := parent.Mkdir(part, 0700); err == nil {
				if err := syncApplyDirectory(parent, "."); err != nil {
					return nil, err
				}
			} else if !errors.Is(err, os.ErrExist) {
				return nil, err
			}
		}
		next, err := openDirAt(parent, part)
		if err != nil {
			return nil, err
		}
		parent = next
		info, err = parent.Stat(".")
		if err != nil || !privateStageDir(info) {
			return nil, errors.Join(ErrNotDirectory, err, parent.Close())
		}
	}
	handle, err := parent.Open(".")
	if err != nil {
		return nil, errors.Join(err, parent.Close())
	}
	doc := &BotDocument{dir: parent, handle: handle, parent: info, Path: filepath.Join(root.path, relative)}
	if err := unix.Flock(int(handle.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		return nil, errors.Join(ErrConflict, err, doc.Close())
	}
	if err := doc.check(); err != nil {
		return nil, errors.Join(err, doc.Close())
	}
	return doc, nil
}

func (d *BotDocument) check() error {
	return nativeInventoryStoreUnchanged(filepath.Dir(d.Path), d.parent)
}

func (d *BotDocument) Close() error {
	return errors.Join(d.handle.Close(), d.dir.Close())
}

func (d *BotDocument) name(operation domain.ID) string {
	if operation == "" {
		return filepath.Base(d.Path)
	}
	return fmt.Sprintf(".%s.swap-%x", filepath.Base(d.Path), operation)
}

func (d *BotDocument) BackupPath(operation domain.ID) string {
	return filepath.Join(filepath.Dir(d.Path), d.name(operation))
}

func (d *BotDocument) Read(operation domain.ID) (DocumentSnapshot, error) {
	snap, err := d.read(d.name(operation))
	if err != nil {
		return DocumentSnapshot{}, err
	}
	if err := d.check(); err != nil {
		return DocumentSnapshot{}, err
	}
	return snap, nil
}

func (d *BotDocument) read(name string) (DocumentSnapshot, error) {
	var out DocumentSnapshot
	before, err := d.dir.Lstat(name)
	if errors.Is(err, os.ErrNotExist) {
		return out, nil
	}
	if err != nil || !before.Mode().IsRegular() || before.Sys().(*syscall.Stat_t).Nlink != 1 {
		return out, errors.Join(ErrStage, err)
	}
	f, err := d.dir.OpenFile(name, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return out, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !sameFileState(info, before) || info.Sys().(*syscall.Stat_t).Nlink != 1 {
		return out, errors.Join(ErrConflict, err)
	}
	data, err := io.ReadAll(io.LimitReader(f, domain.MaxBotDocumentBytes+1))
	if err != nil {
		return out, err
	}
	if err := domain.ValidateBotDocument(string(data)); err != nil {
		return out, err
	}
	after, err := d.dir.Lstat(name)
	if err != nil || !sameFileState(info, after) || int64(len(data)) != info.Size() || after.Sys().(*syscall.Stat_t).Nlink != 1 {
		return out, errors.Join(ErrConflict, err)
	}
	out.Content = string(data)
	out.File, err = documentFile(info, out.Content)
	return out, err
}

func documentFile(info os.FileInfo, content string) (domain.DocumentFile, error) {
	identity, err := directoryResourceKey(info)
	return domain.DocumentFile{Identity: identity, SHA256: fmt.Sprintf("%x", sha256.Sum256([]byte(content)))}, err
}

func (d *BotDocument) Create(operation domain.ID, content string) (domain.DocumentFile, error) {
	if err := d.check(); err != nil {
		return domain.DocumentFile{}, err
	}
	f, err := d.dir.OpenFile(d.name(operation), os.O_CREATE|os.O_EXCL|os.O_WRONLY|syscall.O_NOFOLLOW, 0600)
	if err != nil {
		return domain.DocumentFile{}, err
	}
	if _, err := f.WriteString(content); err != nil {
		return domain.DocumentFile{}, errors.Join(err, f.Close())
	}
	info, err := f.Stat()
	if err := errors.Join(err, f.Sync(), f.Close(), d.handle.Sync(), d.check()); err != nil {
		return domain.DocumentFile{}, err
	}
	if info.Sys().(*syscall.Stat_t).Nlink != 1 {
		return domain.DocumentFile{}, ErrStage
	}
	return documentFile(info, content)
}

func (d *BotDocument) Install(write domain.DocumentWrite) error {
	if write.Request.RecordID == "" || write.Candidate == nil {
		return ErrStage
	}
	name, stage := d.name(""), d.name(write.Request.RecordID)
	for _, check := range []struct {
		name string
		file domain.DocumentFile
	}{{stage, *write.Candidate}, {name, write.Original}} {
		current, err := d.read(check.name)
		if err != nil || current.File != check.file {
			return errors.Join(ErrConflict, err)
		}
	}
	if err := d.check(); err != nil {
		return err
	}
	present := write.Original.Identity != ""
	if write.Missing {
		if !present {
			return nil
		}
		stage, name = name, stage
	}
	if err := renameProjectFile(int(d.handle.Fd()), stage, name, present && !write.Missing); err != nil {
		return err
	}
	return errors.Join(d.handle.Sync(), d.check())
}
