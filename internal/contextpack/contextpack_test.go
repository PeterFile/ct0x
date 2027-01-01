package contextpack

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

var scope = domain.Scope{ProjectID: "p", ChannelID: "c"}

func message(sequence int64, content string) domain.Message {
	return domain.Message{ID: domain.ID(fmt.Sprintf("m%d", sequence)), Scope: scope, Sequence: sequence, Content: content}
}

func TestTurnControlsCountTowardsBudget(t *testing.T) {
	for _, feedback := range []json.RawMessage{nil, json.RawMessage(`{"groups":[{"instruction":"核对三月明细"}]}`)} {
		checkTurnControlsBudget(t, feedback)
	}
}

func checkTurnControlsBudget(t *testing.T, feedback json.RawMessage) {
	t.Helper()
	in := Input{Scope: scope, Responsibility: "接话人", Pending: []domain.Message{message(2, "请保留原话")},
		TurnControls: TurnControls{ArtifactRework: feedback, TurnInstructions: "Answer only this question.", CanAsk: true, ProposalHeading: "## 方案"}}
	for _, after := range []int64{0, 1} {
		in.AfterSequence, in.MaxBytes = after, 4096
		raw, err := Build(in)
		if err != nil {
			t.Fatal(err)
		}
		var got packet
		if err := json.Unmarshal(raw, &got); err != nil || !reflect.DeepEqual(got.TurnControls, in.TurnControls) || len(got.Pending) != 1 || got.Pending[0].Content != in.Pending[0].Content {
			t.Fatalf("缺少本轮指引或原话，after=%d", after)
		}
		in.MaxBytes = len(raw) - 1
		var budget *BudgetError
		if _, err := Build(in); !errors.As(err, &budget) || budget.Required != len(raw) {
			t.Fatalf("本轮指引应计入不可裁剪的上下文，after=%d err=%v", after, err)
		}
	}
}

func TestCodeFitsPromptBudget(t *testing.T) {
	const line = "<li>id > 1 && id < 10</li>"
	code := strings.Repeat(line+"\n", 1600) + `"\u003c"`
	in := Input{Scope: scope, Responsibility: "核对代码", MaxBytes: 64 << 10,
		History: []domain.Message{message(1, line)}, Pending: []domain.Message{message(2, code)}}
	raw, err := Build(in)
	if err != nil {
		t.Fatal(err)
	}
	in.MaxBytes = len(raw)
	again, err := Build(in)
	var got packet
	if err != nil || !bytes.Equal(raw, again) || !bytes.Contains(raw, []byte(line)) || bytes.HasSuffix(raw, []byte("\n")) ||
		json.Unmarshal(raw, &got) != nil || len(got.Pending) != 1 || got.Pending[0].Content != code ||
		len(got.History) != 1 || got.History[0].Content != line {
		t.Fatalf("代码或历史与原文不符，预算 %d 字节，实际 %d 字节，错误 %v", in.MaxBytes, len(again), err)
	}
}

