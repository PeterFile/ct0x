package platform

import (
	"context"
	"errors"
	"slices"

	"agentworkspace/internal/domain"
)

func (s *Service) DeadLetters(ctx context.Context, scope domain.Scope, q domain.DeadLetterQuery) (domain.Page[domain.DeadLetter], error) {
	return view(ctx, s, func(r domain.Reader) (domain.Page[domain.DeadLetter], error) {
		var page domain.Page[domain.DeadLetter]
		switch q.State {
		case "":
			q.State = domain.DeadLetterOpen
		case "all", domain.DeadLetterOpen, domain.DeadLetterArchived, domain.DeadLetterReplayed:
		default:
			return page, domain.Invalid
		}
		switch q.Stage {
		case "", domain.DeadLetterRoute, domain.DeadLetterDelivery, domain.DeadLetterRecovery:
		default:
			return page, domain.Invalid
		}
		if _, err := r.Channel(scope); err != nil {
			return page, err
		}
		rows, err := r.DeadLetters(scope, q, nil)
		if err != nil {
			return page, err
		}
		page.Items = make([]domain.DeadLetter, 0, len(rows.Items))
		page.NextCursor = rows.NextCursor
		history := make(map[domain.ID][]domain.DeadLetterEvent)
		for _, row := range rows.Items {
			if err := deadLetterOptions(r, &row); err != nil {
				return page, err
			}
			if _, found := history[row.Message.ID]; !found {
				events, err := r.DeadLetterHistory(scope, row.Message.ID)
				if err != nil {
					return page, err
				}
				history[row.Message.ID] = events
			}
			row.History = history[row.Message.ID]
			page.Items = append(page.Items, row.DeadLetter)
		}
		return page, nil
	})
}

func deadLetterOptions(r domain.Reader, row *domain.DeadLetterRecord) error {
	m := row.Message
	row.CanReplay, row.CanReassign, row.Advice = false, false, ""
	switch {
	case row.State != domain.DeadLetterOpen:
		return nil
	case row.Stage == domain.DeadLetterRecovery:
		row.Advice = "请核对原消息的工作结果。结果未确认前不能重放。"
		return nil
	case m.SourceKind == domain.SourcePlatform:
		row.Advice = "请在「自动化」中核对执行历史。此处不能重放或改派定时消息。"
		return nil
	case m.SourceKind != domain.SourceUser || m.SenderID != domain.LocalUser:
		row.Advice = "这是成员发出的消息，请回到原讨论查看权限和协作额度。"
		return nil
	case row.Stage == domain.DeadLetterRoute:
		if m.Route == nil || m.Route.Status != domain.MessageRouteUnavailable || len(m.Route.RecipientMemberIDs) != 0 || m.Route.WorkInputState != "" {
			row.Advice = "原消息已有投递或任务输入，请查看原消息。"
			return nil
		}
		if err := checkDeadLetterRoot(r, row); err != nil || row.Advice != "" {
			return err
		}
		row.CanReplay, row.CanReassign = true, true
		return nil
	case m.Route == nil || len(row.RecipientMemberIDs) != 1:
		row.Advice = "原消息缺少可核对的投递记录，请定位原消息查看回复。"
		return nil
	case m.TaskID != "" || m.SubareaID != "":
		row.Advice = "请前往原任务检查当前负责人和任务状态，再继续处理。"
		return nil
	case discussionRequest(m) == privateDiscussion:
		row.Advice = "请查看原私下讨论，不能单独重放讨论邀请。"
		return nil
	}
	if row.WakeupID != "" {
		w, err := r.Wakeup(row.WakeupID)
		if err != nil {
			return err
		}
		if w.Reason != "message" && w.Reason != independentReply || w.TaskID != "" {
			row.Advice = "原讨论受成员、分支和协作额度限制，不能单独重放。"
			return nil
		}
		safe, err := r.UnsentDelivery(w)
		if err != nil {
			return err
		}
		if !safe {
			row.Advice = "暂时无法确认是否已写入，请先核对原消息和文件变更。"
			return nil
		}
	} else if m.Route.SteerState != domain.SteerStateRejected && !slices.ContainsFunc(m.Route.DeliveryOutcomes, func(o domain.RecipientDeliveryOutcome) bool {
		return o.Status == domain.DeliveryOutcomeRecipientUnavailable && slices.Contains(row.RecipientMemberIDs, o.RecipientMemberID)
	}) {
		row.Advice = "原投递受到讨论策略或任务状态限制，请回到原消息处理。"
		return nil
	}
	if err := checkDeadLetterRoot(r, row); err != nil || row.Advice != "" {
		return err
	}
	if row.WakeupID != "" {
		member, err := r.Member(m.Scope, row.RecipientMemberIDs[0])
		if err != nil {
			return err
		}
		if member.Status != domain.MemberActive {
			row.Advice = "原收件人已离开频道，请改派给其他成员。"
			row.CanReassign = true
			return nil
		}
	}
	row.CanReplay, row.CanReassign = true, true
	return nil
}

