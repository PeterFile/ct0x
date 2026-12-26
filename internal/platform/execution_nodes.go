package platform

import (
	"context"
	"os"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/workspacefs"
)

type NodeRoot struct {
	Path        string
	LocalPath   string
	ResourceKey string
	Identity    os.FileInfo
}

type ExecutionNode struct {
	ID          domain.ExecutionNodeID
	Transport   domain.Provider
	ResolveRoot func(string) (NodeRoot, error)
}

type executionNode struct {
	ExecutionNode
	bootID   string
	statuses []domain.ProviderStatus
}

type executionRoots struct {
	service *Service
}

func (roots executionRoots) workerAvailable(id domain.ExecutionNodeID, member domain.Member) bool {
	s := roots.service
	node, err := s.executionNode(id)
	return err == nil && (!s.providersKnown(node) || canScheduleMemberOn(node.Transport, s.assignedStatus(node, member.ProviderID, member.AssignedAccount), member.Model))
}

func (roots executionRoots) resolveExecutionRoot(id domain.ExecutionNodeID, path string) (NodeRoot, error) {
	node, err := roots.service.executionNode(id)
	if err != nil {
		return NodeRoot{}, err
	}
	return roots.service.resolveProjectDirectory(node, path)
}

func (roots executionRoots) managedProjectWorkDir(project domain.Project) string {
	if project.RootPath != "" || project.NodeID != roots.service.defaultNode {
		return ""
	}
	return roots.service.projectWorkDir(project)
}

type executionReader struct {
	domain.Reader
	executionRoots
}

type executionTransaction struct {
	domain.Transaction
	executionRoots
}

func managedProjectWorkDir(reader domain.Reader, project domain.Project) string {
	roots, ok := reader.(interface {
		managedProjectWorkDir(domain.Project) string
	})
	if !ok {
		return ""
	}
	return roots.managedProjectWorkDir(project)
}

func resolveExecutionRoot(reader domain.Reader, node domain.ExecutionNodeID, path string) (NodeRoot, error) {
	roots, ok := reader.(interface {
		resolveExecutionRoot(domain.ExecutionNodeID, string) (NodeRoot, error)
	})
	if !ok {
		return NodeRoot{}, domain.PreconditionFailed
	}
	return roots.resolveExecutionRoot(node, path)
}

func (s *Service) read(ctx context.Context, fn func(domain.Reader) error) error {
	return s.db.View(ctx, func(reader domain.Reader) error {
		return fn(executionReader{Reader: reader, executionRoots: executionRoots{service: s}})
	})
}

func localNodeRoot(path string) (NodeRoot, error) {
	canonical, key, identity, err := workspacefs.ResolveRoot(path)
	return NodeRoot{Path: canonical, LocalPath: canonical, ResourceKey: key, Identity: identity}, err
}

func checkedNodeRoot(resolve func(string) (NodeRoot, error), path, key string) (NodeRoot, error) {
	root, err := resolve(path)
	if err != nil || root.Path != path || root.ResourceKey != key || root.LocalPath == "" || root.Identity == nil {
		return NodeRoot{}, domain.Problem{Code: domain.PreconditionFailed, Message: "目标目录的物理身份已有变化"}
	}
	return root, nil
}

func checkedProjectRoot(reader domain.Reader, sourceRoot domain.ProjectRoot) (NodeRoot, error) {
	return checkedNodeRoot(func(path string) (NodeRoot, error) {
		return resolveExecutionRoot(reader, sourceRoot.NodeID, path)
	}, sourceRoot.ResolvedRoot, sourceRoot.ResourceKey)
}

func loadExecutionNodes(ctx context.Context, db domain.Store, provider domain.Provider, configured []ExecutionNode) (domain.ExecutionNodeID, map[domain.ExecutionNodeID]*executionNode, error) {
	var defaultID domain.ExecutionNodeID
	if err := db.View(ctx, func(r domain.Reader) error {
		var err error
		defaultID, err = r.DefaultExecutionNode()
		return err
	}); err != nil {
		return "", nil, err
	}
	defaultNode := ExecutionNode{ID: defaultID, Transport: provider, ResolveRoot: localNodeRoot}
	nodes := map[domain.ExecutionNodeID]*executionNode{defaultID: {ExecutionNode: defaultNode}}
	for _, node := range configured {
		if node.ID == "" || node.Transport == nil || node.ResolveRoot == nil || nodes[node.ID] != nil {
			return "", nil, domain.Invalid
		}
		nodes[node.ID] = &executionNode{ExecutionNode: node}
	}
	return defaultID, nodes, nil
}

func (s *Service) DefaultExecutionNode() domain.ExecutionNodeID { return s.defaultNode }

func (s *Service) executionNode(id domain.ExecutionNodeID) (*executionNode, error) {
	node, ok := s.nodes[id]
	if !ok {
		return nil, domain.Problem{Code: domain.Unavailable, Message: "原执行节点不可用"}
	}
	return node, nil
}

func (s *Service) projectExecutionNode(r domain.Reader, project domain.ID) (*executionNode, error) {
	p, err := r.Project(project)
	if err != nil {
		return nil, err
	}
	return s.executionNode(p.NodeID)
}

func (s *Service) scopedExecutionNode(ctx context.Context, project domain.ID) (*executionNode, error) {
	return view(ctx, s, func(r domain.Reader) (*executionNode, error) {
		return s.projectExecutionNode(r, project)
	})
}

func (s *Service) initializeExecutionNodes(ctx context.Context) error {
	for _, node := range s.nodes {
		var statuses []domain.ProviderStatus
		if node.ID != s.defaultNode {
			var err error
			statuses, err = node.Transport.Probe(ctx)
			if err != nil {
				return err
			}
		}
		var bootID string
		if gated, ok := node.Transport.(domain.GatedLaunchProvider); ok {
			bootID, _ = gated.LaunchBootID()
		}
		s.probeMu.Lock()
		node.statuses, node.bootID = statuses, bootID
		s.probeMu.Unlock()
	}
	return nil
}

func (s *Service) nodeProviderStatus(node *executionNode, id string) domain.ProviderStatus {
	if node.ID == s.defaultNode {
		return s.localAdmission(s.providerStatus(id))
	}
	s.probeMu.Lock()
	defer s.probeMu.Unlock()
	for _, status := range node.statuses {
		if status.ID == id {
			return status
		}
	}
	return domain.ProviderStatus{}
}

func (s *Service) nodeLaunchBootID(node *executionNode) string {
	s.probeMu.Lock()
	defer s.probeMu.Unlock()
	return node.bootID
}
