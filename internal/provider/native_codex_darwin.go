package provider

import (
	"context"
	"crypto/subtle"
	"encoding/hex"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/workspacefs"
	"golang.org/x/sys/unix"
)

func (*Provider) SupportsNativeExecution(id string) bool { return id == "pi" }

func (p *Provider) InspectNativeWorker(ctx context.Context, want domain.NativeWorkerIdentity) (domain.ProcessState, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if !want.Valid() || want.Sandbox != "darwin-seatbelt" {
		return domain.ProcessMismatch, nil
	}
	return p.Inspect(ctx, domain.ProcessIdentity{PID: want.PID, PGID: want.PGID, BootID: want.BootID, StartedAt: want.StartedAt})
}

func verifyDarwinNativeRequest(req domain.RunRequest, scratch, providerID string) error {
	if req.WorktreeVolume != nil {
		return verifyDarwinVolumeRequest(req, providerID)
	}
	return verifyDarwinNativeScopeRequest(req, scratch, providerID)
}

func checkDarwinInstallationOverlap(installDir string, req domain.RunRequest) error {
	if darwinPathsOverlap(installDir, req.CWD) {
		return domain.Forbidden
	}
	for _, root := range req.NativeScope.Roots {
		if root.Writable && darwinPathsOverlap(installDir, root.Path) {
			return domain.Forbidden
		}
	}
	return nil
}

func applyDarwinWorkerRoots(profile *darwinNativeProfile, req domain.RunRequest, readOnly bool) {
	if req.WorktreeVolume != nil {
		mirror := filepath.Join(filepath.Dir(req.CWD), "mirror")
		profile.readTrees = append(profile.readTrees, mirror)
		profile.writeTrees = append(profile.writeTrees, req.CWD)
		profile.denyWrites = append(profile.denyWrites, filepath.Join(req.CWD, ".git"), mirror, req.WorktreeVolume.ReviewRoot)
		for _, root := range req.NativeScope.Roots {
			if !root.Writable {
				profile.denyWrites = append(profile.denyWrites, root.Path)
			}
		}
	} else {
		if readOnly {
			profile.denyWrites = append(profile.denyWrites, req.CWD)
		}
		for _, root := range req.NativeScope.Roots {
			if !readOnly && root.Writable {
				profile.writeTrees = append(profile.writeTrees, root.Path)
			} else {
				profile.denyWrites = append(profile.denyWrites, root.Path)
			}
		}
	}
	for _, root := range req.NativeScope.Roots {
		profile.readTrees = append(profile.readTrees, root.Path)
	}
}

func verifyDarwinNativeScopeRequest(req domain.RunRequest, scratch, providerID string) error {
	scope := req.NativeScope
	if scope == nil || req.ProviderID != providerID || req.WorktreeVolume != nil ||
		scope.NodeID == "" || scope.WorkingDir != req.CWD || len(scope.Roots) == 0 ||
		scope.WorktreeGit != nil || scope.GitControlFile != "" {
		return domain.PreconditionFailed
	}
	cwdPath, _, _, err := workspacefs.ResolveRoot(req.CWD)
	if err != nil || cwdPath != req.CWD {
		return domain.PreconditionFailed
	}
	protected, err := workspacefs.NativeHostCredentialPaths()
	if err != nil {
		return err
	}
	protected = append(protected, "/System", "/usr", "/bin", "/sbin", "/private/etc", "/private/var/db", "/dev")
	seen := make(map[string]bool, len(scope.Roots))
	cwdGranted := false
	for _, root := range scope.Roots {
		path, key, _, err := workspacefs.ResolveRoot(root.Path)
		if err != nil || path != root.Path || key == "" || key != root.ResourceKey {
			return domain.PreconditionFailed
		}
		if seen[key] {
			return domain.PreconditionFailed
		}
		seen[key] = true
		if scratch != "" && darwinPathsOverlap(path, scratch) {
			return domain.PreconditionFailed
		}
		for _, private := range protected {
			if darwinPathsOverlap(path, private) {
				return domain.Forbidden
			}
		}
		if path == req.CWD || strings.HasPrefix(req.CWD, path+"/") {
			cwdGranted = true
		}
	}
	if !cwdGranted {
		return domain.PreconditionFailed
	}
	return nil
}