func TestBotReferencesUseOnlySpareBudget(t *testing.T) {
	in := Input{Scope: scope, Responsibility: "核对报表", TaskID: "report", TaskRevision: 1,
		TurnControls: TurnControls{CanAsk: true, TurnInstructions: "Check the original."},
		Facts: []domain.ContextFact{{Scope: scope, TaskID: "report", TaskRevision: 1, Kind: domain.FactGoal,
			Revision: 1, SourceSequence: 1, Content: "保留原始列名"}},
		Pending: []domain.Message{message(2, "请确认日期范围")}, AvailableTools: []domain.ToolName{domain.ToolHandbackWork}}
	small := []BotReference{{Kind: domain.UserDocument, Content: "日期用 <年> & 月"},
		{Kind: domain.SoulDocument, Content: "先说结论"}, {Kind: domain.MemoryDocument, Content: "换行\n和引号\""}}
	for _, after := range []int64{0, 1} {
		in.AfterSequence, in.MaxBytes, in.BotReferences = after, 4096, nil
		plain, err := Build(in)
		if err != nil {
			t.Fatal(err)
		}
		in.BotReferences = small
		full, err := Build(in)
		var received packet
		if err != nil || json.Unmarshal(full, &received) != nil || !slices.Equal(received.BotReferences, small) {
			t.Fatalf("新会话或续接时缺少本轮资料，after=%d err=%v", after, err)
		}
		in.BotReferences = append([]BotReference{{Kind: domain.MemoryDocument, Content: strings.Repeat("&", 64<<10)}}, small...)
		for _, expected := range [][]byte{plain, full} {
			in.MaxBytes = len(expected)
			raw, err := Build(in)
			if err != nil || !bytes.Equal(raw, expected) {
				t.Fatalf("超长条目挤掉了本轮内容，after=%d limit=%d err=%v", after, in.MaxBytes, err)
			}
		}
		in.MaxBytes = len(full) - 1
		raw, err := Build(in)
		var tight packet
		if err != nil || len(raw) > in.MaxBytes || json.Unmarshal(raw, &tight) != nil || !slices.Equal(tight.BotReferences, small[:2]) {
			t.Fatalf("资料应按转义后的字节数整条取舍，after=%d err=%v", after, err)
		}
	}
}

func TestDiscussionCandidateBudget(t *testing.T) {
	in := Input{Scope: scope, Responsibility: "接话人", Pending: []domain.Message{message(1, "讨论一下")}, MaxBytes: 4096,
		Teammates: []Teammate{{ID: "a", Name: "甲", Role: "开发"}}}
	plain, err := Build(in)
	if err != nil {
		t.Fatal(err)
	}
	in.Teammates[0].Discussion = &DiscussionCandidate{Available: true, Skills: []string{"性能分析"}}
	in.Collaboration = &CollaborationBudget{DirectedWakeupsLeft: 2}
	in.MaxBytes = len(plain)
	tight, err := Build(in)
	if err != nil || !bytes.Equal(tight, plain) {
		t.Fatalf("候选人扩展资料不能挤掉用户原话和基础名单 %s %v", tight, err)
	}
	in.MaxBytes = 4096
	full, err := Build(in)
	if err != nil || !bytes.Contains(full, []byte("性能分析")) || !bytes.Contains(full, []byte(`"directed_wakeups_left":2`)) {
		t.Fatalf("预算充足时缺少成员技能或协作余量 %s %v", full, err)
	}
}

func TestChatExperienceBudget(t *testing.T) {
	in := Input{Scope: scope, Responsibility: "接话人", Pending: []domain.Message{message(1, "问进度")}, MaxBytes: 4096}
	plain, err := Build(in)
	if err != nil {
		t.Fatal(err)
	}
	in.Experience = []domain.ProjectExperience{{ID: "csv", ProjectID: scope.ProjectID,
		ExperienceInput: domain.ExperienceInput{ChannelID: scope.ChannelID, Decision: "保留旧版列名"}}}
	ordinary, err := Build(in)
	if err != nil || !bytes.Contains(ordinary, []byte("experience:csv")) || bytes.Contains(ordinary, []byte("保留旧版列名")) {
		t.Fatalf("聊天应按需查阅经验 %s %v", ordinary, err)
	}
	in.MaxBytes = len(plain)
	tight, err := Build(in)
	if err != nil || !bytes.Equal(tight, plain) {
		t.Fatalf("经验来源不能挤掉本轮消息 %s %v", tight, err)
	}
	in.SharedExperienceID, in.MaxBytes = "csv", 4096
	shared, err := Build(in)
	if err != nil || !bytes.Contains(shared, []byte("保留旧版列名")) {
		t.Fatalf("主动分享缺少指定结论 %s %v", shared, err)
	}
}

