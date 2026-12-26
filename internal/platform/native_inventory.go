package platform

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/workspacefs"
)

func nativeInventoryBinding(turn domain.Turn, scope domain.NativeExecutionScope) workspacefs.NativeInventoryBinding {
	return workspacefs.NativeInventoryBinding{TurnID: string(turn.ID), GenerationSHA256: hash(turn.ClaimToken), ScopeSHA256: scope.Fingerprint()}
}

func nativeInventoryRoots(scope domain.NativeExecutionScope) []workspacefs.NativeInventoryRoot {
	var paths []workspacefs.NativeInventoryRoot
	for _, root := range scope.Roots {
		if root.Writable {
			paths = append(paths, workspacefs.NativeInventoryRoot{Path: root.Path, ResourceKey: root.ResourceKey})
		}
	}
	return paths
}

func (s *Service) nativeInventoryDir() string {
	return filepath.Join(s.cfg.DataDir, "native-inventories")
}

func (s *Service) validateNativeScopeRoots(scope domain.NativeExecutionScope, privateRoot string) error {
	blocked, err := workspacefs.NativeHostCredentialPaths()
	if err != nil {
		return err
	}
	for _, root := range scope.Roots {
		isolatedTree := privateRoot != "" && containsPath(privateRoot, root.Path)
		if containsPath(root.Path, s.cfg.DataDir) || (containsPath(s.cfg.DataDir, root.Path) && !isolatedTree) {
			return domain.Problem{Code: domain.Forbidden, Message: "工作目录与工作台私有数据重叠"}
		}
		for _, path := range blocked {
			if containsPath(root.Path, path) || containsPath(path, root.Path) {
				return domain.Problem{Code: domain.Forbidden, Message: "工作目录与宿主机凭据重叠"}
			}
		}
	}
	return nil
}

func (s *Service) validateNativeInventoryRoots(roots []workspacefs.NativeInventoryRoot) error {
	return s.validateInventoryRoots(roots, "")
}

func (s *Service) validateProjectInventory(project domain.Project, root workspacefs.NativeInventoryRoot) error {
	var managed string
	if project.RootPath == "" && project.NodeID == s.defaultNode {
		managed = s.projectWorkDir(project)
	}
	return s.validateInventoryRoots([]workspacefs.NativeInventoryRoot{root}, managed)
}

func (s *Service) validateInventoryRoots(roots []workspacefs.NativeInventoryRoot, managed string) error {
	blocked, err := workspacefs.NativeHostCredentialPaths()
	if err != nil {
		return err
	}
	blocked = append(blocked, s.nativeInventoryDir(), filepath.Join(s.cfg.DataDir, "providers"))
	for _, root := range roots {
		for _, path := range blocked {
			if managed != "" && root.Path == managed && path != s.cfg.DataDir && containsPath(path, s.cfg.DataDir) {
				continue
			}
			if containsPath(root.Path, path) || containsPath(path, root.Path) {
				return domain.Problem{Code: domain.Forbidden, Message: "工作目录与宿主机凭据或工作台私有目录重叠"}
			}
		}
	}
	return nil
}

func (s *Service) captureNativeBaseline(ctx context.Context, turn domain.Turn, scope domain.NativeExecutionScope, samples *workspacefs.NativeSamples) (domain.NativeInventoryReference, error) {
	roots := nativeInventoryRoots(scope)
	if len(roots) == 0 {
		return domain.NativeInventoryReference{}, nil
	}
	if err := s.validateNativeInventoryRoots(roots); err != nil {
		return domain.NativeInventoryReference{}, err
	}
	inventory, err := workspacefs.CaptureNativeInventoryWithSamples(ctx, nativeInventoryBinding(turn, scope), roots, samples)
	if err != nil {
		return domain.NativeInventoryReference{}, domain.Problem{Code: domain.PreconditionFailed, Message: err.Error()}
	}
	dir := s.nativeInventoryDir()
	if err := os.Mkdir(dir, 0700); err != nil && !errors.Is(err, os.ErrExist) {
		return domain.NativeInventoryReference{}, err
	}
	parent, err := os.Open(s.cfg.DataDir)
	if err != nil {
		return domain.NativeInventoryReference{}, err
	}
	if err := errors.Join(parent.Sync(), parent.Close()); err != nil {
		return domain.NativeInventoryReference{}, err
	}
	ref, err := workspacefs.StoreNativeInventory(ctx, dir, inventory)
	return domain.NativeInventoryReference(ref), err
}

