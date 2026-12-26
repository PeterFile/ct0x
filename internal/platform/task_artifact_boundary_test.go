package platform_test

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"agentworkspace/internal/domain"
)

func TestNativeArtifactsReachOnlyAuthorizedRunBoundaries(t *testing.T) {
	for _, bound := range []bool{false, true} {
		t.Run(fmt.Sprintf("bound=%t", bound), func(t *testing.T) {
			f := collaborationSetup(t, bound)
			owner := f.next(t)
			defer close(owner.release)
			root := filepath.Join(f.serviceConfig.DataDir, "task-artifacts", string(f.scope.ProjectID), string(f.task.ID))
			check := func(req domain.RunRequest, read, write string) {
				t.Helper()
				if req.Boundary == nil || req.Boundary.ProjectWorkDir != req.CWD {
					t.Fatalf("missing workspace boundary for %q", req.CWD)
				}
				if read == "" {
					if req.TaskArtifacts != nil {
						t.Fatal("ordinary chat inherited task artifacts")
					}
				} else if req.TaskArtifacts == nil || req.TaskArtifacts.ReadDir != read || req.TaskArtifacts.WriteDir != write {
					t.Fatalf("unexpected artifact grant: %+v", req.TaskArtifacts)
				}
				for _, grant := range []struct {
					paths []string
					want  string
				}{
					{req.Boundary.ReadOnlyRoots, read}, {req.Boundary.WritableRoots, write},
				} {
					if grant.want != "" && !slices.Contains(grant.paths, grant.want) {
						t.Fatalf("artifact grant %q missing from %q", grant.want, grant.paths)
					}
					for _, path := range grant.paths {
						if path == f.serviceConfig.DataDir || strings.Contains(path, "/task-artifacts") && path != grant.want {
							t.Fatalf("unexpected artifact grant %q, want %q", path, grant.want)
						}
					}
				}
			}
			check(owner.request, root, filepath.Join(root, "owner-"+string(owner.identity.AssignmentID)))
			main := teamChat(t, f, "请查一下进度")
			check(main.request, "", "")
			close(main.release)
			f.waitForSettled(t, main.identity.TurnID)
			f.message(t, domain.MessageInput{SubareaID: f.task.ID, Content: "请查看交回目录", RecipientMemberIDs: []domain.ID{f.coordinator.ID}}, key("review-artifact-refs"))
			coordinator := f.next(t)
			check(coordinator.request, root, "")
			close(coordinator.release)
			f.waitForSettled(t, coordinator.identity.TurnID)
			d, err := policyMCP[domain.WorkDelegation](t, f.server, owner.request.MCPToken, domain.ToolDelegateWork, domain.ToolDelegateInput{
				ToolWrite: domain.ToolWrite{IdempotencyKey: "shared-artifact"}, TaskID: f.task.ID,
				DelegationInput: domain.DelegationInput{DelegateMemberID: f.child.ID, Question: "请交回评审说明"},
			})
			if err != nil {
				t.Fatal(err)
			}
			peer := f.next(t)
			defer close(peer.release)
			check(peer.request, root, filepath.Join(root, "delegation-"+string(d.ID)))
			if (owner.request.CWD == peer.request.CWD) == bound {
				t.Fatalf("incorrect workspace sharing: %q and %q", owner.request.CWD, peer.request.CWD)
			}
			if strings.Contains(peer.request.SystemPrompt, "shared managed workspace") == bound {
				t.Fatalf("workspace instructions do not match launch location: %q", peer.request.SystemPrompt)
			}
		})
	}
}

func TestOwnerHandoverKeepsPriorReportArtifactsReadOnly(t *testing.T) {
	f := collaborationSetup(t, false)
	first := f.next(t)
	write := func(run taskRun, content string) string {
		t.Helper()
		space := run.request.TaskArtifacts
		if space == nil || space.WriteDir == "" || run.request.Boundary == nil ||
			!slices.Contains(run.request.Boundary.ReadOnlyRoots, space.ReadDir) ||
			!slices.Contains(run.request.Boundary.WritableRoots, space.WriteDir) {
			t.Fatal("owner did not receive task artifact grants")
		}
		if err := os.WriteFile(filepath.Join(space.WriteDir, "notes.md"), []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
		return filepath.Base(space.WriteDir) + "/notes.md"
	}
	prev := write(first, "first")
	report, err := policyMCP[domain.WorkReport](t, f.server, first.request.MCPToken, domain.ToolHandbackWork, domain.ToolHandbackInput{
		ToolWrite: domain.ToolWrite{IdempotencyKey: "before-handover"}, TaskID: f.task.ID,
		HandbackInput: domain.HandbackInput{Report: "需要接手，详见 " + prev, Outcome: domain.TaskBlocked},
	})
	if err != nil || len(report.Artifacts) != 1 || report.Artifacts[0].Path != prev {
		t.Fatalf("original handback lost the path: %+v, %v", report, err)
	}
	admin := f.next(t)
	close(admin.release)
	f.waitForSettled(t, admin.identity.TurnID)
	f.message(t, domain.MessageInput{TaskID: f.task.ID, Content: "请接手修改", RecipientMemberIDs: []domain.ID{f.child.ID}}, key("transfer"))
	var handover domain.Decision
	waitFor(t, func() bool {
		pending, err := f.s.PendingDecisions(f.ctx, f.scope, domain.PageQuery{})
		if err != nil {
			t.Fatal(err)
		}
		for _, decision := range pending.Items {
			if decision.Kind == domain.HandoverDecision && decision.TaskID == f.task.ID {
				handover = decision
				return true
			}
		}
		return false
	})
	close(first.release)
	f.waitForSettled(t, first.identity.TurnID)
	accept := 0
	if _, err := f.s.AnswerDecision(f.ctx, handover.ID, domain.AnswerInput{Version: handover.Version, OptionIndex: &accept}, key("accept")); err != nil {
		t.Fatal(err)
	}
	second := f.next(t)
	defer close(second.release)
	if second.identity.MemberID != f.child.ID || second.identity.TaskID != first.identity.TaskID || second.identity.AssignmentID == first.identity.AssignmentID {
		t.Fatal("owner handover did not start a fresh assignment in the same task")
	}
	next := write(second, "second")
	dir := second.request.TaskArtifacts.ReadDir
	if prev == next || dir != first.request.TaskArtifacts.ReadDir || slices.Contains(second.request.Boundary.WritableRoots, first.request.TaskArtifacts.WriteDir) || slices.Contains(second.request.Boundary.WritableRoots, dir) {
		t.Fatal("the new owner can overwrite a predecessor's files")
	}
	for path, want := range map[string]string{prev: "first", next: "second"} {
		if got, err := os.ReadFile(filepath.Join(dir, path)); err != nil || string(got) != want {
			t.Fatalf("file %q = %q, want %q, err=%v", path, got, want, err)
		}
	}
	saved, err := f.s.WorkReport(f.ctx, f.scope, f.task.ID, report.ID)
	if err != nil || len(saved.Artifacts) != 1 || saved.Artifacts[0].Path != prev {
		t.Fatalf("prior report pointed at a successor's file: %+v, %v", saved, err)
	}
	progress, err := policyMCP[domain.ToolReadTaskProgressResult](t, f.server, second.request.MCPToken, domain.ToolReadTaskProgress, domain.ToolReadTaskProgressInput{TaskID: f.task.ID, ReportID: report.ID})
	if err != nil || len(progress.Artifacts) != 1 || progress.Artifacts[0].Path != prev {
		t.Fatalf("original report references changed after handover: %+v, %v", progress, err)
	}
}
