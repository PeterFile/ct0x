package platform_test

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"agentworkspace/internal/domain"
)

type withdrawReservedStore struct {
	domain.Store
	beforeView func()
}

func (s *withdrawReservedStore) View(ctx context.Context, fn func(domain.Reader) error) error {
	if s.beforeView != nil {
		s.beforeView()
	}
	return s.Store.View(ctx, fn)
}

func TestPublicationPromptWithdrawReservedCreate(t *testing.T) {
	f := newPublicationFixture(t)
	push := f.preview(t, domain.PublicationPush)
	f.remote(t, push)
	store := &withdrawReservedStore{Store: f.db}
	f.restart(t, store)
	name := filepath.Base(f.source)
	in := domain.MessageInput{TaskID: f.task.ID, Content: "请给「" + name + "」建 PR。"}
	request := f.message(t, in, key("reserved-create")).Message.ID
	store.beforeView = func() {
		var p domain.WorktreePublication
		err := f.db.View(f.ctx, func(r domain.Reader) error {
			var err error
			p, err = r.WorktreePublication(f.scope, f.task.ID, push.RepositoryKey)
			return err
		})
		if errors.Is(err, domain.NotFound) {
			return
		}
		if err != nil {
			t.Fatal(err)
		}
		if p.Action != domain.PublicationCreate || p.Status != "pending" {
			return
		}
		store.beforeView = nil
		if p.PublishedHead != push.Head || p.RemoteHead != push.Head || p.PullRequest != 0 {
			t.Fatal("create reserved before the expected push")
		}
		f.expectWrites(t, "push")
		if _, err := f.s.AddWorkInput(f.ctx, f.scope, f.task.ID, domain.WorkInput{Content: "请撤销给「" + name + "」创建 PR 的请求。"}, key("withdraw-reserved")); err != nil {
			t.Fatal(err)
		}
	}
	if err := f.s.RunPublicationRequestForTest(f.ctx, f.scope, request); err != nil {
		t.Fatal(err)
	}
	if store.beforeView != nil {
		t.Fatal("create reservation was never observed")
	}
	f.expectWrites(t, "push")
	f.restart(t, f.db)
	if replay := f.message(t, in, key("reserved-create")); replay.Message.ID != request {
		t.Fatal("replay created a different request")
	}
	if err := f.s.RunPublicationRequestForTest(f.ctx, f.scope, request); !errors.Is(err, domain.Invalid) {
		t.Fatalf("withdrawn request remained runnable: %v", err)
	}
	f.expectWrites(t, "push")
	const changed = "任务、仓库或发布版本已变化"
	if err := f.db.View(f.ctx, func(r domain.Reader) error {
		q, err := r.PublicationRequest(f.scope, request)
		if err != nil {
			return err
		}
		if q.State != domain.PublicationSettled || len(q.Targets) != 1 || !q.Targets[0].Revoked || q.Targets[0].Succeeded {
			t.Fatal("withdrawal was not persisted")
		}
		p, err := r.WorktreePublication(f.scope, f.task.ID, push.RepositoryKey)
		if err != nil {
			return err
		}
		if p.Action != domain.PublicationCreate || p.Status != "failed" || p.PublishedHead != push.Head || p.PullRequest != 0 || !strings.Contains(p.Message, "撤销") || strings.Contains(p.Message, changed) {
			t.Errorf("stored receipt: action=%s status=%s PR=%d reason=%q", p.Action, p.Status, p.PullRequest, p.Message)
		}
		items, err := r.TaskMessages(f.scope, f.task.ID, 0, 0)
		if err != nil {
			return err
		}
		revoked, confirmed := 0, 0
		for _, item := range items {
			m := item.Message
			if m.SenderID != domain.Platform || m.SourceKind != domain.SourcePlatform || m.TaskID != f.task.ID {
				continue
			}
			if strings.Contains(m.Content, changed) {
				t.Errorf("false version change: %q", m.Content)
			}
			if strings.HasPrefix(m.Content, name+"：已撤销") {
				revoked++
			}
			if strings.HasPrefix(m.Content, name+"：已确认推送") && strings.Contains(m.Content, "撤销") {
				confirmed++
			}
		}
		if revoked != 1 || confirmed != 1 {
			t.Errorf("expected one named withdrawal and one named push notice for %q, got %d and %d", name, revoked, confirmed)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}
