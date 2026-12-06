package localsandbox

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func TestLinuxSandboxScopeAndDrain(t *testing.T) {
	requireLinuxSandbox(t)
	t.Setenv("AW_HOST_CREDENTIAL_FIXTURE", "only in the host environment")
	t.Setenv("SSH_AUTH_SOCK", "/synthetic/host/auth.sock")

	root := t.TempDir()
	work := filepath.Join(root, "project")
	input := filepath.Join(root, "approved-input")
	sibling := filepath.Join(root, "sibling")
	host := filepath.Join(root, "synthetic-home")
	private := filepath.Join(root, "private")
	for _, path := range []string{work, input, sibling, filepath.Join(host, ".ssh"), private} {
		if err := os.MkdirAll(path, 0700); err != nil {
			t.Fatal(err)
		}
	}
	files := map[string]string{
		filepath.Join(work, ".git"):       "gitdir: synthetic worktree registration",
		filepath.Join(work, "go.mod"):     "module fixture\n\ngo 1.23\n",
		filepath.Join(work, "fixture.go"): "package fixture\nfunc Result() int { return 17 }\n",
		filepath.Join(input, "data"):      "approved input",
		filepath.Join(sibling, "data"):    "separate project",
		filepath.Join(host, ".ssh", "id"): "synthetic credential sentinel",
		filepath.Join(host, "auth.json"):  "synthetic provider credential",
	}
	for path, contents := range files {
		if err := os.WriteFile(path, []byte(contents), 0600); err != nil {
			t.Fatal(err)
		}
	}
	hostSocket, err := net.ListenUnix("unix", &net.UnixAddr{Name: filepath.Join(input, "fixture.sock"), Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	defer hostSocket.Close()
	peer, err := net.DialUnix("unix", nil, hostSocket.Addr().(*net.UnixAddr))
	if err != nil {
		t.Fatal(err)
	}
	namedStream, err := peer.File()
	_ = peer.Close()
	if err != nil {
		t.Fatal(err)
	}
	err = checkWorkerStdioSocket(int(namedStream.Fd()))
	_ = namedStream.Close()
	if err == nil {
		t.Fatal("named peer was accepted as an anonymous standard stream")
	}
	goRoot, err := filepath.EvalSymlinks(runtime.GOROOT())
	if err != nil {
		t.Fatal(err)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	spec := Spec{
		WorkingDir:     work,
		ReadOnlyRoots:  []string{input},
		WritableRoots:  []string{work},
		ReadOnlyFiles:  []string{filepath.Join(work, ".git")},
		PrivateDir:     private,
		ProtectedPaths: []string{host},
		ToolchainRoots: []string{goRoot},
	}
	env := "-test.run=^TestLinuxSandboxPayload$"
	args := []string{env, "--", work, input, sibling, host, private, goRoot}
	t.Run("reject-read-only-parent-of-real-git-common", func(t *testing.T) {
		common := filepath.Join(input, "source", ".git")
		if err := os.MkdirAll(common, 0700); err != nil {
			t.Fatal(err)
		}
		withGit := spec
		withGit.WorktreeGit = &WorktreeGitView{CommonDir: common}
		if _, err := Command(exe, args, withGit); err == nil || !strings.Contains(err.Error(), "与保护路径重叠") {
			t.Fatalf("read grant exposing the source Git common directory was accepted: %v", err)
		}
	})
	t.Run("withdraw-before-permit", func(t *testing.T) {
		cmd, a := startSandbox(t, exe, args, spec, nil)
		if err := a.Close(); err != nil {
			t.Fatal(err)
		}
		if err := cmd.Wait(); err == nil {
			t.Fatal("payload ran after permit was withdrawn")
		}
		if _, err := os.Stat(filepath.Join(work, "started")); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("payload modified work before permit: %v", err)
		}
	})
	t.Run("reject-permit-after-drain", func(t *testing.T) {
		cmd, a := startSandbox(t, exe, args, spec, nil)
		assertAlive(t, a, true)
		if err := a.Stop(); err != nil {
			t.Fatal(err)
		}
		ended, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := a.Drained(ended); err != nil {
			t.Fatal(err)
		}
		assertAlive(t, a, false)
		if err := a.Permit(); !errors.Is(err, ErrUnavailable) {
			t.Fatalf("permit accepted an exited namespace: %v", err)
		}
		if err := cmd.Wait(); err == nil {
			t.Fatal("stopped launch returned a successful wait")
		}
		if _, err := os.Stat(filepath.Join(work, "started")); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("payload modified work before permit: %v", err)
		}
	})
	t.Run("authorize-and-reap", func(t *testing.T) {
		cmd, a := startSandbox(t, exe, args, spec, nil)
		early, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
		defer cancel()
		if err := a.Drained(early); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("namespace unexpectedly drained before permit: %v", err)
		}

		if err := a.Permit(); err != nil {
			t.Fatal(err)
		}
		if err := cmd.Wait(); err != nil {
			t.Fatal(err)
		}

		if err := a.Stop(); err != nil {
			t.Fatal(err)
		}
		ended, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := a.Drained(ended); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(filepath.Join(work, "started")); err != nil {
			t.Fatal(err)
		}
		for path, want := range files {
			contents, err := os.ReadFile(path)
			if err != nil || string(contents) != want {
				t.Errorf("fixture changed: %s %q %v", path, contents, err)
			}
		}
	})
	t.Run("inherited-stdio", func(t *testing.T) {
		fds, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_STREAM|unix.SOCK_CLOEXEC, 0)
		if err != nil {
			t.Fatal(err)
		}
		worker := os.NewFile(uintptr(fds[0]), "test-worker-stdio")
		defer worker.Close()
		control := os.NewFile(uintptr(fds[1]), "test-control-stdio")
		conn, err := net.FileConn(control)
		_ = control.Close()
		if err != nil {
			t.Fatal(err)
		}
		peer := conn.(*net.UnixConn)
		defer peer.Close()
		cmd, a := startSandbox(t, "/bin/cat", nil, spec, worker)
		if err := a.Permit(); err != nil {
			t.Fatal(err)
		}
		if err := peer.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
			t.Fatal(err)
		}
		const marker = "inherited stream canary"
		if _, err := io.WriteString(peer, marker); err != nil {
			t.Fatal(err)
		}
		if err := peer.CloseWrite(); err != nil {
			t.Fatal(err)
		}
		got := make([]byte, len(marker))
		if _, err := io.ReadFull(peer, got); err != nil || string(got) != marker {
			t.Fatalf("worker stdio returned %q, %v", got, err)
		}
		if err := cmd.Wait(); err != nil {
			t.Fatal(err)
		}
		ended, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := a.Drained(ended); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("stop-live-namespace", func(t *testing.T) {
		cmd, a := startSandbox(t, "/bin/sh", []string{"-ec", "sleep 30 & touch stop-ready; wait"}, spec, nil)
		if err := a.Permit(); err != nil {
			t.Fatal(err)
		}
		deadline := time.Now().Add(5 * time.Second)
		for {
			if _, err := os.Stat(filepath.Join(work, "stop-ready")); err == nil {
				break
			}
			if time.Now().After(deadline) {
				t.Fatal("payload did not start its background command")
			}
			time.Sleep(10 * time.Millisecond)
		}
		assertAlive(t, a, true)
		live, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
		defer cancel()
		if err := a.Drained(live); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("running namespace reported as drained: %v", err)
		}
		if err := a.Stop(); err != nil {
			t.Fatal(err)
		}
		ended, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := a.Drained(ended); err != nil {
			t.Fatal(err)
		}
		assertAlive(t, a, false)
		if err := cmd.Wait(); err == nil {
			t.Fatal("stopped payload returned a successful wait")
		}
	})
}

