package platform_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"testing"

	"agentworkspace/internal/coordination/routeproposal"
	"agentworkspace/internal/domain"
)

type fixtureRouteKey struct{}

type fixtureRouteSpec struct {
	Intent    routeproposal.Intent
	Topic     routeproposal.TopicKind
	Title     string
	Goal      string
	Need      routeproposal.WorkspaceNeed
	Target    routeproposal.TargetKind
	RootLabel string
	Limit     routeproposal.DirectoryLimit
}

func (f fixture) routedMessage(t *testing.T, in domain.MessageInput, key domain.Mutation, spec fixtureRouteSpec) domain.MessageResult {
	t.Helper()
	f.ctx = context.WithValue(f.ctx, fixtureRouteKey{}, spec)
	return f.message(t, in, key)
}

func fixtureDiscussion(ctx context.Context, req routeproposal.Request) (routeproposal.Proposal, error) {
	spec, ok := ctx.Value(fixtureRouteKey{}).(fixtureRouteSpec)
	if !ok {
		return req.Decode(bytes.NewBufferString(discussionRoute))
	}
	var input struct {
		Topics []struct {
			Ref   string
			Title string
		} `json:"visible_topics"`
		Roots []struct {
			Ref   string
			Label string
		} `json:"visible_root_candidates"`
	}
	if err := json.Unmarshal([]byte(req.Prompt()), &input); err != nil {
		return routeproposal.Proposal{}, err
	}
	if spec.Intent == "" {
		spec.Intent = routeproposal.Discuss
	}
	if spec.Topic == "" {
		spec.Topic = routeproposal.Timeline
	}
	if spec.Goal == "" {
		spec.Goal = "交流并记录当前请求"
	}
	if spec.Need == "" {
		spec.Need = routeproposal.NoWorkspaceNeed
	}
	if spec.Target == "" {
		spec.Target = routeproposal.NoTarget
	}
	if spec.Limit == "" {
		spec.Limit = routeproposal.Unchanged
	}
	topic := map[string]any{"kind": spec.Topic, "candidate_ref": nil, "new_title": nil}
	switch spec.Topic {
	case routeproposal.NewTopic:
		topic["new_title"] = spec.Title
	case routeproposal.ExistingTopic:
		for _, candidate := range input.Topics {
			if candidate.Title == spec.Title {
				topic["candidate_ref"] = candidate.Ref
				break
			}
		}
		if topic["candidate_ref"] == nil {
			return routeproposal.Proposal{}, fmt.Errorf("test topic %q missing from routing input", spec.Title)
		}
	}
	target := map[string]any{"kind": spec.Target, "root_ref": nil}
	if spec.Target == routeproposal.CandidateRoot {
		for _, candidate := range input.Roots {
			if candidate.Label == spec.RootLabel {
				target["root_ref"] = candidate.Ref
				break
			}
		}
		if target["root_ref"] == nil {
			return routeproposal.Proposal{}, fmt.Errorf("test root %q missing from routing input", spec.RootLabel)
		}
	}
	var clarification any
	if spec.Intent == routeproposal.Clarify {
		clarification = "请确认这条消息的目标"
	}
	raw, err := json.Marshal(map[string]any{
		"intent": spec.Intent, "topic": topic, "goal_summary": spec.Goal, "speaker_refs": []string{},
		"workspace_need": spec.Need, "clarification": clarification, "workspace_target": target, "directory_limit": spec.Limit,
	})
	if err != nil {
		return routeproposal.Proposal{}, err
	}
	return req.Decode(bytes.NewReader(raw))
}
