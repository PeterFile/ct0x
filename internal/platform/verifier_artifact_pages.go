package platform

import (
	"context"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"strings"

	"agentworkspace/internal/artifactfs"
	"agentworkspace/internal/domain"
)

func validVerifierArtifactRead(in domain.ToolVerifierReadArtifactInput) bool {
	if in.ArtifactID == "" || in.VersionID == "" || in.Length < 0 || in.Length > domain.MaxWorkspaceReadChunkBytes ||
		(in.Encoding != "" && in.Encoding != "base64") ||
		(in.Offset != nil && (*in.Offset < 0 || (*in.Offset > 0 && in.Revision == ""))) {
		return false
	}
	if in.Revision == "" {
		return true
	}
	_, err := hex.DecodeString(in.Revision)
	return len(in.Revision) == 64 && strings.ToLower(in.Revision) == in.Revision && err == nil
}

func (s *Service) readVerifierArtifactContent(ctx context.Context, version domain.ArtifactVersion, in domain.ToolVerifierReadArtifactInput) (domain.ToolReadArtifactResult, error) {
	var out domain.ToolReadArtifactResult
	if in.Revision != "" && in.Revision != version.BlobHash {
		return out, domain.Conflict
	}
	if in.Offset == nil && in.Length == 0 && in.Encoding == "" && in.Revision == "" && version.Size <= domain.MaxMCPToolPayloadBytes {
		content, err := s.blobs.ReadVersion(version)
		if err != nil {
			return out, err
		}
		full := domain.ToolReadArtifactResult{ArtifactContent: &content}
		if _, err := domain.MarshalMCPToolPayload(full); !errors.Is(err, domain.PreconditionFailed) {
			return full, err
		}
	}
	var offset int64
	if in.Offset != nil {
		offset = *in.Offset
	}
	length := in.Length
	if length == 0 {
		length = domain.MaxWorkspaceReadChunkBytes
	}
	page, err := s.blobs.ReadVersionPage(ctx, version, offset, length, in.Encoding == "base64")
	if errors.Is(err, artifactfs.ErrRange) {
		return out, domain.Invalid
	}
	if err != nil {
		return out, err
	}
	chunk := string(page.Data)
	content := chunk
	if page.Encoding == "base64" {
		content = base64.StdEncoding.EncodeToString(page.Data)
	}
	out = domain.ToolReadArtifactResult{
		ArtifactContent: &domain.ArtifactContent{Version: version, Content: content, Encoding: page.Encoding},
		Offset:          &offset,
		ChunkSHA256:     hash(chunk),
		Revision:        version.BlobHash,
	}
	if next := offset + int64(len(page.Data)); next < version.Size {
		out.NextOffset = &next
	}
	return out, nil
}

func recordArtifactChunk(tx domain.Transaction, events *[]domain.Event, id domain.ExecutionIdentity, ref domain.ArtifactRef,
	version domain.ArtifactVersion, start, end int64,
) error {
	if start >= end {
		return nil
	}
	chunk := struct {
		domain.ArtifactRef
		BlobHash string `json:"blob_hash"`
		Start    int64  `json:"start"`
		End      int64  `json:"end"`
	}{ref, version.BlobHash, start, end}
	if err := tx.InsertAudit(domain.AuditEvent{ID: newID(), Scope: id.Scope, ActorID: id.MemberID, Type: "artifact_read_chunk",
		EntityType: "turn", EntityID: id.TurnID, Payload: auditPayload(chunk), CreatedAt: now()}); err != nil {
		return err
	}
	complete, err := tx.ArtifactReadCompleted(id, ref, version.BlobHash, version.Size)
	if err != nil || !complete {
		return err
	}
	return auditTurnRead(tx, events, id, "artifact_read", ref)
}
