package platform_test

import (
	"context"
	"encoding/json"
	"os"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

func TestRecallBrowser(t *testing.T) {
	if os.Getenv("AW_RUN_SUBAREAS_E2E") != "1" {
		t.Skip("设置 AW_RUN_SUBAREAS_E2E=1 运行跨子区检索验证")
	}
	f := newFixture(t)
	owner := f.member(t, "小李", domain.Permanent)
	helper := f.member(t, "小陈", domain.Permanent)
	reader := f.member(t, "小周", domain.Permanent)
	setChatDefault(t, f, owner.ID, "owner")
	const (
		decision    = "周末订单沿用旧表头"
		report      = "样本共有七列"
		explanation = "已检查历史导出记录"
		result      = "已核对旧版表头。"
	)
	var ownerRounds, helperRounds, readerRounds, chats atomic.Int32
	f.p.run = func(ctx context.Context, req domain.RunRequest, emit func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
		at := time.Now().UTC()
		out := domain.ExecutionReceipt{State: domain.RunSucceeded, Process: process, AcceptedAt: &at}
		if err := emit(domain.ProviderEvent{Process: &process, AcceptedAt: &at}); err != nil {
			return out, err
		}
		who, err := f.s.AuthenticateMember(ctx, req.MCPToken)
		if err != nil {
			return out, err
		}
		call := func(name domain.ToolName, input any) any {
			value, err := f.s.CallMemberTool(ctx, who, domain.MemberCall{Name: name, Input: input, PayloadSHA256: key(string(name)).PayloadSHA256})
			if err != nil {
				t.Errorf("调用 %s 失败 %v", name, err)
			}
			return value
		}
		switch who.MemberID {
		case owner.ID:
			if who.TaskID == "" {
				chats.Add(1)
				out.Text = "明天再聊。"
			} else if ownerRounds.Add(1) == 1 {
				call(domain.ToolPublishRunExplanation, domain.ToolExplanationInput{ToolWrite: domain.ToolWrite{IdempotencyKey: "explain"}, Text: explanation})
				call(domain.ToolDelegateWork, domain.ToolDelegateInput{ToolWrite: domain.ToolWrite{IdempotencyKey: "delegate"}, TaskID: who.TaskID,
					DelegationInput: domain.DelegationInput{DelegateMemberID: helper.ID, Question: "旧版样本有几列？"}})
			} else {
				if !strings.Contains(req.Prompt, report) {
					t.Error("负责人没有收到后台报告")
				}
				out.Text = result
			}
		case helper.ID:
			helperRounds.Add(1)
			var assignment struct {
				DelegationID domain.ID `json:"delegation_id"`
			}
			_, body, _ := strings.Cut(req.Prompt, "\n")
			if err := json.Unmarshal([]byte(body), &assignment); err != nil || assignment.DelegationID == "" {
				t.Error("后台委派缺少编号")
			}
			call(domain.ToolHandbackWork, domain.ToolHandbackInput{ToolWrite: domain.ToolWrite{IdempotencyKey: "report"}, TaskID: who.TaskID, DelegationID: assignment.DelegationID,
				HandbackInput: domain.HandbackInput{Report: report}})
			out.Text = "后台成员已完成检查。"
		case reader.ID:
			readerRounds.Add(1)
			for _, text := range []string{"明天去打球", decision, report, explanation} {
				if strings.Contains(req.Prompt, text) {
					t.Errorf("新任务初始输入夹带旧内容 %q", text)
				}
			}
			read := func(input domain.ToolReadHistoryInput) []domain.HistoryRecord {
				page, _ := call(domain.ToolReadHistory, input).(domain.Page[domain.HistoryRecord])
				return page.Items
			}
			var source domain.ID
			var answer []string
			for _, check := range []struct {
				kind, query string
				sender      domain.ID
				around      int
			}{
				{"message", decision, domain.LocalUser, 1},
				{"report", report, helper.ID, 0},
				{"execution", explanation, owner.ID, 1},
			} {
				hits := read(domain.ToolReadHistoryInput{Kind: check.kind, Query: check.query})
				hits = slices.DeleteFunc(hits, func(row domain.HistoryRecord) bool { return row.SenderID != check.sender })
				if len(hits) != 1 {
					t.Errorf("%s 命中 %d 项", check.kind, len(hits))
					continue
				}
				hit := hits[0]
				if source == "" {
					source = hit.SubareaID
				}
				if hit.SubareaID != source || source == "" || source == who.TaskID || hit.SourceID == "" || hit.Kind != check.kind {
					t.Errorf("%s 的来源有误", check.kind)
				}
				nearby := read(domain.ToolReadHistoryInput{SourceID: hit.SourceID, Around: check.around})
				if !slices.ContainsFunc(nearby, func(row domain.HistoryRecord) bool {
					return row.SourceID == hit.SourceID && strings.Contains(row.Content, check.query)
				}) {
					t.Errorf("%s 无法回读原文", check.kind)
				}
				if check.kind == "message" && !slices.ContainsFunc(nearby, func(row domain.HistoryRecord) bool { return row.SubareaID == source && row.Content == result }) {
					t.Error("回读原话缺少同区负责人答复")
				}
				if check.kind == "execution" && !slices.ContainsFunc(nearby, func(row domain.HistoryRecord) bool { return row.TurnID == hit.TurnID && row.SourceID != hit.SourceID }) {
					t.Error("回读说明缺少同轮执行记录")
				}
				answer = append(answer, hit.Content)
				t.Logf("跨区检索命中 %s，回读 %d 条", hit.Kind, len(nearby))
			}
			experiences := read(domain.ToolReadHistoryInput{Kind: "experience", Query: decision})
			if len(experiences) != 1 || experiences[0].SubareaID != source || experiences[0].OriginalMessageID == "" {
				t.Errorf("项目经验来源有误，命中 %d 条", len(experiences))
			} else {
				original := read(domain.ToolReadHistoryInput{MessageID: experiences[0].OriginalMessageID, Around: 1})
				t.Logf("跨区检索命中 experience，回读 %d 条", len(original))
				if len(original) != 2 || original[0].SubareaID != source || original[0].Content != decision || original[1].Content != result {
					t.Error("不能从收录的经验回读同一子区的决定和答复")
				}
			}
			out.Text = strings.Join(answer, "。")
		default:
			t.Error("出现意外执行者")
		}
		end := time.Now().UTC()
		out.FinishedAt = &end
		return out, nil
	}
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	runChatBrowser(t, f.s, os.Getenv("AW_SUBAREAS_EVIDENCE"), "recall")
	if ownerRounds.Load() != 2 || helperRounds.Load() != 1 || readerRounds.Load() != 1 || chats.Load() != 1 {
		t.Errorf("执行轮次异常，负责人 %d，后台成员 %d，新负责人 %d，主频道 %d", ownerRounds.Load(), helperRounds.Load(), readerRounds.Load(), chats.Load())
	}
}
