//go:build darwin && cgo

package provider

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

func TestOpenCodeDarwin4TupleOwnership(t *testing.T) {
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	accepted := make(chan net.Conn, 1)
	go func() {
		conn, err := ln.Accept()
		if err == nil {
			accepted <- conn
		}
	}()

	client, err := net.DialTimeout("tcp4", ln.Addr().String(), 3*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	srvConn := <-accepted
	defer srvConn.Close()

	laddr := client.LocalAddr().(*net.TCPAddr)
	raddr := client.RemoteAddr().(*net.TCPAddr)
	matched, err := tcp4TupleBelongsToPID(os.Getpid(), laddr, raddr)
	if err != nil || !matched {
		t.Fatalf("self PID 4-tuple check failed: matched=%t err=%v", matched, err)
	}
	wrongMatched, _ := tcp4TupleBelongsToPID(1, laddr, raddr)
	if wrongMatched {
		t.Fatal("unrelated PID 1 falsely matched self listener 4-tuple")
	}
}

func TestOpenCodeProbeCancelStopsServerAndChild(t *testing.T) {
	requireProductionOfflineSandbox(t)
	root := canonicalPath(t.TempDir())
	work := filepath.Join(root, "work")
	if err := os.Mkdir(work, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, "opencode")
	if err := os.WriteFile(path, []byte("#!/bin/sh\n/bin/sleep 10 &\necho ready > started\nwait\n"), 0700); err != nil {
		t.Fatal(err)
	}
	binding := inspectExecutable("opencode", path)
	if binding == nil {
		t.Fatal("missing OpenCode fixture")
	}
	p := New("", "", root)
	defer p.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	go func() {
		if awaitFixture(ctx, work, "started") {
			cancel()
		}
	}()
	req := domain.RunRequest{CWD: work, ClaimToken: fixtureClaim}
	receipt, err := p.runOpenCodePlatform(ctx, binding.selection, binding, openCodeHostConfig{}, req, nil, &openCodeProbe{})
	if !errors.Is(err, context.Canceled) || receipt.Process.PID <= 1 {
		t.Fatalf("canceled probe = %+v, err = %v", receipt, err)
	}
	if state, err := p.Inspect(t.Context(), receipt.Process); err != nil || state != domain.ProcessAbsent {
		t.Fatalf("probe group = %s, err = %v", state, err)
	}
	if dirs, err := filepath.Glob(filepath.Join(root, "opencode-*")); err != nil || len(dirs) != 0 {
		t.Fatalf("leftover probe directories = %v, err = %v", dirs, err)
	}
}
