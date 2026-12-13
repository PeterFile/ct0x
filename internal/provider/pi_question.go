package provider

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"regexp"
	"strconv"
	"strings"
	"time"

	"agentworkspace/internal/domain"
)

const piQuestionTool = "aw_ask_user"

type piQuestions struct {
	session  string
	open     domain.OpenQuestion
	kernel   nativePiRun
	offers   map[string]bool
	seen     map[string]bool
	current  *piQuestion
	received []domain.NativePrompt
}

type piQuestion struct {
	call, method, title string
	input               domain.NativeQuestion
	id                  string
	prompt              domain.NativePrompt
	text                string
	confirmText         string
}

type piDialog struct {
	ID, Type, Method, Title, Message, Placeholder, Prefill string
	Options                                                []string
	Timeout                                                *int64
}

var piPrivateQuestion = regexp.MustCompile(`(?i)密[码钥]|口令|验证码|私钥|凭据|令牌|授权|批准|审批|权限|允许.{0,12}(读取|运行|修改|写入|执行)|pass(word|phrase|code)|secret|credential|private[ _-]?key|api[ _-]?key|auth(ori[sz](e|ation)|entication)|\b(token|otp|allow|approve|approval|permission)\b`)

func (q *piQuestions) offer(call string) {
	if q.open == nil || call == "" || len(call) > 256 {
		return
	}
	if q.offers == nil {
		q.offers = make(map[string]bool)
	}
	if _, exists := q.offers[call]; !exists {
		q.offers[call] = true
	}
}

