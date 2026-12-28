package provider

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

func namingRequest() domain.ChannelNamingRequest {
	return domain.ChannelNamingRequest{
		AdministratorID: "admin", Route: domain.ExecutionRoute{ProviderID: "codex"},
		ChannelDiscussion: domain.ChannelDiscussion{Question: "核对清单", Reply: "核对了三项"},
		Bind:              func(domain.ProviderEvent) error { return nil },
	}
}

func TestChannelNamingUsesOnlyAdministratorModel(t *testing.T) {
	driver := &machineTestDriver{id: "codex", priority: 1}
	other := &machineTestDriver{id: "pi", priority: 2}
	g := registeredMachineModels(t, other, driver)
	req := namingRequest()
	req.Route.Model = "admin-model"
	for _, mode := range []string{"success", "wrong-model", "invalid-output", "no-recheck", "denied", "no-dispatch", "unsupported", "separate-account"} {
		t.Run(mode, func(t *testing.T) {
			input := req
			if mode == "unsupported" {
				input.Route.ProviderID = "other"
			}
			if mode == "separate-account" {
				input.Route.AccountID = "separate"
			}
			binds := 0
			input.Bind = func(ev domain.ProviderEvent) error {
				binds++
				if ev.Selection.ID != "codex" || mode == "denied" {
					return domain.Forbidden
				}
				return nil
			}
			driver.run = func(ctx context.Context, r MachineModelRequest) (MachineModelReply, error) {
				if r.Purpose != MachineModelNaming || r.Model != req.Route.Model || r.Bind == nil || !json.Valid(r.Schema) ||
					r.Prompt != `{"question":"核对清单","reply":"核对了三项"}` {
					t.Fatalf("命名请求渠道有误 %+v", r)
				}
				identity := domain.ProcessIdentity{PID: 42, PGID: 42, BootID: "test", StartedAt: "time"}
				for range 2 {
					if err := r.Bind(domain.ProviderEvent{Process: &identity}); err != nil {
						return MachineModelReply{}, err
					}
					if mode == "no-recheck" {
						break
					}
				}
				reply := MachineModelReply{Model: r.Model, Process: identity, State: domain.CompactionCompleted, Dispatched: mode != "no-dispatch", Text: `{"title":"清单核对"}`}
				if mode == "wrong-model" {
					reply.Model = "wrong"
				}
				if mode == "invalid-output" {
					reply.Text = `{"title":"清单","tool":"run"}`
				}
				return reply, nil
			}
			before := driver.calls
			title, err := g.NameChannel(t.Context(), input)
			if mode == "success" {
				if err != nil || title != "清单核对" || binds != 2 {
					t.Fatalf("命名未按管理员执行 %s %v", title, err)
				}
			} else if title != "" || err == nil {
				t.Fatalf("不应接受结果 %s %v", title, err)
			}
			expected := 1
			if mode == "unsupported" || mode == "separate-account" {
				expected = 0
			}
			if other.calls != 0 || driver.calls-before != expected {
				t.Fatal("误用其他服务商或重复消费")
			}
		})
	}
}

func TestChannelNamingProtectedDefaultModel(t *testing.T) {
	dir := t.TempDir()
	cmd := exec.Command(os.Args[0], "-test.run=^TestInspectionCodexFixtureProcess$")
	cmd.Env = []string{"AW_INSPECTION_FIXTURE=naming", "AW_INSPECTION_DIR=" + dir, "GORACE=atexit_sleep_ms=0"}
	cmd.Dir, cmd.Stderr = dir, os.Stderr
	g := fixtureCodexMachineModels(t, func(context.Context) (routeLaunch, error) {
		return routeLaunch{command: cmd, dir: dir, kernel: true, current: func() bool { return true }, cleanup: func() {}}, nil
	})
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	title, err := g.NameChannel(ctx, namingRequest())
	if err != nil || title != "清单核对" || cmd.ProcessState == nil || !cmd.ProcessState.Success() {
		t.Fatalf("默认模型受限调用失败 %s %v", title, err)
	}
}
