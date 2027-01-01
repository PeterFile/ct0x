package platform

import (
	"strings"
	"time"

	"agentworkspace/internal/contextpack"
	"agentworkspace/internal/domain"
)

const maxChatBatchCount = 16
const maxChatBatchBytes = maxPromptBytes / 3

func pendingRunBatch(r domain.Reader, first domain.Wakeup, trigger domain.Message, project domain.Project) ([]domain.Wakeup, int64, error) {
	batch := []domain.Wakeup{first}
	if first.RetryOfTurnID != "" {
		prior, err := r.Turn(first.RetryOfTurnID)
		if err != nil {
			return nil, 0, err
		}
		if prior.WakeupID != first.ID {
			return nil, 0, domain.Conflict
		}
		wakeups, err := r.TurnWakeups(prior.ID)
		if err != nil {
			return nil, 0, err
		}
		for _, wake := range wakeups {
			if wake.RetryOfTurnID != prior.ID || wake.State != domain.WakeupPending {
				return nil, 0, domain.PreconditionFailed
			}
			if wake.ID != first.ID {
				batch = append(batch, wake)
			}
		}
		if first.TaskID != "" && first.AttemptID != "" {
			x, err := r.CurrentExecutorSwitch(first.AssignmentID)
			if err != nil {
				return nil, 0, err
			}
			if x.Status == domain.SwitchReady && x.WakeupID == first.ID && x.DeliveryID == first.DeliveryID {
				additional, err := r.PendingExecutorInputs(first)
				if err != nil {
					return nil, 0, err
				}
				through, err := r.TaskMessageTail(first.Scope, first.TaskID)
				return append(batch, additional...), through, err
			}
		}
		return batch, prior.ContextThrough, nil
	}
	if first.TaskID != "" {
		through, err := r.TaskMessageTail(first.Scope, first.TaskID)
		return batch, through, err
	}
	through := trigger.Sequence
	if first.Reason != "message" || discussionRequest(trigger) != publicChat || strings.HasPrefix(trigger.Content, artifactRequestPrefix) {
		return batch, through, nil
	}
	wakeups, err := r.PendingChatWakeups(first.Scope, first.MemberID, maxChatBatchCount)
	if err != nil {
		return nil, 0, err
	}
	body, err := contextpack.MarshalPrompt(trigger)
	if err != nil {
		return nil, 0, err
	}
	projectChat := project.RootPath != "" && trigger.SubareaID == ""
	var held bool
	if projectChat {
		held, err = chatWorkBlocked(r, trigger)
		if err != nil {
			return nil, 0, err
		}
	}
	used := len(body)
	found := false
	for _, wake := range wakeups {
		if wake.ID == first.ID {
			found = true
			continue
		}
		if !found {
			if wake.Reason == "message" {
				return nil, 0, domain.Conflict
			}
			continue
		}
		if wake.Reason != "message" || wake.RetryOfTurnID != "" {
			break
		}
		delivery, err := r.Delivery(first.Scope, wake.DeliveryID)
		if err != nil {
			return nil, 0, err
		}
		message, err := r.Message(first.Scope, delivery.MessageID)
		if err != nil {
			return nil, 0, err
		}
		if message.SubareaID != trigger.SubareaID || separateDiscussionInput(trigger, message) || strings.HasPrefix(message.Content, artifactRequestPrefix) {
			break
		}
		if projectChat {
			blocked, err := chatWorkBlocked(r, message)
			if err != nil {
				return nil, 0, err
			}
			if blocked != held || sharedGitRequest(message) != sharedGitRequest(trigger) {
				break
			}
		}
		body, err := contextpack.MarshalPrompt(message)
		if err != nil {
			return nil, 0, err
		}
		if used+len(body)+1 > maxChatBatchBytes {
			break
		}
		used += len(body) + 1
		through = message.Sequence
		batch = append(batch, wake)
	}
	return batch, through, nil
}

func separateDiscussionInput(first, next domain.Message) bool {
	switch discussionRequest(next) {
	case privateDiscussion:
		return true
	case openDiscussion:
		return next.ReplyToMessageID == "" || next.ReplyToMessageID != first.ReplyToMessageID ||
			len(next.RecipientMemberIDs) != 0 || messageWorkIntent(next) != workHeld || jointDiscussion.MatchString(next.Content)
	default:
		return false
	}
}

func claimRunBatch(tx domain.Transaction, turn domain.Turn, batch []domain.Wakeup) error {
	for _, wake := range batch {
		wake.State, wake.UpdatedAt = domain.WakeupClaimed, turn.CreatedAt
		wake.RetryOfTurnID, wake.NotBefore = "", nil
		if err := tx.SaveWakeup(wake); err != nil {
			return err
		}
		if wake.ID != turn.WakeupID {
			if err := tx.InsertTurnWakeup(turn.ID, wake.ID); err != nil {
				return err
			}
		}
	}
	return nil
}

func acceptRunBatch(tx domain.Transaction, events *[]domain.Event, turn domain.Turn, at time.Time) error {
	wakeups, err := tx.TurnWakeups(turn.ID)
	if err != nil {
		return err
	}
	for _, wake := range wakeups {
		if err := tx.AcceptDelivery(wake.DeliveryID, at); err != nil {
			return err
		}
		emit(events, domain.EventDelivery, turn.Scope, wake.DeliveryID)
	}
	return nil
}

func saveFinishedWake(tx domain.Transaction, events *[]domain.Event, wake domain.Wakeup) error {
	if err := tx.SaveWakeup(wake); err != nil {
		return err
	}
	if queuedDelegateTurn(wake.Reason) != "" {
		return completeTaskIfReady(tx, events, wake.Scope, wake.TaskID)
	}
	if !isDiscussionWake(wake.Reason) {
		return nil
	}
	if wake.Reason == discussionInvitation && (wake.State == domain.WakeupSettled || wake.State == domain.WakeupSuppressed) {
		if err := unblockPrivateDiscussion(tx, events, wake); err != nil {
			return err
		}
	}
	taskID, err := tx.TaskForDiscussionWake(wake)
	if err != nil {
		return err
	}
	return completeTaskIfReady(tx, events, wake.Scope, taskID)
}

func settleRunBatch(tx domain.Transaction, events *[]domain.Event, turn domain.Turn, state domain.WakeupState) error {
	wakeups, err := tx.TurnWakeups(turn.ID)
	if err != nil {
		return err
	}
	for _, wake := range wakeups {
		wake.State, wake.UpdatedAt = state, turn.UpdatedAt
		if err := saveFinishedWake(tx, events, wake); err != nil {
			return err
		}
	}
	return nil
}
