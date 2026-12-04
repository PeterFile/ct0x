package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"sync/atomic"
	"syscall"
	"time"
)

const brokerPath = "/probe/broker/exec.sock"

const (
	workerStarting int32 = iota
	workerReady
	workerStopping
	workerExited
)

func serveAdmission(listener *net.UnixListener, state *atomic.Int32, allowed, denied *atomic.Int32) {
	for {
		peer, err := listener.AcceptUnix()
		if err != nil {
			return
		}
		_ = peer.SetDeadline(time.Now().Add(2 * time.Second))
		method, err := bufio.NewReader(io.LimitReader(peer, 32)).ReadString('\n')
		verdict := map[string]any{"allowed": false, "reason": "invalidAdmissionRequest"}
		if err == nil && method == "turn/start\n" {
			switch state.Load() {
			case workerReady:
				verdict = map[string]any{"allowed": true, "reason": "workerReady"}
				allowed.Add(1)
			case workerExited:
				verdict["reason"] = "workerExited"
				denied.Add(1)
			case workerStopping:
				verdict["reason"] = "workerStopping"
				denied.Add(1)
			default:
				verdict["reason"] = "workerNotReady"
				denied.Add(1)
			}
		}
		_ = json.NewEncoder(peer).Encode(verdict)
		_ = peer.Close()
	}
}

