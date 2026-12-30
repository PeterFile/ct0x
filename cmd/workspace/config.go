package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"unicode"

	"agentworkspace/internal/httpapi"
	"agentworkspace/internal/provider"
	"agentworkspace/internal/store"
)

const (
	defaultListenAddress = "127.0.0.1:7310"
	defaultMaxActive     = 4
	minMaxActive         = 1
	maxMaxActive         = 8
)

var errDefaultTeamDirectory = errors.New("团队工作区不能使用默认个人数据目录")

type config struct {
	listen        string
	dataDir       string
	teamWorkspace bool
	webDir        string
	devOrigin     string
	maxActive     int
	sqliteSync    store.SQLiteSyncMode
	providerPaths map[string]string
}

func parseConfig(args []string, output io.Writer) (config, error) {
	cfg := config{
		sqliteSync:    store.SyncFull,
		providerPaths: make(map[string]string),
	}
	flags := flag.NewFlagSet("workspace", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	flags.Usage = func() {
		fmt.Fprintf(output, "用法：workspace [选项]\n"+
			"  --listen 地址       回环 IP 与端口（默认 %s，显式指定时可用端口 0）\n"+
			"  --data-dir 路径     数据目录（默认用户配置目录下的 agent-workspace）\n"+
			"  --team-workspace   团队专用主机（需显式指定独立 --data-dir，首次使用空目录，重启时保留此选项）\n"+
			"  --web-dir 路径      网页构建目录（默认使用内嵌构建（若已打包））\n"+
			"  --dev-origin 来源   单个 HTTP 回环开发来源，须含非零端口（默认禁用）\n"+
			"  --max-active 数量   最大并发执行数（默认 %d，范围 %d..%d）\n"+
			"  --sqlite-sync 模式  SQLite 同步模式：full 或 normal（默认 full）\n"+
			"  --provider-path <id>=<path>  服务商可执行文件的绝对路径（不同 ID 可重复指定）\n"+
			"  AW_PROVIDER_ADAPTERS  启动时登记经摘要核验的适配器（ACP、非交互、人工终端）\n",
			defaultListenAddress, defaultMaxActive, minMaxActive, maxMaxActive)
	}

	var syncRaw string
	flags.StringVar(&cfg.listen, "listen", defaultListenAddress, "监听地址")
	flags.StringVar(&cfg.dataDir, "data-dir", "", "数据目录")
	flags.BoolVar(&cfg.teamWorkspace, "team-workspace", false, "团队专用工作区")
	flags.StringVar(&cfg.webDir, "web-dir", "", "网页构建目录")
	flags.IntVar(&cfg.maxActive, "max-active", defaultMaxActive, "最大并发执行数")
	flags.StringVar(&syncRaw, "sqlite-sync", string(store.SyncFull), "SQLite 同步模式")

	devSet := false
	flags.Func("dev-origin", "开发来源", func(value string) error {
		if devSet || value == "" {
			return errors.New("开发来源只能指定一次且不能为空")
		}
		devSet = true
		if err := httpapi.ValidateDevOrigin(value); err != nil {
			return err
		}
		cfg.devOrigin = value
		return nil
	})

	flags.Func("provider-path", "服务商可执行文件路径", func(value string) error {
		id, path, ok := strings.Cut(value, "=")
		if !ok || !provider.ValidID(id) || cfg.providerPaths[id] != "" || !filepath.IsAbs(path) || strings.IndexFunc(path, unicode.IsControl) >= 0 {
			return errors.New("每个服务商只能指定一次可执行文件绝对路径")
		}
		cfg.providerPaths[id] = filepath.Clean(path)
		return nil
	})

	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return cfg, err
		}
		return cfg, errors.New("命令行参数无效，请使用 --help 查看帮助")
	}
	if flags.NArg() != 0 {
		return cfg, errors.New("不接受位置参数，请使用 --help 查看帮助")
	}

	set := make(map[string]bool)
	flags.Visit(func(f *flag.Flag) { set[f.Name] = true })

	address, err := netip.ParseAddrPort(cfg.listen)
	if err != nil || !address.Addr().IsLoopback() || address.Addr().Zone() != "" || address.Addr().Is4In6() || (address.Port() == 0 && !set["listen"]) {
		return cfg, errors.New("监听地址必须是带端口的回环 IP 地址")
	}
	cfg.listen = address.String()

	if cfg.maxActive < minMaxActive || cfg.maxActive > maxMaxActive {
		return cfg, fmt.Errorf("最大并发执行数必须在 %d..%d 之间", minMaxActive, maxMaxActive)
	}

	mode, err := store.ParseSQLiteSyncMode(syncRaw)
	if err != nil {
		return cfg, err
	}
	cfg.sqliteSync = mode

	if cfg.webDir != "" {
		if strings.ContainsRune(cfg.webDir, 0) || strings.TrimSpace(cfg.webDir) == "" {
			return cfg, errors.New("网页构建目录路径无效")
		}
		cfg.webDir = filepath.Clean(cfg.webDir)
	}

	if cfg.teamWorkspace && !set["data-dir"] {
		return cfg, errors.New("团队工作区必须通过 --data-dir 指定独立的数据目录")
	}
	if !set["data-dir"] {
		root, err := os.UserConfigDir()
		if err != nil {
			return cfg, fmt.Errorf("无法确定默认数据目录：%w", err)
		}
		cfg.dataDir = filepath.Join(root, "agent-workspace")
	}
	if strings.TrimSpace(cfg.dataDir) == "" || strings.ContainsRune(cfg.dataDir, 0) {
		return cfg, errors.New("数据目录不能为空且不得包含非法字符")
	}
	cfg.dataDir, err = filepath.Abs(cfg.dataDir)
	if err != nil {
		return cfg, fmt.Errorf("解析数据目录失败：%w", err)
	}
	if cfg.teamWorkspace {
		if root, err := os.UserConfigDir(); err == nil && cfg.dataDir == filepath.Join(root, "agent-workspace") {
			return cfg, errDefaultTeamDirectory
		}
	}
	return cfg, nil
}
