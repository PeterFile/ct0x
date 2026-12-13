package platform_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"agentworkspace/internal/coordination/routeproposal"
	"agentworkspace/internal/domain"
)

type fixtureRouteKey struct{}

var fixtureRoutes sync.Map

type fixtureRouteSpec struct {
	Intent           routeproposal.Intent
	TaskTitle        string
	Goal             string
	Need             routeproposal.WorkspaceNeed
	Target           routeproposal.TargetKind
	RootLabel        string
	SpeakerNames     []string
	Limit            routeproposal.DirectoryLimit
	ObjectiveText    string
	RequirementText  string
	RequirementQuote string
}

func (f fixture) startLegacyChannel(t *testing.T) {
	t.Helper()
	channel, err := f.s.Channel(f.ctx, f.scope)
	if err != nil || channel.DefaultChatMemberID != "" {
		t.Fatalf("预期未设默认接话人的旧频道 %+v %v", channel, err)
	}
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
}

func (f fixture) routedMessage(t *testing.T, in domain.MessageInput, change domain.Mutation, spec fixtureRouteSpec) domain.MessageResult {
	t.Helper()
	fixtureRoutes.Store(in.Content, spec)
	defer fixtureRoutes.Delete(in.Content)
	sent := f.message(t, in, change)
	ctx := context.WithValue(f.ctx, fixtureRouteKey{}, spec)
	out, err := f.completeFixtureRoute(ctx, sent)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func (f fixture) completeFixtureRoute(ctx context.Context, sent domain.MessageResult) (domain.MessageResult, error) {
	scope, id := sent.Message.Scope, sent.Message.ID
	if _, err := f.s.ReprobeProviders(ctx); err != nil {
		return sent, err
	}
	if err := f.s.AdvanceMessageRouteForTest(ctx, scope, id); err != nil {
		return sent, err
	}
	history, err := f.s.History(ctx, scope, domain.HistoryQuery{MessageID: id})
	if err != nil || len(history.Items) != 1 {
		return sent, fmt.Errorf("查询已发送消息 %s：%w", id, err)
	}
	sent.Message = history.Items[0]
	decisions, err := f.s.PendingDecisions(ctx, scope, domain.PageQuery{})
	if err != nil {
		return sent, err
	}
	for _, decision := range decisions.Items {
		if decision.SourceMessageID == id {
			sent.Decision = &decision
			break
		}
	}
	tasks, err := f.s.Tasks(ctx, scope, domain.PageQuery{})
	if err != nil {
		return sent, err
	}
	for _, task := range tasks.Items {
		detail, err := f.s.Task(ctx, scope, task.ID)
		if err != nil {
			return sent, err
		}
		if detail.Mandate != nil && detail.Mandate.OriginMessageID == id {
			sent.Task = &task
			break
		}
	}
	if f.db == nil {
		return sent, nil
	}
	if err := f.db.View(ctx, func(r domain.Reader) error {
		intent, err := r.LatestMessageDispatch(scope, id)
		if err == nil && intent.DeliveryID != "" {
			d, err := r.Delivery(scope, intent.DeliveryID)
			if err == nil {
				sent.Deliveries = append(sent.Deliveries, d)
			}
			return err
		}
		return err
	}); err != nil {
		return sent, err
	}
	return sent, nil
}

func routeFixtureHTTP(f fixture, h http.Handler, spec fixtureRouteSpec) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || !strings.HasSuffix(r.URL.Path, "/messages") {
			h.ServeHTTP(w, r)
			return
		}
		body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
		if err != nil {
			http.Error(w, "读取测试输入失败", http.StatusBadRequest)
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(body))
		var in domain.MessageInput
		if json.Unmarshal(body, &in) == nil {
			fixtureRoutes.Store(in.Content, spec)
			defer fixtureRoutes.Delete(in.Content)
		}
		res := httptest.NewRecorder()
		h.ServeHTTP(res, r)
		data := res.Body.Bytes()
		if res.Code == http.StatusCreated {
			var sent domain.MessageResult
			if err := json.Unmarshal(data, &sent); err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			ctx := context.WithValue(r.Context(), fixtureRouteKey{}, spec)
			out, err := f.completeFixtureRoute(ctx, sent)
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			data, err = json.Marshal(out)
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
		}
		for header, values := range res.Header() {
			for _, value := range values {
				w.Header().Add(header, value)
			}
		}
		w.Header().Del("Content-Length")
		w.WriteHeader(res.Code)
		_, _ = w.Write(data)
	})
}

