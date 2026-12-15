package platform

import (
	"errors"
	"slices"

	"agentworkspace/internal/domain"
)

func policyWorkerAllowed(p domain.Policy, member domain.ID) bool {
	return len(p.AllowedWorkerIDs) == 0 || slices.Contains(p.AllowedWorkerIDs, member)
}

func taskAuthority(r domain.Reader, scope domain.Scope, task domain.TaskDetails) (domain.Policy, error) {
	m := task.Mandate
	if m == nil || m.TaskRevision != task.Revision || m.TaskID != task.ID {
		return domain.Policy{}, domain.PreconditionFailed
	}
	p, err := policy(r, scope)
	if err != nil {
		return p, err
	}
	if m.Status != domain.MandateActive || m.Scope != scope {
		return p, domain.PreconditionFailed
	}
	_, err = authoritySourceCurrent(r, scope, m.OriginMessageID)
	return p, err
}

func authoritySourceCurrent(r domain.Reader, scope domain.Scope, id domain.ID) (domain.Message, error) {
	if id == "" {
		return domain.Message{}, nil
	}
	source, err := r.Message(scope, id)
	if err == nil && source.SourceKind == domain.SourcePolicy && source.ReplyToMessageID != "" {
		source, err = r.Message(scope, source.ReplyToMessageID)
	}
	if errors.Is(err, domain.NotFound) {
		return source, domain.PreconditionFailed
	}
	return source, err
}