func TestCrossMonthNoiseIsolation(t *testing.T) {
	january := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	february := january.AddDate(0, 1, 0)
	old := message(1, "原始约束已入持久状态")
	old.CreatedAt = january
	var history []domain.Message
	for n := int64(2); n <= 201; n++ {
		noise := message(n, "unrelated body")
		noise.CreatedAt, noise.ChannelID = february, "noise"
		history = append(history, noise)
	}
	outside := message(202, "unrelated channel")
	outside.ChannelID = "noise"
	related := message(203, "确切的新进展")
	foreign := message(204, "foreign project body")
	foreign.ProjectID = "other"
	trigger := message(205, "继续处理")
	trigger.ReplyToMessageID, trigger.QuoteExcerpt, trigger.QuotedSourceKind = "m202", "仅带指定原话", domain.SourceUser
	in := Input{Scope: scope, Responsibility: "协调交付", SkillIDs: []domain.ID{"csv"}, TaskID: "task", TaskRevision: 2,
		History: append(history, outside, related, foreign), Pending: []domain.Message{trigger},
		Facts: []domain.ContextFact{
			{Scope: scope, TaskID: "task", TaskRevision: 2, Kind: domain.FactConstraint, Revision: 1, Content: "必须保留旧版本", SourceMessageID: old.ID, SourceSequence: old.Sequence, CoveredThroughMessageID: old.ID, CoveredThroughSequence: old.Sequence, ConfirmedAt: january},
			{Scope: scope, TaskID: "task", TaskRevision: 1, Kind: domain.FactConstraint, Revision: 1, Content: "wrong revision", SourceSequence: 1},
		},
		Experience: []domain.ProjectExperience{
			{ID: "e1", ProjectID: "p", ExperienceInput: domain.ExperienceInput{ChannelID: "c", TaskID: "task", Decision: "适用经验"}},
			{ID: "e2", ProjectID: "p", ExperienceInput: domain.ExperienceInput{ChannelID: "c", Decision: "曾用方案", TaskID: "task"}, RetiredAt: &february, Retirement: &domain.RetireExperienceInput{RetirementMessageID: "m203"}},
			{ID: "e3", ProjectID: "p", ExperienceInput: domain.ExperienceInput{ChannelID: "c", TaskID: "noise", Decision: "irrelevant retired"}, RetiredAt: &february},
			{ID: "e4", ProjectID: "p", ExperienceInput: domain.ExperienceInput{ChannelID: "private", Decision: "foreign experience"}},
			{ID: "e5", ProjectID: "p", ExperienceInput: domain.ExperienceInput{ChannelID: "c", TaskID: "task", Decision: "已停用的方案"}, RetiredAt: &february, Retirement: &domain.RetireExperienceInput{RetirementMessageID: "m204"}},
		}, MaxBytes: 8192}
	data, err := Build(in)
	if err != nil {
		t.Fatal(err)
	}
	for _, text := range []string{"必须保留旧版本", "确切的新进展", "仅带指定原话", "适用经验", "曾用方案", "已停用的方案", `"retirement_message_id":"m204"`} {
		if !bytes.Contains(data, []byte(text)) {
			t.Errorf("missing %q in %s", text, data)
		}
	}
	for _, text := range []string{"unrelated", "foreign", "wrong revision", "irrelevant retired", "原始约束已入持久状态"} {
		if bytes.Contains(data, []byte(text)) {
			t.Errorf("unexpected %q in %s", text, data)
		}
	}
	var last int
	for _, key := range []string{`"scope":`, `"responsibility":`, `"skill_snapshot_ids":["csv"]`, `"context_state":`, `"history":`, `"overflow":`, `"pending":`} {
		at := bytes.Index(data, []byte(key))
		if at < last {
			t.Fatalf("key %s out of order: %s", key, data)
		}
		last = at
	}
	in.Pending[0].Content = "新的请求内容"
	next, err := Build(in)
	pending := []byte(`"pending":`)
	if err != nil || !bytes.Equal(bytes.SplitN(data, pending, 2)[0], bytes.SplitN(next, pending, 2)[0]) {
		t.Fatalf("pending change altered prefix: %s, %v", next, err)
	}
	in.Pending[0].Content = trigger.Content
	in.AfterSequence = 206
	in.History = []domain.Message{message(2, "本轮关联的旧原话")}
	delta, err := Build(in)
	if err != nil || !bytes.Contains(delta, []byte(`"after_sequence":206`)) || !bytes.Contains(delta, []byte("继续处理")) ||
		!bytes.Contains(delta, []byte("本轮关联的旧原话")) || bytes.Contains(delta, []byte("skill_snapshot_ids")) ||
		bytes.Contains(delta, []byte("必须保留旧版本")) || bytes.Contains(delta, []byte("确切的新进展")) {
		t.Fatalf("delta=%s err=%v", delta, err)
	}
}

