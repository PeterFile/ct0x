package platform

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"time"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/workspacefs"
)

var (
	setupChanged   = domain.Problem{Code: domain.PreconditionFailed, Message: "初始化脚本、配置或提交已变化，或确认已过期，请重新预览"}
	setupUntrusted = domain.Problem{Code: domain.PreconditionFailed, Message: "初始化脚本尚未获信任或内容已变更，请在项目设置中核对"}
)

func setupBinding(repo domain.ProjectRepository, digest string) string {
	return hash(fmt.Sprintf("%s\x00%s\x00%s\x00%s\x00%s\x00%s\x00%s\x00%s\x00%s",
		repo.ProjectID, repo.ID, repo.NodeID, repo.RootPath, repo.ResourceKey, repo.GitCommonPath, repo.GitCommonKey, repo.SetupPath, digest))
}

func (s *Service) setupPreviewID(repo domain.ProjectRepository, p domain.RepositorySetupPreview) string {
	mac := hmac.New(sha256.New, s.promotionKey[:])
	fmt.Fprintf(mac, "repository-setup:%s:%d:%s:%d", setupBinding(repo, p.SHA256), repo.Revision, p.Commit, p.ExpiresAt)
	return hex.EncodeToString(mac.Sum(nil))
}

func (s *Service) readRepositorySetup(ctx context.Context, repo *domain.ProjectRepository, base string) (domain.RepositorySetupPreview, error) {
	var p domain.RepositorySetupPreview
	root, err := s.inspectRepository(ctx, repo)
	if err != nil {
		return p, err
	}
	if base == "" {
		base, err = workspacefs.ResolveWorktreeBase(ctx, root.LocalPath)
		if err != nil {
			return p, domain.Problem{Code: domain.PreconditionFailed, Message: "无法核对仓库的当前提交"}
		}
	}
	data, err := workspacefs.ReadRepositorySetup(ctx, root.LocalPath, root.Identity, base, repo.SetupPath)
	if err != nil {
		return p, domain.Problem{Code: domain.PreconditionFailed, Message: "请核对初始化脚本。须为已提交、未改动、非空且不超过 64 KiB 的普通 UTF-8 文本文件"}
	}
	if err := (&gitDirectory{path: repo.GitCommonPath, key: repo.GitCommonKey}).verify(root.LocalPath); err != nil {
		return p, repositoryChanged
	}
	p.Path, p.Commit = repo.SetupPath, base
	if data == nil {
		if p.Path != domain.DefaultRepositorySetupPath {
			return p, domain.Problem{Code: domain.PreconditionFailed, Message: "当前提交中找不到指定的初始化脚本"}
		}
		return p, nil
	}
	p.Content = string(data)
	p.SHA256 = hash(p.Content)
	p.Trusted = repo.SetupTrust == setupBinding(*repo, p.SHA256)
	return p, nil
}

func (s *Service) RepositorySetup(ctx context.Context, project, id domain.ID) (domain.RepositorySetupPreview, error) {
	return view(ctx, s, func(r domain.Reader) (domain.RepositorySetupPreview, error) {
		repo, err := r.ProjectRepository(project, id)
		if err != nil {
			return domain.RepositorySetupPreview{}, err
		}
		p, err := s.readRepositorySetup(ctx, &repo, "")
		if err != nil || p.Content == "" {
			return p, err
		}
		p.ExpiresAt = now().Add(10 * time.Minute).Unix()
		p.PreviewID = s.setupPreviewID(repo, p)
		return p, nil
	})
}

func (s *Service) TrustRepositorySetup(ctx context.Context, project, id domain.ID, in domain.RepositorySetupConfirmation, m domain.Mutation) (domain.ProjectRepository, error) {
	if !in.Confirm || in.PreviewID == "" {
		return domain.ProjectRepository{}, domain.Problem{Code: domain.Invalid, Message: "请先核对并明确确认初始化脚本"}
	}
	return mutateScope(ctx, s, "trust_setup:"+string(id), domain.LocalUser, domain.Scope{ProjectID: project}, m, func(tx domain.Transaction, events *[]domain.Event) (domain.ProjectRepository, error) {
		repo, err := tx.ProjectRepository(project, id)
		if err != nil {
			return repo, err
		}
		p, err := s.readRepositorySetup(ctx, &repo, "")
		if err != nil {
			return repo, err
		}
		p.ExpiresAt = in.ExpiresAt
		if p.Content == "" || in.ExpiresAt <= now().Unix() || !hmac.Equal([]byte(in.PreviewID), []byte(s.setupPreviewID(repo, p))) {
			return repo, setupChanged
		}
		repo.SetupTrust = setupBinding(repo, p.SHA256)
		return saveRepository(tx, events, repo)
	})
}

func (s *Service) RevokeRepositorySetup(ctx context.Context, project, id domain.ID, m domain.Mutation) (domain.ProjectRepository, error) {
	return mutateScope(ctx, s, "revoke_setup:"+string(id), domain.LocalUser, domain.Scope{ProjectID: project}, m, func(tx domain.Transaction, events *[]domain.Event) (domain.ProjectRepository, error) {
		repo, err := tx.ProjectRepository(project, id)
		if err != nil {
			return repo, err
		}
		if repo.NodeID != s.defaultNode {
			return repo, repositoryNode
		}
		if repo.Revision == 0 {
			if _, err := s.inspectRepository(ctx, &repo); err != nil {
				return repo, err
			}
		}
		repo.SetupTrust = ""
		return saveRepository(tx, events, repo)
	})
}

func (s *Service) trustedRepositorySetup(ctx context.Context, r domain.Reader, repo domain.ProjectRepository, base string) ([]byte, error) {
	current, err := r.ProjectRepository(repo.ProjectID, repo.ID)
	if err != nil {
		return nil, err
	}
	if base == "" || current.NodeID != repo.NodeID || current.RootPath != repo.RootPath || current.ResourceKey != repo.ResourceKey || current.SetupPath != repo.SetupPath {
		return nil, setupChanged
	}
	p, err := s.readRepositorySetup(ctx, &current, base)
	if err != nil {
		return nil, err
	}
	if p.Content == "" {
		return nil, nil
	}
	if !p.Trusted {
		return nil, setupUntrusted
	}
	return []byte(p.Content), nil
}
