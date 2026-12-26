package platform

import (
	"errors"
	"fmt"
	"time"

	"agentworkspace/internal/contextpack"
	"agentworkspace/internal/domain"
)

const rootBudgetRunTime = 30 * time.Minute

type rootBudgetChildKind uint8

const (
	rootBudgetDiscussion rootBudgetChildKind = iota
	rootBudgetDelegation
	rootBudgetCoordinatorSplit
	rootBudgetFollowup
)

type rootBudgetStop struct {
	status      domain.DeliveryOutcomeStatus
	reason      string
	runtimeOnly bool
}

func (s rootBudgetStop) stopped() bool {
	return s.status != ""
}

func prepareRootBudgetBatch(tx domain.Transaction, events *[]domain.Event, batch []domain.Wakeup) ([]domain.Wakeup, error) {
	if len(batch) == 0 {
		return batch, nil
	}
	p, err := policy(tx, batch[0].Scope)
	if err != nil {
		return nil, err
	}
	p = discussionPolicy(p)
	allowed := make([]domain.Wakeup, 0, len(batch))
	activities := make([]domain.RootBudgetActivity, 0, len(batch))
	for i, wake := range batch {
		activity, existing, err := rootBudgetForWake(tx, wake)
		if err != nil {
			return nil, err
		}
		usage, err := tx.RootBudgetUsage(wake.Scope, activity.RootMessageID, "", "", now())
		if err != nil {
			return nil, err
		}
		stop, err := runBudgetStop(tx, activity, wake, usage, p)
		if err != nil {
			return nil, err
		}
		if stop.stopped() {
			if err := recordRootBudgetStop(tx, events, activity, wake.TaskID, stop, usage, false); err != nil {
				return nil, err
			}
			if err := suppressWake(tx, events, wake); err != nil {
				return nil, err
			}
			if err := settleSuppressedDelegation(tx, events, wake); err != nil {
				return nil, err
			}
			if wake.TaskID != "" {
				emit(events, domain.EventTask, wake.Scope, wake.TaskID)
			}
			if i == 0 {
				return nil, releaseRootBudgetRetryPeers(tx, batch)
			}
			continue
		}
		if wake.Reason == "delegation_report" && usage.RunTime >= rootBudgetRunTime {
			if err := tx.InsertAudit(domain.AuditEvent{ID: newID(), Scope: wake.Scope, ActorID: domain.Platform, Type: "runtime_reserved",
				EntityType: "root_budget_summary", EntityID: wake.ID, Payload: auditPayload(wake.DeliveryID), CreatedAt: now()}); err != nil {
				return nil, err
			}
		}
		allowed = append(allowed, wake)
		if !existing {
			activities = append(activities, activity)
		}
	}
	for _, activity := range activities {
		if err := tx.InsertRootBudgetActivity(activity); err != nil {
			return nil, err
		}
	}
	return allowed, nil
}

func releaseRootBudgetRetryPeers(tx domain.Transaction, batch []domain.Wakeup) error {
	retry := batch[0].RetryOfTurnID
	if retry == "" {
		return nil
	}
	for _, peer := range batch[1:] {
		if peer.State == domain.WakeupPending && peer.RetryOfTurnID == retry {
			peer.RetryOfTurnID = ""
			if err := tx.SaveWakeup(peer); err != nil {
				return err
			}
		}
	}
	return nil
}

func rootBudgetForWake(r domain.Reader, wake domain.Wakeup) (domain.RootBudgetActivity, bool, error) {
	activity, err := r.RootBudgetActivity(wake.Scope, wake.DeliveryID)
	if !errors.Is(err, domain.NotFound) {
		return activity, err == nil, err
	}
	delivery, err := r.Delivery(wake.Scope, wake.DeliveryID)
	if err != nil {
		return activity, false, err
	}
	activity = domain.RootBudgetActivity{Scope: wake.Scope, DeliveryID: delivery.ID, RootMessageID: delivery.MessageID, RecipientID: wake.MemberID}
	if wake.TaskID == "" {
		return activity, false, nil
	}
	source, err := r.Message(wake.Scope, delivery.MessageID)
	if err != nil {
		return activity, false, err
	}
	if source.SourceKind == domain.SourceUser || source.SourceKind == domain.SourcePolicy || wake.Reason == "start_attempt" {
		return activity, false, nil
	}
	task, err := r.Task(wake.Scope, wake.TaskID)
	if err != nil || task.Mandate == nil {
		return activity, false, err
	}
	origin, err := authoritySourceCurrent(r, wake.Scope, task.Mandate.OriginMessageID)
	if err != nil {
		return activity, false, err
	}
	if origin.ID != "" {
		activity.RootMessageID = origin.ID
	}
	return activity, false, nil
}