func (s *Service) inspectNativeReconciliation(ctx context.Context, driver processDriver, turn domain.Turn, record domain.NativeWorkerRecord) (*domain.NativeReconcileReview, error) {
	node := driver.node
	if node.ID != record.Scope.NodeID {
		return nil, domain.PreconditionFailed
	}
	native, ok := node.Transport.(domain.NativeWorkerInspector)
	if !ok || record.Scope.Fingerprint() != record.Lease.ScopeHash || turn.Process.BootID != record.Lease.Worker.BootID {
		return nil, domain.PreconditionFailed
	}
	state, err := native.InspectNativeWorker(ctx, record.Lease.Worker)
	if err != nil || state != domain.ProcessAbsent {
		return nil, domain.Problem{Code: domain.PreconditionFailed, Message: "尚未核验内核执行端已经停止"}
	}
	gated, ok := node.Transport.(domain.GatedLaunchProvider)
	if !ok {
		return nil, domain.PreconditionFailed
	}
	boot, err := gated.LaunchBootID()
	if err != nil {
		return nil, err
	}
	if boot != turn.Process.BootID {
		return nil, domain.Problem{Code: domain.PreconditionFailed, Message: "系统启动代次已改变，当前证据无法核验原执行和写入目录"}
	}
	state, err = driver.inspect(ctx, turn.Process)
	if err != nil {
		return nil, err
	}
	if state != domain.ProcessAbsent {
		return nil, domain.PreconditionFailed
	}

	roots := nativeInventoryRoots(record.Scope)
	if len(roots) == 0 {
		if record.Baseline != (domain.NativeInventoryReference{}) {
			return nil, domain.PreconditionFailed
		}
		return nil, nil
	}
	if err := s.validateNativeInventoryRoots(roots); err != nil {
		return nil, err
	}
	binding := nativeInventoryBinding(turn, record.Scope)
	before, err := workspacefs.LoadNativeInventory(ctx, s.nativeInventoryDir(), workspacefs.NativeInventoryRef(record.Baseline), binding)
	if err != nil {
		return nil, nativeInventoryUnavailable(err)
	}
	after, err := workspacefs.CaptureNativeInventory(ctx, binding, roots)
	if err != nil {
		return nil, nativeInventoryUnavailable(err)
	}
	diff, err := workspacefs.CompareNativeInventory(before, after)
	if err != nil {
		return nil, nativeInventoryUnavailable(err)
	}
	if len(diff) == 0 {
		return nil, nil
	}
	digest := sha256.New()
	encoder := json.NewEncoder(digest)
	if err := encoder.Encode(record.Baseline); err != nil {
		return nil, err
	}
	names := make(map[string]string, len(roots))
	for _, root := range roots {
		names[root.ResourceKey] = filepath.Base(root.Path)
	}
	review := &domain.NativeReconcileReview{Count: len(diff), Paths: make([]string, 0, min(len(diff), 100))}
	for _, item := range diff {
		if err := encoder.Encode(item); err != nil {
			return nil, err
		}
		if len(review.Paths) < cap(review.Paths) {
			review.Paths = append(review.Paths, filepath.ToSlash(filepath.Join(names[item.ResourceKey], item.Path)))
		}
	}
	review.Revision = hex.EncodeToString(digest.Sum(nil))
	return review, nil
}

func nativeInventoryUnavailable(err error) error {
	return domain.Problem{Code: domain.PreconditionFailed, Message: "无法复核原生写入证据，保留执行锁。 " + err.Error()}
}
