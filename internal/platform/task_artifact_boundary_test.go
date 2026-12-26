package platform_test

import (
	"fmt"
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
			check(owner.request, root, filepath.Join(root, "owner"))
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
