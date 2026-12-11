package contextpack

import (
	"bytes"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"agentworkspace/internal/domain"
)

func summaryFixture() (SummarySnapshot, []SummaryEvidence) {
	snapshot := SummarySnapshot{
		Scope: scope, TaskID: "repair", TaskRevision: 3, SessionID: "session", Generation: "generation-4",
		ContextRevision: "source-context", AuthorityRevision: "policy-and-grants",
		PriorAnchor: Source{Scope: scope, ID: "prior", Sequence: 2},
	}
	evidence := []SummaryEvidence{
		{Message: message(3, "旧中文记录，保留来源"), TaskID: "repair", TaskRevision: 3},
		{Message: message(7, "English tool observation 🧪"), TaskID: "repair", TaskRevision: 3},
		{Message: message(14, "这一条须保留原文"), TaskID: "repair", TaskRevision: 3},
	}
	evidence[0].Message.SourceKind = domain.SourceUser
	evidence[1].Message.SourceKind = domain.SourceMember
	return snapshot, evidence
}

const validProposal = `{"schema":2,"claims":[{"kind":"observation","text":"引用两条历史记录","refs":["s1","s2"]}],"keep_verbatim":["s3"]}`

func TestStructuredSummaryRoundTripRequiresCurrentEvidence(t *testing.T) {
	snapshot, evidence := summaryFixture()
	req, err := PrepareSummary(snapshot, evidence)
	if err != nil {
		t.Fatal(err)
	}
	modelInput := req.ModelInput()
	if !bytes.Contains(modelInput, []byte(`"handle":"s1"`)) ||
		!bytes.Contains(modelInput, []byte(evidence[0].Message.Content)) ||
		bytes.Contains(modelInput, []byte(snapshot.AuthorityRevision)) ||
		bytes.Contains(modelInput, []byte(`"scope"`)) {
		t.Fatalf("model input %s", modelInput)
	}
	modelInput[0] = 'x'
	if req.ModelInput()[0] != '{' {
		t.Fatal("model input mutation changed the bound request")
	}

	result, err := req.BindProposal([]byte(validProposal))
	if err != nil {
		t.Fatal(err)
	}
	want := Source{Scope: snapshot.Scope, ID: evidence[2].Message.ID, Sequence: evidence[2].Message.Sequence}
	if result.CoverageAnchor != want || !slices.Equal(result.Retained, []Source{want}) {
		t.Fatalf("computed anchor=%+v retained=%+v", result.CoverageAnchor, result.Retained)
	}
	if refs := result.SourceRefs(); len(refs) != len(evidence) || refs[0].Sequence != 3 || refs[2] != want {
		t.Fatalf("source refs %+v", refs)
	}
	raw, err := json.Marshal(result)
	if err != nil {
		t.Fatal(err)
	}
	stored, err := DecodeSummary(raw)
	if err != nil {
		t.Fatal(err)
	}
	if err := VerifySummary(stored, snapshot, evidence); err != nil {
		t.Fatal(err)
	}
	changed := slices.Clone(evidence)
	changed[0].Message.Content = "更正为不同原文"
	if err := VerifySummary(stored, snapshot, changed); !errors.Is(err, ErrInvalid) {
		t.Fatalf("source drift error = %v", err)
	}
	changed[0].Message = evidence[0].Message
	changed[0].Message.ChannelID = "foreign-channel"
	if err := VerifySummary(stored, snapshot, changed); !errors.Is(err, ErrInvalid) {
		t.Fatalf("channel drift error = %v", err)
	}
	unauthorized := snapshot
	unauthorized.AuthorityRevision = "revoked"
	if err := VerifySummary(stored, unauthorized, evidence); !errors.Is(err, ErrInvalid) {
		t.Fatalf("authorization drift error = %v", err)
	}
	advanced := snapshot
	advanced.Generation = "generation-5"
	if err := VerifySummary(stored, advanced, evidence); !errors.Is(err, ErrInvalid) {
		t.Fatalf("generation drift error = %v", err)
	}
	stored.CoverageAnchor = Source{Scope: snapshot.Scope, ID: "unverified", Sequence: 20}
	if err := VerifySummary(stored, snapshot, evidence); !errors.Is(err, ErrInvalid) {
		t.Fatalf("forged anchor error = %v", err)
	}
	tampered, err := json.Marshal(stored)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := DecodeSummary(tampered); !errors.Is(err, ErrInvalid) {
		t.Fatalf("tampered persisted anchor error = %v", err)
	}
}

