package routeproposal_test

import (
	"encoding/json"
	"errors"
	"io"
	"reflect"
	"strings"
	"testing"

	"agentworkspace/internal/coordination/routeproposal"
	"agentworkspace/internal/domain"
)

const valid = `{"intent":"request_work","topic":{"kind":"existing","candidate_ref":"T1","new_title":null},"goal_summary":"修复","objective_ref":null,"acceptance_criterion":null,"speaker_refs":["S1","S2"],"workspace_need":"read","clarification":null,"workspace_target":{"kind":"candidate_root","root_ref":"R1"},"directory_limit":"read_only"}`

func input() routeproposal.Input {
	return routeproposal.Input{
		Message: "先看原话中的告警。\n保持文件不变。",
		Project: routeproposal.Project{Name: "工作台", DefaultRootLabel: "源码仓库"},
		Quote:   &routeproposal.Quote{ThreadID: "trusted-quote-thread", Message: "原话"},
		Topics: []routeproposal.TopicCandidate{
			{ID: "trusted-quote-thread", Title: "告警验证", Goal: "核对周末样本"},
			{ID: "trusted-release-thread", Title: "发版规划"},
		},
		Speakers: []routeproposal.SpeakerCandidate{
			{ID: "trusted-speaker-id", Kind: routeproposal.MemberSpeaker, Name: "Alex", Role: "排查"},
			{ID: "trusted-speaker-id", Kind: routeproposal.ProfileSpeaker, Name: "评审", Role: "核对"},
		},
		Roots: []routeproposal.RootCandidate{{ID: "trusted-root-id", Label: "告警样本"}},
	}
}

