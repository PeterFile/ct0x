package platform_test

import (
	"errors"
	"net/http"
	"slices"
	"testing"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/platform"
	"agentworkspace/internal/store"
)

func TestConsoleDecisionReceiptsKeepOriginalTurnsAfterRestart(t *testing.T) {
	f, a, b := sharedGapRuns(t)
	other := sliceChannel(t, f.fixture, false)
	first := reportSharedGap(t, f, a, "财务样本", "ask finance")
	second := reportSharedGap(t, f, b, "客服样本", "ask support")
	if first.ID == second.ID || first.SourceMessageID == second.SourceMessageID || first.AuthorTurnID != a.identity.TurnID || second.AuthorTurnID != b.identity.TurnID {
		t.Fatal("同文不同来源的问题没有保留各自的消息和运行")
	}
	close(a.release)
	close(b.release)
	f.waitForSettled(t, a.identity.TurnID)
	f.waitForSettled(t, b.identity.TurnID)
	const text = "只看工作日"
	replies := make(map[domain.ID]domain.Decision)
	for i, question := range []domain.Decision{first, second} {
		path := "/api/v1/me/decisions/" + string(question.ID) + "/answer"
		send := func(key string) domain.Decision {
			t.Helper()
			in := domain.AnswerInput{Version: question.Version, Text: text}
			return libraryResponse[domain.Decision](t, libraryRequest(t, f.server, http.MethodPost, path, key, "", in), http.StatusOK)
		}
		answer := send("chat")
		for _, retry := range []domain.Decision{send("chat"), send("inbox")} {
			if answer.AnswerID == "" || answer.AnswerMessageID == "" || retry.AnswerID != answer.AnswerID || retry.AnswerMessageID != answer.AnswerMessageID {
				t.Fatal("重复作答未复用原回执")
			}
		}
		changed := domain.AnswerInput{Version: question.Version, Text: "也看周末"}
		if res := libraryRequest(t, f.server, http.MethodPost, path, "chat", "", changed); res.Code != http.StatusConflict {
			t.Fatalf("同键异载荷返回 %d", res.Code)
		}
		if i == 0 {
			if pending := sharedGapInbox(t, f); len(pending) != 1 || pending[0].ID != second.ID {
				t.Fatal("答复第一项改变了另一项待答问题")
			}
		}
		next := f.next(t)
		if next.identity.MemberID != question.OwnerMemberID || next.identity.Scope != question.Scope {
			t.Fatal("答复投递给了其他成员或频道")
		}
		close(next.release)
		f.waitForSettled(t, next.identity.TurnID)
		replies[question.ID] = answer
	}
	if replies[first.ID].AnswerID == replies[second.ID].AnswerID || replies[first.ID].AnswerMessageID == replies[second.ID].AnswerMessageID {
		t.Fatal("同文答复共用了回执")
	}
	api := reopenDecisionREST(t, f.fixture)
	read := func(scope domain.Scope) []domain.Decision {
		t.Helper()
		req := libraryRequest(t, api, http.MethodGet, scopedDecisionList(scope)+"&status=answered", "", "", nil)
		return libraryResponse[domain.Page[domain.Decision]](t, req, http.StatusOK).Items
	}
	if len(read(other.scope)) != 0 {
		t.Fatal("其他频道读到了问题回执")
	}
	receipts := read(f.scope)
	if len(receipts) != 2 {
		t.Fatalf("重启后应仅有两条回执，得到 %d", len(receipts))
	}
	for _, q := range []domain.Decision{first, second} {
		idx := slices.IndexFunc(receipts, func(r domain.Decision) bool { return r.ID == q.ID })
		if idx < 0 {
			t.Fatal("重启后缺失原问题")
		}
		got, answer := receipts[idx], replies[q.ID]
		if got.SourceMessageID != q.SourceMessageID || got.AuthorTurnID != q.AuthorTurnID || got.OwnerMemberID != q.OwnerMemberID ||
			got.AnswerID != answer.AnswerID || got.AnswerMessageID != answer.AnswerMessageID || got.AnswerText != text ||
			got.Status != domain.DecisionAnswered || got.AnswerProgress != domain.AnswerResumed {
			t.Fatal("答复回执与原消息、成员或实际运行不一致")
		}
	}
}

func scopedDecisionList(scope domain.Scope) string {
	return "/api/v1/me/pending-decisions?project_id=" + string(scope.ProjectID) + "&channel_id=" + string(scope.ChannelID)
}

func reopenDecisionREST(t *testing.T, f fixture) *http.Server {
	t.Helper()
	if err := errors.Join(f.s.Close(), f.db.Close()); err != nil {
		t.Fatal(err)
	}
	db, err := store.Open(f.databasePath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	})
	s, err := platform.New(f.serviceConfig, db, f.executor)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Error(err)
		}
	})
	f.s = s
	return libraryAPI(t, f)
}