func verifyDarwinVolumeRequest(req domain.RunRequest, providerID string) error {
	volume := req.WorktreeVolume
	if volume == nil || req.NativeScope == nil || req.ProviderID != providerID ||
		req.CWD != req.NativeScope.WorkingDir || req.CWD != volume.WritableRoot || volume.VolumeUUID == "" ||
		!darwinHexField(volume.Generation, 16) || !darwinHexField(volume.RootIdentity, 32) ||
		!filepath.IsAbs(volume.ReviewRoot) || filepath.Clean(volume.ReviewRoot) != volume.ReviewRoot || volume.ReviewRoot == req.CWD {
		return domain.PreconditionFailed
	}
	writeMount := filepath.Dir(filepath.Dir(req.CWD))
	reviewMount := filepath.Dir(filepath.Dir(volume.ReviewRoot))
	if filepath.Base(req.CWD) != "worktree" || filepath.Base(filepath.Dir(req.CWD)) != "checkout" ||
		filepath.Base(volume.ReviewRoot) != "worktree" || filepath.Base(filepath.Dir(volume.ReviewRoot)) != "checkout" ||
		filepath.Dir(writeMount) != filepath.Dir(reviewMount) || writeMount == reviewMount {
		return domain.PreconditionFailed
	}
	var mount unix.Statfs_t
	if err := unix.Statfs(req.CWD, &mount); err != nil || unix.ByteSliceToString(mount.Fstypename[:]) != "apfs" ||
		unix.ByteSliceToString(mount.Mntonname[:]) != writeMount || mount.Flags&unix.MNT_RDONLY != 0 {
		return domain.Problem{Code: domain.PreconditionFailed, Message: "没有找到本次授权的 macOS 可写工作树卷"}
	}
	mirror := filepath.Join(filepath.Dir(req.CWD), "mirror")
	physical, _, _, err := workspacefs.ResolveRoot(mirror)
	var mirrorVolume unix.Statfs_t
	if err != nil || physical != mirror || unix.Statfs(mirror, &mirrorVolume) != nil || mirrorVolume.Fsid != mount.Fsid {
		return domain.PreconditionFailed
	}
	protected, err := workspacefs.NativeHostCredentialPaths()
	if err != nil {
		return err
	}
	protected = append(protected, filepath.Dir(writeMount))
	writes := 0
	for _, root := range req.NativeScope.Roots {
		path, key, _, err := workspacefs.ResolveRoot(root.Path)
		if err != nil || path != root.Path || key != root.ResourceKey {
			return domain.PreconditionFailed
		}
		if root.Writable {
			if root.Path != req.CWD {
				return domain.Forbidden
			}
			writes++
			continue
		}
		for _, private := range protected {
			if darwinPathsOverlap(path, private) {
				return domain.Forbidden
			}
		}
	}
	if writes != 1 {
		return domain.Forbidden
	}
	return nil
}

func darwinPathsOverlap(left, right string) bool {
	return left == "/" || right == "/" || left == right || strings.HasPrefix(left, right+"/") || strings.HasPrefix(right, left+"/")
}

func darwinHexField(value string, bytes int) bool {
	if len(value) != bytes*2 {
		return false
	}
	_, err := hex.DecodeString(value)
	return err == nil
}

func startDarwinNativeMCP(ctx context.Context, raw string) (*http.Server, *url.URL, error) {
	return startDarwinMCPBridge(ctx, raw, "")
}

func startDarwinMCPBridge(ctx context.Context, raw, requiredToken string) (*http.Server, *url.URL, error) {
	target, err := memberMCPEndpoint(raw)
	if err != nil {
		return nil, nil, err
	}
	listener, err := newDarwinLoopbackListener()
	if err != nil {
		return nil, nil, err
	}
	endpoint := *target
	endpoint.Host = listener.Addr().String()
	proxy := &httputil.ReverseProxy{
		Rewrite: func(request *httputil.ProxyRequest) {
			request.SetURL(target)
			request.Out.URL.Path = target.Path
			request.Out.Host = target.Host
		},
		Transport: &http.Transport{Proxy: nil, DisableKeepAlives: true}, FlushInterval: -1,
	}
	server := &http.Server{
		BaseContext:       func(net.Listener) context.Context { return ctx },
		ReadHeaderTimeout: 5 * time.Second, MaxHeaderBytes: 8 << 10,
		Handler: http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			if req.Method != http.MethodPost || req.Host != endpoint.Host || req.URL.Path != target.Path ||
				req.URL.RawPath != "" || req.URL.RawQuery != "" || req.URL.ForceQuery || req.URL.IsAbs() {
				http.NotFound(w, req)
				return
			}
			if requiredToken != "" {
				auth := req.Header.Values("Authorization")
				if len(auth) != 1 || subtle.ConstantTimeCompare([]byte(auth[0]), []byte("Bearer "+requiredToken)) != 1 {
					http.Error(w, "成员工具凭据不匹配", http.StatusForbidden)
					return
				}
			}
			proxy.ServeHTTP(w, req)
		}),
	}
	go func() { _ = server.Serve(listener) }()
	return server, &endpoint, nil
}

func inspectDarwinVolumeLaunchStopped(ctx context.Context, request domain.RunRequest, control domain.ProcessIdentity,
	worker *exec.Cmd, workerID domain.ProcessIdentity, workerDone <-chan struct{},
) *domain.WorktreeVolumeLaunchStopped {
	if request.WorktreeVolume == nil || request.NativeScope == nil {
		return nil
	}
	p := &Provider{}
	if state, err := p.Inspect(ctx, control); err != nil || state != domain.ProcessAbsent {
		return nil
	}
	proof := &domain.WorktreeVolumeLaunchStopped{Generation: request.WorktreeVolume.Generation,
		ScopeHash: request.NativeScope.Fingerprint(), Control: control}
	if worker != nil && worker.Process != nil {
		select {
		case <-workerDone:
		default:
			return nil
		}
		if workerID.PID != worker.Process.Pid || workerID.PID == control.PID || workerID.BootID != control.BootID {
			return nil
		}
		if state, err := p.Inspect(ctx, workerID); err != nil || state != domain.ProcessAbsent {
			return nil
		}
		proof.Worker = &workerID
	}
	return proof
}