func checkDeadLetterRoot(r domain.Reader, row *domain.DeadLetterRecord) error {
	m := row.Message
	if _, err := r.Discussion(m.Scope, m.ID); !errors.Is(err, domain.NotFound) {
		row.Advice = "请在原讨论内处理，不能绕过讨论分支和协作额度。"
		return err
	}
	if _, err := r.Message(m.Scope, rootBudgetNoticeID(m.ID)); !errors.Is(err, domain.NotFound) {
		row.Advice = "原消息已触发协作额度限制，不能重放。"
		return err
	}
	return nil
}

func (s *Service) ResolveDeadLetters(ctx context.Context, scope domain.Scope, in domain.DeadLetterInput, mutation domain.Mutation) (domain.DeadLetterResult, error) {
	out, err := mutateScope(ctx, s, "resolve_dead_letters", domain.LocalUser, scope, mutation, func(tx domain.Transaction, events *[]domain.Event) (domain.DeadLetterResult, error) {
		var result domain.DeadLetterResult
		if in.Action != domain.DeadLetterReplay && in.Action != domain.DeadLetterArchive || len(in.Items) == 0 || len(in.Items) > 100 {
			return result, domain.Invalid
		}
		ids := make([]domain.ID, 0, len(in.Items))
		for _, item := range in.Items {
			if item.ID == "" || len(item.ID) > 512 || len(item.RecipientMemberIDs) > maxChatRecipients || !validRecipientIDs(item.RecipientMemberIDs) ||
				in.Action == domain.DeadLetterArchive && len(item.RecipientMemberIDs) > 0 {
				return result, domain.Invalid
			}
			ids = append(ids, item.ID)
		}
		rows, err := tx.DeadLetters(scope, domain.DeadLetterQuery{State: "all", PageQuery: domain.PageQuery{Limit: len(ids)}}, ids)
		if err != nil {
			return result, err
		}
		byID := make(map[domain.ID]domain.DeadLetterRecord, len(rows.Items))
		for _, row := range rows.Items {
			byID[row.ID] = row
		}
		for _, item := range in.Items {
			row := byID[item.ID]
			receipt, err := s.resolveDeadLetter(tx, events, &row, in.Action, item)
			if err != nil {
				return result, err
			}
			byID[item.ID] = row
			result.Items = append(result.Items, receipt)
		}
		return result, nil
	})
	if err == nil && in.Action == domain.DeadLetterReplay {
		s.signalMessageRoutes()
	}
	return out, err
}

func (s *Service) resolveDeadLetter(tx domain.Transaction, events *[]domain.Event, row *domain.DeadLetterRecord, action domain.DeadLetterAction, item domain.DeadLetterItem) (domain.DeadLetterReceipt, error) {
	receipt := domain.DeadLetterReceipt{ID: item.ID, Status: domain.DeadLetterSkipped, Detail: "记录已变化或不在当前频道，请刷新后重试。"}
	if row.ID == "" {
		return receipt, nil
	}
	targets := discussionRecipients(item.RecipientMemberIDs)
	state := domain.DeadLetterArchived
	if action == domain.DeadLetterReplay {
		state = domain.DeadLetterReplayed
	}
	if row.State != domain.DeadLetterOpen {
		if row.State == state && slices.Equal(row.TargetIDs, targets) {
			receipt.Status, receipt.Detail = domain.DeadLetterUnchanged, "本次失败已按相同方式处理。"
		}
		return receipt, nil
	}
	if action == domain.DeadLetterReplay {
		message, err := tx.Message(row.Message.Scope, row.Message.ID)
		if err != nil {
			return receipt, err
		}
		row.Message = message
		if err := deadLetterOptions(tx, row); err != nil {
			return receipt, err
		}
		if len(targets) == 0 && !row.CanReplay || len(targets) > 0 && !row.CanReassign {
			receipt.Detail = row.Advice
			return receipt, nil
		}
		reason, err := s.replayDeadLetter(tx, events, *row, targets)
		if err != nil {
			return receipt, err
		}
		if reason != "" {
			receipt.Detail = reason
			return receipt, nil
		}
		receipt.Detail = "已请求重放，请查看接收结果。"
	} else {
		receipt.Detail = "已归档，保留原消息和投递记录。"
	}
	if err := tx.RecordDeadLetterAction(row.DeadLetter, state, targets, now()); err != nil {
		return receipt, err
	}
	row.State, row.TargetIDs = state, targets
	receipt.Status = state
	emitMessage(events, row.Message)
	return receipt, nil
}