func TestStructuredSummaryCarriesVerifiedOldSourcesAndMovesCoverageForward(t *testing.T) {
	snapshot, evidence := summaryFixture()
	snapshot.PriorAnchor = Source{Scope: scope, ID: evidence[1].Message.ID, Sequence: evidence[1].Message.Sequence}
	if _, err := PrepareSummary(snapshot, evidence[:2]); !errors.Is(err, ErrInvalid) {
		t.Fatalf("no new coverage was allowed: %v", err)
	}
	req, err := PrepareSummary(snapshot, evidence)
	if err != nil {
		t.Fatal(err)
	}
	bound, err := req.BindProposal([]byte(validProposal))
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(bound)
	if err != nil {
		t.Fatal(err)
	}
	got, err := DecodeSummary(raw)
	if err != nil {
		t.Fatal(err)
	}
	if err := VerifySummary(got, snapshot, evidence); err != nil {
		t.Fatal(err)
	}
	if got.CoverageAnchor.Sequence <= snapshot.PriorAnchor.Sequence || got.SourceRefs()[0].Sequence >= snapshot.PriorAnchor.Sequence {
		t.Fatalf("prior evidence or progression lost: %+v", got)
	}
}

func TestStructuredSummaryRejectsUnownedSourcesAndProposalFields(t *testing.T) {
	snapshot, evidence := summaryFixture()
	for name, edit := range map[string]func(*SummaryEvidence){
		"foreign_channel": func(row *SummaryEvidence) { row.Message.Scope.ChannelID = "other" },
		"other_task":      func(row *SummaryEvidence) { row.TaskID = "other" },
		"old_revision":    func(row *SummaryEvidence) { row.TaskRevision-- },
		"protected":       func(row *SummaryEvidence) { row.Protected = true },
		"bad_text":        func(row *SummaryEvidence) { row.Message.Content = "abc\x00" },
		"prior_anchor":    func(row *SummaryEvidence) { row.Message.Sequence = snapshot.PriorAnchor.Sequence },
	} {
		t.Run(name, func(t *testing.T) {
			in := slices.Clone(evidence)
			edit(&in[0])
			if _, err := PrepareSummary(snapshot, in); !errors.Is(err, ErrInvalid) {
				t.Fatalf("got error %v", err)
			}
		})
	}
	req, err := PrepareSummary(snapshot, evidence)
	if err != nil {
		t.Fatal(err)
	}
	for name, raw := range map[string]string{
		"scope":          strings.Replace(validProposal, `"schema":2`, `"schema":2,"scope":"another-project"`, 1),
		"coverage":       strings.Replace(validProposal, `"schema":2`, `"schema":2,"coverage_anchor":"m14"`, 1),
		"capitalized":    strings.Replace(validProposal, `"schema"`, `"SCHEMA"`, 1),
		"duplicate":      strings.Replace(validProposal, `"schema":2`, `"schema":2,"sch\u0065ma":2`, 1),
		"duplicate_ref":  strings.Replace(validProposal, `"kind":"observation"`, `"kind":"observation","refs":[]`, 1),
		"trailing":       validProposal + `{}`,
		"reference":      strings.Replace(validProposal, `"s1"`, `"unbound"`, 1),
		"source_order":   strings.Replace(validProposal, `"s1","s2"`, `"s2","s1"`, 1),
		"same_ref_twice": strings.Replace(validProposal, `"s1","s2"`, `"s1","s1","s2"`, 1),
		"missing_source": strings.Replace(validProposal, `"s1","s2"`, `"s1"`, 1),
		"keep_same_ref":  strings.Replace(validProposal, `"s3"`, `"s1","s3"`, 1),
		"kind":           strings.Replace(validProposal, "observation", "verified_permission", 1),
		"action":         strings.Replace(validProposal, `"kind":"observation"`, `"kind":"observation","action":"approve"`, 1),
		"surrogate":      strings.Replace(validProposal, "引用两条历史记录", `\uD800`, 1),
		"zero":           strings.Replace(validProposal, "引用两条历史记录", `fact\u0000`, 1),
		"invalid_utf8":   strings.Replace(validProposal, "引用两条历史记录", "\xff", 1),
		"null_retain":    strings.Replace(validProposal, `["s3"]`, `null`, 1),
		"oversize":       strings.Replace(validProposal, "引用两条历史记录", strings.Repeat("抵", 300), 1),
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := req.BindProposal([]byte(raw)); !errors.Is(err, ErrInvalid) {
				t.Fatalf("got %v", err)
			}
		})
	}
	pair := strings.Replace(validProposal, "引用两条历史记录", `emoji \uD83E\uDDEA`, 1)
	if _, err := req.BindProposal([]byte(pair)); err != nil {
		t.Fatalf("valid supplementary character was rejected: %v", err)
	}
}

