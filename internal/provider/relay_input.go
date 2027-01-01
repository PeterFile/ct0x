package provider

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"agentworkspace/internal/domain"
)

func (d *adapterDriver) validateRelayWorkspace(req domain.RunRequest) error {
	b := req.Boundary
	if b == nil || b.Relay == nil {
		return nil
	}
	if d.production == nil || d.production.mode != adapterScoped || d.Transport != TransportNonInteractive || !d.NoAccount ||
		d.Capabilities != (domain.DriverCapabilities{OrdinaryKernel: true, Workspace: true, GatedLaunch: true}) ||
		!req.SingleUse || !req.OrdinaryKernel || req.NetworkMode != domain.NetworkOffline || hasNamedAccount(req) ||
		req.OpenQuestion != nil || req.NativeSessionID != "" || req.NativeScope != nil || req.WorktreeVolume != nil ||
		req.TaskArtifacts != nil || req.MCPToken != "" || req.MCPURL != "" || req.BindCompaction != nil ||
		req.CWD != b.ProjectWorkDir || len(b.WorktreeMarkers)+len(b.WritableRoots)+len(b.ReadOnlyRoots) != 0 {
		return domain.Problem{Code: domain.Invalid, Message: "接力仅支持独立工作目录内的一次离线执行"}
	}
	root, err := filepath.EvalSymlinks(req.CWD)
	if err != nil || root != req.CWD || !filepath.IsAbs(root) {
		return domain.Invalid
	}
	info, err := os.Lstat(root)
	if err != nil || !info.IsDir() || info.Mode().Perm()&0077 != 0 || !relayOwned(info) || !relayFile(root, b.Relay.Output, 0600) {
		return domain.Problem{Code: domain.Invalid, Message: "接力须使用独立目录和预留的空白输出文件"}
	}
	if input := b.Relay.Input; input != "" && !relayFile(root, input, 0400) {
		return domain.Problem{Code: domain.Invalid, Message: "接力输入须为本次工作目录中的独立只读文件"}
	}
	items, err := os.ReadDir(root)
	if err != nil || len(items) == 0 || len(items) > 2 || (len(items) == 2) != (b.Relay.Input != "") {
		return domain.Invalid
	}
	for _, file := range items {
		if file.Name() != b.Relay.Input && file.Name() != b.Relay.Output {
			return domain.Invalid
		}
	}
	return nil
}

func relayOwned(info os.FileInfo) bool {
	stat, ok := info.Sys().(*syscall.Stat_t)
	return ok && stat.Uid == uint32(os.Geteuid())
}

func relayFile(root, name string, mode os.FileMode) bool {
	if !validDriverText(name) || filepath.Base(name) != name || strings.HasPrefix(name, ".") || strings.Contains(name, "\\") {
		return false
	}
	info, err := os.Lstat(filepath.Join(root, name))
	if err != nil || info.Mode() != mode || (info.Size() == 0) != (mode == 0600) {
		return false
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	return ok && stat.Nlink == 1 && relayOwned(info)
}
