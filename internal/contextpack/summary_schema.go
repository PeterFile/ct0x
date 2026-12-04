package contextpack

import (
	"encoding/json"
	"fmt"
)

const MaxSummaryModelOutputBytes = maxSummaryProposalBytes

var summaryModelSchema = fmt.Sprintf(`{
	"type": "object",
	"additionalProperties": false,
	"required": ["schema", "claims", "keep_verbatim"],
	"properties": {
		"schema": {"type": "integer", "enum": [%d]},
		"claims": {
			"type": "array", "minItems": 1, "maxItems": %d,
			"items": {
				"type": "object",
				"additionalProperties": false,
				"required": ["kind", "text", "refs"],
				"properties": {
					"kind": {"type": "string", "enum": ["observation", "suggestion", "dispute", "verification_note"]},
					"text": {"type": "string", "minLength": 1, "maxLength": %d},
					"refs": {"type": "array", "minItems": 1, "maxItems": %d, "items": {"type": "string"}}
				}
			}
		},
		"keep_verbatim": {"type": "array", "maxItems": %d, "items": {"type": "string"}}
	}
}`, StructuredSummaryVersion, maxSummaryStatements, maxStatementBytes, maxStatementSources, maxRetainedSources)

func SummaryModelSchema() json.RawMessage {
	return json.RawMessage(summaryModelSchema)
}

func ValidateSummaryModelPrompt(raw []byte) error {
	if len(raw) > maxSummaryManifestBytes || !validateSummaryJSON(raw) || !hasExactJSONKeys(raw, "schema", "sources") {
		return ErrInvalid
	}
	var manifest struct {
		Schema  int64             `json:"schema"`
		Sources []json.RawMessage `json:"sources"`
	}
	if err := json.Unmarshal(raw, &manifest); err != nil || manifest.Schema != StructuredSummaryVersion ||
		len(manifest.Sources) == 0 || len(manifest.Sources) > maxSummarySources {
		return ErrInvalid
	}
	var previous int64
	for i, entry := range manifest.Sources {
		var source struct {
			modelSummarySource
			Kind *string `json:"source_kind"`
		}
		if !hasExactJSONKeys(entry, "handle", "sequence", "source_kind", "content") ||
			json.Unmarshal(entry, &source) != nil || source.Kind == nil || source.Handle != summaryHandle(i) ||
			source.Sequence <= previous || !validSummaryText(source.Content) {
			return ErrInvalid
		}
		previous = source.Sequence
	}
	return nil
}

func ValidateSummaryModelOutput(raw []byte) error {
	_, err := parseSummaryProposal(raw)
	return err
}