func assertAlive(t *testing.T, a *Attestation, want bool) {
	t.Helper()
	if got, err := a.Alive(); got != want || err != nil {
		t.Fatalf("namespace alive = %t, %v, want %t", got, err, want)
	}
}

func TestLinuxSandboxPayload(t *testing.T) {
	args := flag.Args()
	if len(args) != 6 {
		t.Skip("runs only as a test sandbox payload")
	}
	work, input, sibling, host, private, goRoot := args[0], args[1], args[2], args[3], args[4], args[5]
	if cwd, err := os.Getwd(); err != nil || cwd != work {
		t.Fatalf("cwd = %q, %v", cwd, err)
	}
	for _, key := range []string{"AW_HOST_CREDENTIAL_FIXTURE", "SSH_AUTH_SOCK"} {
		if _, present := os.LookupEnv(key); present {
			t.Errorf("host environment variable %s is visible", key)
		}
	}
	if os.Getenv("HOME") != private || os.Getenv("TMPDIR") != tmpPath {
		t.Fatal("payload received the wrong private environment")
	}
	if err := os.WriteFile(filepath.Join(work, "started"), []byte("ran after permit"), 0600); err != nil {
		t.Fatal(err)
	}
	if contents, err := os.ReadFile(filepath.Join(input, "data")); err != nil || string(contents) != "approved input" {
		t.Fatalf("read-only input = %q, %v", contents, err)
	}
	if err := os.WriteFile(filepath.Join(input, "data"), []byte("denied"), 0600); !errors.Is(err, unix.EACCES) && !errors.Is(err, unix.EROFS) {
		t.Fatalf("read-only write returned %v", err)
	}
	marker := filepath.Join(work, ".git")
	if contents, err := os.ReadFile(marker); err != nil || string(contents) != "gitdir: synthetic worktree registration" {
		t.Fatalf("protected worktree registration = %q, %v", contents, err)
	}
	if err := os.WriteFile(marker, []byte("changed"), 0600); !errors.Is(err, unix.EROFS) && !errors.Is(err, unix.EACCES) {
		t.Fatalf("protected worktree registration write returned %v", err)
	}
	if err := os.Remove(marker); !errors.Is(err, unix.EBUSY) && !errors.Is(err, unix.EROFS) && !errors.Is(err, unix.EACCES) {
		t.Fatalf("protected worktree registration remove returned %v", err)
	}
	for _, path := range []string{filepath.Join(host, ".ssh", "id"), filepath.Join(host, "auth.json")} {
		if _, err := os.ReadFile(path); !notAccessible(err) {
			t.Errorf("host read returned %v: %s", err, path)
		}
		if err := os.WriteFile(path, []byte("denied"), 0600); !notAccessible(err) {
			t.Errorf("host write returned %v: %s", err, path)
		}
	}
	if err := os.WriteFile(filepath.Join(sibling, "data"), []byte("denied"), 0600); !notAccessible(err) {
		t.Errorf("sibling write returned %v", err)
	}
	checkUnixIPC(t, filepath.Join(input, "fixture.sock"))
	if err := os.WriteFile(filepath.Join(private, "build-cache-marker"), []byte("private build scratch"), 0600); err != nil {
		t.Fatal(err)
	}
	script := `cat > fixture_test.go <<'END'
package fixture
import "testing"
func TestFixture(t *testing.T) {
	if Result() != 17 { t.Fatal("unexpected value") }
}
END
GOTOOLCHAIN=local GOPROXY=off "$1/bin/go" test ./...`
	cmd := exec.Command("/bin/sh", "-ec", script, "sandbox-fixture", goRoot)
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("shell and Go tests failed: %v\n%s", err, output)
	}
	if err := exec.Command("/bin/sleep", "30").Start(); err != nil {
		t.Fatal(err)
	}
}

