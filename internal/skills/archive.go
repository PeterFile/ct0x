package skills

import (
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"io"

	"agentworkspace/internal/domain"
)

func ReadArchive(in io.Reader, record domain.SkillSnapshot, limits Limits) (*Snapshot, error) {
	hash := sha256.New()
	stream := io.TeeReader(in, hash)
	prefix := make([]byte, len(snapshotPrefix))
	if _, err := io.ReadFull(stream, prefix); err != nil || string(prefix) != snapshotPrefix {
		return nil, ErrInvalid
	}
	snapshot := &Snapshot{files: make(map[string]string)}
	remaining := limits.MaxTotalBytes
	var previous string
	var size [8]byte
	for {
		if _, err := io.ReadFull(stream, size[:]); err == io.EOF {
			break
		} else if err != nil {
			return nil, ErrInvalid
		}
		length := binary.BigEndian.Uint64(size[:])
		if length > maxResourcePath || len(snapshot.files) >= limits.MaxFiles {
			return nil, ErrLimit
		}
		data := make([]byte, int(length))
		if _, err := io.ReadFull(stream, data); err != nil {
			return nil, ErrInvalid
		}
		name := string(data)
		if !safeResourcePath(name) || name <= previous {
			return nil, ErrInvalid
		}
		if _, err := io.ReadFull(stream, size[:]); err != nil {
			return nil, ErrInvalid
		}
		length = binary.BigEndian.Uint64(size[:])
		if remaining < 0 || limits.MaxFileBytes < 0 || length > uint64(min(remaining, limits.MaxFileBytes)) || length > uint64(^uint(0)>>1) {
			return nil, ErrLimit
		}
		data = make([]byte, int(length))
		if _, err := io.ReadFull(stream, data); err != nil {
			return nil, ErrInvalid
		}
		previous = name
		snapshot.files[name] = string(data)
		remaining -= int64(length)
		snapshot.manifest = append(snapshot.manifest, File{Path: name, Size: int64(length), SHA256: contentHash(string(data))})
	}
	snapshot.version = fmt.Sprintf("%x", hash.Sum(nil))
	if snapshot.version != record.ContentSHA256 {
		return nil, ErrChanged
	}
	raw := snapshot.files["SKILL.md"]
	header, offset, err := splitHeader([]byte(raw), limits.MaxHeaderBytes)
	if err != nil {
		return nil, err
	}
	metadata, err := parseHeader(header, record.Name)
	if err != nil {
		return nil, err
	}
	snapshot.body = raw[offset:]
	snapshot.entry = Entry{ID: Identity{Name: record.Name, SkillSHA256: contentHash(raw)}, Metadata: metadata,
		SourcePath: record.SourceURI, Source: record.Source, Scope: domain.Scope{ProjectID: record.ProjectID, ChannelID: record.ChannelID}}
	return snapshot, nil
}
