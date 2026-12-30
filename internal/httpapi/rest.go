package httpapi

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/remote"
)

const (
	projectPath       = "/api/v1/projects/{project}"
	channelPath       = projectPath + "/channels/{channel}"
	messagesPath      = channelPath + "/messages"
	channelByNamePath = projectPath + "/channels/by-name/{name}"
	taskPath          = channelPath + "/tasks/{task}"
	attemptPath       = projectPath + "/attempts/{attempt}"
	pageFields        = "before limit"
	scopeFields       = "project_id channel_id"
)

type request struct {
	ctx     context.Context
	r       *http.Request
	query   url.Values
	scope   domain.Scope
	page    domain.PageQuery
	history domain.HistoryQuery
}

func (q request) id(name string) domain.ID { return domain.ID(q.r.PathValue(name)) }

func bounded(s string, max int) bool {
	return len(s) <= max && utf8.ValidString(s) && strings.IndexFunc(s, unicode.IsControl) < 0
}

func readRequest(r *http.Request, fields string) (request, error) {
	q := request{ctx: r.Context(), r: r}
	if len(r.URL.RawQuery) > 8192 {
		return q, domain.Invalid
	}
	values, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		return q, domain.Invalid
	}
	for key, list := range values {
		if len(list) != 1 || !strings.Contains(" "+fields+" ", " "+key+" ") || key == "" || strings.ContainsRune(key, ' ') || !bounded(list[0], 2048) {
			return q, domain.Invalid
		}
	}
	q.query = values
	for _, name := range strings.Fields("project repository channel account profile bot chat schedule provider skill decision run member grant suggestion message task dep attempt attachment experience report session version name") {
		if !bounded(r.PathValue(name), 256) {
			return q, domain.Invalid
		}
	}
	q.scope = domain.Scope{ProjectID: q.id("project"), ChannelID: q.id("channel")}
	for _, item := range []struct {
		key    string
		target *domain.ID
	}{
		{"project_id", &q.scope.ProjectID}, {"channel_id", &q.scope.ChannelID},
	} {
		if values.Has(item.key) {
			if values.Get(item.key) == "" || !bounded(values.Get(item.key), 256) {
				return q, domain.Invalid
			}
			*item.target = domain.ID(values.Get(item.key))
		}
	}
	if q.scope.ChannelID != "" && q.scope.ProjectID == "" {
		return q, domain.Invalid
	}
	q.page = domain.PageQuery{Before: values.Get("before"), Limit: 50}
	if values.Has("limit") {
		q.page.Limit, err = strconv.Atoi(values.Get("limit"))
		if err != nil || q.page.Limit < 1 || q.page.Limit > 200 {
			return q, domain.Invalid
		}
	}
	q.history = domain.HistoryQuery{PageQuery: q.page, Text: values.Get("q"), MessageID: domain.ID(values.Get("message_id"))}
	if values.Has("fuzzy") {
		switch values.Get("fuzzy") {
		case "1", "true":
			q.history.Fuzzy = true
		case "0", "false", "":
			q.history.Fuzzy = false
		default:
			return q, domain.Invalid
		}
	}
	if values.Has("subarea_id") || (q.history.Text == "" && q.history.MessageID == "") {
		subarea := domain.ID(values.Get("subarea_id"))
		q.history.SubareaID = &subarea
	}
	if values.Has("after_sequence") {
		q.history.AfterSequence, err = strconv.ParseInt(values.Get("after_sequence"), 10, 64)
		if err != nil || q.history.AfterSequence < 0 {
			return q, domain.Invalid
		}
	}
	for _, name := range []string{"member_id", "message_id", "subarea_id", "activity_subarea_id"} {
		if !bounded(values.Get(name), 256) {
			return q, domain.Invalid
		}
	}
	return q, nil
}

func read[R any](path, fields string, call func(request) (R, error)) Route {
	return Route{http.MethodGet, path, func(w http.ResponseWriter, r *http.Request) {
		q, err := readRequest(r, fields)
		if err != nil {
			writeProblem(w, err)
			return
		}
		result, err := call(q)
		respond(w, http.StatusOK, result, err)
	}}
}

type noBody struct{}

type changeRequest interface {
	decodeRequest(http.ResponseWriter, *http.Request) bool
}

type decisionAnswerRequest struct {
	domain.AnswerInput
}

