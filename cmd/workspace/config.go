package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"agentworkspace/internal/store"
)

const (
	defaultListenAddress = "127.0.0.1:7310"
	defaultMaxActive     = 4
	minMaxActive         = 1
	maxMaxActive         = 8
)

type config struct {
	listen     string
	dataDir    string
	webDir     string
	devOrigin  string
	maxActive  int
	sqliteSync store.SQLiteSyncMode
	piPath     string
	codexPath  string
}

func parseConfig(args []string, output io.Writer) (config, error) {
	cfg := config{
		sqliteSync: store.SyncFull,
	}
	flags := flag.NewFlagSet("workspace", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	flags.Usage = func() {
		fmt.Fprintf(output, "用法：workspace [选项]\n"+
			"  --listen 地址       回环 IP 与端口（默认 %s，显式指定时可用端口 0）\n"+
			"  --data-dir 路径     数据目录（默认用户配置目录下的 agent-workspace）\n"+
			"  --web-dir 路径      网页构建目录（默认禁用，仅提供 API）\n"+
			"  --dev-origin 来源   单个 HTTP 回环开发来源，须含非零端口（默认禁用）\n"+
			"  --max-active 数量   最大并发执行数（默认 %d，范围 %d..%d）\n"+
			"  --sqlite-sync 模式  SQLite 同步模式：full 或 normal（默认 full）\n"+
			"  --pi-path 路径      Pi 可执行文件绝对路径（可选）\n"+
			"  --codex-path 路径   Codex 可执行文件绝对路径（可选）\n",
			defaultListenAddress, defaultMaxActive, minMaxActive, maxMaxActive)
	}

	var syncRaw string
	flags.StringVar(&cfg.listen, "listen", defaultListenAddress, "监听地址")
	flags.StringVar(&cfg.dataDir, "data-dir", "", "数据目录")
	flags.StringVar(&cfg.webDir, "web-dir", "", "网页构建目录")
	flags.IntVar(&cfg.maxActive, "max-active", defaultMaxActive, "最大并发执行数")
	flags.StringVar(&syncRaw, "sqlite-sync", string(store.SyncFull), "SQLite 同步模式")

	devSet := false
	flags.Func("dev-origin", "开发来源", func(value string) error {
		if devSet || value == "" {
			return errors.New("开发来源只能指定一次且不能为空")
		}
		devSet = true
		if err := validateDevOrigin(value); err != nil {
			return err
		}
		cfg.devOrigin = value
		return nil
	})

	for name, destination := range map[string]*string{"pi-path": &cfg.piPath, "codex-path": &cfg.codexPath} {
		flags.Func(name, "CLI 绝对路径", func(value string) error {
			if *destination != "" || !filepath.IsAbs(value) || strings.ContainsRune(value, 0) {
				return errors.New("CLI 路径只能指定一次且必须是绝对路径")
			}
			*destination = filepath.Clean(value)
			return nil
		})
	}

	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			flags.Usage()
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
	return cfg, nil
}

func validateDevOrigin(origin string) error {
	authority, httpScheme := strings.CutPrefix(origin, "http://")
	if !httpScheme || authority == "" || strings.ContainsAny(authority, "/?#\\@") {
		return errors.New("开发来源必须是包含明确非零端口的 HTTP 回环来源，不得含有路径或其他 URL 内容")
	}
	if host, portText, ok := strings.Cut(authority, ":"); ok && strings.EqualFold(host, "localhost") {
		port, err := strconv.Atoi(portText)
		if err != nil || port < 1 || port > 65535 || portText != strconv.Itoa(port) {
			return errors.New("开发来源端口无效")
		}
		return nil
	}
	address, err := netip.ParseAddrPort(authority)
	if err != nil || !address.Addr().IsLoopback() || address.Addr().Zone() != "" || address.Port() == 0 {
		return errors.New("开发来源必须是包含明确非零端口的 HTTP 回环 IP 或 localhost 来源")
	}
	if address.Addr().Is4In6() {
		return errors.New("开发来源不支持 IPv4 映射 IPv6 地址")
	}
	return nil
}