func TestHistoryExcerptAndOverflowKeepSourceIDs(t *testing.T) {
	old := message(1, strings.Repeat("核对表头", 100)+"保留字段")
	old.SourceKind = domain.SourceMember
	in := Input{Scope: scope, Responsibility: "接话人", History: []domain.Message{old}, Pending: []domain.Message{message(2, "之前的要求是什么？")}, MaxBytes: 64 << 10}
	build := func() packet {
		t.Helper()
		data, err := Build(in)
		if err != nil || len(data) > in.MaxBytes {
			t.Fatalf("上下文超出限制 %d，长度 %d，错误 %v", in.MaxBytes, len(data), err)
		}
		var p packet
		if err := json.Unmarshal(data, &p); err != nil {
			t.Fatal(err)
		}
		return p
	}
	if p := build(); len(p.History) != 1 || !p.History[0].ExcerptOnly || p.History[0].ID != old.ID || strings.Contains(p.History[0].Content, "保留字段") {
		t.Fatalf("聊天长发言应保留短摘和来源编号 %+v", p.History)
	}
	in.Pending[0].ReplyToMessageID = old.ID
	if p := build(); len(p.History) != 1 || p.History[0].ExcerptOnly || p.History[0].Content != old.Content {
		t.Fatal("直接引用的发言应保留原文")
	}
	in.Pending[0].ReplyToMessageID = ""
	in.TaskID, in.TaskRevision = "csv", 1
	if p := build(); len(p.History) != 1 || p.History[0].ExcerptOnly || p.History[0].Content != old.Content {
		t.Fatal("工作轮应保留关联原文")
	}
	in.MaxBytes = len(old.Content)
	if p := build(); len(p.History) != 0 || len(p.Overflow) != 1 || p.Overflow[0].ID != old.ID || len(p.Pending) != 1 || p.Pending[0].Content != in.Pending[0].Content {
		t.Fatalf("预算不足时应保留历史编号和当前原话 %+v", p)
	}
}

