package platform

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"

	"agentworkspace/internal/artifactfs"
	"agentworkspace/internal/domain"
)

const (
	artifactChunkSize = 1 << 20
	artifactSizeLimit = 512 << 20
)

func (s *Service) storeArtifact(ctx context.Context, r io.Reader, size int64) (domain.ArtifactResource, error) {
	var file domain.ArtifactResource
	if size < 0 || size > artifactSizeLimit {
		return file, artifactfs.ErrTooLarge
	}
	digest := sha256.New()
	buffer := make([]byte, min(int64(artifactChunkSize), size)+1)
	for {
		if err := ctx.Err(); err != nil {
			return domain.ArtifactResource{}, err
		}
		expected := min(int64(artifactChunkSize), size-file.Size)
		limit := expected
		if file.Size+expected == size {
			limit++
		}
		n, err := io.ReadFull(r, buffer[:limit])
		if canceled := ctx.Err(); canceled != nil {
			return domain.ArtifactResource{}, canceled
		}
		if err != nil && err != io.EOF && err != io.ErrUnexpectedEOF {
			return domain.ArtifactResource{}, err
		}
		if int64(n) != expected {
			return domain.ArtifactResource{}, domain.PreconditionFailed
		}
		if size > artifactChunkSize {
			digest.Write(buffer[:n])
		}
		blob, err := s.blobs.PutChunk(ctx, buffer[:n])
		if err != nil {
			return domain.ArtifactResource{}, err
		}
		if canceled := ctx.Err(); canceled != nil {
			return domain.ArtifactResource{}, canceled
		}
		file.Chunks = append(file.Chunks, domain.ArtifactChunk{Hash: blob.Hash, Size: blob.Size})
		file.Size += blob.Size
		if file.Size == size {
			file.Digest = blob.Hash
			if size > artifactChunkSize {
				file.Digest = hex.EncodeToString(digest.Sum(nil))
			}
			return file, nil
		}
	}
}

func (s *Service) ArtifactVersions(ctx context.Context, scope domain.Scope, q domain.ArtifactQuery) (domain.Page[domain.ArtifactVersion], error) {
	return view(ctx, s, func(r domain.Reader) (domain.Page[domain.ArtifactVersion], error) {
		if err := requireActiveScope(r, scope); err != nil {
			return domain.Page[domain.ArtifactVersion]{}, err
		}
		return r.ArtifactVersions(scope, q)
	})
}

func (s *Service) ArtifactVersion(ctx context.Context, project, version domain.ID) (domain.ArtifactVersion, error) {
	return view(ctx, s, func(r domain.Reader) (domain.ArtifactVersion, error) {
		return r.ArtifactVersion(project, version)
	})
}

func (s *Service) ArtifactContent(ctx context.Context, project, version domain.ID, resource string) (domain.ArtifactContent, error) {
	file, err := view(ctx, s, func(r domain.Reader) (domain.ArtifactResource, error) {
		return r.ArtifactFile(project, version, resource)
	})
	if err != nil {
		return domain.ArtifactContent{}, err
	}
	return domain.ArtifactContent{Path: file.Path, Size: file.Size, WriteRange: func(out io.Writer, offset, length int64) error {
		if offset < 0 || length < 0 || offset > file.Size || length > file.Size-offset {
			return domain.Invalid
		}
		for _, chunk := range file.Chunks {
			if length == 0 {
				break
			}
			if chunk.Size <= 0 || chunk.Size > artifactChunkSize {
				return artifactfs.ErrCorrupt
			}
			if offset >= chunk.Size {
				offset -= chunk.Size
				continue
			}
			n := min(chunk.Size-offset, length)
			data, err := s.blobs.ReadBlobPage(ctx, artifactfs.Blob{Hash: chunk.Hash, Size: chunk.Size}, offset, int(n), true)
			if err != nil {
				return domain.Problem{Code: domain.Unavailable, Message: "历史内容缺失或校验未通过，无法读取此版本"}
			}
			written, err := out.Write(data.Data)
			if err != nil {
				return err
			}
			if int64(written) != n {
				return io.ErrShortWrite
			}
			length -= n
			offset = 0
		}
		if length != 0 {
			return artifactfs.ErrCorrupt
		}
		return nil
	}}, nil
}