func prepareRootBudgetActorChild(tx domain.Transaction, events *[]domain.Event, author domain.Turn, actor, recipient domain.ID,
	kind rootBudgetChildKind, p domain.Policy) (domain.RootBudgetActivity, rootBudgetStop, error) {
	parent, err := tx.RootBudgetActivity(author.Scope, author.DeliveryID)
	if err != nil {
		return parent, rootBudgetStop{}, err
	}
	if actor == "" {
		actor = author.MemberID
	}
	return prepareRootBudgetEdge(tx, events, parent, actor, recipient, domain.Wakeup{TaskID: author.TaskID}, kind, p)
}

func prepareRootBudgetEdge(tx domain.Transaction, events *[]domain.Event, activity domain.RootBudgetActivity, actor, recipient domain.ID, wake domain.Wakeup,
	kind rootBudgetChildKind, p domain.Policy) (domain.RootBudgetActivity, rootBudgetStop, error) {
	activity.DeliveryID, activity.ActorID, activity.RecipientID = "", actor, recipient
	activity.Directed = kind != rootBudgetFollowup && kind != rootBudgetCoordinatorSplit
	if kind != rootBudgetFollowup {
		notice, err := tx.Message(activity.Scope, rootBudgetNoticeID(activity.RootMessageID))
		if err == nil {
			reason := notice.Content
			if reason == "" {
				reason = "本次请求已触发协作熔断，已停止安排新的活动"
			}
			return activity, rootBudgetStop{status: domain.DeliveryOutcomeCircuitOpen, reason: reason}, nil
		}
		if !errors.Is(err, domain.NotFound) {
			return activity, rootBudgetStop{}, err
		}
	}
	switch kind {
	case rootBudgetDiscussion:
		activity.DiscussionHops++
	case rootBudgetDelegation, rootBudgetCoordinatorSplit:
		activity.DelegationDepth++
	}
	usage, err := tx.RootBudgetUsage(activity.Scope, activity.RootMessageID, actor, recipient, now())
	if err != nil {
		return activity, rootBudgetStop{}, err
	}
	stop, err := runBudgetStop(tx, activity, wake, usage, p)
	if err != nil {
		return activity, stop, err
	}
	if stop.stopped() {
		return activity, stop, recordRootBudgetStop(tx, events, activity, wake.TaskID, stop, usage, false)
	}
	if activity.Directed {
		switch {
		case usage.DirectedWakeups >= p.DiscussionBudget:
			stop = rootBudgetStop{status: domain.DeliveryOutcomeBudgetExhausted, reason: "定向唤醒次数已达上限"}
		case usage.PairWakeups >= 2:
			stop = rootBudgetStop{status: domain.DeliveryOutcomeBudgetExhausted, reason: "这两位成员的互派次数已达上限"}
		case activity.DiscussionHops > p.MaxInviteHops:
			stop = rootBudgetStop{status: domain.DeliveryOutcomeHopLimit, reason: "讨论接力已达上限"}
		case activity.DelegationDepth > maxDelegationDepth(p):
			stop = rootBudgetStop{status: domain.DeliveryOutcomeBudgetExhausted, reason: "委派深度已达上限"}
		}
	} else if kind == rootBudgetCoordinatorSplit && activity.DelegationDepth > maxDelegationDepth(p) {
		stop = rootBudgetStop{status: domain.DeliveryOutcomeBudgetExhausted, reason: "委派深度已达上限"}
	}
	if stop.stopped() {
		err = recordRootBudgetStop(tx, events, activity, wake.TaskID, stop, usage, kind == rootBudgetDiscussion && actor != domain.LocalUser)
	}
	return activity, stop, err
}

