package platform

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"io/fs"
	"os"
	"unicode/utf8"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/workspacefs"
)

func workspaceRead[T any](ctx context.Context, s *Service, id domain.ExecutionIdentity, tool domain.ToolName, grantID domain.ID, eventType string,
	read func(*workspacefs.Root, domain.WorkspaceGrant) (T, any, error),
) (T, error) {
	var zero T
	release := s.guardFiles("turn:" + string(id.TurnID))
	defer release()
	type binding struct {
		grant domain.WorkspaceGrant
		root  NodeRoot
	}
	authorize := func(r domain.Reader) (binding, error) {
		a, err := memberAccess(r, id, tool, false)
		if err != nil {
			return binding{}, err
		}
		grant, err := authorizedGrant(r, a, grantID, false)
		if err != nil {
			return binding{}, err
		}
		root, err := checkedGrantRoot(r, grant)
		return binding{grant: grant, root: root}, err
	}
	bound, err := view(ctx, s, authorize)
	if err != nil {
		return zero, err
	}
	root, err := workspacefs.Open(bound.root.LocalPath, bound.root.Identity)
	if err != nil {
		return zero, err
	}
	defer root.Close()
	result, evidence, err := read(root, bound.grant)
	if err != nil {
		switch {
		case errors.Is(err, workspacefs.ErrConflict), errors.Is(err, workspacefs.ErrRootChanged):
			return zero, domain.Conflict
		case errors.Is(err, workspacefs.ErrPath), errors.Is(err, workspacefs.ErrRange):
			return zero, domain.Invalid
		case errors.Is(err, workspacefs.ErrNotDirectory), errors.Is(err, workspacefs.ErrNotRegular), errors.Is(err, fs.ErrPermission):
			return zero, domain.Forbidden
		case errors.Is(err, fs.ErrNotExist):
			return zero, domain.NotFound
		default:
			return zero, err
		}
	}
	err = s.update(ctx, func(tx domain.Transaction, events *[]domain.Event) error {
		current, err := authorize(tx)
		if err != nil {
			return err
		}
		if current.grant.NodeID != bound.grant.NodeID || current.root.Path != bound.root.Path ||
			current.root.ResourceKey != bound.root.ResourceKey || current.root.LocalPath != bound.root.LocalPath ||
			!os.SameFile(current.root.Identity, bound.root.Identity) {
			return domain.PreconditionFailed
		}
		return auditTurnRead(tx, events, id, eventType, evidence)
	})
	if err != nil {
		return zero, err
	}
	return result, nil
}

func (s *Service) toolWorkspaceRead(ctx context.Context, id domain.ExecutionIdentity, in domain.ToolReadArtifactInput) (domain.ToolReadArtifactResult, error) {
	if in.Length < 0 || in.Length > domain.MaxWorkspaceReadChunkBytes || (in.Encoding != "" && in.Encoding != "base64") {
		return domain.ToolReadArtifactResult{}, domain.Invalid
	}
	length := in.Length
	if length == 0 {
		length = domain.MaxWorkspaceReadChunkBytes
	}
	var offset int64
	if in.Offset != nil {
		offset = *in.Offset
	}
	return workspaceRead(ctx, s, id, domain.ToolReadArtifact, in.ReadGrantID, "workspace_read",
		func(root *workspacefs.Root, grant domain.WorkspaceGrant) (domain.ToolReadArtifactResult, any, error) {
			chunk, err := root.ReadChunk(ctx, in.Path, offset, length, in.Revision)
			if err != nil {
				return domain.ToolReadArtifactResult{}, nil, err
			}
			raw := string(chunk.Data)
			sha := hash(raw)
			out := domain.ToolReadArtifactResult{Path: in.Path, FileSize: &chunk.Size, ChunkSHA256: sha, Revision: chunk.Revision}
			size := int64(len(chunk.Data))
			if next := offset + size; next < chunk.Size {
				out.NextOffset = &next
			}
			if in.Encoding == "base64" || !utf8.Valid(chunk.Data) || bytes.IndexByte(chunk.Data, 0) >= 0 {
				encoded := base64.StdEncoding.EncodeToString(chunk.Data)
				out.ChunkEncoding, out.Base64 = "base64", &encoded
			} else {
				out.ChunkEncoding, out.Text = "utf-8", &raw
			}
			evidence := domain.WorkspaceRead{GrantID: grant.ID, ResourceKey: grant.ResourceKey, Path: in.Path, SHA256: sha, Size: size, Offset: offset}
			if size != chunk.Size {
				evidence.FileSize = chunk.Size
			}
			return out, evidence, nil
		})
}

func (s *Service) toolWorkspaceList(ctx context.Context, id domain.ExecutionIdentity, in domain.ToolListWorkspaceDirectoryInput) (domain.ToolListWorkspaceDirectoryResult, error) {
	if in.Path == "" {
		in.Path = "."
	}
	return workspaceRead(ctx, s, id, domain.ToolListWorkspaceDirectory, in.ReadGrantID, "workspace_list",
		func(root *workspacefs.Root, grant domain.WorkspaceGrant) (domain.ToolListWorkspaceDirectoryResult, any, error) {
			page, err := root.List(ctx, in.Path, workspacefs.DirectoryQuery{Limit: in.Limit, After: in.After, Revision: in.Revision})
			if err != nil {
				return domain.ToolListWorkspaceDirectoryResult{}, nil, err
			}
			items := make([]domain.WorkspaceDirectoryEntry, 0, len(page.Items))
			for _, entry := range page.Items {
				kind := "other"
				switch {
				case entry.Mode.IsRegular():
					kind = "file"
				case entry.Mode.IsDir():
					kind = "directory"
				case entry.Mode&fs.ModeSymlink != 0:
					kind = "symlink"
				}
				items = append(items, domain.WorkspaceDirectoryEntry{Name: entry.Name, Kind: kind, Size: entry.Size})
			}
			out := domain.ToolListWorkspaceDirectoryResult{Path: in.Path, Items: items, NextAfter: page.NextAfter, Revision: page.Revision}
			evidence := map[string]any{"grant_id": grant.ID, "resource_key": grant.ResourceKey, "path": in.Path, "entry_count": len(items)}
			return out, evidence, nil
		})
}