func build(t *testing.T, in routeproposal.Input) routeproposal.Request {
	t.Helper()
	r, err := routeproposal.Build(in)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestInputBudgetCountsEncodedMixedText(t *testing.T) {
	in := input()
	base := build(t, in).EstimatedInputTokens()
	for _, tc := range []struct {
		addition string
		tokens   int
	}{
		{"abc", 1},
		{"甲🙂", 4},
		{"\n\n\n甲🙂", 6},
	} {
		extra := in
		extra.Message += tc.addition
		if got := build(t, extra).EstimatedInputTokens() - base; got != tc.tokens {
			t.Errorf("additional encoded cost of %q = %d, want %d", tc.addition, got, tc.tokens)
		}
	}
}

func TestBuildBindsCandidateReferences(t *testing.T) {
	in := input()
	r := build(t, in)
	var shown map[string]json.RawMessage
	if err := json.Unmarshal([]byte(r.Prompt()), &shown); err != nil {
		t.Fatal(err)
	}
	for key, raw := range map[string]string{
		"visible_topics":          `[{"ref":"T1","title":"告警验证","goal":"核对周末样本"},{"ref":"T2","title":"发版规划","goal":""}]`,
		"visible_speakers":        `[{"ref":"S1","name":"Alex","role":"排查"},{"ref":"S2","name":"评审","role":"核对"}]`,
		"quoted_in_reply":         `{"topic_ref":"T1","message":"原话"}`,
		"visible_root_candidates": `[{"ref":"R1","label":"告警样本"}]`,
	} {
		if string(shown[key]) != raw {
			t.Errorf("%s = %s, want %s", key, shown[key], raw)
		}
	}
	var message string
	if err := json.Unmarshal(shown["message"], &message); err != nil || message != in.Message || strings.Contains(r.Prompt(), "trusted-") {
		t.Fatalf("unexpected model input: %s", r.Prompt())
	}
	in.Topics[0].ID = "other-thread"
	in.Quote.ThreadID = "other-thread"
	in.Speakers[0].ID = "other-member"
	in.Roots[0].ID = "other-root"

	first, err := r.Decode(strings.NewReader(valid))
	if err != nil {
		t.Fatal(err)
	}
	want := routeproposal.Proposal{
		Intent:      routeproposal.RequestWork,
		Topic:       routeproposal.Topic{Kind: routeproposal.ExistingTopic, ThreadID: "trusted-quote-thread"},
		GoalSummary: "修复",
		Speakers: []routeproposal.Speaker{
			{Kind: routeproposal.MemberSpeaker, ID: "trusted-speaker-id"},
			{Kind: routeproposal.ProfileSpeaker, ID: "trusted-speaker-id"},
		},
		Workspace: routeproposal.Workspace{Need: routeproposal.WorkspaceRead, Target: routeproposal.CandidateRoot, RootID: "trusted-root-id", Limit: routeproposal.ReadOnly},
	}
	if !reflect.DeepEqual(first, want) {
		t.Fatalf("proposal = %+v, want %+v", first, want)
	}
	next, err := build(t, in).Decode(strings.NewReader(valid))
	if err != nil || next.Topic.ThreadID != "other-thread" || next.Speakers[0].ID != "other-member" || next.Workspace.RootID != "other-root" {
		t.Fatalf("same aliases in a second request were not rebound: %+v, %v", next, err)
	}
	in.Roots = nil
	reject(t, build(t, in), strings.NewReader(valid))
}

func TestBuildRejectsInvalidOrUnboundedInput(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*routeproposal.Input)
		err    error
	}{
		{"blank message", func(i *routeproposal.Input) { i.Message = " " }, routeproposal.ErrInvalidInput},
		{"bad UTF-8", func(i *routeproposal.Input) { i.Message = string([]byte{0xff}) }, routeproposal.ErrInvalidInput},
		{"oversized message", func(i *routeproposal.Input) { i.Message = strings.Repeat("a", routeproposal.MaxMessageBytes+1) }, routeproposal.ErrInputTooLarge},
		{"oversized quote", func(i *routeproposal.Input) { i.Quote.Message = strings.Repeat("a", routeproposal.MaxQuoteBytes+1) }, routeproposal.ErrInputTooLarge},
		{"oversized topics", func(i *routeproposal.Input) {
			i.Topics = make([]routeproposal.TopicCandidate, routeproposal.MaxTopicCandidates+1)
		}, routeproposal.ErrInputTooLarge},
		{"oversized speakers", func(i *routeproposal.Input) {
			i.Speakers = make([]routeproposal.SpeakerCandidate, routeproposal.MaxSpeakerCandidates+1)
		}, routeproposal.ErrInputTooLarge},
		{"oversized roots", func(i *routeproposal.Input) {
			i.Roots = make([]routeproposal.RootCandidate, routeproposal.MaxRootCandidates+1)
		}, routeproposal.ErrInputTooLarge},
		{"oversized source history", func(i *routeproposal.Input) {
			i.TextSources = []routeproposal.TextSourceCandidate{{ID: "candidate", Text: strings.Repeat("a", routeproposal.MaxInputBytes)}}
		}, routeproposal.ErrInputTooLarge},
		{"unknown history topic", func(i *routeproposal.Input) {
			i.RecentContext = []routeproposal.ContextCandidate{{TopicID: "foreign-topic", Kind: domain.SourceUser, Text: "可见文本"}}
		}, routeproposal.ErrInvalidInput},
		{"unsupported context source", func(i *routeproposal.Input) {
			i.RecentContext = []routeproposal.ContextCandidate{{Kind: domain.SourcePlatform, Text: "平台活动"}}
		}, routeproposal.ErrInvalidInput},
		{"duplicate source", func(i *routeproposal.Input) {
			i.TextSources = []routeproposal.TextSourceCandidate{{ID: "candidate", Text: "甲"}, {ID: "candidate", Text: "乙"}}
		}, routeproposal.ErrInvalidInput},
		{"oversized encoded prompt", func(i *routeproposal.Input) { i.Message = strings.Repeat("<", routeproposal.MaxMessageBytes) }, routeproposal.ErrInputTooLarge},
		{"missing project", func(i *routeproposal.Input) { i.Project.Name = "" }, routeproposal.ErrInvalidInput},
		{"unknown quote topic", func(i *routeproposal.Input) { i.Quote.ThreadID = "another-thread" }, routeproposal.ErrInvalidInput},
		{"duplicate topic", func(i *routeproposal.Input) { i.Topics[1].ID = i.Topics[0].ID }, routeproposal.ErrInvalidInput},
		{"duplicate speaker", func(i *routeproposal.Input) { i.Speakers[1] = i.Speakers[0] }, routeproposal.ErrInvalidInput},
		{"duplicate root", func(i *routeproposal.Input) { i.Roots = append(i.Roots, i.Roots[0]) }, routeproposal.ErrInvalidInput},
		{"unknown speaker kind", func(i *routeproposal.Input) { i.Speakers[0].Kind = "owner" }, routeproposal.ErrInvalidInput},
		{"blank stable id", func(i *routeproposal.Input) { i.Roots[0].ID = "" }, routeproposal.ErrInvalidInput},
	} {
		t.Run(tc.name, func(t *testing.T) {
			in := input()
			tc.change(&in)
			r, err := routeproposal.Build(in)
			if !errors.Is(err, tc.err) || r.Prompt() != "" {
				t.Fatalf("Build returned prompt %q and error %v, want %v", r.Prompt(), err, tc.err)
			}
		})
	}
}

