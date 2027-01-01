package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"sync"
	"syscall"
	"time"
	_ "time/tzdata"

	"agentworkspace/internal/browserdevice"
	"agentworkspace/internal/domain"
	"agentworkspace/internal/httpapi"
	"agentworkspace/internal/platform"
	"agentworkspace/internal/provider"
	"agentworkspace/internal/remote"
	"agentworkspace/internal/store"
	"agentworkspace/internal/webassets"
	"agentworkspace/web"
)

const instanceLockName = "workspace.lock"

func checkTeamDirectory(dir string) error {
	team, err := os.Stat(dir)
	if err != nil {
		return fmt.Errorf("检查团队数据目录失败：%w", err)
	}
	if root, err := os.UserConfigDir(); err == nil {
		personal, err := os.Stat(filepath.Join(root, "agent-workspace"))
		if err != nil && !os.IsNotExist(err) {
			return fmt.Errorf("检查默认个人数据目录失败：%w", err)
		}
		if err == nil && os.SameFile(team, personal) {
			return errDefaultTeamDirectory
		}
	}
	if _, err := os.Lstat(filepath.Join(dir, "workspace.db")); !os.IsNotExist(err) {
		return err
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return fmt.Errorf("检查团队数据目录失败：%w", err)
	}
	for _, entry := range entries {
		if entry.Name() != instanceLockName {
			return errors.New("新团队工作区需要独立的空目录，请更换 --data-dir")
		}
	}
	return nil
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	err := run(ctx, os.Args[1:], os.Stdout)
	stop()
	if err != nil {
		fmt.Fprintln(os.Stderr, "运行失败：", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string, output io.Writer) (err error) {
	cfg, err := parseConfig(args, output)
	if errors.Is(err, flag.ErrHelp) {
		return nil
	}
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("启动已取消：%w", err)
	}
	providerDir := filepath.Join(cfg.dataDir, "providers")
	adapter, err := provider.NewProductionRegistry(cfg.providerPaths, providerDir, os.Getenv("AW_PROVIDER_ADAPTERS"))
	if err != nil {
		return fmt.Errorf("适配器启动配置无效：%w", err)
	}
	if err := os.MkdirAll(cfg.dataDir, 0700); err != nil {
		return fmt.Errorf("创建数据目录失败：%w", err)
	}
	if cfg.teamWorkspace {
		if err := checkTeamDirectory(cfg.dataDir); err != nil {
			return err
		}
	}
	lock, err := lockDataDir(cfg.dataDir)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, lock.Close()) }()
	if cfg.teamWorkspace {
		if err := checkTeamDirectory(cfg.dataDir); err != nil {
			return err
		}
	}
	db, err := store.OpenWithOptions(filepath.Join(cfg.dataDir, "workspace.db"), store.OpenOptions{
		SyncMode: cfg.sqliteSync, TeamWorkspace: cfg.teamWorkspace,
	})
	if err != nil {
		return fmt.Errorf("打开工作区数据库失败：%w", err)
	}
	defer func() { err = errors.Join(err, db.Close()) }()
	listener, err := (&net.ListenConfig{}).Listen(ctx, "tcp", cfg.listen)
	if err != nil {
		return fmt.Errorf("监听本地地址失败：%w", err)
	}
	defer listener.Close()

	var assets *webassets.Handler
	if cfg.webDir != "" {
		assets, err = webassets.Open(cfg.webDir)
	} else if _, probe := fs.Stat(web.Assets, "dist/index.html"); probe == nil {
		dist, subErr := fs.Sub(web.Assets, "dist")
		if subErr != nil {
			return subErr
		}
		assets, err = webassets.FromFS(dist)
	}
	if err != nil {
		return err
	}
	var webHandler http.Handler
	if assets != nil {
		defer func() { err = errors.Join(err, assets.Close()) }()
		webHandler = assets
	}

	address := listener.Addr().String()
	baseURL := "http://" + address
	models := adapter.MachineModels()
	defer func() { err = errors.Join(err, adapter.Close()) }()
	var browser platform.BrowserHost
	if !cfg.teamWorkspace {
		browser = &browserdevice.Host{}
	}
	service, err := platform.New(platform.Config{
		Browser:        browser,
		DataDir:        cfg.dataDir,
		SkillHTTP:      provider.PublicHTTPTransport(),
		MaxActive:      cfg.maxActive,
		MCPURL:         baseURL + domain.MemberMCPPath,
		MessageRouter:  provider.NewMessageRouter(models),
		SummaryGateway: summaryGateway{model: provider.NewSummaryModel(models)},

		InspectionModel: models,
		ChannelNamer:    models,
	}, db, adapter)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, service.Close()) }()
	business, err := httpapi.NewRemoteHandler(service)
	if err != nil {
		return err
	}
	if err := service.Start(ctx); err != nil {
		return err
	}
	var teamHostID string
	if cfg.teamWorkspace {
		teamHostID = string(service.DefaultExecutionNode())
	}
	devices := remote.New(cfg.dataDir, business, teamHostID)
	defer func() { err = errors.Join(err, devices.Close()) }()
	server, err := httpapi.NewServerWithConfig(httpapi.Config{
		Remote:      devices,
		Address:     address,
		DevOrigin:   cfg.devOrigin,
		DataDir:     cfg.dataDir,
		SQLiteSync:  string(db.SyncMode()),
		UserVersion: db.UserVersion(),
	}, service, webHandler)
	if err != nil {
		return err
	}
	if _, err := fmt.Fprintf(output, "本地 HTTP 进程已启动： %s\n", baseURL); err != nil {
		return fmt.Errorf("输出启动信息失败：%w", err)
	}
	if cfg.teamWorkspace {
		if _, err := fmt.Fprintln(output, "团队专用主机：获准设备将按授权共享整个工作区，包括全部 Bot 和私聊记录。请使用独立的系统账号和服务商凭据。"); err != nil {
			return fmt.Errorf("输出共享范围失败：%w", err)
		}
	}
	return serve(ctx, server, listener)
}

func serve(ctx context.Context, server *http.Server, listener net.Listener) error {
	requests, cancelRequests := context.WithCancel(context.Background())
	defer cancelRequests()
	server.BaseContext = func(net.Listener) context.Context { return requests }

	handler := server.Handler
	var admission sync.Mutex
	var active sync.WaitGroup
	stopping := false
	server.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		admission.Lock()
		if stopping {
			admission.Unlock()
			httpapi.WriteError(w, http.StatusServiceUnavailable, "unavailable", "HTTP 进程正在关闭")
			return
		}
		active.Add(1)
		admission.Unlock()
		defer active.Done()
		handler.ServeHTTP(w, r)
	})

	done := make(chan error, 1)
	go func() { done <- server.Serve(listener) }()
	var serveErr error
	served := false
	select {
	case serveErr = <-done:
		served = true
	case <-ctx.Done():
	}
	admission.Lock()
	stopping = true
	admission.Unlock()
	cancelRequests()
	grace, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	shutdownErr := server.Shutdown(grace)
	if shutdownErr != nil {
		shutdownErr = fmt.Errorf("HTTP 服务关闭失败：%w", errors.Join(shutdownErr, server.Close()))
	}
	if !served {
		serveErr = <-done
	}
	active.Wait()
	if errors.Is(serveErr, http.ErrServerClosed) {
		serveErr = nil
	} else if serveErr != nil {
		serveErr = fmt.Errorf("HTTP 服务异常停止：%w", serveErr)
	}
	return errors.Join(serveErr, shutdownErr)
}