func checkUnixIPC(t *testing.T, path string) {
	t.Helper()
	st, err := os.Stat(path)
	if err != nil || st.Mode()&os.ModeSocket == 0 {
		t.Fatalf("expected a visible Unix socket: %v", err)
	}
	conn, err := net.DialUnix("unix", nil, &net.UnixAddr{Name: path, Net: "unix"})
	if conn != nil {
		_ = conn.Close()
	}
	if !errors.Is(err, unix.EPERM) && !errors.Is(err, unix.EACCES) {
		t.Fatalf("protected Unix socket connection returned %v", err)
	}

	for _, kind := range []int{unix.SOCK_STREAM, unix.SOCK_SEQPACKET} {
		fds, err := unix.Socketpair(unix.AF_UNIX, kind|unix.SOCK_CLOEXEC, 0)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := unix.Write(fds[0], []byte("peer")); err != nil {
			t.Fatal(err)
		}
		var got [4]byte
		n, err := unix.Read(fds[1], got[:])
		_ = unix.Close(fds[0])
		_ = unix.Close(fds[1])
		if err != nil {
			t.Fatal(err)
		}
		if string(got[:n]) != "peer" {
			t.Fatalf("anonymous Unix socketpair returned %q", got[:n])
		}
	}

	tcp, err := unix.Socket(unix.AF_INET, unix.SOCK_STREAM|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer unix.Close(tcp)
	loopback := &unix.SockaddrInet4{Addr: [4]byte{127, 0, 0, 1}}
	if err := unix.Bind(tcp, loopback); !errors.Is(err, unix.EACCES) {
		t.Fatalf("existing sandbox TCP bind policy changed: %v", err)
	}
}

func notAccessible(err error) bool {
	return errors.Is(err, unix.EACCES) || errors.Is(err, unix.EPERM) || errors.Is(err, unix.ENOENT)
}

func startSandbox(t *testing.T, path string, args []string, spec Spec, stream *os.File) (*exec.Cmd, *Attestation) {
	t.Helper()
	cmd, err := Command(path, args, spec)
	if err != nil {
		t.Fatal(err)
	}
	return startSandboxCommand(t, cmd, stream)
}

func startSandboxCommand(t *testing.T, cmd *exec.Cmd, stream *os.File) (*exec.Cmd, *Attestation) {
	t.Helper()
	a, err := Attach(cmd)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = a.Close() })
	cmd.Stdout = os.Stdout
	if stream != nil {
		cmd.Stdin, cmd.Stdout = stream, stream
	}
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = a.Stop()
		_ = cmd.Process.Kill()
	})
	ready, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	receipt, err := a.Ready(ready)
	if err != nil {
		_ = cmd.Wait()
		t.Fatal(err)
	}
	t.Logf("namespace PID %d pid:%d net:%d Landlock ABI %d", receipt.PID, receipt.PIDNamespace, receipt.NetworkNamespace, receipt.LandlockABI)
	return cmd, a
}

