package platform_test

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"agentworkspace/internal/domain"
)

func TestDependencyBindsReferencedArtifactVersion(t *testing.T) {
	for _, mutation := range []string{"unchanged", "replaced", "deleted", "alias"} {
		t.Run(mutation, func(t *testing.T) {
			f := collaborationSetup(t, false)
			owner := f.next(t)
			tester := f.member(t, "核验文件", domain.Permanent)
			design, err := f.s.DelegateWork(f.ctx, f.scope, f.task.ID, domain.DelegationInput{DelegateMemberID: f.child.ID, Question: "准备样本"}, key("source"))
			if err != nil {
				t.Fatal(err)
			}
			source := f.next(t)
			required, err := f.s.DelegateWork(f.ctx, f.scope, f.task.ID, domain.DelegationInput{DelegateMemberID: tester.ID, Question: "核验样本", DependsOn: []domain.ID{design.ID}}, key("review"))
			if err != nil {
				t.Fatal(err)
			}
			space := source.request.TaskArtifacts
			if space == nil || space.WriteDir == "" {
				t.Fatal("缺少任务产物目录")
			}
			filename := filepath.Join(space.WriteDir, "sample.txt")
			relative, err := filepath.Rel(space.ReadDir, filename)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filename, []byte("abc"), 0600); err != nil {
				t.Fatal(err)
			}
			args := fmt.Sprintf(`{"idempotency_key":"published","task_id":%q,"delegation_id":%q,"report":%q}`, f.task.ID, design.ID, "样本见 "+relative)
			report := toolResponse[domain.WorkReport](t, f.tool(source, domain.MemberMCPPath, "handback_work", args))
			switch mutation {
			case "replaced":
				if err := os.WriteFile(filename, []byte("xyz"), 0600); err != nil {
					t.Fatal(err)
				}
			case "deleted", "alias":
				if err := os.Remove(filename); err != nil {
					t.Fatal(err)
				}
				if mutation == "alias" {
					other := filepath.Join(space.WriteDir, "replacement.txt")
					if err := os.WriteFile(other, []byte("abc"), 0600); err != nil {
						t.Fatal(err)
					}
					if err := os.Symlink(other, filename); err != nil {
						t.Fatal(err)
					}
				}
			}
			close(owner.release)
			close(source.release)
			next := f.next(t)
			if mutation == "unchanged" {
				if next.identity.MemberID != tester.ID || !strings.Contains(next.request.Prompt, relative) || !strings.Contains(next.request.Prompt, string(report.ID)) {
					t.Fatal("未收到可用产物的正式交回")
				}
				data, err := os.ReadFile(filepath.Join(next.request.TaskArtifacts.ReadDir, relative))
				if err != nil || string(data) != "abc" {
					t.Fatalf("任务产物不可读 %q %v", data, err)
				}
				return
			}
			if next.identity.MemberID != f.owner.ID || !strings.Contains(next.request.Prompt, "交回文件已变更或无法读取") {
				t.Fatalf("无效产物仍触发下游执行 %v", next.identity)
			}
			page, err := f.s.Delegations(f.ctx, f.scope, f.task.ID, domain.PageQuery{})
			if err != nil {
				t.Fatal(err)
			}
			for _, d := range page.Items {
				if d.ID == required.ID && d.Status == "suppressed" && d.ExecutionState == "" && strings.Contains(d.Notice, "交回文件已变更或无法读取") {
					return
				}
			}
			t.Fatal("下游抑制原因没有持久化")
		})
	}
}

func TestOwnerDependencyUsesExactOutputBeyondFileListing(t *testing.T) {
	f := collaborationSetup(t, false)
	owner := f.next(t)
	if _, err := f.s.DelegateWork(f.ctx, f.scope, f.task.ID, domain.DelegationInput{DelegateMemberID: f.child.ID, Question: "核验实际产出", DependsOn: []domain.ID{domain.OwnerPrerequisite}}, key("review")); err != nil {
		t.Fatal(err)
	}
	space := owner.request.TaskArtifacts
	if space == nil || space.WriteDir == "" {
		t.Fatal("缺少负责人产物目录")
	}
	slot := filepath.Base(space.WriteDir)
	for i := range 65 {
		if err := os.WriteFile(filepath.Join(space.WriteDir, fmt.Sprintf("%02d", i)), []byte("x"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"a", "设计 说明.md", "报告，最终版.txt"} {
		if err := os.WriteFile(filepath.Join(space.WriteDir, name), []byte("ready"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	publish := func(k, text string) error {
		in := domain.ToolHandbackInput{ToolWrite: domain.ToolWrite{IdempotencyKey: k}, TaskID: f.task.ID, HandbackInput: domain.HandbackInput{Outcome: domain.TaskPartial, ReadyForDependents: true, Report: text}}
		_, err := f.s.CallMemberTool(f.ctx, owner.identity, domain.MemberCall{Name: domain.ToolHandbackWork, Input: in, PayloadSHA256: key(k).PayloadSHA256})
		return err
	}
	if err := publish("bad", "设计稿见 "+slot+"/abc。"); !errors.Is(err, domain.Invalid) {
		t.Fatalf("文件名只匹配前缀即判定交回成功 %v", err)
	}
	if err := publish("correct", strings.Repeat("资料", 400)+"请检查 "+slot+"/设计 说明.md，另见“"+slot+"/报告，最终版.txt”。"); err != nil {
		t.Fatal(err)
	}
	close(owner.release)
	next := f.next(t)
	if next.identity.MemberID != f.child.ID || !strings.Contains(next.request.Prompt, slot+"/设计 说明.md") || !strings.Contains(next.request.Prompt, slot+"/报告，最终版.txt") {
		t.Fatal("有效的完整路径不能被清单和摘要截断")
	}
	records, err := f.s.WorkReports(f.ctx, f.scope, f.task.ID, domain.PageQuery{})
	if err != nil || len(records.Items) != 1 || !records.Items[0].ReadyForDependents {
		t.Fatalf("无效的交回不应写入记录 %v", err)
	}
}