func TestSummaryAnchorAndByteBudget(t *testing.T) {
	anchor := Source{Scope: scope, ID: "m1", Sequence: 1}
	in := Input{Scope: scope, Responsibility: "执行", MaxBytes: 8192, Summary: &Summary{Scope: scope, Version: 1, CoverageAnchor: anchor},
		History: []domain.Message{message(1, "covered"), message(2, strings.Repeat("旧", 120)), message(3, strings.Repeat("新", 40))}, Pending: []domain.Message{message(4, "确认")}}
	anchorOnly, err := Build(in)
	if err != nil || !bytes.Contains(anchorOnly, []byte(`"content":"covered"`)) {
		t.Fatalf("anchor-only summary lost history: %s err=%v", anchorOnly, err)
	}
	in.Summary.Statements = []Statement{{Kind: "observation", Text: "已记录历史消息", Sources: []Source{anchor}}}
	full, err := Build(in)
	if err != nil || bytes.Contains(full, []byte("covered")) {
		t.Fatalf("full=%s err=%v", full, err)
	}
	again, err := Build(in)
	if err != nil || !bytes.Equal(full, again) {
		t.Fatalf("non-deterministic result")
	}
	found := false
	for limit := 0; limit <= len(full); limit++ {
		in.MaxBytes = limit
		data, err := Build(in)
		if err != nil {
			var budget *BudgetError
			if !errors.As(err, &budget) || budget.Required <= limit {
				t.Fatal(err)
			}
			continue
		}
		var p packet
		if err := json.Unmarshal(data, &p); err != nil || len(data) > limit || len(p.Pending) != 1 {
			t.Fatalf("budget=%d pack=%s err=%v", limit, data, err)
		}
		if len(p.History) == 1 && len(p.Overflow) == 1 && p.History[0].Sequence == 3 && p.Overflow[0].Sequence == 2 {
			found = true
		}
	}
	if !found {
		t.Fatal("no budget yielded the newest body and older evidence reference")
	}
	in.History[1], in.History[2] = in.History[2], in.History[1]
	if _, err := Build(in); !errors.Is(err, ErrInvalid) {
		t.Fatalf("unordered input error=%v", err)
	}
	in.History = nil
	foreign := message(1, "foreign")
	foreign.ChannelID = "other"
	in.SummaryEvidence = []domain.Message{foreign}
	if _, err = Build(in); !errors.Is(err, ErrInvalid) {
		t.Fatalf("summary used a different channel: %v", err)
	}
	in.SummaryEvidence = []domain.Message{message(1, "exact evidence")}
	in.MaxBytes = 8192
	data, err := Build(in)
	if err != nil || bytes.Contains(data, []byte("exact evidence")) {
		t.Fatalf("non-rendered evidence leaked or failed: %s %v", data, err)
	}
	in.Summary.CoverageAnchor.Scope.ProjectID = "other"
	if _, err := Build(in); !errors.Is(err, ErrInvalid) {
		t.Fatalf("cross-project error=%v", err)
	}
}

func TestCumulativeSummaryUsesEncodedByteBudget(t *testing.T) {
	var messages []domain.Message
	for i := int64(1); i <= 16; i++ {
		messages = append(messages, message(i, strings.Repeat("&", 256)+"结尾"))
	}
	prior, err := Summarize(scope, nil, messages[:8])
	if err != nil {
		t.Fatal(err)
	}
	merged, err := Summarize(scope, &prior, messages[8:])
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := json.Marshal(merged)
	if err != nil {
		t.Fatal(err)
	}
	kept := len(merged.Statements)
	if len(encoded) > 16<<10 || kept <= 8 || kept >= len(messages) || len(prior.Statements) != 8 {
		t.Fatalf("budget did not retain a bounded suffix of both batches: bytes=%d statements=%d prior=%d", len(encoded), kept, len(prior.Statements))
	}
	for i, statement := range merged.Statements {
		m := messages[len(messages)-kept+i]
		want := Source{Scope: scope, ID: m.ID, Sequence: m.Sequence}
		if len(statement.Sources) != 1 || statement.Sources[0] != want || statement.Kind != "observation" || strings.Contains(statement.Text, "结尾") {
			t.Fatalf("source %d changed during budget trimming: %+v", m.Sequence, statement)
		}
	}
	if merged.CoverageAnchor != merged.Statements[kept-1].Sources[0] || prior.CoverageAnchor.Sequence != 8 {
		t.Fatal("budget trimming lost the latest represented source or changed the prior anchor")
	}
}

func TestHistoryChangedFilesIncludedAndBudgeted(t *testing.T) {
	reply := message(1, "已修改 main.go 和 old.go")
	reply.SourceKind = domain.SourceMember
	plain := message(2, "好的")
	plain.SourceKind = domain.SourceUser
	trigger := message(3, "继续优化")
	trigger.SourceKind = domain.SourceUser

	in := Input{
		Scope:          scope,
		Responsibility: "开发成员",
		History:        []domain.Message{reply, plain},
		Pending:        []domain.Message{trigger},
		MessageChanges: map[domain.ID][]ChangedFile{
			reply.ID: {
				{Path: "main.go", Type: "modify", Additions: 4, Deletions: 2},
				{Path: "new.go", OldPath: "old.go", Type: "rename", Additions: 1, Deletions: 0},
			},
		},
		MaxBytes: 8192,
	}
	raw, err := Build(in)
	if err != nil {
		t.Fatal(err)
	}
	var got packet
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	if len(got.History) != 2 {
		t.Fatalf("expected 2 history messages, got %+v", got.History)
	}
	if len(got.History[0].ChangedFiles) != 2 || got.History[0].ChangedFiles[0].Path != "main.go" ||
		got.History[0].ChangedFiles[1].OldPath != "old.go" || len(got.History[1].ChangedFiles) != 0 {
		t.Fatalf("unexpected changed_files: %+v", got.History)
	}
	if !bytes.Contains(raw, []byte(`"changed_files"`)) {
		t.Fatalf("missing changed_files in serialized packet: %s", raw)
	}
}

