package main

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"agentworkspace/internal/store"
)

func TestParseConfigDefaults(t *testing.T) {
	var out bytes.Buffer
	cfg, err := parseConfig(nil, &out)
	if err != nil {
		t.Fatalf("parseConfig(nil) failed: %v", err)
	}
	if cfg.listen != defaultListenAddress {
		t.Fatalf("listen = %q, want %q", cfg.listen, defaultListenAddress)
	}
	if cfg.maxActive != defaultMaxActive {
		t.Fatalf("maxActive = %d, want %d", cfg.maxActive, defaultMaxActive)
	}
	if cfg.sqliteSync != store.SyncFull {
		t.Fatalf("sqliteSync = %q, want %q", cfg.sqliteSync, store.SyncFull)
	}
	if !filepath.IsAbs(cfg.dataDir) || filepath.Base(cfg.dataDir) != "agent-workspace" {
		t.Fatalf("unexpected default dataDir %q", cfg.dataDir)
	}
	if cfg.webDir != "" || cfg.devOrigin != "" || len(cfg.providerPaths) != 0 {
		t.Fatalf("unexpected non-empty optional defaults: %+v", cfg)
	}
}

func TestParseConfigValidOverridesAndHelp(t *testing.T) {
	var helpOut bytes.Buffer
	if _, err := parseConfig([]string{"--help"}, &helpOut); !errors.Is(err, flag.ErrHelp) {
		t.Fatalf("expected ErrHelp, got %v", err)
	}
	help := helpOut.String()
	for _, required := range []string{"--listen", "--data-dir", "--web-dir", "--dev-origin", "--max-active", "--sqlite-sync", "--provider-path <id>=<path>"} {
		if !strings.Contains(help, required) {
			t.Fatalf("help missing %s: %s", required, help)
		}
	}

	tmp := t.TempDir()
	cfg, err := parseConfig([]string{
		"--listen", "127.0.0.1:0",
		"--data-dir", filepath.Join(tmp, "data"),
		"--web-dir", filepath.Join(tmp, "dist"),
		"--dev-origin", "http://localhost:5173",
		"--max-active", "8",
		"--sqlite-sync", "normal",
		"--provider-path", "pi=" + filepath.Join(tmp, "pi"),
		"--provider-path=codex=" + filepath.Join(tmp, "codex"),
		"--provider-path", "custom-agent=" + filepath.Join(tmp, "CLI v=2"),
	}, &bytes.Buffer{})
	if err != nil {
		t.Fatalf("valid overrides failed: %v", err)
	}
	if cfg.listen != "127.0.0.1:0" || cfg.maxActive != 8 || cfg.sqliteSync != store.SyncNormal {
		t.Fatalf("unexpected parsed config: %+v", cfg)
	}
	if !maps.Equal(cfg.providerPaths, map[string]string{"pi": filepath.Join(tmp, "pi"), "codex": filepath.Join(tmp, "codex"), "custom-agent": filepath.Join(tmp, "CLI v=2")}) {
		t.Fatalf("unexpected provider paths: %v", cfg.providerPaths)
	}
}

func TestRunPrintsHelpOnceWithoutStarting(t *testing.T) {
	for _, arg := range []string{"--help", "-h"} {
		t.Run(arg, func(t *testing.T) {
			dataDir := filepath.Join(t.TempDir(), "data")
			ctx, cancel := context.WithCancel(context.Background())
			cancel()
			var output bytes.Buffer
			if err := run(ctx, []string{"--data-dir", dataDir, arg}, &output); err != nil {
				t.Fatalf("help returned an error: %v", err)
			}
			if count := strings.Count(output.String(), "用法：workspace [选项]"); count != 1 {
				t.Fatalf("help printed %d usage headers, want 1:\n%s", count, &output)
			}
			if _, err := os.Stat(dataDir); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("help touched the data directory: %v", err)
			}
		})
	}
}

func TestParseConfigRejectsRemovedFlagsAndInvalidInputs(t *testing.T) {
	abs := t.TempDir()
	cases := []struct {
		name string
		args []string
	}{
		{"legacy enable-execution", []string{"--enable-execution"}},
		{"legacy enable-member-tools", []string{"--enable-member-tools"}},
		{"legacy extension", []string{"--pi-member-tools-extension", filepath.Join(abs, "ext.ts")}},
		{"legacy preview dispatch", []string{"--group-background-dispatch-preview", filepath.Join(abs, "p.json")}},
		{"positional arg", []string{"extra"}},
		{"non-loopback listen", []string{"--listen", "0.0.0.0:7310"}},
		{"implicit port zero rejected unless listen explicit", []string{"--listen", "bad-addr"}},
		{"max-active low", []string{"--max-active", "0"}},
		{"max-active high", []string{"--max-active", "9"}},
		{"invalid sqlite-sync", []string{"--sqlite-sync", "off"}},
		{"dev-origin https", []string{"--dev-origin", "https://127.0.0.1:5173"}},
		{"dev-origin path", []string{"--dev-origin", "http://127.0.0.1:5173/path"}},
		{"dev-origin non-loopback", []string{"--dev-origin", "http://10.0.0.1:5173"}},
		{"dev-origin zero port", []string{"--dev-origin", "http://localhost:0"}},
		{"removed pi-path", []string{"--pi-path", filepath.Join(abs, "pi")}},
		{"removed codex-path", []string{"--codex-path", filepath.Join(abs, "codex")}},
		{"missing assignment", []string{"--provider-path", abs}},
		{"missing provider", []string{"--provider-path", "=" + abs}},
		{"invalid provider", []string{"--provider-path", "bad/id=" + abs}},
		{"missing executable", []string{"--provider-path", "agent="}},
		{"relative executable", []string{"--provider-path", "agent=bin/agent"}},
		{"control character", []string{"--provider-path", "agent=" + abs + "\x00"}},
		{"duplicate provider", []string{"--provider-path", "agent=" + filepath.Join(abs, "a"), "--provider-path", "agent=" + filepath.Join(abs, "b")}},
		{"blank data-dir", []string{"--data-dir", "   "}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := parseConfig(tc.args, &bytes.Buffer{}); err == nil {
				t.Fatalf("expected error for %s (%v)", tc.name, tc.args)
			}
		})
	}
}