func TestStructuredSummaryPacketRetainsFactsAndUntouchedHistory(t *testing.T) {
	snapshot, evidence := summaryFixture()
	req, err := PrepareSummary(snapshot, evidence)
	if err != nil {
		t.Fatal(err)
	}
	result, err := req.BindProposal([]byte(validProposal))
	if err != nil {
		t.Fatal(err)
	}
	older := message(4, "没有交给摘要模型，必须留下")
	recent := message(18, "最近历史")
	pending := message(20, "下一轮待处理输入")
	foreign := message(25, "不可见")
	foreign.Scope.ProjectID = "foreign"
	in := Input{
		Scope: scope, TaskID: snapshot.TaskID, TaskRevision: snapshot.TaskRevision, Responsibility: "协调", MaxBytes: 16_384,
		History: []domain.Message{evidence[0].Message, older, evidence[1].Message, evidence[2].Message, recent, foreign},
		Pending: []domain.Message{pending}, Summary: result, SummarySnapshot: &snapshot, SummaryManifest: evidence,
		ProtectedFacts: []ProtectedFact{
			{Scope: scope, TaskID: "repair", TaskRevision: 3, Kind: ProtectedWritePending, SourceID: "op-1", Text: "更新写入尚未确认"},
			{Scope: scope, TaskID: "repair", TaskRevision: 2, Kind: ProtectedWritePending, SourceID: "old-op", Text: "旧任务版本"},
			{Scope: foreign.Scope, Kind: ProtectedTurnUnknown, SourceID: "foreign-turn", Text: "外项目"},
		},
	}
	raw, err := Build(in)
	if err != nil {
		t.Fatal(err)
	}
	var out packet
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	if out.Summary == nil || out.Summary.Binding != nil || len(out.Summary.Retained) != 0 || len(out.ProtectedFacts) != 1 ||
		out.ProtectedFacts[0].SourceID != "op-1" || len(out.History) != 2 || out.History[0].ID != older.ID ||
		out.History[1].ID != recent.ID || len(out.Retained) != 1 || out.Retained[0].ID != evidence[2].Message.ID ||
		len(out.Pending) != 1 || out.Pending[0].ID != pending.ID {
		t.Fatalf("packet %s", raw)
	}
	in.History = in.History[:3]
	in.Pending = []domain.Message{evidence[2].Message, pending}
	raw, err = Build(in)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &out); err != nil || bytes.Contains(raw, []byte(`"retained":`)) || out.Pending[0].ID != evidence[2].Message.ID {
		t.Fatalf("retained source already pending was duplicated: %s %v", raw, err)
	}
	in.AfterSequence = 18
	raw, err = Build(in)
	if err != nil || bytes.Contains(raw, []byte(`"summary":`)) || !bytes.Contains(raw, []byte("op-1")) {
		t.Fatalf("incremental preserved facts %s %v", raw, err)
	}
	in.AfterSequence, in.SummarySnapshot = 0, nil
	if _, err := Build(in); !errors.Is(err, ErrInvalid) {
		t.Fatalf("packet accepted without v2 revalidation: %v", err)
	}
}

func TestDecodeLegacySummaryRemainsEvidenceChecked(t *testing.T) {
	evidence := message(7, "旧摘要来源")
	source := Source{Scope: scope, ID: evidence.ID, Sequence: evidence.Sequence}
	raw, err := json.Marshal(Summary{
		Scope: scope, Version: LegacySummaryVersion, CoverageAnchor: source,
		Statements: []Statement{{Kind: "observation", Text: "旧格式", Sources: []Source{source}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	stored, err := DecodeSummary(raw)
	if err != nil {
		t.Fatal(err)
	}
	in := Input{Scope: scope, Responsibility: "验证", MaxBytes: 4096, Summary: stored}
	if _, err := Build(in); !errors.Is(err, ErrInvalid) {
		t.Fatalf("legacy summary without source verification: %v", err)
	}
	in.SummaryEvidence = []domain.Message{evidence}
	if _, err := Build(in); err != nil {
		t.Fatal(err)
	}
}
