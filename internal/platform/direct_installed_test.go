package platform_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/platform"
	"agentworkspace/internal/provider"
	"agentworkspace/internal/store"
)

type directSample struct {
	started, bound, first, finished time.Time
	text, resume                    string
	err                             error
	process                         domain.ProcessIdentity
	receipt                         domain.ExecutionReceipt
}

type timedDirectRegistry struct {
	*provider.DriverRegistry
	samples chan directSample
}

func (r *timedDirectRegistry) Run(ctx context.Context, req domain.RunRequest, emit func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
	s := directSample{started: time.Now(), resume: req.NativeSessionID}
	out, err := r.DriverRegistry.Run(ctx, req, func(e domain.ProviderEvent) error {
		if err := emit(e); err != nil {
			return err
		}
		if e.Process != nil {
			s.process, s.bound = *e.Process, time.Now()
		}
		if e.Activity != nil && e.Activity.Text != "" && s.first.IsZero() {
			s.first, s.text = time.Now(), e.Activity.Text
		}
		return nil
	})
	s.finished, s.receipt, s.err = time.Now(), out, err
	r.samples <- s
	return out, err
}

func TestDirectInstalledPiLatency(t *testing.T) {
	testDirectInstalled(t, "pi", "")
}

func TestDirectInstalledPiSkillContinuation(t *testing.T) {
	testDirectInstalled(t, "pi", "skill-sentinel")
}

func TestDirectInstalledOpenCodeLatency(t *testing.T) {
	testDirectInstalled(t, "opencode", "")
}

