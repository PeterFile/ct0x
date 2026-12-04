package platform_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"testing"
	"time"

	"agentworkspace/internal/coordination/routeproposal"
	"agentworkspace/internal/domain"
)

type fixtureRouteKey struct{}

type fixtureRouteSpec struct {
	Intent          routeproposal.Intent
	Topic           routeproposal.TopicKind
	Title           string
	Goal            string
	Need            routeproposal.WorkspaceNeed
	Target          routeproposal.TargetKind
	RootLabel       string
	SpeakerNames    []string
	Limit           routeproposal.DirectoryLimit
	ObjectiveText   string
	AcceptanceText  string
	AcceptanceQuote string
}

func (f fixture) routedMessage(t *testing.T, in domain.MessageInput, key domain.Mutation, spec fixtureRouteSpec) domain.MessageResult {
	t.Helper()
	f.ctx = context.WithValue(f.ctx, fixtureRouteKey{}, spec)
	return f.message(t, in, key)
}

func routeFixtureHTTP(h http.Handler, spec fixtureRouteSpec) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), fixtureRouteKey{}, spec)))
	})
}

func routeFixtureAPI(s *http.Server, spec fixtureRouteSpec) *http.Server {
	return &http.Server{Addr: s.Addr, Handler: routeFixtureHTTP(s.Handler, spec)}
}

func (f fixture) fixtureTopic(t *testing.T, title, key string) domain.Scope {
	t.Helper()
	scope := f.scope
	id := sha256.Sum256([]byte(string(scope.ProjectID) + "/" + string(scope.ChannelID) + "/" + key))
	scope.ThreadID = domain.ID(fmt.Sprintf("fixture-topic-%x", id[:12]))
	if err := f.db.Update(f.ctx, func(tx domain.Transaction) error {
		return tx.SaveThread(domain.Thread{ID: scope.ThreadID, Scope: scope, TopicKey: string(scope.ThreadID), Title: title,
			Status: domain.ThreadOpen, CreatedAt: time.Now().UTC()})
	}); err != nil {
		t.Fatal(err)
	}
	return scope
}

func (f fixture) publicTopicMessage(t *testing.T, content, title, requestKey string) domain.MessageResult {
	t.Helper()
	scope := f.fixtureTopic(t, title, requestKey)
	return f.message(t, domain.MessageInput{ThreadID: scope.ThreadID, Content: content, Routing: domain.RoutePublic}, key(requestKey))
}

func (f fixture) seedThreadFact(t *testing.T, source domain.Message, kind domain.ThreadFactKind, slot int) {
	t.Helper()
	if err := f.db.Update(f.ctx, func(tx domain.Transaction) error {
		return tx.InsertThreadFact(domain.ThreadFact{Scope: source.Scope, Revision: 1, Kind: kind, Content: source.Content, SourceMessageID: source.ID,
			SourceSequence: source.Sequence, ConfirmedAt: source.CreatedAt, Slot: slot})
	}); err != nil {
		t.Fatal(err)
	}
}

func scriptedFixtureRoutes(byMessage map[string]fixtureRouteSpec) testMessageRouter {
	return func(ctx context.Context, req routeproposal.Request) (routeproposal.Proposal, error) {
		if _, ok := ctx.Value(fixtureRouteKey{}).(fixtureRouteSpec); ok {
			return fixtureDiscussion(ctx, req)
		}
		var input struct {
			Message string `json:"message"`
		}
		if err := json.Unmarshal([]byte(req.Prompt()), &input); err != nil {
			return routeproposal.Proposal{}, err
		}
		if spec, ok := byMessage[input.Message]; ok {
			ctx = context.WithValue(ctx, fixtureRouteKey{}, spec)
		}
		return fixtureDiscussion(ctx, req)
	}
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
		Speakers []struct {
			Ref  string
			Name string
		} `json:"visible_speakers"`
		Roots []struct {
			Ref   string
			Label string
		} `json:"visible_root_candidates"`
		CurrentMessageRef string `json:"current_message_ref"`
		TextSources       []struct {
			Ref  string
			Text string
		} `json:"text_sources"`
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
	speakers := []string{}
	for _, name := range spec.SpeakerNames {
		ref := ""
		for _, speaker := range input.Speakers {
			if speaker.Name == name {
				ref = speaker.Ref
				break
			}
		}
		if ref == "" {
			return routeproposal.Proposal{}, fmt.Errorf("test speaker %q missing from routing input", name)
		}
		speakers = append(speakers, ref)
	}
	textRef := func(text string) string {
		for _, source := range input.TextSources {
			if source.Text == text {
				return source.Ref
			}
		}
		return ""
	}
	var objective any
	if spec.ObjectiveText != "" {
		ref := textRef(spec.ObjectiveText)
		if ref == "" {
			return routeproposal.Proposal{}, fmt.Errorf("test objective %q missing from routing input", spec.ObjectiveText)
		}
		objective = ref
	}
	var criterion any
	if spec.AcceptanceQuote != "" {
		ref := input.CurrentMessageRef
		if spec.AcceptanceText != "" {
			ref = textRef(spec.AcceptanceText)
		}
		if ref == "" {
			return routeproposal.Proposal{}, fmt.Errorf("test criterion %q missing from routing input", spec.AcceptanceText)
		}
		criterion = map[string]any{"source_ref": ref, "quote": spec.AcceptanceQuote}
	}
	raw, err := json.Marshal(map[string]any{
		"intent": spec.Intent, "topic": topic, "goal_summary": spec.Goal, "speaker_refs": speakers,
		"workspace_need": spec.Need, "clarification": clarification, "workspace_target": target, "directory_limit": spec.Limit,
		"objective_ref": objective, "acceptance_criterion": criterion,
	})
	if err != nil {
		return routeproposal.Proposal{}, err
	}
	return req.Decode(bytes.NewReader(raw))
}
