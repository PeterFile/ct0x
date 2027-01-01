package provider

import (
	"bufio"
	"encoding/json"
	"os"
	"os/exec"
	"strconv"
	"syscall"
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

func TestParkedWorkerDiesWithParent(t *testing.T) {
	if os.Getenv("AW_TEST_PARK_PARENT") == "1" {
		cmd := exec.Command("/bin/sh", "-c", "trap '' HUP; echo ready; exec sleep 10")
		cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
		installParentGuard(cmd)
		out, err := cmd.StdoutPipe()
		if err != nil {
			t.Fatal(err)
		}
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		id, err := identify(cmd.Process.Pid)
		if err != nil || !bufio.NewScanner(out).Scan() || !parkProcess(id) {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
			t.Fatalf("unable to park worker: %v", err)
		}
		if err := json.NewEncoder(os.Stdout).Encode(id); err != nil {
			t.Fatal(err)
		}
		return
	}
	parent := exec.Command(os.Args[0], "-test.run=^TestParkedWorkerDiesWithParent$")
	parent.Env = append(os.Environ(), "AW_TEST_PARK_PARENT=1")
	out, err := parent.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := parent.Start(); err != nil {
		t.Fatal(err)
	}
	var id domain.ProcessIdentity
	decodeErr := json.NewDecoder(out).Decode(&id)
	if err := parent.Wait(); err != nil || decodeErr != nil {
		t.Fatalf("worker setup failed: %v, %v", err, decodeErr)
	}
	deadline := time.Now().Add(2 * time.Second)
	for {
		fields, err := processStat("/proc/" + strconv.Itoa(id.PID))
		if os.IsNotExist(err) || err == nil && (fields[0] == "Z" || fields[19] != id.StartedAt) {
			return
		}
		if time.Now().After(deadline) {
			_ = sendProcessSignal(id, syscall.SIGKILL)
			t.Fatal("worker survived its parent")
		}
		time.Sleep(time.Millisecond)
	}
}