func TestDecodeRejectsInvalidOrUnscopedProposals(t *testing.T) {
	r := build(t, input())
	replace := func(before, after string) string { return strings.Replace(valid, before, after, 1) }
	for name, raw := range map[string]string{
		"duplicate top-level":                       `{"intent":"discuss",` + valid[1:],
		"duplicate decoded key":                     `{"\u0069ntent":"discuss",` + valid[1:],
		"duplicate nested":                          replace(`"new_title":null`, `"new_title":null,"kind":"existing"`),
		"duplicate directory":                       replace(`"root_ref":"R1"`, `"root_ref":"R1","root_ref":null`),
		"case is significant":                       replace(`"intent"`, `"Intent"`),
		"unknown nested":                            replace(`"new_title":null`, `"new_title":null,"project_id":"different"`),
		"missing nested":                            replace(`,"new_title":null`, ""),
		"missing target":                            replace(`,"workspace_target":{"kind":"candidate_root","root_ref":"R1"}`, ""),
		"grant field":                               `{"grant_id":"new",` + valid[1:],
		"approval field":                            `{"approved":true,` + valid[1:],
		"project id as root":                        replace(`"root_ref":"R1"`, `"root_ref":"trusted-root-id"`),
		"path as field":                             replace(`"root_ref":"R1"`, `"root_ref":"R1","path":"/fixture"`),
		"invalid UTF-8":                             replace("修复", string([]byte{0xff})),
		"unpaired high surrogate":                   replace("修复", `\ud800`),
		"unpaired low surrogate":                    replace("修复", `\udfff`),
		"oversized wire output":                     valid + strings.Repeat(" ", routeproposal.MaxProposalBytes),
		"oversized goal":                            replace("修复", strings.Repeat("修", 401)),
		"unknown intent":                            replace(`"request_work"`, `"allow_work"`),
		"unknown target kind":                       replace(`"candidate_root"`, `"filesystem"`),
		"unknown directory limit":                   replace(`"read_only"`, `"write_allowed"`),
		"unlisted topic":                            replace(`"T1"`, `"T9"`),
		"unlisted speaker":                          replace(`"S1"`, `"S9"`),
		"repeated speaker":                          replace(`"S1"`, `"S2"`),
		"null speaker array":                        replace(`["S1","S2"]`, "null"),
		"unlisted root":                             replace(`"R1"`, `"R9"`),
		"root reference required":                   replace(`"R1"`, "null"),
		"outside target with root":                  replace(`"candidate_root"`, `"outside"`),
		"new topic without title":                   replace(`"kind":"existing","candidate_ref":"T1"`, `"kind":"new","candidate_ref":null`),
		"known need with no target":                 replace(`"kind":"candidate_root","root_ref":"R1"`, `"kind":"none","root_ref":null`),
		"write proposal with read-only restriction": replace(`"workspace_need":"read"`, `"workspace_need":"write"`),
		"read proposal with no access":              replace(`"read_only"`, `"no_access"`),
		"missing clarification":                     replace(`"request_work"`, `"clarify"`),
		"clarification has no intent":               replace(`"clarification":null`, `"clarification":"先问什么？"`),
		"unclear target requires clarify":           replace(`"kind":"candidate_root","root_ref":"R1"`, `"kind":"unclear","root_ref":null`),
		"second JSON document":                      valid + `{}`,
		"markdown wrapper":                          "```json\n" + valid + "\n```",
	} {
		t.Run(name, func(t *testing.T) { reject(t, r, strings.NewReader(raw)) })
	}
	reject(t, r, nil)
	reject(t, routeproposal.Request{}, strings.NewReader(valid))
}

