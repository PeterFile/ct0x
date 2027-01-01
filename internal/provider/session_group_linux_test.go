package provider

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

const groupACP = `#!/bin/sh
read -r init || exit 1
echo '{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":1,"agentInfo":{"name":"OpenCode","version":"2.5.1"},"agentCapabilities":{"loadSession":true}}}'
read -r session || exit 1
/usr/bin/setsid /bin/sh -c '
  echo ready
  n=0
  while read -r request; do
    [ "$request" = quit ] && exit 0
    echo "$request" >> activity
    [ "$request" = probe ] && continue
    n=$((n+1))
    echo "$n"
  done
  exec /bin/sleep 10
' <requests >replies &
service=$!
exec 3>requests 4<replies
read -r ready <&4 || exit 1
echo '{"jsonrpc":"2.0","id":2,"result":{"sessionId":"session"}}'
while read -r prompt; do
  echo turn >&3
  read -r n <&4 || exit 1
  case "$prompt" in *paused*)
    kill -STOP "$service" || exit 1
    until grep -q '^State:.*T' "/proc/$service/status"; do :; done
  ;; esac
  printf '{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"session","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"answer-%d"}}}}\n' "$n"
  printf '{"jsonrpc":"2.0","id":%d,"result":{"stopReason":"end_turn"}}\n' "$((n+2))"
done
kill -CONT "$service"
echo quit >&3
wait "$service"
`

type fixtureGroup [2]domain.ProcessIdentity

func parkedFixtureGroup(t *testing.T, agent domain.ProcessIdentity) fixtureGroup {
	t.Helper()
	children, err := os.ReadFile(fmt.Sprintf("/proc/%d/task/%d/children", agent.PID, agent.PID))
	pid, parseErr := strconv.Atoi(strings.TrimSpace(string(children)))
	if err != nil || parseErr != nil || pid <= 1 {
		t.Fatalf("expected one service under %d, found %q: %v", agent.PID, children, err)
	}
	service, err := identify(pid)
	if err != nil || service.PGID != pid {
		t.Fatalf("service did not start its own process group: %+v %v", service, err)
	}
	group := fixtureGroup{agent, service}
	for _, id := range group {
		fields, err := processStat("/proc/" + strconv.Itoa(id.PID))
		if err != nil || fields[19] != id.StartedAt || fields[0] != "T" {
			t.Fatalf("expected stopped process: %+v stat=%v err=%v", id, fields, err)
		}
		if id == service && (fields[1] != strconv.Itoa(agent.PID) || fields[3] != strconv.Itoa(pid)) {
			t.Fatalf("expected setsid child of %d: %v", agent.PID, fields)
		}
	}
	return group
}

func (g fixtureGroup) requireGone(t *testing.T) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for _, id := range g {
		for {
			fields, err := processStat("/proc/" + strconv.Itoa(id.PID))
			if os.IsNotExist(err) || err == nil && (fields[0] == "Z" || fields[19] != id.StartedAt) {
				break
			}
			if time.Now().After(deadline) {
				_ = sendProcessSignal(id, syscall.SIGKILL)
				t.Errorf("session process survived: %+v stat=%v err=%v", id, fields, err)
				break
			}
			time.Sleep(time.Millisecond)
		}
	}
}

func runGroupHost(t *testing.T) {
	work, data := t.TempDir(), t.TempDir()
	for _, name := range []string{"requests", "replies"} {
		if err := syscall.Mkfifo(filepath.Join(work, name), 0600); err != nil {
			t.Fatal(err)
		}
	}
	path := filepath.Join(t.TempDir(), "opencode")
	if err := os.WriteFile(path, []byte(groupACP), 0700); err != nil {
		t.Fatal(err)
	}
	registry := testRegistry(t, map[string]string{"opencode": path}, filepath.Join(data, "run"))
	entry, _ := registry.lookup("opencode")
	binding := inspectExecutable("opencode", path)
	if binding == nil {
		t.Fatal("test executable not found")
	}
	binding.selection.Transport, binding.selection.Version, binding.selection.ExecutableIdentity = entry.spec.Transport, "2.5.1", binding.identity("")
	entry.driver.(interface{ rememberExecutable(*executableBinding) }).rememberExecutable(binding)
	ctx, stop := context.WithTimeout(t.Context(), 15*time.Second)
	defer stop()
	req := domain.RunRequest{ProviderID: "opencode", SessionID: "chat", CWD: work, Boundary: &domain.RunBoundary{DataDir: data, ProjectWorkDir: work}, Trust: domain.TrustedLocal}
	var parked fixtureGroup
	for _, turn := range []struct{ claim, answer, activity string }{
		{"first", "answer-1", "turn\n"},
		{"resume", "answer-2", "turn\nprobe\nturn\n"},
		{"deny", "", "turn\nprobe\nturn\n"},
		{"paused", "answer-1", "turn\nprobe\nturn\nturn\n"},
		{"fresh", "answer-1", "turn\nprobe\nturn\nturn\nturn\n"},
	} {
		req.ClaimToken, req.Prompt = turn.claim, turn.claim
		var announced domain.ProcessIdentity
		r, err := registry.Run(ctx, req, func(e domain.ProviderEvent) error {
			if e.Process == nil {
				return nil
			}
			announced = *e.Process
			if turn.claim == "resume" || turn.claim == "deny" {
				if parkedFixtureGroup(t, announced) != parked {
					t.Fatal("group changed before authorization")
				}
				if turn.claim == "deny" {
					return domain.PreconditionFailed
				}
			}
			return nil
		})
		if turn.claim == "deny" {
			if !errors.Is(err, domain.PreconditionFailed) || announced != parked[0] || r.State != domain.RunNotStarted || r.AcceptedAt != nil || r.Text != "" {
				t.Fatalf("denied turn: %+v err=%v", r, err)
			}
			parked.requireGone(t)
		} else if turn.claim == "paused" {
			if err != nil || r.State != domain.RunSucceeded || r.Text != turn.answer || registry.ParkedSession(req, r) != nil {
				t.Fatalf("the service was already stopped by the agent: %+v err=%v", r, err)
			}
		} else {
			if err != nil || r.Process != announced || r.State != domain.RunSucceeded || r.AcceptedAt == nil || r.Text != turn.answer || registry.ParkedSession(req, r) == nil {
				t.Fatalf("%s failed to park: %+v err=%v", turn.claim, r, err)
			}
			group := parkedFixtureGroup(t, announced)
			if turn.claim == "resume" && group != parked || turn.claim == "fresh" && group[0] == parked[0] {
				t.Fatalf("%s: unexpected group transition from %+v to %+v", turn.claim, parked, group)
			}
			parked, req.NativeSessionID = group, r.NativeSessionID
		}
		if turn.claim == "first" || turn.claim == "resume" {
			if err := os.WriteFile(filepath.Join(work, "requests"), []byte("probe\n"), 0600); err != nil {
				t.Fatal(err)
			}
			time.Sleep(30 * time.Millisecond)
		}
		if got, err := os.ReadFile(filepath.Join(work, "activity")); err != nil || string(got) != turn.activity {
			t.Fatalf("%s: service activity %q err=%v", turn.claim, got, err)
		}
	}
	first := parked
	for i := range nativeIdleLimit / 2 {
		req.SessionID, req.NativeSessionID = domain.ID(fmt.Sprintf("peer-%d", i)), ""
		req.ClaimToken = fmt.Sprintf("peer-claim-%d", i)
		r, err := registry.Run(ctx, req, func(domain.ProviderEvent) error { return nil })
		if err != nil || r.State != domain.RunSucceeded || registry.ParkedSession(req, r) == nil {
			t.Fatalf("parallel session %d: %+v err=%v", i, r, err)
		}
		parked = parkedFixtureGroup(t, r.Process)
	}
	first.requireGone(t)
	if err := json.NewEncoder(os.Stdout).Encode(parked); err != nil {
		t.Fatal(err)
	}
	<-ctx.Done()
}