func collaborationBudget(r domain.Reader, job run, task domain.TaskDetails, p domain.Policy, stage discussionStage) (*contextpack.CollaborationBudget, error) {
	canDiscuss := (stage == openDiscussion || stage == privateDiscussion || task.ID != "") &&
		policyWorkerAllowed(p, job.member.ID) && memberAllowsTool(job.member, domain.ToolSendMessage)
	preparation := delegationPolicy(p, task)
	canDelegate := task.ID != "" && preparationAllowed(preparation) && memberAllowsTool(job.member, domain.ToolDelegateWork)
	if !canDiscuss && !canDelegate {
		return nil, nil
	}

	root, err := r.RootBudgetActivity(job.turn.Scope, job.turn.DeliveryID)
	if err != nil {
		return nil, err
	}
	usage, err := r.RootBudgetUsage(root.Scope, root.RootMessageID, "", "", now())
	if err != nil {
		return nil, err
	}
	discussion := discussionPolicy(p)
	budget := &contextpack.CollaborationBudget{
		Instruction:              "Shared budget remaining at the start of this turn. New activity must fit all applicable limits. The platform rechecks them at delivery.",
		NewTurnsLeft:             max(0, maxRootTurns(discussion)-usage.Turns),
		SharedRuntimeSecondsLeft: int64(max(0, rootBudgetRunTime-usage.RunTime) / time.Second),
		DirectedWakeupsLeft:      max(0, discussion.DiscussionBudget-usage.DirectedWakeups),
	}
	if _, err := r.Message(root.Scope, rootBudgetNoticeID(root.RootMessageID)); err == nil {
		budget.DirectedWakeupsLeft = 0
	} else if !errors.Is(err, domain.NotFound) {
		return nil, err
	}
	if canDiscuss {
		budget.DiscussionHopsLeft = new(max(0, discussion.MaxInviteHops-root.DiscussionHops))
	}
	if canDelegate {
		count, err := r.DelegationCount(root.Scope, task.ID)
		if err != nil {
			return nil, err
		}
		budget.TaskDelegationsLeft = new(max(0, delegationLimit(preparation)-count))
		budget.DelegationDepthLeft = new(max(0, maxDelegationDepth(preparation)-root.DelegationDepth))
	}
	return budget, nil
}

func maxRootTurns(p domain.Policy) int {
	return max(8, 1+p.DiscussionBudget)
}

func runBudgetStop(r domain.Reader, activity domain.RootBudgetActivity, wake domain.Wakeup, usage domain.RootBudgetUsage, p domain.Policy) (rootBudgetStop, error) {
	if usage.Turns >= maxRootTurns(p) {
		return rootBudgetStop{status: domain.DeliveryOutcomeBudgetExhausted, reason: "本次请求的运行轮数已达上限"}, nil
	}
	if usage.RunTime < rootBudgetRunTime {
		return rootBudgetStop{}, nil
	}
	allowed, err := reservedOwnerWork(r, activity, wake)
	if err != nil || allowed {
		return rootBudgetStop{}, err
	}
	return rootBudgetStop{status: domain.DeliveryOutcomeBudgetExhausted, reason: "本次请求的累计运行时长已达上限", runtimeOnly: true}, nil
}

func bindRootBudgetDelivery(tx domain.Transaction, activity domain.RootBudgetActivity, delivery domain.Delivery) error {
	activity.DeliveryID = delivery.ID
	return tx.InsertRootBudgetActivity(activity)
}

func recordDiscussionBudgetStop(tx domain.Transaction, events *[]domain.Event, activity domain.RootBudgetActivity, message domain.Message, reason string) error {
	usage, err := tx.RootBudgetUsage(activity.Scope, activity.RootMessageID, "", "", now())
	if err != nil {
		return err
	}
	return recordRootBudgetStop(tx, events, activity, message.TaskID, rootBudgetStop{reason: reason}, usage, message.SourceKind == domain.SourceMember)
}

func recordRootBudgetStop(tx domain.Transaction, events *[]domain.Event, activity domain.RootBudgetActivity, task domain.ID,
	stop rootBudgetStop, usage domain.RootBudgetUsage, discussion bool) error {
	id := rootBudgetNoticeID(activity.RootMessageID)
	if _, err := tx.Message(activity.Scope, id); !errors.Is(err, domain.NotFound) {
		return err
	}
	if stop.runtimeOnly {
		if err := tx.InsertAudit(domain.AuditEvent{ID: newID(), Scope: activity.Scope, ActorID: domain.Platform, Type: "runtime_exhausted",
			EntityType: "root_budget_notice", EntityID: id, Payload: auditPayload(activity.RootMessageID), CreatedAt: now()}); err != nil {
			return err
		}
	}
	_, err := insertMessage(tx, events, domain.Message{ID: id, Scope: activity.Scope, SubareaID: task, TaskID: task, SenderID: domain.Platform,
		Background: discussion && task == "",
		SourceKind: domain.SourcePlatform, ReplyToMessageID: activity.RootMessageID, CreatedAt: now(),
		Content: fmt.Sprintf("%s，已停止安排新的活动。已有 %d 次运行结束，已安排 %d 次定向唤醒。可查看已有结果，再决定是否继续。",
			stop.reason, usage.FinishedTurns, usage.DirectedWakeups)})
	return err
}

func rootBudgetNoticeID(root domain.ID) domain.ID {
	return domain.ID("root-budget-" + hash(string(root)))
}