func TestDeliveryOutcomesDoNotDisplaceUserInput(t *testing.T) {
	trigger := message(2, strings.Repeat("x", 63<<10))
	trigger.RecipientMemberIDs = []domain.ID{"lead", "peer"}
	trigger.Route = &domain.MessageRouteReceipt{
		Status: domain.MessageRouteResolved, QueueState: "processing",
		DeliveryOutcomes: []domain.RecipientDeliveryOutcome{
			{RecipientMemberID: "lead", Status: domain.DeliveryOutcomeDelivered, DeliveryID: "internal-delivery"},
			{RecipientMemberID: "peer", Status: domain.DeliveryOutcomeFailed, Reason: strings.Repeat("未送达", 128)},
		},
	}
	prior := message(1, "上轮问题")
	prior.Route = trigger.Route
	in := Input{Scope: scope, Responsibility: "接话人", History: []domain.Message{prior}, Pending: []domain.Message{trigger}, MaxBytes: 64 << 10}
	raw, err := Build(in)
	if err != nil || len(raw) > in.MaxBytes {
		t.Fatalf("delivery metadata displaced the user input: size=%d err=%v", len(raw), err)
	}
	var got packet
	if err := json.Unmarshal(raw, &got); err != nil || len(got.Pending) != 1 || got.Pending[0].Content != trigger.Content ||
		len(got.History) != 1 || got.History[0].Content != prior.Content || !slices.Equal(got.Pending[0].RecipientMemberIDs, trigger.RecipientMemberIDs) {
		t.Fatalf("pending message, audience or prior message lost: %v", err)
	}
	if bytes.Contains(raw, []byte("delivery_outcomes")) || len(trigger.Route.DeliveryOutcomes) != 2 {
		t.Fatal("route outcomes must remain on the original receipt and outside the provider prompt")
	}
}

func TestWorkspaceRosterUsesOnlySpareBudget(t *testing.T) {
	in := Input{Scope: scope, Responsibility: "核对", MaxBytes: 64 << 10, Pending: []domain.Message{message(2, "谁负责建模")},
		BotReferences: []BotReference{{Kind: domain.UserDocument, Content: "先说结论"}}}
	for _, after := range []int64{0, 1} {
		in.AfterSequence, in.MaxBytes, in.WorkspaceBots = after, 64<<10, nil
		base, err := Build(in)
		if err != nil {
			t.Fatal(err)
		}
		for i := range 100 {
			in.WorkspaceBots = append(in.WorkspaceBots, domain.BotRosterEntry{
				ID: domain.ID(fmt.Sprintf("bot-%d", i)), Name: "绘图", Role: strings.Repeat("<日期>", 20), Self: i == 0, Primary: i == 1,
			})
		}
		raw, err := Build(in)
		var got packet
		if err != nil || json.Unmarshal(raw, &got) != nil || len(raw) > len(base)+(8<<10) ||
			len(got.WorkspaceBots) < 2 || !got.WorkspaceBots[0].Self || !got.WorkspaceBots[1].Primary {
			t.Fatalf("花名册超过预算或丢失自己和主 Bot，after=%d err=%v", after, err)
		}
		in.MaxBytes = len(base)
		if raw, err := Build(in); err != nil || !bytes.Equal(raw, base) {
			t.Fatalf("花名册挤掉了消息或偏好，after=%d err=%v", after, err)
		}
	}
}