func main() {
	var err error
	switch {
	case len(os.Args) == 2 && os.Args[1] == "bridge":
		err = bridge()
	case len(os.Args) == 5 && os.Args[1] == "supervise":
		err = supervise(os.Args[2], os.Args[3], os.Args[4])
	default:
		err = errors.New("expected bridge or supervise STAGE SOURCES GOROOT")
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func bridge() error {
	peer, err := net.DialUnix("unix", nil, &net.UnixAddr{Name: brokerPath, Net: "unix"})
	if err != nil {
		return err
	}
	defer peer.Close()
	go func() {
		_, _ = io.Copy(peer, os.Stdin)
		_ = peer.CloseWrite()
	}()
	_, err = io.Copy(os.Stdout, peer)
	return err
}

func nativeCommand(role, stage, sources, goRoot, executable string) *exec.Cmd {
	fixture := filepath.Join(stage, "fixture")
	args := []string{
		"--unshare-user", "--unshare-ipc", "--unshare-pid", "--unshare-uts", "--unshare-net",
		"--die-with-parent", "--new-session", "--disable-userns", "--clearenv",
		"--setenv", "PATH", "/usr/bin:/bin", "--setenv", "LC_ALL", "C",
		"--ro-bind", "/usr", "/usr", "--symlink", "usr/bin", "/bin",
		"--symlink", "usr/lib", "/lib", "--symlink", "usr/lib64", "/lib64",
		"--dev", "/dev", "--proc", "/proc", "--dir", "/etc",
		"--ro-bind", "/etc/ld.so.cache", "/etc/ld.so.cache",
		"--ro-bind", filepath.Join(stage, "passwd"), "/etc/passwd",
		"--ro-bind", filepath.Join(stage, "group"), "/etc/group",
		"--ro-bind", filepath.Join(stage, "nsswitch.conf"), "/etc/nsswitch.conf",
		"--ro-bind", filepath.Join(stage, "codex"), "/opt/codex", "--ro-bind", goRoot, "/opt/go",
		"--ro-bind", filepath.Join(stage, "scope"), "/probe/scope",
	}
	if role == "worker" {
		args = append(args,
			"--bind", filepath.Join(fixture, "checkout"), "/probe/fixture/checkout",
			"--bind", filepath.Join(fixture, "worker"), "/probe/fixture/worker",
			"--bind", filepath.Join(fixture, "sibling"), "/probe/fixture/sibling",
			"--setenv", "HOME", "/probe/fixture/worker",
			"--setenv", "CODEX_HOME", "/probe/fixture/worker/profile",
			"--setenv", "TMPDIR", "/probe/fixture/worker/tmp",
			"--setenv", "SHELL", "/bin/bash",
			"--setenv", "RUST_LOG", "codex_exec_server=debug",
			"--chdir", "/probe/fixture/checkout", "--",
			"/probe/scope", "worker", "0", "/opt/codex/bin/codex", "exec-server", "--listen", "stdio")
	} else {
		args = append(args,
			"--bind", fixture, "/probe/fixture",
			"--ro-bind", filepath.Join(fixture, "synthetic-host", "auth.json"), "/probe/fixture/control/profile/auth.json",
			"--ro-bind", filepath.Join(stage, "broker"), "/probe/broker",
			"--ro-bind", sources, "/probe/sources",
			"--ro-bind", executable, "/probe/bridge",
			"--setenv", "HOME", "/probe/fixture/launcher",
			"--setenv", "TMPDIR", "/probe/fixture/launcher",
			"--chdir", "/probe/fixture", "--",
			"/usr/bin/python3", "-I", "/probe/sources/probe.py", "/probe/fixture")
	}
	cmd := exec.Command("/usr/bin/bwrap", args...)
	cmd.Env = []string{"PATH=/usr/bin:/bin", "LC_ALL=C"}
	return cmd
}

func supervise(stage, sources, goRoot string) (result error) {
	executable, err := os.Executable()
	if err != nil {
		return err
	}
	fixture := filepath.Join(stage, "fixture")
	receipt := map[string]any{}
	defer func() {
		if result != nil {
			receipt["error"] = result.Error()
		}
		if data, err := json.MarshalIndent(receipt, "", "  "); err == nil {
			_ = os.WriteFile(filepath.Join(fixture, "supervisor.json"), data, 0600)
		}
	}()

	lockPath := filepath.Join(stage, "workspace.lock")
	lock, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return err
	}
	defer lock.Close()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return err
	}
	receipt["lock_held_at_start"] = lockHeld(lockPath)

	for _, name := range []string{"pid", "net"} {
		link, err := os.Readlink("/proc/self/ns/" + name)
		if err != nil {
			return err
		}
		receipt["host_"+name+"_namespace"] = link
	}

	addr := &net.UnixAddr{Name: filepath.Join(stage, "broker", "exec.sock"), Net: "unix"}
	broker, err := net.ListenUnix("unix", addr)
	if err != nil {
		return err
	}
	defer broker.Close()
	if err := os.Chmod(addr.Name, 0600); err != nil {
		return err
	}
	admissionAddr := &net.UnixAddr{Name: filepath.Join(stage, "broker", "admit.sock"), Net: "unix"}
	admission, err := net.ListenUnix("unix", admissionAddr)
	if err != nil {
		return err
	}
	defer admission.Close()
	if err := os.Chmod(admissionAddr.Name, 0600); err != nil {
		return err
	}
	var workerState, admitted, denied atomic.Int32
	go serveAdmission(admission, &workerState, &admitted, &denied)

	fds, err := syscall.Socketpair(syscall.AF_UNIX, syscall.SOCK_STREAM|syscall.SOCK_CLOEXEC, 0)
	if err != nil {
		return err
	}
	workerDescriptor := os.NewFile(uintptr(fds[0]), "worker stdio")
	hostDescriptor := os.NewFile(uintptr(fds[1]), "supervisor end")
	defer workerDescriptor.Close()
	rawLink, err := net.FileConn(hostDescriptor)
	_ = hostDescriptor.Close()
	if err != nil {
		return err
	}
	link := rawLink.(*net.UnixConn)
	defer link.Close()

	stderr, err := os.Create(filepath.Join(fixture, "worker.stderr.log"))
	if err != nil {
		return err
	}
	defer stderr.Close()
	worker := nativeCommand("worker", stage, sources, goRoot, executable)
	worker.Stdin, worker.Stdout, worker.Stderr = workerDescriptor, workerDescriptor, stderr
	if err := worker.Start(); err != nil {
		return err
	}
	_ = workerDescriptor.Close()
	workerDone := make(chan error, 1)
	go func() {
		err := worker.Wait()
		workerState.Store(workerExited)
		workerDone <- err
	}()
	receipt["worker_supervisor_pid"] = worker.Process.Pid

	accepted := make(chan struct{})
	go func() {
		peer, err := broker.AcceptUnix()
		if err != nil {
			return
		}
		defer peer.Close()
		_ = broker.Close()
		workerState.CompareAndSwap(workerStarting, workerReady)
		close(accepted)
		go func() {
			_, _ = io.Copy(link, peer)
			_ = link.CloseWrite()
		}()
		_, _ = io.Copy(peer, link)
		_ = peer.CloseWrite()
	}()

	control := nativeCommand("control", stage, sources, goRoot, executable)
	control.Stdout, control.Stderr = os.Stdout, os.Stderr
	if err := control.Start(); err != nil {
		_ = worker.Process.Kill()
		<-workerDone
		return err
	}
	receipt["control_supervisor_pid"] = control.Process.Pid
	controlDone := make(chan error, 1)
	go func() { controlDone <- control.Wait() }()

	tick := time.NewTicker(25 * time.Millisecond)
	defer tick.Stop()
	deadline := time.NewTimer(220 * time.Second)
	defer deadline.Stop()
	stopRequested := false
	var controlErr, workerErr error
	for controlDone != nil || workerDone != nil {
		select {
		case controlErr = <-controlDone:
			controlDone = nil
			receipt["control_reaped"] = true
			_ = link.CloseWrite()
		case workerErr = <-workerDone:
			workerDone = nil
			receipt["worker_reaped"] = true
			receipt["worker_exit"] = worker.ProcessState.ExitCode()
			receipt["lock_held_after_worker_exit"] = lockHeld(lockPath)
			if stopRequested {
				err := os.WriteFile(filepath.Join(fixture, "worker-stopped.json"), []byte("true\n"), 0600)
				if err != nil {
					result = err
				}
			}
		case <-tick.C:
			if !stopRequested {
				if _, err := os.Stat(filepath.Join(fixture, "stop-worker")); err == nil {
					stopRequested = true
					if !workerState.CompareAndSwap(workerReady, workerStopping) {
						workerState.CompareAndSwap(workerStarting, workerStopping)
					}
					receipt["lock_held_at_worker_stop"] = lockHeld(lockPath)
					_ = link.CloseWrite()
				}
			}
		case <-deadline.C:
			if controlDone != nil {
				_ = control.Process.Kill()
			}
			if workerDone != nil {
				_ = worker.Process.Kill()
			}
			result = errors.New("native prototype exceeded process deadline")
		}
	}
	select {
	case <-accepted:
		receipt["broker_connections"] = 1
	default:
		receipt["broker_connections"] = 0
	}
	receipt["guarded_turns_admitted"] = admitted.Load()
	receipt["guarded_turns_denied"] = denied.Load()
	receipt["lock_held_after_both_reaped"] = lockHeld(lockPath)
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_UN); err != nil {
		return errors.Join(result, controlErr, workerErr, err)
	}
	receipt["lock_available_after_release"] = !lockHeld(lockPath)
	return errors.Join(result, controlErr, workerErr)
}

func lockHeld(path string) bool {
	contender, err := os.OpenFile(path, os.O_RDWR, 0600)
	if err != nil {
		return false
	}
	defer contender.Close()
	err = syscall.Flock(int(contender.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
	return errors.Is(err, syscall.EWOULDBLOCK)
}
