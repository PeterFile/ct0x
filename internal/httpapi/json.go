package httpapi

import (
	"agentworkspace/internal/domain"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"strings"
	"unicode"
	"unicode/utf8"
)

const MaxJSONBodyBytes = 1 << 20

// DecodeJSON writes a JSON error and returns false on invalid input. Callers must
// use a pointer to a narrow request DTO without server-owned identity fields and
// stop on false. Query parameters are never merged into the body; their meaning
// and duplicate validation belong to each route, not to this decoder.
func DecodeJSON(w http.ResponseWriter, r *http.Request, dst any) bool {
	body, ok := readBody(w, r, true)
	return ok && decodeJSONBody(w, body, dst)
}

func decodeJSONBody(w http.ResponseWriter, body []byte, dst any) bool {
	if DecodeStrictJSONObject(body, dst) {
		return true
	}
	WriteError(w, http.StatusBadRequest, "invalid", "请求体必须是有效的单个 JSON 对象，且不得含有未知或重复字段")
	return false
}

func readBody(w http.ResponseWriter, r *http.Request, required bool) ([]byte, bool) {
	return readBoundedBody(w, r, required, MaxJSONBodyBytes)
}

func readBoundedBody(w http.ResponseWriter, r *http.Request, required bool, limit int64) ([]byte, bool) {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, limit))
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		WriteError(w, http.StatusRequestEntityTooLarge, "invalid", fmt.Sprintf("请求体不能超过 %d MiB", limit>>20))
		return nil, false
	}
	if err != nil {
		writeProblem(w, domain.Invalid)
		return nil, false
	}
	if !required && len(bytes.TrimSpace(body)) == 0 {
		return body, true
	}
	types := r.Header.Values("Content-Type")
	if len(types) == 1 {
		mediaType, params, err := mime.ParseMediaType(types[0])
		if err == nil && mediaType == "application/json" && (params["charset"] == "" || strings.EqualFold(params["charset"], "utf-8")) {
			return body, true
		}
	}
	WriteError(w, http.StatusUnsupportedMediaType, "invalid", "请求必须使用单一的 application/json 内容类型及 UTF-8 编码")
	return nil, false
}

// DecodeStrictJSONObject decodes a single UTF-8 JSON object into a narrow DTO,
// rejecting unknown fields and case-folded duplicate keys at any depth. Callers
// must bound the input size, pass a pointer and discard the result on failure.
func DecodeStrictJSONObject(body []byte, dst any) bool {
	return decodeObject(body, dst, true)
}

func decodeObject(body []byte, dst any, deep bool) bool {
	trimmed := bytes.TrimSpace(body)
	if !utf8.Valid(body) || len(trimmed) == 0 || trimmed[0] != '{' {
		return false
	}
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.DisallowUnknownFields()
	return decoder.Decode(dst) == nil && decoder.Decode(new(any)) == io.EOF && uniqueJSONKeys(json.NewDecoder(bytes.NewReader(body)), deep)
}

// Token traversal catches duplicate keys in nested objects, including arrays.
func uniqueJSONKeys(decoder *json.Decoder, deep bool) bool {
	token, err := decoder.Token()
	if err != nil {
		return false
	}
	delimiter, container := token.(json.Delim)
	if !container {
		return true
	}
	keys := make(map[string]bool)
	for decoder.More() {
		if delimiter == '{' {
			token, err := decoder.Token()
			key, ok := token.(string)
			if err != nil || !ok {
				return false
			}
			key = foldedJSONKey(key)
			if keys[key] {
				return false
			}
			keys[key] = true
		}
		if deep {
			if !uniqueJSONKeys(decoder, true) {
				return false
			}
		} else {
			var raw json.RawMessage
			if decoder.Decode(&raw) != nil {
				return false
			}
		}
	}
	_, err = decoder.Token()
	return err == nil
}

func foldedJSONKey(key string) string {
	// encoding/json also matches struct field names case-insensitively.
	return strings.Map(func(r rune) rune {
		minimum := r
		for next := unicode.SimpleFold(r); next != r; next = unicode.SimpleFold(next) {
			if next < minimum {
				minimum = next
			}
		}
		return minimum
	}, key)
}
