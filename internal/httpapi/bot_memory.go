package httpapi

import (
	"encoding/json"
	"net/http"

	"agentworkspace/internal/domain"
)

type memoryActionRequest struct {
	domain.MemoryAction
}

const maxOrganizeBodyBytes = 3 << 20

func (body *memoryActionRequest) decodeRequest(w http.ResponseWriter, r *http.Request) bool {
	raw, ok := readBoundedBody(w, r, true, maxOrganizeBodyBytes)
	if !ok {
		return false
	}
	var kind struct {
		Action     string          `json:"action"`
		Selections json.RawMessage `json:"selections"`
	}
	err := json.Unmarshal(raw, &kind)
	if len(raw) > MaxJSONBodyBytes && (err != nil || kind.Action != "organize") {
		WriteError(w, http.StatusRequestEntityTooLarge, "invalid", "请求体不能超过 1 MiB")
		return false
	}
	if err != nil || kind.Action != "organize" && kind.Selections != nil {
		writeProblem(w, domain.Invalid)
		return false
	}
	if kind.Action != "organize" {
		return decodeJSONBody(w, raw, &body.MemoryAction)
	}
	var batch struct {
		Action       string                    `json:"action"`
		BaseRevision string                    `json:"base_revision"`
		Selections   []domain.MemorySuggestion `json:"selections"`
	}
	if !decodeJSONBody(w, raw, &batch) {
		return false
	}
	body.MemoryAction = domain.MemoryAction{Action: batch.Action, BaseRevision: batch.BaseRevision, Selections: batch.Selections}
	return true
}
