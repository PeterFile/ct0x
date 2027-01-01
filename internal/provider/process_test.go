package provider

import (
	"bufio"
	"fmt"
	"os/exec"
	"syscall"
	"testing"
	"time"
)

func TestParkProcessFencesInputAndChecksIdentity(t *testing.T) {
	cmd := exec.Command("/bin/cat")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	}()
	id, err := identify(cmd.Process.Pid)
	if err != nil {
		t.Fatal(err)
	}
	replies := make(chan string, 3)
	go func() {
		defer close(replies)
		scan := bufio.NewScanner(out)
		for scan.Scan() {
			replies <- scan.Text()
		}
	}()
	send := func(input string) {
		t.Helper()
		if _, err := fmt.Fprintln(in, input); err != nil {
			t.Fatal(err)
		}
	}
	expect := func(reply string) {
		t.Helper()
		select {
		case value := <-replies:
			if value != reply {
				t.Fatalf("got %q, want %q", value, reply)
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("missing reply %q", reply)
		}
	}
	stale := id
	stale.StartedAt += "0"
	if parkProcess(stale) || processParked(id) || resumeProcess(id) {
		t.Fatal("stale claim or running worker accepted")
	}
	send("first")
	expect("first")
	if !parkProcess(id) || !processParked(id) || processParked(stale) || resumeProcess(stale) {
		t.Fatal("idle state not bound to the worker identity")
	}
	send("second")
	select {
	case reply := <-replies:
		t.Fatalf("parked worker processed input %q", reply)
	case <-time.After(30 * time.Millisecond):
	}
	if !resumeProcess(id) {
		t.Fatal("resume failed")
	}
	expect("second")

	peer := exec.Command("/bin/sleep", "10")
	peer.SysProcAttr = &syscall.SysProcAttr{Setpgid: true, Pgid: id.PGID}
	if err := peer.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = peer.Process.Kill()
		_ = peer.Wait()
	}()
	if parkProcess(id) {
		t.Fatal("retained worker sharing its process group")
	}
	send("third")
	expect("third")
}