func routeFixtureAPI(f fixture, s *http.Server, spec fixtureRouteSpec) *http.Server {
	return &http.Server{Addr: s.Addr, Handler: routeFixtureHTTP(f, s.Handler, spec)}
}

func (f fixture) fixtureChannel(t *testing.T, title, requestKey string) domain.Scope {
	t.Helper()
	ch, err := f.s.CreateChannel(f.ctx, f.scope.ProjectID, domain.ChannelInput{Name: title}, key(requestKey))
	if err != nil {
		t.Fatal(err)
	}
	return domain.Scope{ProjectID: ch.ProjectID, ChannelID: ch.ID}
}

func (f fixture) savedChannelMessage(t *testing.T, content, _ string, requestKey string) domain.MessageResult {
	t.Helper()
	return f.message(t, domain.MessageInput{Content: content}, key(requestKey))
}

func (f fixture) seedContextFact(t *testing.T, source domain.Message, kind domain.ContextFactKind, slot int) {
	t.Helper()
	if err := f.db.Update(f.ctx, func(tx domain.Transaction) error {
		return tx.InsertContextFact(domain.ContextFact{Scope: source.Scope, Revision: 1, Kind: kind, Content: source.Content,
			SourceMessageID: source.ID, SourceSequence: source.Sequence, ConfirmedAt: time.Now().UTC(), Slot: slot})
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
	var input struct {
		Message string `json:"message"`
		Tasks   []struct {
			Ref   string
			Title string
		} `json:"visible_tasks"`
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
	spec, ok := ctx.Value(fixtureRouteKey{}).(fixtureRouteSpec)
	if !ok {
		if scripted, exists := fixtureRoutes.Load(input.Message); exists {
			spec = scripted.(fixtureRouteSpec)
		}
	}
	if spec.Intent == "" {
		spec.Intent = routeproposal.Discuss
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
	var taskRef any
	for _, candidate := range input.Tasks {
		if candidate.Title == spec.TaskTitle {
			taskRef = candidate.Ref
			break
		}
	}
	if spec.TaskTitle != "" && taskRef == nil {
		return routeproposal.Proposal{}, fmt.Errorf("测试任务 %q 不在候选中", spec.TaskTitle)
	}
	if spec.Intent == routeproposal.ContinueTask && taskRef == nil {
		spec.Intent = routeproposal.NewWork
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
			return routeproposal.Proposal{}, fmt.Errorf("测试目录 %q 不在候选中", spec.RootLabel)
		}
	}
	var clarification any
	if spec.Intent == routeproposal.Clarify {
		clarification = "请确认这条消息的目标"
	}
	var speaker any
	if len(spec.SpeakerNames) == 0 && len(input.Speakers) > 0 {
		speaker = input.Speakers[0].Ref
	}
	if len(spec.SpeakerNames) > 0 {
		for _, candidate := range input.Speakers {
			if candidate.Name == spec.SpeakerNames[0] {
				speaker = candidate.Ref
				break
			}
		}
		if speaker == nil {
			return routeproposal.Proposal{}, fmt.Errorf("测试成员 %q 不在候选中", spec.SpeakerNames[0])
		}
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
			return routeproposal.Proposal{}, fmt.Errorf("测试目标 %q 不在候选中", spec.ObjectiveText)
		}
		objective = ref
	}
	var requirement any
	if spec.RequirementQuote != "" {
		ref := input.CurrentMessageRef
		if spec.RequirementText != "" {
			ref = textRef(spec.RequirementText)
		}
		if ref == "" {
			return routeproposal.Proposal{}, fmt.Errorf("测试补充要求 %q 不在候选中", spec.RequirementText)
		}
		requirement = map[string]any{"source_ref": ref, "quote": spec.RequirementQuote}
	}
	raw, err := json.Marshal(map[string]any{
		"action": spec.Intent, "task_ref": taskRef, "goal_summary": spec.Goal, "speaker_ref": speaker, "reason": "固定测试提议",
		"workspace_need": spec.Need, "clarification": clarification, "workspace_target": target, "directory_limit": spec.Limit,
		"objective_ref": objective, "supplemental_requirement": requirement,
	})
	if err != nil {
		return routeproposal.Proposal{}, err
	}
	return req.Decode(bytes.NewReader(raw))
}
