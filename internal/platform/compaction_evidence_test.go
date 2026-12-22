package platform

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"agentworkspace/internal/contextpack"
	"agentworkspace/internal/domain"
)

type summarySourceReader struct {
	domain.Reader
	messages map[domain.ID]domain.Message
	scope    domain.Scope
	ids      []domain.ID
	reads    int
	err      error
}

func (r *summarySourceReader) MessagesByID(scope domain.Scope, ids []domain.ID) (map[domain.ID]domain.Message, error) {
	r.reads++
	r.scope, r.ids = scope, slices.Clone(ids)
	return r.messages, r.err
}

func (r *summarySourceReader) MessageSteer(id domain.ID) (domain.SteerRecord, error) {
	return domain.SteerRecord{Scope: r.scope, MemberID: "member", MessageID: id, State: domain.SteerStateAccepted}, nil
}

func (r *summarySourceReader) TaskHistory(domain.Scope, domain.ID, domain.HistoryQuery) (domain.Page[domain.Message], error) {
	return domain.Page[domain.Message]{}, nil
}

func TestSummaryEvidenceFetchesOnlyScopedSourcesInOneRead(t *testing.T) {
	scope := domain.Scope{ProjectID: "p", ChannelID: "c"}
	session := domain.Session{Scope: scope, MemberID: "member"}
	older := contextpack.Source{Scope: scope, ID: "older", Sequence: 1}
	newer := contextpack.Source{Scope: scope, ID: "newer", Sequence: 3}
	missing := contextpack.Source{Scope: scope, ID: "missing", Sequence: 2}
	r := &summarySourceReader{messages: map[domain.ID]domain.Message{
		older.ID: {ID: older.ID, Scope: scope, Sequence: older.Sequence},
		newer.ID: {ID: newer.ID, Scope: scope, Sequence: newer.Sequence},
	}}
	sources := []contextpack.Source{newer, missing, older, newer}
	got, err := exactSummaryEvidence(r, session, "", 0, sources, false)
	if err != nil || r.reads != 1 || r.scope != scope || !slices.Equal(r.ids, []domain.ID{"newer", "missing", "older", "newer"}) {
		t.Fatalf("source lookup = %+v, %v", r, err)
	}
	if len(got) != 3 || got[0].Message.ID != newer.ID || got[1].Message.ID != older.ID || got[2].Message.ID != newer.ID {
		t.Fatalf("source order changed: %+v", got)
	}
	if _, err := exactSummaryEvidence(r, session, "", 0, sources, true); !errors.Is(err, domain.NotFound) {
		t.Fatalf("missing source accepted at commit: %v", err)
	}
	foreign := newer
	foreign.Scope.ChannelID = "other"
	reads := r.reads
	if _, err := exactSummaryEvidence(r, session, "", 0, []contextpack.Source{older, foreign}, false); !errors.Is(err, domain.PreconditionFailed) || r.reads != reads {
		t.Fatalf("mixed scopes reached storage: %v", err)
	}
	stale := newer
	stale.Sequence++
	if _, err := exactSummaryEvidence(r, session, "", 0, []contextpack.Source{stale}, false); !errors.Is(err, domain.PreconditionFailed) {
		t.Fatalf("changed sequence accepted: %v", err)
	}
	r.err = domain.Unavailable
	if _, err := exactSummaryEvidence(r, session, "", 0, sources, false); !errors.Is(err, domain.Unavailable) {
		t.Fatalf("storage error suppressed: %v", err)
	}
}

func TestSummaryEvidenceSpansMultipleBatches(t *testing.T) {
	scope := domain.Scope{ProjectID: "p", ChannelID: "c"}
	session := domain.Session{Scope: scope, MemberID: "member"}
	r := &summarySourceReader{messages: make(map[domain.ID]domain.Message)}
	var sources []contextpack.Source
	for i := range 2*compactionMaxSources + 1 {
		id := domain.ID(fmt.Sprintf("message-%d", i))
		message := domain.Message{Scope: scope, ID: id, Sequence: int64(i + 1)}
		r.messages[id] = message
		sources = append(sources, contextpack.Source{Scope: scope, ID: id, Sequence: message.Sequence})
	}
	got, err := exactSummaryEvidence(r, session, "", 0, sources, true)
	if err != nil || len(got) != len(sources) || r.reads != 3 || len(r.ids) != 1 {
		t.Fatalf("read %d sources in %d batches: %v", len(got), r.reads, err)
	}
	for i, source := range sources {
		if got[i].Message.ID != source.ID {
			t.Fatalf("source %d changed order", i)
		}
	}
	delete(r.messages, sources[len(sources)-1].ID)
	if partial, err := exactSummaryEvidence(r, session, "", 0, sources, true); !errors.Is(err, domain.NotFound) || len(partial) != 0 {
		t.Fatalf("returned %d sources for incomplete evidence: %v", len(partial), err)
	}
}