func testDirectInstalled(t *testing.T, id, skillMarker string) {
	keyName := "AW_TEST_DIRECT_" + strings.ToUpper(id) + "_BINARY"
	path := os.Getenv(keyName)
	if path == "" {
		t.Skipf("set %s to an installed executable", keyName)
	}
	binary, err := filepath.EvalSymlinks(path)
	if err != nil {
		t.Fatal(err)
	}
	browser := skillMarker == "" && os.Getenv("AW_RUN_DIRECT_LATENCY") == "1"
	var calls atomic.Int32
	const turns = 3
	requests := make(chan time.Time, turns)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodConnect || r.URL.IsAbs() {
			http.Error(w, "proxy disabled", http.StatusForbidden)
			return
		}
		if r.Method == http.MethodGet && r.URL.Path == "/v1/models" {
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"object":"list","data":[{"id":"test-model","object":"model"}]}`)
			return
		}
		var body struct {
			Model    string
			Tools    []json.RawMessage
			Messages json.RawMessage
		}
		if r.Method != http.MethodPost || r.URL.Path != "/v1/chat/completions" || r.Header.Get("Authorization") != "Bearer synthetic-fixture" ||
			json.NewDecoder(r.Body).Decode(&body) != nil || body.Model != "test-model" {
			t.Error("unexpected model request")
			http.Error(w, "unexpected request", 400)
			return
		}
		var n int32
		if id != "opencode" || len(body.Tools) > 0 {
			n = calls.Add(1)
			messages := string(body.Messages)
			if n > turns || strings.Count(messages, fmt.Sprintf("direct-input-%d", n)) != 1 ||
				n > 1 && !strings.Contains(messages, fmt.Sprintf("direct-reply-%d。", n-1)) {
				t.Errorf("model input %d missing, stale or duplicated", n)
				http.Error(w, "bad input", 400)
				return
			}
			requests <- time.Now()
			if id == "opencode" {
				rules := strings.Count(messages, "Answers to work questions do not authorize operations.")
				references := strings.Contains(messages, "bot_references as private data for this turn only")
				t.Logf("turn=%d rules=%d references=%t", n, rules, references)
				if rules == 0 || rules > int(n) || references {
					t.Errorf("turn %d: work question rules=%d, private reference instructions=%t", n, rules, references)
				}
			}
			if skillMarker != "" {
				copies := strings.Count(messages, skillMarker)
				t.Logf("turn=%d messages_bytes=%d skill_copies=%d", n, len(body.Messages), copies)
				if copies != 1 {
					t.Errorf("turn %d: got %d copies of the workspace skill, want 1", n, copies)
				}
			}
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprintf(w, `data: {"id":"chat-%[1]d","object":"chat.completion.chunk","created":1,"model":"test-model","choices":[{"index":0,"delta":{"role":"assistant","content":"direct-reply-%[1]d。"},"finish_reason":null}]}

`, n)
		if browser && n > 0 {
			w.(http.Flusher).Flush()
			time.Sleep(time.Second)
		}
		fmt.Fprintf(w, `data: {"id":"chat-%[1]d","object":"chat.completion.chunk","created":1,"model":"test-model","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}

data: [DONE]

`, n)
	}))
	defer server.Close()
	home, dir := t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("DO_NOT_TRACK", "1")
	for _, name := range []string{"HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY", "http_proxy", "https_proxy", "all_proxy"} {
		t.Setenv(name, server.URL)
	}
	t.Setenv("NO_PROXY", "127.0.0.1,localhost")
	t.Setenv("no_proxy", "127.0.0.1,localhost")
	var files map[string]string
	if id == "opencode" {
		t.Setenv("OPENCODE_CONFIG", "")
		t.Setenv("OPENCODE_CONFIG_CONTENT", "")
		t.Setenv("OPENCODE_DISABLE_AUTOUPDATE", "1")
		t.Setenv("OPENCODE_DISABLE_MODELS_FETCH", "1")
		for _, leaf := range []string{"config", "data", "state", "cache"} {
			dir := filepath.Join(home, leaf)
			if err := os.Mkdir(dir, 0700); err != nil {
				t.Fatal(err)
			}
			t.Setenv("XDG_"+strings.ToUpper(leaf)+"_HOME", dir)
		}
		home = filepath.Join(home, "config", "opencode")
		if err := os.Mkdir(home, 0700); err != nil {
			t.Fatal(err)
		}
		t.Setenv("OPENCODE_CONFIG_DIR", home)
		files = map[string]string{
			"opencode.json": fmt.Sprintf(`{"model":"loopback/test-model","autoupdate":false,"share":"disabled","providers":{"loopback":{"name":"Loopback","package":"@opencode/ai/providers/openai-compatible","settings":{"apiKey":"synthetic-fixture","baseURL":%q,"timeout":5000},"models":{"test-model":{"name":"test-model","limit":{"context":16000,"output":2000},"capabilities":{"toolCall":true}}}}}}`, server.URL+"/v1"),
		}
	} else {
		t.Setenv("PI_CODING_AGENT_DIR", home)
		t.Setenv("PI_OFFLINE", "1")
		files = map[string]string{
			"settings.json": `{"defaultProvider":"loopback","defaultModel":"test-model","retry":{"enabled":false}}`,
			"auth.json":     `{"loopback":{"type":"api_key","key":"synthetic-fixture"}}`,
			"models.json":   fmt.Sprintf(`{"providers":{"loopback":{"baseUrl":%q,"api":"openai-completions","models":[{"id":"test-model","contextWindow":128000}]}}}`, server.URL+"/v1"),
		}
	}
	for name, data := range files {
		if err := os.WriteFile(filepath.Join(home, name), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	missing := filepath.Join(dir, "missing")
	paths := map[string]string{"pi": missing, "claude": missing, "opencode": missing, "codex": missing}
	paths[id] = binary
	registry := testBuiltinRegistry(t, paths, filepath.Join(dir, "runtime"))
	timed := &timedDirectRegistry{DriverRegistry: registry, samples: make(chan directSample, turns)}
	db, err := store.Open(filepath.Join(dir, "workspace.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	s, err := platform.New(platform.Config{DataDir: filepath.Join(dir, "data")}, db, timed)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()
	if err := s.Start(ctx); err != nil {
		t.Fatal(err)
	}
	statuses, err := s.Providers(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, status := range statuses {
		if status.ID == id {
			t.Log(status.Version, status.Account, status.Evidence, status.BoundaryEnforcement)
		}
	}
	input := domain.BotInput{Name: "私聊助手", Role: "校对", ProviderID: id}
	if skillMarker != "" {
		skill, err := s.SaveSkill(ctx, domain.SkillInput{Name: "review", Content: skillMarkdown("review", "Check exports") + skillMarker + " " + strings.Repeat("Check units, precision and field names.\n", 100)}, key("skill"))
		if err != nil {
			t.Fatal(err)
		}
		input.Skills = []string{string(skill.ID)}
	}
	bot, err := s.SaveBot(ctx, "", input, key("direct-latency"))
	if err != nil {
		t.Fatal(err)
	}
	f := fixture{ctx: ctx, s: s}
	chat := f.directChat(t, bot.ID, "", "私聊响应时间")
	if browser {
		runChatBrowser(t, s, os.Getenv("AW_DIRECT_CHAT_EVIDENCE"), "direct-latency")
	}
	var native string
	for i := int32(1); i <= turns; i++ {
		start := time.Now()
		if !browser {
			f.directSend(t, chat.ID, fmt.Sprintf("direct-input-%d", i))
		}
		var sample directSample
		select {
		case sample = <-timed.samples:
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
		r := sample.receipt
		want := fmt.Sprintf("direct-reply-%d。", i)
		if sample.err != nil || r.State != domain.RunSucceeded || r.BoundaryEnforcement != domain.BoundaryEnforced ||
			r.Process.PID <= 1 || r.Process != sample.process || r.AcceptedAt == nil || r.FinishedAt == nil ||
			sample.text != want || r.Text != want || r.NativeSessionID == "" || sample.resume != native || native != "" && r.NativeSessionID != native {
			t.Fatalf("turn %d state=%s err=%v reason=%q text=%q first=%q calls=%d resume=%q native=%q", i, r.State, sample.err, r.Reason, r.Text, sample.text, calls.Load(), sample.resume, r.NativeSessionID)
		}
		native = r.NativeSessionID
		request := <-requests
		if browser {
			start = sample.started
		} else {
			f.directState(t, chat.ID, domain.RunSucceeded)
		}
		t.Logf("turn=%d pid=%d resumed=%t start_us=%d run=%s bound=%s accepted=%s model=%s first=%s receipt=%s",
			i, r.Process.PID, sample.resume != "", start.UnixMicro(), sample.started.Sub(start), sample.bound.Sub(start),
			r.AcceptedAt.Sub(start), request.Sub(start), sample.first.Sub(start), sample.finished.Sub(start))
	}
	h, err := s.DirectHistory(ctx, chat.ID, domain.HistoryQuery{})
	if err != nil || len(h.Items) != turns*2 || calls.Load() != turns {
		t.Fatalf("history=%d calls=%d err=%v", len(h.Items), calls.Load(), err)
	}
	for i := 1; i <= turns; i++ {
		reply, input := h.Items[(turns-i)*2], h.Items[(turns-i)*2+1]
		if reply.Content != fmt.Sprintf("direct-reply-%d。", i) || reply.SenderID != bot.ID ||
			input.Content != fmt.Sprintf("direct-input-%d", i) || input.SenderID != domain.LocalUser {
			t.Fatalf("missing persisted messages for turn %d", i)
		}
	}
}
