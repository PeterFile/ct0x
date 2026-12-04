package contextpack

import (
	"bytes"
	"encoding/json"
	"io"
	"strconv"
	"unicode/utf8"
)

type summaryProposal struct {
	Schema       int64          `json:"schema"`
	Claims       []summaryClaim `json:"claims"`
	KeepVerbatim []string       `json:"keep_verbatim"`
}

type summaryClaim struct {
	Kind string   `json:"kind"`
	Text string   `json:"text"`
	Refs []string `json:"refs"`
}

func parseSummaryProposal(raw []byte) (summaryProposal, error) {
	var out summaryProposal
	if len(raw) == 0 || len(raw) > maxSummaryProposalBytes || !validateSummaryJSON(raw) ||
		!hasExactJSONKeys(raw, "schema", "claims", "keep_verbatim") {
		return out, ErrInvalid
	}
	var top struct {
		Claims []json.RawMessage `json:"claims"`
	}
	if err := json.Unmarshal(raw, &top); err != nil || len(top.Claims) == 0 || len(top.Claims) > maxSummaryStatements {
		return out, ErrInvalid
	}
	for _, claim := range top.Claims {
		if !hasExactJSONKeys(claim, "kind", "text", "refs") {
			return out, ErrInvalid
		}
	}
	if err := json.Unmarshal(raw, &out); err != nil || out.Schema != StructuredSummaryVersion ||
		out.KeepVerbatim == nil || len(out.KeepVerbatim) > maxRetainedSources {
		return out, ErrInvalid
	}
	for _, claim := range out.Claims {
		if !validStructuredClaim(claim.Kind, claim.Text) || len(claim.Refs) == 0 || len(claim.Refs) > maxStatementSources {
			return out, ErrInvalid
		}
	}
	return out, nil
}

func hasExactJSONKeys(raw []byte, keys ...string) bool {
	var object map[string]json.RawMessage
	if err := json.Unmarshal(raw, &object); err != nil || len(object) != len(keys) {
		return false
	}
	for _, key := range keys {
		if _, ok := object[key]; !ok {
			return false
		}
	}
	return true
}

func validStructuredClaim(kind, text string) bool {
	switch kind {
	case "observation", "suggestion", "dispute", "verification_note":
		return len(text) <= maxStatementBytes && validSummaryText(text)
	default:
		return false
	}
}

func validateSummaryJSON(raw []byte) bool {
	if !utf8.Valid(raw) || !validSummaryUnicodeEscapes(raw) {
		return false
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	if !uniqueJSONValue(decoder, 0) {
		return false
	}
	_, err := decoder.Token()
	return err == io.EOF
}

func uniqueJSONValue(decoder *json.Decoder, depth int) bool {
	if depth > 16 {
		return false
	}
	token, err := decoder.Token()
	if err != nil {
		return false
	}
	switch token {
	case json.Delim('{'):
		seen := make(map[string]bool)
		for decoder.More() {
			key, err := decoder.Token()
			name, ok := key.(string)
			if err != nil || !ok || seen[name] || !uniqueJSONValue(decoder, depth+1) {
				return false
			}
			seen[name] = true
		}
		end, err := decoder.Token()
		return err == nil && end == json.Delim('}')
	case json.Delim('['):
		for decoder.More() {
			if !uniqueJSONValue(decoder, depth+1) {
				return false
			}
		}
		end, err := decoder.Token()
		return err == nil && end == json.Delim(']')
	default:
		_, delimiter := token.(json.Delim)
		return !delimiter
	}
}

func validSummaryUnicodeEscapes(raw []byte) bool {
	inString := false
	for index := 0; index < len(raw); index++ {
		switch raw[index] {
		case '"':
			inString = !inString
		case '\\':
			if !inString {
				continue
			}
			index++
			if index == len(raw) {
				return false
			}
			if raw[index] != 'u' {
				continue
			}
			code, ok := summaryHexEscape(raw[index+1:])
			if !ok || code >= 0xdc00 && code <= 0xdfff {
				return false
			}
			index += 4
			if code >= 0xd800 && code <= 0xdbff {
				pair := raw[index+1:]
				if len(pair) < 6 || pair[0] != '\\' || pair[1] != 'u' {
					return false
				}
				next, ok := summaryHexEscape(pair[2:])
				if !ok || next < 0xdc00 || next > 0xdfff {
					return false
				}
				index += 6
			}
		}
	}
	return !inString
}

func summaryHexEscape(raw []byte) (uint64, bool) {
	if len(raw) < 4 {
		return 0, false
	}
	code, err := strconv.ParseUint(string(raw[:4]), 16, 16)
	return code, err == nil
}
