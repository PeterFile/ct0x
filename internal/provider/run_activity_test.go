package provider

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"agentworkspace/internal/domain"
)

type progressDriver struct {
	contractDriver
	script func(context.Context, domain.RunRequest, func(domain.ProviderEvent) error) error
	cli    *cliBinary
}

func (d *progressDriver) Run(ctx context.Context, req domain.RunRequest, send func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
	if d.cli != nil {
		return d.cli.run(ctx, req, send, d, false)
	}
	return d.executeCLI(ctx, domain.ProviderSelection{}, nil, req, send, false)
}

func (d *progressDriver) executeCLI(ctx context.Context, _ domain.ProviderSelection, _ *executableBinding, req domain.RunRequest, send func(domain.ProviderEvent) error, _ bool) (domain.ExecutionReceipt, error) {
	if err := d.script(ctx, req, send); err != nil {
		return domain.ExecutionReceipt{State: domain.RunUnknown}, err
	}
	return domain.ExecutionReceipt{State: domain.RunSucceeded, Text: "完成"}, nil
}

func runProgressScript(t *testing.T, ctx context.Context, driver *progressDriver, question domain.OpenQuestion) (domain.ExecutionReceipt, error) {
	t.Helper()
	reg := NewDriverRegistry()
	defer reg.Close()
	driver.spec = DriverSpec{ID: "progress", DisplayName: "活动测试", Transport: "custom"}
	if err := reg.Register(driver); err != nil {
		t.Fatal(err)
	}
	req := domain.RunRequest{ProviderID: driver.spec.ID, CWD: t.TempDir(), SessionID: "one", Prompt: "执行", OpenQuestion: question}
	return reg.Run(ctx, req, func(domain.ProviderEvent) error { return nil })
}

func TestRunActivityCLIProgressSurvivesWallClock(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "progress")
		if err := os.WriteFile(path, []byte("#!/bin/sh\nexit 1\n"), 0700); err != nil {
			t.Fatal(err)
		}
		cli := newCLIBinary(map[string]string{"progress": path}, t.TempDir(), DriverSpec{ID: "progress"}, [3]int{})
		cli.allowMetadataLaunch, cli.versionFromHandshake = true, true
		driver := &progressDriver{cli: &cli, script: func(ctx context.Context, req domain.RunRequest, send func(domain.ProviderEvent) error) error {
			for step := range 6 {
				time.Sleep(7 * time.Minute)
				if err := ctx.Err(); err != nil {
					return err
				}
				if err := send(domain.ProviderEvent{Activity: &domain.ProviderActivity{Text: fmt.Sprintf("第 %d 步完成", step), Phase: domain.LiveResponding}}); err != nil {
					return err
				}
			}
			return nil
		}}
		receipt, err := runProgressScript(t, t.Context(), driver, nil)
		if err != nil || receipt.State != domain.RunSucceeded || receipt.Text != "完成" {
			t.Fatalf("progressing CLI stopped: %s %v", receipt.State, err)
		}
	})
}

