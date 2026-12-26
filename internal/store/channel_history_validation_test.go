package store

import (
	"errors"
	"strings"
	"testing"

	"agentworkspace/internal/domain"
)

func TestChannelHistoryFieldLevelChineseErrors(t *testing.T) {
	f := newFixture(t)
	f.seed(t)
	var msgID domain.ID
	var taskID domain.ID
	requireOK(t, f.db.Update(f.ctx, func(tx domain.Transaction) error {
		m := f.message("m-anchor")
		m.Content = "简短锚点消息"
		saved, err := tx.InsertMessage(m)
		if err != nil {
			return err
		}
		msgID = saved.ID
		taskID = "t-anchor"
		return tx.SaveTask(domain.Task{
			ID:        taskID,
			ProjectID: f.scope.ProjectID,
			ChannelID: f.scope.ChannelID,
			TaskInput: domain.TaskInput{Title: "历史测试任务", Kind: domain.GeneralTask},
			Status:    domain.TaskOpen,
			Revision:  1,
			CreatedAt: f.at,
		})
	}))

	cases := []struct {
		name  string
		in    domain.ToolReadHistoryInput
		wants []string
	}{
		{
			name:  "message_id and source_id conflict",
			in:    domain.ToolReadHistoryInput{MessageID: msgID, SourceID: "message:" + string(msgID)},
			wants: []string{"message_id", "source_id"},
		},
		{
			name:  "after_sequence with non-message kind",
			in:    domain.ToolReadHistoryInput{AfterSequence: 1, Kind: "report"},
			wants: []string{"after_sequence", "kind", "message"},
		},
		{
			name:  "after_sequence with source_id",
			in:    domain.ToolReadHistoryInput{AfterSequence: 1, SourceID: "message:" + string(msgID)},
			wants: []string{"after_sequence", "source_id"},
		},
		{
			name:  "after_sequence with message_id",
			in:    domain.ToolReadHistoryInput{AfterSequence: 1, MessageID: msgID},
			wants: []string{"after_sequence", "message_id"},
		},
		{
			name:  "negative after_sequence",
			in:    domain.ToolReadHistoryInput{AfterSequence: -3},
			wants: []string{"after_sequence", "-3"},
		},
		{
			name:  "source_id missing prefix",
			in:    domain.ToolReadHistoryInput{SourceID: string(msgID)},
			wants: []string{"source_id", "<kind>:<id>"},
		},
		{
			name:  "source_id empty id",
			in:    domain.ToolReadHistoryInput{SourceID: "message:"},
			wants: []string{"source_id", "<kind>:<id>"},
		},
		{
			name:  "source_id invalid kind prefix",
			in:    domain.ToolReadHistoryInput{SourceID: "unknown:" + string(msgID)},
			wants: []string{"source_id", "unknown", "message", "report"},
		},
		{
			name:  "source_id with query",
			in:    domain.ToolReadHistoryInput{SourceID: "message:" + string(msgID), Query: "锚点"},
			wants: []string{"query"},
		},
		{
			name:  "source_id with before",
			in:    domain.ToolReadHistoryInput{SourceID: "message:" + string(msgID), ToolPage: domain.ToolPage{Before: "cursor"}},
			wants: []string{"before"},
		},
		{
			name:  "source_id and kind mismatch",
			in:    domain.ToolReadHistoryInput{SourceID: "message:" + string(msgID), Kind: "task"},
			wants: []string{"source_id", "kind"},
		},
		{
			name:  "around on task record",
			in:    domain.ToolReadHistoryInput{SourceID: "task:" + string(taskID), Around: 1},
			wants: []string{"around", "message", "execution", "task"},
		},
		{
			name:  "around without anchor",
			in:    domain.ToolReadHistoryInput{Around: 2},
			wants: []string{"around", "source_id", "message_id"},
		},
		{
			name:  "around exceeds 10",
			in:    domain.ToolReadHistoryInput{MessageID: msgID, Around: 11},
			wants: []string{"around", "11", "10"},
		},
		{
			name:  "offset without anchor",
			in:    domain.ToolReadHistoryInput{Offset: 10},
			wants: []string{"offset", "source_id", "message_id"},
		},
		{
			name:  "offset exceeding rune length",
			in:    domain.ToolReadHistoryInput{SourceID: "message:" + string(msgID), Offset: 999},
			wants: []string{"offset", "999"},
		},
		{
			name:  "query exceeds 2048 bytes",
			in:    domain.ToolReadHistoryInput{Query: strings.Repeat("查", 700)},
			wants: []string{"query", "2048", "2100"},
		},
		{
			name:  "query exceeds 16 terms",
			in:    domain.ToolReadHistoryInput{Query: strings.TrimSpace(strings.Repeat("t ", 17))},
			wants: []string{"query", "16", "17"},
		},
		{
			name:  "invalid kind",
			in:    domain.ToolReadHistoryInput{Kind: "bogus"},
			wants: []string{"kind", "bogus", "message", "task", "report", "execution", "experience"},
		},
		{
			name:  "invalid before cursor",
			in:    domain.ToolReadHistoryInput{ToolPage: domain.ToolPage{Before: "not-a-valid-cursor"}},
			wants: []string{"before"},
		},
		{
			name:  "limit exceeds 50",
			in:    domain.ToolReadHistoryInput{ToolPage: domain.ToolPage{Limit: 51}},
			wants: []string{"limit", "51", "50"},
		},
	}

	requireOK(t, f.db.View(f.ctx, func(r domain.Reader) error {
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				_, err := r.ChannelHistory(f.scope, tc.in)
				if !errors.Is(err, domain.Invalid) {
					t.Fatalf("err = %v, want domain.Invalid", err)
				}
				var problem domain.Problem
				if !errors.As(err, &problem) || problem.Message == "" || problem.Message == domain.Invalid.Error() {
					t.Fatalf("expected detailed Chinese domain.Problem, got %#v (%q)", err, err.Error())
				}
				for _, want := range tc.wants {
					if !strings.Contains(problem.Message, want) {
						t.Errorf("message %q missing %q", problem.Message, want)
					}
				}
			})
		}
		return nil
	}))
}
