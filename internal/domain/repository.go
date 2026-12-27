package domain

import (
	"context"
	"path/filepath"
)

const DefaultRepositorySetupPath = ".agent-workspace/setup.sh"

type ProjectRepository struct {
	ID            ID              `json:"id"`
	ProjectID     ID              `json:"project_id"`
	NodeID        ExecutionNodeID `json:"node_id"`
	Name          string          `json:"name"`
	RootPath      string          `json:"root_path"`
	Primary       bool            `json:"primary"`
	SetupPath     string          `json:"setup_path"`
	Revision      int64           `json:"revision"`
	HasTrust      bool            `json:"has_trust"`
	ResourceKey   string          `json:"-"`
	GitCommonPath string          `json:"-"`
	GitCommonKey  string          `json:"-"`
	SetupTrust    string          `json:"-"`
}

func (p Project) PrimaryRepository() ProjectRepository {
	return ProjectRepository{ID: p.ID, ProjectID: p.ID, NodeID: p.NodeID, Name: filepath.Base(p.RootPath),
		RootPath: p.RootPath, ResourceKey: p.RootResourceKey, Primary: true, SetupPath: DefaultRepositorySetupPath}
}

type ProjectRepositoryInput struct {
	Name      string `json:"name"`
	RootPath  string `json:"root_path"`
	SetupPath string `json:"setup_path,omitempty"`
}

type ProjectRepositoryUpdate struct {
	Revision  int64   `json:"revision"`
	Name      *string `json:"name,omitempty"`
	SetupPath *string `json:"setup_path,omitempty"`
}

type RepositorySetupPreview struct {
	Path      string `json:"path"`
	Commit    string `json:"commit"`
	Content   string `json:"content,omitempty"`
	SHA256    string `json:"sha256,omitempty"`
	Trusted   bool   `json:"trusted"`
	PreviewID string `json:"preview_id,omitempty"`
	ExpiresAt int64  `json:"expires_at,omitempty"`
}

type RepositorySetupConfirmation struct {
	Confirm   bool   `json:"confirm"`
	PreviewID string `json:"preview_id"`
	ExpiresAt int64  `json:"expires_at"`
}

var (
	ErrSetupUnavailable = Problem{Code: Unavailable, Message: "无法核实本机离线沙箱，已停止仓库初始化"}
	ErrSetupUndrained   = Problem{Code: PreconditionFailed, Message: "无法核实初始化进程已经退出，保留工作树等待对账"}
)

type RepositorySetup struct {
	Worktree string
	RootKey  string
	Source   string
	Common   string
	Script   []byte `json:"-"`
}

type RepositorySetupPermit func(ProcessIdentity, func() error) error

type RepositorySetupRunner interface {
	RunRepositorySetup(context.Context, RepositorySetup, RepositorySetupPermit) error
}
