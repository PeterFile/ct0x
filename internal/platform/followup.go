package platform

import (
	"regexp"
	"strings"

	"agentworkspace/internal/domain"
)

type workReference struct {
	origin domain.Message
	owner  domain.ID
}

var reviewRequest = regexp.MustCompile(`(?i:\breview\b)|评审|点评|提意见`)
var followupChange = regexp.MustCompile(`^(?:@\S+\s+)*(?:请|帮我|麻烦|现在|这次|本次|再|继续|接着|重新|还要|需要|\s)*(?:修改|修复|修一下|继续修|调整|变更|补充|增加|添加|新增|加上|加一|加个|改|移除|删除|替换|优化|完善|(?:把|将|给).{1,70}(?:改|换|加|移除|删除|替换|调))`)

func asksForChange(body string) bool {
	text := directoryQuotes.ReplaceAllString(body, " ")
	return !isProgressOnly(text) && !strings.ContainsAny(text, "?？") && !reviewRequest.MatchString(text) &&
		currentWorkClause(text, followupChange.MatchString)
}

func completedWorkReference(r domain.Reader, source, quote domain.Message) (*workReference, error) {
	id := source.TaskID
	if quote.ID != "" {
		if id != "" && quote.TaskID != "" && quote.TaskID != id {
			return nil, domain.PreconditionFailed
		}
		ref, err := r.TaskForWorkMessage(source.Scope, quote.ID)
		if err != nil {
			return nil, err
		}
		if id != "" && ref != "" && ref != id {
			return nil, domain.PreconditionFailed
		}
		if id == "" {
			id = ref
		}
	}
	if id == "" {
		return nil, nil
	}
	task, err := r.Task(source.Scope, id)
	if err != nil || task.Status != domain.TaskCompleted {
		return nil, err
	}
	origin, err := r.TaskTextOrigin(source.Scope, id)
	if err != nil {
		return nil, err
	}
	ref := &workReference{owner: task.AssigneeMemberID}
	if origin.MessageID != "" && !origin.ApprovedDraft {
		ref.origin, err = priorRequest(r, source, origin.MessageID)
		if err != nil {
			return nil, err
		}
	}
	return ref, nil
}

func priorRequest(r domain.Reader, source domain.Message, id domain.ID) (domain.Message, error) {
	original, _, err := currentTaskTextSource(r, source, id)
	if err != nil {
		return domain.Message{}, err
	}
	if original.Sequence >= source.Sequence {
		return domain.Message{}, taskTextStale
	}
	record, err := r.Idempotency(admissionRecord(original))
	if err != nil {
		if staleMessageRoute(err) {
			return domain.Message{}, taskTextStale
		}
		return domain.Message{}, err
	}
	if record == nil || len(record.Result) == 0 {
		return domain.Message{}, taskTextStale
	}
	return original, nil
}