func (body *decisionAnswerRequest) decodeRequest(w http.ResponseWriter, r *http.Request) bool {
	raw, ok := readBody(w, r, true)
	if !ok || !decodeJSONBody(w, raw, &body.AnswerInput) {
		return false
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil {
		writeProblem(w, domain.Invalid)
		return false
	}
	if strings.HasPrefix(r.PathValue("decision"), domain.DirectQuestionPrefix) {
		if len(fields) != 3 || fields["direct_source"] == nil || fields["version"] == nil ||
			fields["text"] == nil && fields["answers"] == nil && fields["permission"] == nil {
			writeProblem(w, domain.Invalid)
			return false
		}
	} else {
		for key := range fields {
			if strings.EqualFold(key, "direct_source") {
				writeProblem(w, domain.Invalid)
				return false
			}
		}
	}
	return true
}

func (noBody) decodeRequest(w http.ResponseWriter, r *http.Request) bool {
	raw, ok := readBody(w, r, false)
	if !ok {
		return false
	}
	switch strings.TrimSpace(string(raw)) {
	case "", "null":
		return true
	default:
		writeProblem(w, domain.Invalid)
		return false
	}
}

func change[B, R any](method, path, fields string, status int, call func(request, B, domain.Mutation) (R, error)) Route {
	return Route{method, path, changeHandler(method, "", fields, status, call)}
}

func changeHandler[B, R any](method, suffix, fields string, status int, call func(request, B, domain.Mutation) (R, error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		q, err := readRequest(r, fields)
		if err != nil {
			writeProblem(w, err)
			return
		}
		keys := r.Header.Values("Idempotency-Key")
		var mutation domain.Mutation
		if len(keys) > 1 || len(keys) == 1 && !validKey(keys[0]) {
			writeProblem(w, domain.Invalid)
			return
		}
		if len(keys) == 1 {
			mutation.Key = keys[0]
		}
		var body B
		if custom, ok := any(&body).(changeRequest); ok {
			if !custom.decodeRequest(w, r) {
				return
			}
		} else if !DecodeJSON(w, r, &body) {
			return
		}
		mutation.PayloadSHA256 = mutationSHA(method, strings.TrimSuffix(r.URL.Path, suffix), q.query.Encode(), remote.DeviceID(q.ctx), body)
		result, err := call(q, body, mutation)
		respond(w, status, result, err)
	}
}

func mutationSHA(method, path, query, device string, body any) string {
	if device == "" {
		method = ""
	}
	return canonicalSHA(struct {
		Path   string `json:"path"`
		Query  string `json:"query"`
		Body   any    `json:"body"`
		Method string `json:"method,omitempty"`
		Device string `json:"device,omitempty"`
	}{path, query, body, method, device})
}

func canonicalSHA(value any) string {
	body, _ := json.Marshal(value)
	sum := sha256.Sum256(body)
	return hex.EncodeToString(sum[:])
}

func validKey(key string) bool {
	return key != "" && bounded(key, 128) && !strings.ContainsAny(key, " ,\t")
}

func respond(w http.ResponseWriter, status int, result any, err error) {
	if err != nil {
		writeProblem(w, err)
		return
	}
	WriteJSON(w, status, result)
}

func resolveProblem(err error) domain.Problem {
	problem := domain.Problem{Code: domain.Internal}
	var detail domain.Problem
	var detailPtr *domain.Problem
	var code domain.Code
	switch {
	case errors.As(err, &detail):
		problem = detail
	case errors.As(err, &detailPtr) && detailPtr != nil:
		problem = *detailPtr
	case errors.As(err, &code):
		problem.Code = code
	case errors.Is(err, context.DeadlineExceeded), errors.Is(err, context.Canceled):
		problem.Code = domain.Unavailable
	}
	switch problem.Code {
	case domain.Invalid, domain.Unauthorized, domain.Forbidden, domain.NotFound,
		domain.Conflict, domain.PreconditionFailed, domain.PreconditionRequired, domain.Unavailable:
	default:
		problem = domain.Problem{Code: domain.Internal}
	}
	problem.Message = problem.Error()
	return problem
}

func writeProblem(w http.ResponseWriter, err error) {
	problem := resolveProblem(err)
	status := map[domain.Code]int{
		domain.Invalid: 400, domain.Unauthorized: 401, domain.Forbidden: 403, domain.NotFound: 404,
		domain.Conflict: 409, domain.PreconditionFailed: 412, domain.PreconditionRequired: 428,
		domain.Unavailable: 503, domain.Internal: 500,
	}[problem.Code]
	if status == 0 {
		status = http.StatusInternalServerError
		problem = domain.Problem{Code: domain.Internal, Message: domain.Internal.Error()}
	}
	WriteJSON(w, status, struct {
		Error domain.Problem `json:"error"`
	}{problem})
}

type cancelTaskInput struct {
	Reason string `json:"reason,omitempty"`
}
