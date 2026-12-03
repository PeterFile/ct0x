package provider

import (
	"bytes"
	"encoding/json"
	"io"
	"strings"
	"unicode/utf8"
)

func decodeExactJSONObject(raw []byte, fields map[string]any, allowExtensions bool) error {
	if !utf8.Valid(raw) {
		return protocolError
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	if start, err := dec.Token(); err != nil || start != json.Delim('{') {
		return protocolError
	}
	seen := make(map[string]struct{}, len(fields))
	var ignored json.RawMessage
	for dec.More() {
		token, err := dec.Token()
		name, ok := token.(string)
		if err != nil || !ok {
			return protocolError
		}
		if field, known := fields[name]; known {
			if _, duplicate := seen[name]; duplicate || dec.Decode(field) != nil {
				return protocolError
			}
			seen[name] = struct{}{}
			continue
		}
		if !allowExtensions {
			return protocolError
		}
		for known := range fields {
			if strings.EqualFold(name, known) {
				return protocolError
			}
		}
		if dec.Decode(&ignored) != nil {
			return protocolError
		}
	}
	if end, err := dec.Token(); err != nil || end != json.Delim('}') {
		return protocolError
	}
	if _, err := dec.Token(); err != io.EOF {
		return protocolError
	}
	return nil
}