func (s *Service) replayDeadLetter(tx domain.Transaction, events *[]domain.Event, row domain.DeadLetterRecord, targets []domain.ID) (string, error) {
	m := row.Message
	if len(targets) == 0 && row.Stage != domain.DeadLetterRoute {
		targets = row.RecipientMemberIDs
	}
	if len(targets) > 0 {
		setup, err := s.channelSetup(tx, m.Scope)
		if err != nil {
			return "", err
		}
		_, unavailable, err := s.chatRecipients(tx, setup, targets)
		if err != nil {
			return "", err
		}
		if unavailable {
			return "收件人不可用，请检查频道成员或改派。", nil
		}
	}
	if row.Stage == domain.DeadLetterRoute {
		prior, err := tx.LatestMessageDispatch(m.Scope, m.ID)
		if err != nil {
			return "", err
		}
		if prior.State != "unavailable" || row.ID != "route:"+prior.SourceID {
			return "路由已变化，请刷新后重试。", nil
		}
		if len(targets) == 0 {
			targets = prior.Input.RecipientMemberIDs
		}
		return "", saveMessageRoute(tx, m, targets, &prior)
	}
	if len(targets) != 1 {
		return "单个失败收件人只能改派给一位成员。", nil
	}
	target := targets[0]
	original := row.RecipientMemberIDs[0]
	var delivery domain.Delivery
	if target == original && row.WakeupID != "" {
		w, err := tx.Wakeup(row.WakeupID)
		if err != nil {
			return "", err
		}
		if err := tx.RequeueDeadLetter(w, now()); err != nil {
			return "", err
		}
		emit(events, domain.EventDelivery, m.Scope, w.DeliveryID)
		delivery = domain.Delivery{ID: w.DeliveryID, RecipientMemberID: target}
	} else {
		prior, err := tx.DiscussionParticipants(m.Scope, m.ID)
		if err != nil {
			return "", err
		}
		if slices.Contains(prior, target) || target != original && slices.ContainsFunc(m.Route.DeliveryOutcomes, func(o domain.RecipientDeliveryOutcome) bool { return o.RecipientMemberID == target }) {
			return "这位成员已有投递记录，请选择其他成员。", nil
		}
		reason := "message"
		if row.WakeupID != "" {
			w, err := tx.Wakeup(row.WakeupID)
			if err != nil {
				return "", err
			}
			reason = w.Reason
		}
		d, err := enqueue(tx, events, m, target, domain.Wakeup{Reason: reason})
		if err != nil {
			return "", err
		}
		delivery = d
	}
	if m.Route.SteerState != "" {
		return "", nil
	}
	outcomes := slices.DeleteFunc(slices.Clone(m.Route.DeliveryOutcomes), func(o domain.RecipientDeliveryOutcome) bool { return o.RecipientMemberID == original })
	outcomes = append(outcomes, domain.RecipientDeliveryOutcome{RecipientMemberID: target, DeliveryID: delivery.ID, Status: domain.DeliveryOutcomeQueued})
	recipients := slices.DeleteFunc(slices.Clone(m.Route.RecipientMemberIDs), func(id domain.ID) bool { return id == original })
	recipients = append(recipients, target)
	slices.Sort(recipients)
	facts := messageRouteFacts{Recovered: true, Route: domain.MessageRouteReceipt{Status: m.Route.Status,
		RecipientMemberIDs: recipients, DeliveryOutcomes: outcomes, Detail: summarizeDeliveryNotice(outcomes)}}
	proposal, ok, err := messageRouteProposal(tx, m)
	if err != nil {
		return "", err
	}
	if ok {
		facts.Proposal = &proposal
	}
	return "", insertMessageRouteEvent(tx, m, messageRouteReceipt, facts)
}

func replayableChatReceipt(w domain.Wakeup, receipt domain.ExecutionReceipt) bool {
	return w.TaskID == "" && (w.Reason == "message" || w.Reason == independentReply) && receipt.AcceptedAt == nil &&
		receipt.Text == "" && len(receipt.Tools) == 0 && !receipt.ToolsCropped && receipt.NativeWorker == nil &&
		receipt.WorktreeVolumeLease == nil && receipt.WorktreeVolumeLaunchStopped == nil && receipt.Usage == nil &&
		receipt.FirstCallUsage == nil && len(receipt.UsageCalls) == 0 && receipt.Accounting == nil
}
