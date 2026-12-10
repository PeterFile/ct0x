package localsandbox

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func TestLinuxPrivateLoopbackScope(t *testing.T) {
	requireLinuxSandbox(t)
	abi, _, errno := unix.Syscall(unix.SYS_LANDLOCK_CREATE_RULESET, 0, 0, unix.LANDLOCK_CREATE_RULESET_VERSION)
	if errno != 0 || abi < 6 {
		if os.Getenv("AW_REQUIRE_LINUX_SANDBOX") == "1" {
			t.Fatalf("private loopback requires Landlock ABI 6, got %d: %v", abi, errno)
		}
		t.Skip("private loopback requires Landlock ABI 6")
	}
	t.Setenv("AW_PRIVATE_LOOPBACK_HOST_CANARY", "host credential fixture")
	root, err := os.MkdirTemp("/tmp", "aw-private-loopback.")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(root) })
	work := filepath.Join(root, "work")
	profile := filepath.Join(root, "profile")
	project := filepath.Join(root, "unrelated-project")
	credentials := filepath.Join(root, "synthetic-home", ".ssh")
	for _, path := range []string{work, profile, project, credentials} {
		if err := os.MkdirAll(path, 0700); err != nil {
			t.Fatal(err)
		}
	}
	sibling := filepath.Join(project, "unrelated.txt")
	credential := filepath.Join(credentials, "account-fixture")
	for _, path := range []string{sibling, credential} {
		if err := os.WriteFile(path, []byte("untouched synthetic fixture"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	socket := filepath.Join(root, "synthetic-model.sock")
	broker, err := net.ListenUnix("unix", &net.UnixAddr{Name: socket, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	defer broker.Close()
	if err := os.Chmod(socket, 0600); err != nil {
		t.Fatal(err)
	}
	hostTCP, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer hostTCP.Close()
	addr := hostTCP.Addr().(*net.TCPAddr)
	port := uint16(31843)
	if addr.Port == int(port) {
		port++
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	hostPID := os.Getpid()
	if hostPID <= 64 {
		t.Fatalf("test requires a host process ID greater than the private fixture's process range, got %d", hostPID)
	}
	hostProc := fmt.Sprintf("/proc/%d/cmdline", hostPID)
	cmd, err := CommandWithPrivateLoopback(exe,
		[]string{"-test.run=^TestLinuxPrivateLoopbackPayload$", "--", hostProc, credential, sibling, addr.String()},
		Spec{WorkingDir: work, PrivateDir: profile, WritableRoots: []string{work}},
		PrivateLoopback{Socket: socket, Port: port})
	if err != nil {
		t.Fatal(err)
	}
	cmd, attestation := startSandboxCommand(t, cmd, nil)
	if err := attestation.PermitWithEnvironment([]string{"AW_PRIVATE_LOOPBACK_RUN_CANARY=synthetic run credential"}); err != nil {
		t.Fatal(err)
	}
	if err := cmd.Wait(); err != nil {
		t.Fatal(err)
	}
	ended, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if err := attestation.Drained(ended); err != nil {
		t.Fatal(err)
	}
	if files, err := os.ReadDir(profile); err != nil || len(files) != 0 {
		t.Fatalf("sandbox profile retained startup data: %v, %v", files, err)
	}
	for _, path := range []string{sibling, credential} {
		got, err := os.ReadFile(path)
		if err != nil || string(got) != "untouched synthetic fixture" {
			t.Fatalf("host fixture changed: %q %v", got, err)
		}
	}

	t.Run("tunnel", func(t *testing.T) {
		tunnelSocket := filepath.Join(root, "tunnel.sock")
		tunnelBroker, err := net.ListenUnix("unix", &net.UnixAddr{Name: tunnelSocket, Net: "unix"})
		if err != nil {
			t.Fatal(err)
		}
		defer tunnelBroker.Close()
		if err := os.Chmod(tunnelSocket, 0600); err != nil {
			t.Fatal(err)
		}
		caFile := filepath.Join(root, "public-ca.pem")
		if err := os.WriteFile(caFile, []byte("SYNTHETIC-PUBLIC-EGRESS-CA\n"), 0400); err != nil {
			t.Fatal(err)
		}
		tunnelEnv := filepath.Join(profile, "tunnel-env.json")
		if err := os.WriteFile(tunnelEnv, []byte(`[]`), 0400); err != nil {
			t.Fatal(err)
		}
		serverErr := make(chan error, 1)
		go func() {
			conn, err := tunnelBroker.Accept()
			if err != nil {
				serverErr <- err
				return
			}
			defer conn.Close()
			got, err := io.ReadAll(conn)
			if err != nil {
				serverErr <- err
				return
			}
			if string(got) != "ping-via-tunnel\n" {
				serverErr <- fmt.Errorf("unexpected tunnel request %q", got)
				return
			}
			if _, err := io.WriteString(conn, "pong-via-tunnel\n"); err != nil {
				serverErr <- err
				return
			}
			serverErr <- nil
		}()

		tunnelPort := port + 1
		if addr.Port == int(tunnelPort) {
			tunnelPort++
		}
		tunnelCmd, err := CommandWithPrivateLoopback(exe,
			[]string{"-test.run=^TestLinuxPrivateLoopbackTunnelPayload$", "--", fmt.Sprintf("127.0.0.1:%d", tunnelPort)},
			Spec{WorkingDir: work, PrivateDir: profile, WritableRoots: []string{work}},
			PrivateLoopback{Socket: tunnelSocket, Port: tunnelPort, EnvFile: tunnelEnv, Tunnel: true, CAFile: caFile})
		if err != nil {
			t.Fatal(err)
		}
		tunnelCmd, tunnelAttest := startSandboxCommand(t, tunnelCmd, nil)
		if err := tunnelAttest.Permit(); err != nil {
			t.Fatal(err)
		}
		if err := tunnelCmd.Wait(); err != nil {
			t.Fatal(err)
		}
		tunnelEnded, tunnelCancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer tunnelCancel()
		if err := tunnelAttest.Drained(tunnelEnded); err != nil {
			t.Fatal(err)
		}
		if err := <-serverErr; err != nil {
			t.Fatal(err)
		}
	})
}

func TestLinuxPrivateLoopbackTunnelPayload(t *testing.T) {
	args := flag.Args()
	if len(args) != 1 {
		t.Skip("runs only as a private loopback tunnel payload")
	}
	ca, err := os.ReadFile("/.agent-workspace/public-egress-ca.pem")
	if err != nil || !bytes.Equal(ca, []byte("SYNTHETIC-PUBLIC-EGRESS-CA\n")) {
		t.Fatalf("public-egress-ca mismatch: %q %v", ca, err)
	}
	if err := os.WriteFile("/.agent-workspace/public-egress-ca.pem", []byte("tamper"), 0600); !errors.Is(err, syscall.EROFS) && !notAccessible(err) {
		t.Fatalf("public-egress-ca is writable: %v", err)
	}
	conn, err := net.DialTimeout("tcp4", args[0], 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if _, err := io.WriteString(conn, "ping-via-tunnel\n"); err != nil {
		t.Fatal(err)
	}
	tcpConn, ok := conn.(*net.TCPConn)
	if !ok {
		t.Fatalf("expected *net.TCPConn, got %T", conn)
	}
	if err := tcpConn.CloseWrite(); err != nil {
		t.Fatal(err)
	}
	reply, err := io.ReadAll(conn)
	if err != nil || string(reply) != "pong-via-tunnel\n" {
		t.Fatalf("tunnel reply = %q, err=%v", reply, err)
	}
}

func TestLinuxPrivateLoopbackPayload(t *testing.T) {
	args := flag.Args()
	if len(args) != 4 {
		t.Skip("runs only as a private loopback sandbox payload")
	}
	if _, present := os.LookupEnv("AW_PRIVATE_LOOPBACK_HOST_CANARY"); present {
		t.Fatal("host environment is visible")
	}
	if os.Getenv("AW_PRIVATE_LOOPBACK_RUN_CANARY") != "synthetic run credential" {
		t.Fatal("sandbox did not receive the permitted environment")
	}
	if data, err := os.ReadFile("/proc/self/maps"); err != nil || len(data) == 0 {
		t.Fatalf("private executable maps missing: %v", err)
	}
	var proc unix.Statfs_t
	if err := unix.Statfs("/proc", &proc); err != nil || proc.Type != unix.PROC_SUPER_MAGIC || proc.Flags&unix.ST_RDONLY == 0 {
		t.Fatalf("namespace procfs is not read-only: %v", err)
	}
	for _, path := range args[:3] {
		if _, err := os.ReadFile(path); !notAccessible(err) {
			t.Errorf("host-only resource is readable: %q %v", path, err)
		}
	}
	for _, path := range args[1:3] {
		if err := os.WriteFile(path, []byte("write fixture"), 0600); !notAccessible(err) {
			t.Errorf("host-only resource is writable: %q %v", path, err)
		}
	}
	for _, path := range []string{"/proc/kcore", "/proc/kmsg", "/proc/keys", "/proc/kallsyms"} {
		f, err := os.Open(path)
		if notAccessible(err) {
			continue
		}
		if err != nil {
			t.Errorf("unexpected sensitive proc result: %q %v", path, err)
			continue
		}
		var probe [1]byte
		n, err := f.Read(probe[:])
		_ = f.Close()
		if n != 0 || !errors.Is(err, io.EOF) {
			t.Errorf("sensitive proc entry returned data: %q %d %v", path, n, err)
		}
	}
	if conn, err := net.DialTimeout("tcp4", args[3], time.Second); !errors.Is(err, unix.ECONNREFUSED) {
		if conn != nil {
			_ = conn.Close()
		}
		t.Errorf("host TCP listener was not isolated: %v", err)
	}
	for _, test := range []struct{ family, kind, protocol int }{
		{unix.AF_PACKET, unix.SOCK_DGRAM, 0},
		{unix.AF_NETLINK, unix.SOCK_RAW, unix.NETLINK_ROUTE},
	} {
		fd, err := unix.Socket(test.family, test.kind, test.protocol)
		if !errors.Is(err, unix.EPERM) {
			if fd >= 0 {
				_ = unix.Close(fd)
			}
			t.Errorf("unapproved socket family %d returned %v", test.family, err)
		}
	}
	if _, _, err := unix.Syscall(unix.SYS_IO_URING_SETUP, 1, 0, 0); err != unix.EPERM {
		t.Errorf("io_uring returned %v", err)
	}
}
