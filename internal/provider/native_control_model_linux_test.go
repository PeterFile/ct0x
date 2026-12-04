package provider

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

func TestNativeCodexControlModelOnlyKernelBoundary(t *testing.T) {
	required := os.Getenv("AW_REQUIRE_LINUX_SANDBOX") == "1"
	if _, err := os.Stat("/usr/bin/bwrap"); err != nil {
		if required {
			t.Fatal(err)
		}
		t.Skip("bubblewrap is unavailable")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	root := nativeControlFixtureDir(t)
	executable := filepath.Join(root, "model-fixture")
	build := exec.CommandContext(ctx, "go", "build", "-o", executable, "./testdata/native_route_model")
	build.Env = append(os.Environ(), "CGO_ENABLED=0")
	if output, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build fixed static child: %v: %s", err, output)
	}
	spec := nativeModelControlFixture(t, root)
	sibling := filepath.Join(root, "outside")
	if err := os.WriteFile(sibling, []byte("synthetic-outside"), 0600); err != nil {
		t.Fatal(err)
	}
	var dials atomic.Int32
	egress, err := newScopedNativeModelEgressWithDial(ctx, root, nativeChatGPTOnly, func(_ context.Context, network, target string) (net.Conn, error) {
		dials.Add(1)
		if network != "tcp" || target != "chatgpt.com:443" {
			return nil, fmt.Errorf("unexpected destination: %s %s", network, target)
		}
		local, fixture := net.Pipe()
		go func() {
			defer fixture.Close()
			_ = fixture.SetDeadline(time.Now().Add(3 * time.Second))
			if line, err := bufio.NewReader(fixture).ReadString('\n'); err == nil && line == "request\n" {
				_, _ = io.WriteString(fixture, "fixture-model\n")
			}
		}()
		return local, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = egress.Close() })
	completed := 0
	for _, mode := range []string{"offline", "model"} {
		t.Run(mode, func(t *testing.T) {
			run := spec
			if mode == "model" {
				run.EgressSocket = egress.SocketPath
			}
			command, err := nativeCodexControlCommand(executable, []string{mode, spec.AuthPath, sibling}, run)
			if err != nil {
				t.Fatal(err)
			}
			var output bytes.Buffer
			command.Stdout, command.Stderr = &output, &output
			if err := command.Start(); err != nil {
				t.Fatal(err)
			}
			stop := context.AfterFunc(ctx, func() { _ = command.Process.Kill() })
			defer stop()
			err = command.Wait()
			if err != nil && !required && strings.Contains(output.String(), "bwrap:") &&
				strings.Contains(output.String(), "Operation not permitted") {
				t.Skipf("unprivileged namespace creation is unavailable: %s", output.String())
			}
			if err != nil || !strings.Contains(output.String(), "model-only-kernel-boundary=passed") {
				t.Fatalf("Linux model-only %s control: %v: %s", mode, err, output.String())
			}
			completed++
		})
	}
	if completed == 0 {
		t.Skip("unprivileged namespace creation is unavailable")
	}
	if dials.Load() != 1 {
		t.Fatalf("expected one ChatGPT tunnel and no other host dials; got %d", dials.Load())
	}
	if body, err := os.ReadFile(spec.AuthPath); err != nil || string(body) != "synthetic-auth" {
		t.Fatalf("synthetic auth changed: %v", err)
	}
}

func TestNativeCodexControlModelOnlyRejectsBroaderPlan(t *testing.T) {
	root := nativeControlFixtureDir(t)
	spec := nativeModelControlFixture(t, root)
	for _, test := range []struct {
		name  string
		setup func(*nativeCodexControlSpec)
	}{
		{"worker", func(s *nativeCodexControlSpec) { s.WorkerSocket = "/tmp/worker" }},
		{"mcp", func(s *nativeCodexControlSpec) { s.MCPSocket = "/tmp/mcp" }},
		{"coding-without-worker", func(s *nativeCodexControlSpec) { s.ModelOnly = false }},
	} {
		t.Run(test.name, func(t *testing.T) {
			run := spec
			test.setup(&run)
			if _, err := prepareNativeControlPlan("/usr/bin/true", run); !errors.Is(err, domain.Forbidden) {
				t.Fatalf("broader plan accepted: %v", err)
			}
		})
	}
	if err := os.WriteFile(filepath.Join(spec.ProjectDir, "project.txt"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := prepareNativeControlPlan("/usr/bin/true", spec); !errors.Is(err, domain.Forbidden) {
		t.Fatalf("nonempty model-only working directory accepted: %v", err)
	}
}

func nativeModelControlFixture(t *testing.T, root string) nativeCodexControlSpec {
	t.Helper()
	spec := nativeCodexControlSpec{
		Profile: filepath.Join(root, "profile"), ProjectDir: filepath.Join(root, "empty"), ModelOnly: true,
		AuthPath: filepath.Join(root, "source-auth"), ConfigPath: filepath.Join(root, "config.toml"),
		EnvironmentsPath: filepath.Join(root, "environments.toml"),
	}
	for _, dir := range []string{spec.Profile, spec.ProjectDir} {
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	for path, body := range map[string]string{
		spec.AuthPath: "synthetic-auth", spec.ConfigPath: "", spec.EnvironmentsPath: "default = \"none\"\ninclude_local = false\n",
	} {
		if err := os.WriteFile(path, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	return spec
}