func TestRunActivityRejectsNoiseAndIdenticalRetries(t *testing.T) {
	for _, tc := range []struct {
		name, reason string
		event        func(int) domain.ProviderActivity
	}{
		{"silence", "进展", nil},
		{"heartbeat", "进展", func(int) domain.ProviderActivity {
			return domain.ProviderActivity{Phase: domain.LiveThinking, Steerable: true}
		}},
		{"same reply", "重复", func(int) domain.ProviderActivity {
			return domain.ProviderActivity{Text: "仍在等待", ReplaceText: true}
		}},
		{"alternating reply", "重复", func(i int) domain.ProviderActivity {
			return domain.ProviderActivity{Text: []string{"等等", "正在等待"}[i%2]}
		}},
		{"same failed command", "重复", func(i int) domain.ProviderActivity {
			return domain.ProviderActivity{Tool: &domain.ProviderToolActivity{
				Key: fmt.Sprintf("call-%d", i/2), Kind: domain.LiveCommand, State: []domain.LiveToolState{domain.LiveToolRunning, domain.LiveToolFailed}[i%2],
				LiveToolDetails: domain.LiveToolDetails{Detail: "find /invalid"},
			}}
		}},
		{"hung tool", "工具", func(int) domain.ProviderActivity {
			return domain.ProviderActivity{Tool: &domain.ProviderToolActivity{Key: "cmd", State: domain.LiveToolRunning, Kind: domain.LiveCommand}}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				start := time.Now()
				driver := &progressDriver{script: func(ctx context.Context, _ domain.RunRequest, send func(domain.ProviderEvent) error) error {
					for i := 0; i < 65; i++ {
						if err := ctx.Err(); err != nil {
							return err
						}
						if tc.event != nil {
							activity := tc.event(i)
							if err := send(domain.ProviderEvent{Activity: &activity}); err != nil {
								return err
							}
						}
						time.Sleep(time.Minute)
					}
					return nil
				}}
				out, err := runProgressScript(t, t.Context(), driver, nil)
				if !errors.Is(err, context.DeadlineExceeded) || out.State != domain.RunUnknown || !strings.Contains(out.Reason, tc.reason) {
					t.Fatalf("after %s: state=%s reason=%q error=%v", time.Since(start), out.State, out.Reason, err)
				}
			})
		})
	}
}

func TestRunActivityWaitsForToolsAndQuestions(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ready := make(chan struct{})
		open := func(context.Context, domain.NativeQuestion) (domain.NativePrompt, error) {
			return domain.NativePrompt{Ready: ready, Close: func() {}, Claim: func(context.Context) (domain.NativeAnswer, error) {
				return domain.NativeAnswer{Text: "继续"}, nil
			}}, nil
		}
		driver := &progressDriver{script: func(ctx context.Context, req domain.RunRequest, send func(domain.ProviderEvent) error) error {
			tool := func(key string, state domain.LiveToolState) error {
				return send(domain.ProviderEvent{Activity: &domain.ProviderActivity{Tool: &domain.ProviderToolActivity{
					Key: key, Kind: domain.LiveCommand, State: state, LiveToolDetails: domain.LiveToolDetails{Detail: "build " + key},
				}}})
			}
			if err := tool("one", domain.LiveToolRunning); err != nil {
				return err
			}
			if err := tool("two", domain.LiveToolRunning); err != nil {
				return err
			}
			if err := tool("one", domain.LiveToolSucceeded); err != nil {
				return err
			}
			time.Sleep(20 * time.Minute)
			if err := ctx.Err(); err != nil {
				return err
			}
			if err := tool("two", domain.LiveToolSucceeded); err != nil {
				return err
			}
			prompt, err := req.OpenQuestion(ctx, domain.NativeQuestion{Key: "confirm"})
			if err != nil {
				return err
			}
			time.Sleep(time.Hour)
			if err := ctx.Err(); err != nil {
				return err
			}
			close(ready)
			<-prompt.Ready
			answer, err := prompt.Claim(ctx)
			prompt.Close()
			if err != nil || answer.Text != "继续" {
				t.Fatalf("answer: %+v %v", answer, err)
			}
			time.Sleep(16 * time.Minute)
			return ctx.Err()
		}}
		out, err := runProgressScript(t, t.Context(), driver, open)
		if !errors.Is(err, context.DeadlineExceeded) || out.State != domain.RunUnknown || !strings.Contains(out.Reason, "进展") {
			t.Fatalf("idle after question: state=%s reason=%q error=%v", out.State, out.Reason, err)
		}
	})
}

func TestRunActivityDisconnect(t *testing.T) {
	driver := &progressDriver{script: func(context.Context, domain.RunRequest, func(domain.ProviderEvent) error) error {
		return io.ErrUnexpectedEOF
	}}
	out, err := runProgressScript(t, t.Context(), driver, nil)
	if !errors.Is(err, io.ErrUnexpectedEOF) || out.State != domain.RunUnknown || !strings.Contains(out.Reason, "断开") {
		t.Fatalf("disconnect: state=%s reason=%q error=%v", out.State, out.Reason, err)
	}
}