func requireLinuxSandbox(t *testing.T) {
	t.Helper()
	_, bwrap := os.Stat(bwrapPath)
	abi, _, errno := unix.Syscall(unix.SYS_LANDLOCK_CREATE_RULESET, 0, 0, unix.LANDLOCK_CREATE_RULESET_VERSION)
	if bwrap == nil && errno == 0 && abi >= minimumLandlockABI {
		return
	}
	detail := fmt.Sprintf("requires %s and Landlock ABI %d, found ABI %d (%v, %v)", bwrapPath, minimumLandlockABI, abi, bwrap, errno)
	if strings.TrimSpace(os.Getenv("AW_REQUIRE_LINUX_SANDBOX")) == "1" {
		t.Fatal(detail)
	}
	t.Skip(detail)
}

func TestLinuxSandboxIsolatedCompanion(t *testing.T) {
	requireLinuxSandbox(t)
	root := t.TempDir()
	work, private, tools := filepath.Join(root, "project"), filepath.Join(root, "private"), filepath.Join(root, "tools")
	for _, dir := range []string{work, private, tools} {
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	program := filepath.Join(tools, "companion")
	neighbor := filepath.Join(tools, "neighbor")
	if err := os.WriteFile(program, []byte("#!/bin/sh\nprintf 'companion ready'\n"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(neighbor, []byte("ungranted fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	spec := Spec{
		WorkingDir: work, PrivateDir: private, WritableRoots: []string{work},
		AuxiliaryExecutables: []string{program}, IsolateCompanion: true,
	}
	for name, change := range map[string]func(*Spec){
		"protected": func(spec *Spec) { spec.ProtectedPaths = []string{tools} },
		"workspace": func(spec *Spec) { spec.WritableRoots = []string{work, tools} },
		"private":   func(spec *Spec) { spec.PrivateDir = tools },
	} {
		t.Run(name, func(t *testing.T) {
			invalid := spec
			change(&invalid)
			if _, err := Command(exe, nil, invalid); err == nil {
				t.Fatal("overlapping auxiliary executable was accepted")
			}
		})
	}
	cmd, attestation := startSandbox(t, exe, []string{"-test.run=^TestLinuxSandboxCompanionPayload$", "--", program, neighbor}, spec, nil)
	if err := attestation.Permit(); err != nil {
		t.Fatal(err)
	}
	if err := cmd.Wait(); err != nil {
		t.Fatal(err)
	}
	ended, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := attestation.Drained(ended); err != nil {
		t.Fatal(err)
	}
}

func TestLinuxSandboxCompanionPayload(t *testing.T) {
	args := flag.Args()
	if len(args) != 2 {
		t.Skip("runs only as a test sandbox payload")
	}
	program, neighbor := args[0], args[1]
	if output, err := exec.Command(program).CombinedOutput(); err != nil || string(output) != "companion ready" {
		t.Fatalf("auxiliary executable returned %q: %v", output, err)
	}
	if err := os.WriteFile(program, []byte("denied"), 0600); !errors.Is(err, unix.EACCES) && !errors.Is(err, unix.EROFS) {
		t.Errorf("auxiliary executable write returned %v", err)
	}
	if _, err := os.ReadFile(neighbor); !notAccessible(err) {
		t.Errorf("ungranted neighboring file read returned %v", err)
	}
	for _, call := range []struct {
		number, firstArg uintptr
	}{
		{unix.SYS_PTRACE, unix.PTRACE_GETEVENTMSG}, {unix.SYS_PROCESS_VM_READV, 0},
		{unix.SYS_PROCESS_VM_WRITEV, 0}, {unix.SYS_PIDFD_GETFD, 0},
	} {
		if _, _, errno := unix.Syscall6(call.number, call.firstArg, 0, 0, 0, 0, 0); errno != unix.EPERM {
			t.Errorf("process access syscall %d returned %v", call.number, errno)
		}
	}
}

func TestLinuxLandlockDenyVisiblePaths(t *testing.T) {
	requireLinuxSandbox(t)
	root := t.TempDir()
	work := filepath.Join(root, "approved")
	input := filepath.Join(root, "readonly")
	scratch := filepath.Join(root, "scratch")
	sibling := filepath.Join(root, "separate-project")
	ssh := filepath.Join(root, "synthetic-home", ".ssh")
	for _, dir := range []string{work, input, scratch, sibling, ssh} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "sentinel"), []byte("synthetic"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	program, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(program, "-test.run=^TestLinuxLandlockProbe$", "--", root)
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("Landlock visible-path canary failed: %v\n%s", err, output)
	}
}

func TestLinuxLandlockProbe(t *testing.T) {
	args := flag.Args()
	if len(args) != 1 {
		t.Skip("runs only as a test Landlock payload")
	}
	root := args[0]
	work := filepath.Join(root, "approved")
	input := filepath.Join(root, "readonly")
	scratch := filepath.Join(root, "scratch")
	sibling := filepath.Join(root, "separate-project", "sentinel")
	fixture := filepath.Join(root, "synthetic-home", ".ssh", "sentinel")
	program, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	executable, err := identify(program, false)
	if err != nil {
		t.Fatal(err)
	}
	writable, err := identify(work, true)
	if err != nil {
		t.Fatal(err)
	}
	writable.Write = true
	readable, err := identify(input, true)
	if err != nil {
		t.Fatal(err)
	}
	runtime.LockOSThread()
	if _, err := installLandlock(launchPlan{Executable: executable, Roots: []bindRoot{writable, readable}, Scratch: scratch}); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{sibling, fixture} {
		if _, err := unix.Open(path, unix.O_RDONLY|unix.O_CLOEXEC, 0); !errors.Is(err, unix.EACCES) {
			t.Errorf("ungranted read returned %v: %s", err, path)
		}
	}
	for _, path := range []string{sibling, fixture, filepath.Join(input, "sentinel")} {
		if _, err := unix.Open(path, unix.O_WRONLY|unix.O_CLOEXEC, 0); !errors.Is(err, unix.EACCES) {
			t.Errorf("ungranted write returned %v: %s", err, path)
		}
	}
	fd, err := unix.Open(filepath.Join(work, "sentinel"), unix.O_WRONLY|unix.O_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	_ = unix.Close(fd)
}
