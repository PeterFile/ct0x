package routeproposal

import (
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"agentworkspace/internal/domain"
)

const (
	MaxRequirementBytes = 1024
	currentMessageRef   = "U0"
)

type SupplementalRequirement struct {
	MessageID domain.ID
	Quote     string
}

func CanProposeRequirement(intent Intent) bool {
	switch intent {
	case Discuss, NewWork, ContinueTask:
		return true
	default:
		return false
	}
}

func RequirementMatchesSource(quote, source string) bool {
	return len(quote) <= MaxRequirementBytes && utf8.ValidString(quote) &&
		strings.TrimSpace(quote) != "" && strings.Contains(source, quote)
}

func (r Request) decodeObjective(raw []byte, intent Intent) (domain.ID, error) {
	if jsonNull(raw) {
		return "", nil
	}
	ref, err := jsonText(raw, len(historyReference(len(r.sources))))
	source := r.sources[ref]
	if (intent != NewWork && intent != ContinueTask) || err != nil || source.ID == "" {
		return "", errors.New("开工或续办可以引用本次可见的历史目标原话")
	}
	return source.ID, nil
}

func (r Request) decodeRequirement(raw []byte, intent Intent) (*SupplementalRequirement, error) {
	if jsonNull(raw) {
		return nil, nil
	}
	if !CanProposeRequirement(intent) {
		return nil, errors.New("此意图不能附带补充要求")
	}
	fields, err := exactObject(raw, "source_ref", "quote")
	if err != nil {
		return nil, err
	}
	ref, err := jsonText(fields["source_ref"], len(historyReference(len(r.sources))))
	source, known := r.sources[ref]
	if err != nil || !known {
		return nil, errors.New("补充要求须引用本次可见的用户原话")
	}
	quote, err := jsonText(fields["quote"], MaxRequirementBytes)
	if err != nil || !RequirementMatchesSource(quote, source.Text) {
		return nil, fmt.Errorf("补充要求须逐字引用用户原话，且不超过 %d 字节", MaxRequirementBytes)
	}
	return &SupplementalRequirement{MessageID: source.ID, Quote: quote}, nil
}