func (q *piQuestions) begin(call string, raw json.RawMessage) {
	if !q.offers[call] || q.current != nil {
		return
	}
	q.offers[call] = false
	var args struct {
		Question, Method string
		Options          []struct {
			Label, Impact     string
			RecommendedReason string `json:"recommended_reason"`
		}
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if len(raw) > 64<<10 || decoder.Decode(&args) != nil || strings.TrimSpace(args.Question) == "" {
		return
	}
	in := domain.NativeQuestion{Key: "pi:" + call, NativeSessionID: q.session, Text: args.Question}
	if args.Method != "select" && len(args.Options) != 0 {
		return
	}
	item := domain.QuestionItem{ID: "q1", Text: in.Text}
	switch args.Method {
	case "select":
		if len(args.Options) < 2 || len(args.Options) > 20 {
			return
		}
		item.Kind = domain.QuestionSingle
		for i, o := range args.Options {
			item.Options = append(item.Options, domain.QuestionOption{ID: domain.ID(fmt.Sprintf("o%d", i+1)), Label: o.Label, Impact: o.Impact, RecommendedReason: o.RecommendedReason})
		}
		in.Items = []domain.QuestionItem{item}
	case "confirm":
		item.Kind = domain.QuestionYesNo
		item.Options = []domain.QuestionOption{{ID: "o1", Label: "是"}, {ID: "o2", Label: "否"}}
		in.Items = []domain.QuestionItem{item}
	case "input", "editor":
	default:
		return
	}
	visible, _ := json.Marshal(in.Items)
	if piPrivateQuestion.MatchString(in.Text + string(visible)) {
		return
	}
	q.current = &piQuestion{call: call, method: args.Method, title: "aw:" + q.session + ":" + call, input: in}
}

func (q *piQuestions) tool(ctx context.Context, frame piFrame) error {
	if frame.Type == "tool_execution_start" {
		q.begin(frame.ToolCallID, frame.Args)
		return nil
	}
	current := q.current
	if frame.Type != "tool_execution_end" || current == nil || frame.ToolCallID != current.call {
		return nil
	}
	q.current = nil
	if current.prompt.Close == nil {
		return nil
	}
	var result struct{ Content []struct{ Type, Text string } }
	if current.text == "" || current.confirmText != "" || frame.IsError == nil || *frame.IsError || json.Unmarshal(frame.Result, &result) != nil || len(result.Content) != 1 || result.Content[0].Type != "text" || result.Content[0].Text != current.text {
		current.prompt.Close()
		return nil
	}
	if err := current.prompt.Record(ctx, domain.NativeReceived); err != nil {
		current.prompt.Close()
		return err
	}
	q.received = append(q.received, current.prompt)
	return nil
}

func (q *piQuestions) resumed(ctx context.Context) error {
	for call := range q.offers {
		q.offers[call] = false
	}
	for len(q.received) > 0 {
		p := q.received[0]
		q.received = q.received[1:]
		err := p.Record(ctx, domain.NativeResumed)
		p.Close()
		if err != nil {
			return err
		}
	}
	return nil
}

func (q *piQuestions) close() {
	if q.current != nil && q.current.prompt.Close != nil {
		q.current.prompt.Close()
	}
	for _, p := range q.received {
		p.Close()
	}
}

func (q *piQuestions) read(w *wire, frame *piFrame) error {
	for {
		var ready <-chan struct{}
		if q.current != nil {
			ready = q.current.prompt.Ready
		}
		raw, err := w.next(ready)
		if errors.Is(err, errAdapterCancelRequested) {
			select {
			case incoming, ok := <-w.incoming:
				if !ok {
					return io.ErrUnexpectedEOF
				}
				raw, err = incoming, nil
			default:
				if err = q.answer(w); err != nil {
					return err
				}
				continue
			}
		}
		if errors.Is(err, io.EOF) {
			return io.ErrUnexpectedEOF
		}
		if err != nil {
			return err
		}
		if json.Unmarshal(raw, frame) != nil {
			return protocolError
		}
		if frame.Type == "extension_ui_request" {
			return q.dialog(w, raw, frame.ID)
		}
		return nil
	}
}

func cancelPiDialog(w *wire, id string) error {
	return w.send(map[string]any{"type": "extension_ui_response", "id": id, "cancelled": true})
}

func (q *piQuestions) dialog(w *wire, raw json.RawMessage, id string) error {
	var d piDialog
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	err := decoder.Decode(&d)
	switch d.Method {
	case "select", "confirm", "input", "editor":
	default:
		return nil
	}
	if id == "" || len(id) > 256 {
		return protocolError
	}
	if q.seen[id] {
		return nil
	}
	if q.seen == nil {
		q.seen = make(map[string]bool)
	}
	q.seen[id] = true
	a := q.current
	if err != nil || a == nil || d.ID != id || d.Prefill != "" || d.Placeholder != "" {
		return cancelPiDialog(w, id)
	}
	if q.kernel != nil {
		if err := q.kernel.requireWorker(); err != nil {
			return err
		}
	}
	if a.confirmText != "" && d.Method == "input" && d.Title == a.confirmText && d.Message == "" && len(d.Options) == 0 {
		a.confirmText = ""
		return w.send(map[string]any{"type": "extension_ui_response", "id": id, "value": a.text})
	}
	if a.id != "" || d.Title != a.title || d.Method != a.method || (d.Method == "confirm" && d.Message != "普通问答") || (d.Method != "confirm" && d.Message != "") {
		return cancelPiDialog(w, id)
	}
	if d.Method == "select" {
		options := a.input.Items[0].Options
		if len(d.Options) != len(options) {
			return cancelPiDialog(w, id)
		}
		for i, o := range options {
			if d.Options[i] != o.Label {
				return cancelPiDialog(w, id)
			}
		}
	} else if len(d.Options) != 0 {
		return cancelPiDialog(w, id)
	}
	if d.Timeout != nil {
		if *d.Timeout <= 0 || *d.Timeout > math.MaxInt64/int64(time.Millisecond) {
			return cancelPiDialog(w, id)
		}
		end := time.Now().UTC().Add(time.Duration(*d.Timeout) * time.Millisecond)
		a.input.ExpiresAt = &end
	}
	prompt, err := q.open(w.ctx, a.input)
	if err != nil {
		q.current = nil
		return cancelPiDialog(w, id)
	}
	a.id, a.prompt = id, prompt
	return nil
}

func (q *piQuestions) answer(w *wire) error {
	a := q.current
	if err := w.ctx.Err(); err != nil {
		return err
	}
	if q.kernel != nil {
		if err := q.kernel.requireWorker(); err != nil {
			return err
		}
	}
	if a.input.ExpiresAt != nil && !a.input.ExpiresAt.After(time.Now()) {
		a.prompt.Close()
		q.current = nil
		return cancelPiDialog(w, a.id)
	}
	answer, err := a.prompt.Claim(w.ctx)
	if err != nil {
		a.prompt.Close()
		q.current = nil
		return cancelPiDialog(w, a.id)
	}
	a.prompt.Ready = nil
	text, yes := a.value(answer)
	if strings.TrimSpace(text) == "" {
		return protocolError
	}
	a.text = text
	reply := map[string]any{"type": "extension_ui_response", "id": a.id}
	if a.method == "confirm" {
		reply["confirmed"] = yes
		a.confirmText = a.title + ":" + strconv.FormatBool(yes)
	} else {
		reply["value"] = text
	}
	return w.send(reply)
}

func (a *piQuestion) value(answer domain.NativeAnswer) (string, bool) {
	if len(answer.Answers) == 0 {
		return answer.Text, answer.Text == "是"
	}
	if len(answer.Answers) != 1 || len(a.input.Items) != 1 {
		return "", false
	}
	item, selection := a.input.Items[0], answer.Answers[0]
	if selection.QuestionID != item.ID || len(selection.OptionIDs) > 1 {
		return "", false
	}
	if len(selection.OptionIDs) == 0 {
		return selection.Text, false
	}
	for _, opt := range item.Options {
		if opt.ID == selection.OptionIDs[0] {
			text := opt.Label
			if selection.Text != "" {
				text += "，" + selection.Text
			}
			return text, opt.ID == "o1"
		}
	}
	return "", false
}
