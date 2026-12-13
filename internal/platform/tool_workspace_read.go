package platform

import (
	"bytes"
	"context"
	"encoding/base64"
	"io/fs"
	"os"
	"unicode/utf8"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/workspacefs"
)

type workspaceReadBinding struct {
	id   domain.ID
	node domain.ExecutionNodeID
	root NodeRoot
}

func (b workspaceReadBinding) matches(current workspaceReadBinding) bool {
	return b.id == current.id && b.node == current.node &&
		b.root.Path == current.root.Path && b.root.ResourceKey == current.root.ResourceKey &&
		b.root.LocalPath == current.root.LocalPath && os.SameFile(b.root.Identity, current.root.Identity)
}

func bindWorkspaceRead(r domain.Reader, a access, id domain.ID) (workspaceReadBinding, error) {
	if a.delegation != nil {
		if id != a.delegation.ID {
			return workspaceReadBinding{}, domain.Forbidden
		}
		node, root, err := activeDelegationDirectory(r, a.task, *a.delegation)
		return workspaceReadBinding{id: id, node: node, root: root}, err
	}
	grant, err := authorizedGrant(r, a, id, false)
	if err != nil {
		return workspaceReadBinding{}, err
	}
	root, err := checkedGrantRoot(r, grant)
	return workspaceReadBinding{id: grant.ID, node: grant.NodeID, root: root}, err
}

func workspaceRead[T any](ctx context.Context, s *Service, id domain.ExecutionIdentity, tool domain.ToolName, grantID domain.ID, eventType string,
	read func(*workspacefs.Root, workspaceReadBinding) (T, any, error),
) (T, error) {
	var zero T
	release := s.guardFiles("turn:" + string(id.TurnID))
	defer release()
	authorize := func(r domain.Reader) (workspaceReadBinding, error) {
		a, err := memberAccess(r, id, tool, false)
		if err != nil {
			return workspaceReadBinding{}, err
		}
		return bindWorkspaceRead(r, a, grantID)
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
	result, evidence, err := read(root, bound)
	if err != nil {
		return zero, workspaceFileError(err)
	}
	err = s.update(ctx, func(tx domain.Transaction, events *[]domain.Event) error {
		current, err := authorize(tx)
		if err != nil {
			return err
		}
		if !bound.matches(current) {
			return domain.PreconditionFailed
		}
		return auditTurnRead(tx, events, id, eventType, evidence)
	})
	if err != nil {
		return zero, err
	}
	return result, nil
}

func (s *Service) toolWorkspaceRead(ctx context.Context, id domain.ExecutionIdentity, in domain.ToolReadWorkspaceFileInput) (domain.ToolReadWorkspaceFileResult, error) {
	if in.Length < 0 || in.Length > domain.MaxWorkspaceReadChunkBytes || (in.Encoding != "" && in.Encoding != "base64") {
		return domain.ToolReadWorkspaceFileResult{}, domain.Invalid
	}
	length := in.Length
	if length == 0 {
		length = domain.MaxWorkspaceReadChunkBytes
	}
	var offset int64
	if in.Offset != nil {
		offset = *in.Offset
	}
	return workspaceRead(ctx, s, id, domain.ToolReadWorkspaceFile, in.ReadGrantID, "workspace_read",
		func(root *workspacefs.Root, grant workspaceReadBinding) (domain.ToolReadWorkspaceFileResult, any, error) {
			chunk, err := root.ReadChunk(ctx, in.Path, offset, length, in.Revision)
			if err != nil {
				return domain.ToolReadWorkspaceFileResult{}, nil, err
			}
			raw := string(chunk.Data)
			sha := hash(raw)
			out := domain.ToolReadWorkspaceFileResult{Path: in.Path, FileSize: chunk.Size, ChunkSHA256: sha, Revision: chunk.Revision}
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
			evidence := domain.WorkspaceRead{GrantID: grant.id, ResourceKey: grant.root.ResourceKey, Path: in.Path, SHA256: sha, Size: size, Offset: offset}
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
		func(root *workspacefs.Root, grant workspaceReadBinding) (domain.ToolListWorkspaceDirectoryResult, any, error) {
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
			evidence := map[string]any{"grant_id": grant.id, "resource_key": grant.root.ResourceKey, "path": in.Path, "entry_count": len(items)}
			return out, evidence, nil
		})
}