func TestDecodeAcceptsValidUnicodeAndEmptyCandidateLists(t *testing.T) {
	r := build(t, input())
	body := strings.Replace(valid, "修复", `对照\ud83d\ude00\ufffd\u4e2d`, 1)
	body += strings.Repeat(" ", routeproposal.MaxProposalBytes-len(body))
	p, err := r.Decode(strings.NewReader(body))
	if err != nil || p.GoalSummary != "对照😀�中" {
		t.Fatalf("decoder did not preserve valid Unicode: %+v %v", p, err)
	}

	const textOnly = `{"intent":"discuss","topic":{"kind":"timeline","candidate_ref":null,"new_title":null},"goal_summary":"讨论","objective_ref":null,"acceptance_criterion":null,"speaker_refs":[],"workspace_need":"none","clarification":null,"workspace_target":{"kind":"none","root_ref":null},"directory_limit":"no_access"}`
	r = build(t, routeproposal.Input{Message: "早。", Project: routeproposal.Project{Name: "空项目"}})
	p, err = r.Decode(strings.NewReader(textOnly))
	if err != nil || p.Topic.Kind != routeproposal.Timeline || p.Workspace != (routeproposal.Workspace{
		Need: routeproposal.NoWorkspaceNeed, Target: routeproposal.NoTarget, Limit: routeproposal.NoAccess,
	}) || len(p.Speakers) != 0 {
		t.Fatalf("zero-member discussion proposal: %+v %v", p, err)
	}
}

func reject(t *testing.T, r routeproposal.Request, raw io.Reader) {
	t.Helper()
	p, err := r.Decode(raw)
	if !errors.Is(err, routeproposal.ErrInvalidProposal) || !reflect.DeepEqual(p, routeproposal.Proposal{}) {
		t.Errorf("accepted invalid or partial proposal: %+v %v", p, err)
	}
}

func TestSchemaBindsOnlyRequestSources(t *testing.T) {
	in := input()
	in.TextSources = []routeproposal.TextSourceCandidate{{ID: "available", Text: "历史目标"}}
	in.RecentContext = []routeproposal.ContextCandidate{{TopicID: in.Topics[0].ID, Kind: domain.SourceMember, Text: "成员近况"}}
	request := build(t, in)
	wire := request.Schema()
	var schema struct {
		Properties struct {
			Objective struct {
				Enum []any
			} `json:"objective_ref"`
			Acceptance struct {
				Properties struct {
					Source struct {
						Enum []string
					} `json:"source_ref"`
				}
			} `json:"acceptance_criterion"`
		}
	}
	if err := json.Unmarshal(wire, &schema); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(schema.Properties.Objective.Enum, []any{nil, "U1"}) ||
		!reflect.DeepEqual(schema.Properties.Acceptance.Properties.Source.Enum, []string{"U0", "U1"}) {
		t.Fatalf("schema offered an unknown objective or acceptance source: %s", wire)
	}
	wire[0] = '!'
	if schema := request.Schema(); !json.Valid(schema) {
		t.Fatal("altering one schema changed subsequent requests")
	}
}

func TestParallelRequestsRetainOwnCandidateScope(t *testing.T) {
	for n := 1; n <= 4; n++ {
		t.Run(string(rune('A'+n-1)), func(t *testing.T) {
			t.Parallel()
			in := input()
			id := domain.ID(t.Name())
			in.Topics[0].ID, in.Quote.ThreadID = id, id
			r := build(t, in)
			p, err := r.Decode(strings.NewReader(valid))
			if err != nil || p.Topic.ThreadID != id {
				t.Fatalf("candidate leaked across concurrent requests: %+v %v", p, err)
			}
		})
	}
}