func TestSummaryEvidenceRetainsVisibilityAndQuoteChecks(t *testing.T) {
	scope := domain.Scope{ProjectID: "p", ChannelID: "c"}
	session := domain.Session{Scope: scope, MemberID: "member"}
	sources := []contextpack.Source{{Scope: scope, ID: "extra", Sequence: 1}, {Scope: scope, ID: "reply", Sequence: 2}}
	r := &summarySourceReader{messages: map[domain.ID]domain.Message{
		"extra": {Scope: scope, ID: "extra", Sequence: 1, Route: &domain.MessageRouteReceipt{SteerState: domain.SteerStateAccepted}},
		"reply": {Scope: scope, ID: "reply", Sequence: 2, ReplyToMessageID: "extra", QuoteExcerpt: "private", QuotedSourceKind: domain.SourceUser},
	}}
	if _, err := exactSummaryEvidence(r, session, "", 0, sources, true); !errors.Is(err, domain.PreconditionFailed) {
		t.Fatalf("accepted a hidden source at commit: %v", err)
	}
	for _, task := range []domain.ID{"", "task"} {
		requested := sources
		wantReply := domain.ID("extra")
		if task != "" {
			requested = sources[1:]
			wantReply = ""
		}
		got, err := exactSummaryEvidence(r, session, task, 1, requested, false)
		if err != nil || len(got) != 1 || got[0].Message.ID != "reply" || got[0].TaskID != task ||
			got[0].Message.ReplyToMessageID != wantReply || got[0].Message.QuoteExcerpt != "" || got[0].Message.QuotedSourceKind != "" {
			t.Fatalf("quote escaped visibility checks for %q: %+v, %v", task, got, err)
		}
	}
}

func TestCompactionEvidenceUsesOnlyBoundTaskInput(t *testing.T) {
	scope := domain.Scope{ProjectID: "project", ChannelID: "channel"}
	job := run{turn: domain.Turn{Scope: scope, SessionID: "session"},
		session: domain.Session{ID: "session"}, member: domain.Member{ID: "member"}}
	history := domain.Message{Scope: scope, ID: "unbound-history", Sequence: 2, Content: "同频道未关联的历史"}
	pending := domain.Message{Scope: scope, ID: "bound-task-input", Sequence: 3, Content: "本轮工作输入"}
	moved := domain.Message{Scope: scope, ID: "moved", Sequence: 4, Content: "其他频道"}
	moved.ChannelID = "other"
	encoded, err := json.Marshal(struct {
		History []domain.Message `json:"history"`
		Pending []domain.Message `json:"pending"`
	}{[]domain.Message{history}, []domain.Message{pending, moved}})
	if err != nil {
		t.Fatal(err)
	}
	work, err := describeDeliveredContext(encoded, job, "task", 7, "assignment")
	if err != nil || work.TaskID != "task" || work.TaskRevision != 7 || work.AssignmentID != "assignment" ||
		len(work.Sources) != 1 || work.Sources[0].ID != pending.ID {
		t.Fatalf("bound task delivery proof = %+v, %v", work, err)
	}
	chat, err := describeDeliveredContext(encoded, job, "", 0, "")
	if err != nil || len(chat.Sources) != 2 || !slices.Equal([]domain.ID{chat.Sources[0].ID, chat.Sources[1].ID}, []domain.ID{history.ID, pending.ID}) {
		t.Fatalf("chat delivery proof = %+v, %v", chat, err)
	}
}

func TestTeamPreviewIsNotAFullDelivery(t *testing.T) {
	scope := domain.Scope{ProjectID: "project", ChannelID: "channel"}
	job := run{turn: domain.Turn{Scope: scope, SessionID: "session"}, session: domain.Session{ID: "session"}, member: domain.Member{ID: "member"}}
	pending := domain.Message{Scope: scope, ID: "pending", TaskID: "work", Sequence: 5, Content: strings.Repeat("用户", 300), SourceKind: domain.SourceUser, ReplyToMessageID: "quoted"}
	history := []domain.Message{
		{Scope: scope, ID: "long", Sequence: 1, Content: strings.Repeat("背景", 300) + "历史末尾", SourceKind: domain.SourceMember},
		{Scope: scope, ID: "quoted", Sequence: 2, Content: strings.Repeat("引用", 300) + "引用末尾", SourceKind: domain.SourceMember},
		{Scope: scope, ID: "user", Sequence: 3, Content: strings.Repeat("原话", 300) + "用户末尾", SourceKind: domain.SourceUser},
		{Scope: scope, ID: "other-source", Sequence: 4, TaskID: "another", SubareaID: "another", SourceKind: domain.SourceMember, Content: "无关任务摘要"},
	}
	data, err := contextpack.Build(contextpack.Input{Scope: scope, Responsibility: "协调", History: history, Pending: []domain.Message{pending}, MaxBytes: 64 << 10})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "无关任务摘要") || strings.Contains(string(data), "other-source") || strings.Contains(string(data), "历史末尾") || !strings.Contains(string(data), `"excerpt_only":true`) || !strings.Contains(string(data), pending.Content) || !strings.Contains(string(data), "用户末尾") || !strings.Contains(string(data), "引用末尾") {
		t.Fatal("长文本短摘丢失了用户原话或引用")
	}
	proof, err := describeDeliveredContext(data, job, "", 0, "")
	if err != nil || len(proof.Sources) != 3 || proof.Sources[0].ID != "quoted" || proof.Sources[2].ID != "pending" {
		t.Fatalf("短摘进入原文压缩证据 %+v %v", proof.Sources, err)
	}
}
