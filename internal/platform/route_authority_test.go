package platform_test

import (
	"bytes"
	"context"
	"encoding/json"

	"net/http"

	"testing"

	"agentworkspace/internal/coordination/routeproposal"
	"agentworkspace/internal/domain"
)

type directoryRoute struct {
	intent    routeproposal.Intent
	operation routeproposal.WorkspaceNeed
	target    routeproposal.TargetKind
	rootLabel string
	limit     routeproposal.DirectoryLimit
}

type directoryRouter func(string) directoryRoute

func fixedDirectoryRouter(operation routeproposal.WorkspaceNeed) directoryRouter {
	return func(string) directoryRoute { return directoryRoute{operation: operation} }
}
func (route directoryRouter) ProposeMessageRoute(_ context.Context, request routeproposal.Request) (routeproposal.Proposal, error) {
	var input struct {
		Message string
		Roots   []struct{ Ref, Label string } `json:"visible_root_candidates"`
	}
	if err := json.Unmarshal([]byte(request.Prompt()), &input); err != nil {
		return routeproposal.Proposal{}, err
	}
	spec := route(input.Message)
	if spec.intent == "" {
		spec.intent = routeproposal.NewWork
	}
	need := routeproposal.NoWorkspaceNeed
	if spec.operation == routeproposal.WorkspaceWrite {
		need = routeproposal.WorkspaceWrite
	}
	if spec.operation == routeproposal.WorkspaceRead {
		need = routeproposal.WorkspaceRead
	}
	if spec.target == "" {
		spec.target = routeproposal.NoTarget
		if need != routeproposal.NoWorkspaceNeed {
			spec.target = routeproposal.CurrentProjectRoot
		}
	}
	if spec.limit == "" {
		spec.limit = routeproposal.Unchanged
	}
	var root any
	if spec.target == routeproposal.CandidateRoot {
		for _, candidate := range input.Roots {
			if candidate.Label == spec.rootLabel {
				root = candidate.Ref
				break
			}
		}
	}
	var clarification any
	if spec.intent == routeproposal.Clarify {
		clarification = "请先确认本次工作的目录范围"
	}
	frame, err := json.Marshal(map[string]any{
		"action": spec.intent, "task_ref": nil, "speaker_ref": nil, "reason": "匹配测试请求",
		"objective_ref": nil, "supplemental_requirement": nil,
		"goal_summary": "测试记录中的自然语言请求", "workspace_need": need,
		"workspace_target": map[string]any{"kind": spec.target, "root_ref": root}, "directory_limit": spec.limit, "clarification": clarification,
	})
	if err != nil {
		return routeproposal.Proposal{}, err
	}
	return request.Decode(bytes.NewReader(frame))
}
func TestRoutedCrossScopeQuoteFailsBeforeModelCall(t *testing.T) {
	calls := 0
	root := t.TempDir()
	f := newFixtureWithRouter(t, directoryRouter(func(string) directoryRoute {
		calls++
		return directoryRoute{operation: routeproposal.WorkspaceWrite}
	}), root)
	oldScope := f.scope
	older := f.message(t, domain.MessageInput{Content: "上次未授权的目录讨论"}, key("older"))
	channel, err := f.s.CreateChannel(f.ctx, oldScope.ProjectID, domain.ChannelInput{Name: "另一频道"}, key("another"))
	if err != nil {
		t.Fatal(err)
	}
	newScope := domain.Scope{ProjectID: oldScope.ProjectID, ChannelID: channel.ID}
	api := libraryAPI(t, f)
	response := libraryRequest(t, api, http.MethodPost, channelAPI(newScope)+"/messages", "cross-route-quote", "",
		domain.MessageInput{Content: "继续处理刚才的目录", ReplyToMessageID: older.Message.ID})
	if response.Code != http.StatusNotFound || calls != 0 {
		t.Fatalf("cross-scope quote accepted or reached model: HTTP %d, calls=%d", response.Code, calls)
	}
}