func TestSessionGroupContinuation(t *testing.T) {
	if os.Getenv("AW_TEST_GROUP_HOST") == "1" {
		runGroupHost(t)
		return
	}
	requireBoundaryOrSkip(t)
	probe := exec.Command("/usr/bin/bwrap", "--die-with-parent", "--unshare-user", "--disable-userns", "--unshare-pid", "--ro-bind", "/", "/", "--proc", "/proc", "--", "/usr/bin/setsid", "/bin/true")
	if out, err := probe.CombinedOutput(); err != nil {
		t.Skipf("private PID namespace with setsid unavailable: %v %s", err, out)
	}
	peer := exec.Command("/bin/sleep", "30")
	if err := peer.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = peer.Process.Kill()
		_ = peer.Wait()
	}()
	ctx, stop := context.WithTimeout(t.Context(), 20*time.Second)
	defer stop()
	host := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestSessionGroupContinuation$")
	host.Env = []string{"AW_TEST_GROUP_HOST=1", "TMPDIR=" + t.TempDir(), "HOME=" + t.TempDir(), "PATH=/usr/bin:/bin"}
	host.Stderr = os.Stderr
	out, err := host.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := host.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = host.Process.Kill()
		_ = host.Wait()
	}()
	var parked fixtureGroup
	var output bytes.Buffer
	if err := json.NewDecoder(io.TeeReader(out, &output)).Decode(&parked); err != nil {
		_, _ = io.Copy(&output, out)
		t.Fatalf("host failed before parking: %s", output.String())
	}
	namespace := func(pid int) string {
		ns, err := os.Readlink(fmt.Sprintf("/proc/%d/ns/pid", pid))
		if err != nil {
			t.Error(err)
		}
		return ns
	}
	if ns := namespace(parked[0].PID); ns != namespace(parked[1].PID) || ns == namespace(peer.Process.Pid) {
		t.Error("agent and service must share a PID namespace separate from the peer")
	}
	checkPeer := func() {
		fields, err := processStat("/proc/" + strconv.Itoa(peer.Process.Pid))
		if err != nil || fields[0] != "S" && fields[0] != "R" {
			t.Errorf("unrelated peer affected: %v %v", fields, err)
		}
	}
	checkPeer()
	if err := host.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	parked.requireGone(t)
	checkPeer()
}

func TestSessionGroupExitProof(t *testing.T) {
	cmd := exec.Command("/bin/true")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	id, err := identify(cmd.Process.Pid)
	if waitErr := cmd.Wait(); err != nil || waitErr != nil {
		t.Fatal(err, waitErr)
	}
	root := t.TempDir()
	child := filepath.Join(root, "3")
	if err := os.Mkdir(child, 0700); err != nil {
		t.Fatal(err)
	}
	proc, err := os.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	defer proc.Close()
	pool := newSessionPool[struct{}]()
	pool.sessions["chat"] = &sessionWorker[struct{}]{identity: id, pending: &linuxSessionGroup{proc: proc}}
	if state, err := pool.Inspect(t.Context(), id); err != nil || state == domain.ProcessAbsent {
		t.Fatalf("leader exit incorrectly confirmed group exit: %v %v", state, err)
	}
	if err := os.Remove(child); err != nil {
		t.Fatal(err)
	}
	if state, err := pool.Inspect(t.Context(), id); err != nil || state != domain.ProcessAbsent {
		t.Fatalf("empty group did not reconcile: %v %v", state, err)
	}
}
