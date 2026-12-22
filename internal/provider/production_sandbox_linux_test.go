//go:build linux && (amd64 || arm64)

package provider

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"syscall"
	"testing"
	"time"
)

func TestProductionAdapterPolicyReadBoundary(t *testing.T) {
	if args := flag.Args(); len(args) == 4 {
		observePolicyReadBoundary(t, args[0], args[1], args[2], args[3])
		return
	}
	requireProductionOfflineSandbox(t)
	program, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	root, work := t.TempDir(), t.TempDir()
	private := filepath.Join(root, "private")
	if err := os.Mkdir(private, 0700); err != nil {
		t.Fatal(err)
	}
	visible := filepath.Join(root, "ungranted")
	unmounted := filepath.Join(root, "unmounted")
	allowed := filepath.Join(work, "granted")
	for _, path := range []string{visible, unmounted, allowed} {
		if err := os.WriteFile(path, []byte("synthetic fixture"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for _, variant := range []struct {
		name     string
		mount    bool
		wantExit int
	}{
		{name: "original", wantExit: 17},
		{name: "A"},
		{name: "B", mount: true},
	} {
		t.Run(variant.name, func(t *testing.T) {
			cmd, err := policySandboxCommand(adapterSandbox{root: root, profile: private, work: work, binary: program, writable: []string{work}})
			if err != nil {
				t.Fatal(err)
			}
			if variant.mount {
				cmd.Args = slices.Insert(cmd.Args, 1, "--ro-bind", visible, visible)
			}
			cmd.Args = append(cmd.Args, "-test.run=^TestProductionAdapterPolicyReadBoundary$", "--", variant.name, visible, unmounted, allowed)
			fence, err := attachPolicySandboxFence(cmd)
			if err != nil || fence == nil {
				t.Fatalf("attach sandbox fence: %v", err)
			}
			defer fence.close()
			var output bytes.Buffer
			cmd.Stdout, cmd.Stderr = &output, &output
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			if err := fence.armAndPermit(ctx, nil); err != nil {
				_ = cmd.Process.Kill()
				_ = cmd.Wait()
				t.Fatalf("sandbox start: %v\n%s", err, &output)
			}
			wait := cmd.Wait()
			exit := cmd.ProcessState.ExitCode()
			t.Logf("payload exit=%d, wait=%v\n%s", exit, wait, &output)
			if exit != variant.wantExit {
				t.Fatalf("payload exit=%d, want %d", exit, variant.wantExit)
			}
		})
	}
}

func observePolicyReadBoundary(t *testing.T, variant, visible, unmounted, allowed string) {
	t.Helper()
	if body, err := os.ReadFile(allowed); err != nil || string(body) != "synthetic fixture" {
		t.Fatalf("granted read failed: %v", err)
	}
	_, err := os.ReadFile(unmounted)
	var errno syscall.Errno
	_ = errors.As(err, &errno)
	fmt.Printf("unmounted read errno=%d (%v)\n", errno, err)
	if variant == "original" && errors.Is(err, syscall.ENOENT) {
		os.Exit(17)
	}
	if !errors.Is(err, syscall.ENOENT) {
		t.Fatalf("unmounted fixture returned %v, want ENOENT", err)
	}
	if variant == "B" {
		if _, err := os.Stat(visible); err != nil {
			t.Fatalf("ungranted fixture is not visible: %v", err)
		}
		_, err := os.ReadFile(visible)
		errno = 0
		_ = errors.As(err, &errno)
		fmt.Printf("visible ungranted read errno=%d (%v)\n", errno, err)
		if !errors.Is(err, syscall.EACCES) && !errors.Is(err, syscall.EPERM) {
			t.Fatalf("visible fixture returned %v, want EACCES or EPERM", err)
		}
	}
}
