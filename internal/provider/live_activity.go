package provider

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"agentworkspace/internal/domain"
)

type activitySink struct {
	event     func(domain.ProviderEvent) error
	token     string
	cwd       string
	redaction activityRedaction
	err       error
}

type activityRedaction struct {
	pending         string
	memoryProposals map[string]bool
}

func (r *activityRedaction) apply(activity *domain.ProviderActivity, token string) {
	if tool := activity.Tool; tool != nil && (tool.Operation == domain.ToolProposeMemory || r.memoryProposals[tool.Key] ||
		tool.Name == "aw_member_propose_memory" || tool.Name == "mcp__aw_member__propose_memory") {
		if tool.State == domain.LiveToolFailed || tool.State == domain.LiveToolSucceeded {
			delete(r.memoryProposals, tool.Key)
		} else {
			if r.memoryProposals == nil {
				r.memoryProposals = make(map[string]bool)
			}
			r.memoryProposals[tool.Key] = true
		}
		activity.Tool = &domain.ProviderToolActivity{
			Key: tool.Key, Kind: domain.LiveConnector, State: tool.State, Operation: domain.ToolProposeMemory,
		}
	}
	if token != "" && activity.Tool != nil &&
		(strings.Contains(activity.Tool.Detail, token) || strings.Contains(activity.Tool.Error, token)) {
		tool := *activity.Tool
		tool.Detail = redactDriverText(tool.Detail, token)
		tool.Error = redactDriverText(tool.Error, token)
		activity.Tool = &tool
	}
	if activity.Phase == domain.LiveThinking {
		if activity.PhaseSummary != "" {
			activity.PhaseSummary = redactInlineSecrets(activity.PhaseSummary, token)
		}
		activity.Text, activity.ReplaceText = "", false
		return
	}
	activity.PhaseSummary = ""
	if activity.ReplaceText {
		r.pending = ""
	}
	if token == "" || activity.Text == "" {
		return
	}
	text := redactDriverText(r.pending+activity.Text, token)
	tail := min(len(text), len(token)-1)
	for tail > 0 && !strings.HasPrefix(token, text[len(text)-tail:]) {
		tail--
	}
	r.pending = strings.Clone(text[len(text)-tail:])
	activity.Text = text[:len(text)-tail]
}

func (s *activitySink) emit(activity domain.ProviderActivity) error {
	if s.event == nil {
		return nil
	}
	s.redaction.apply(&activity, s.token)
	if activity == (domain.ProviderActivity{}) {
		return nil
	}
	s.err = s.event(domain.ProviderEvent{Activity: &activity})
	return s.err
}

func (s *activitySink) tool(key string, kind domain.LiveToolKind, state domain.LiveToolState, details domain.LiveToolDetails) error {
	return s.publishTool(domain.ProviderToolActivity{Key: key, Kind: kind, State: state, LiveToolDetails: details})
}

func (s *activitySink) connector(key, server, name string, state domain.LiveToolState) error {
	return s.connectorWithMeta(key, server, name, nil, nil, state)
}

func (s *activitySink) connectorWithMeta(key, server, name string, args, errRaw json.RawMessage, state domain.LiveToolState) error {
	tool := domain.ProviderToolActivity{Key: key, Kind: domain.LiveConnector, State: state}
	if op := domain.ToolName(name); server == domain.MemberMCPName && op.Valid() {
		tool.Operation = op
		tool.Detail = platformToolDetail(op, args)
	} else {
		tool.Detail = connectorToolDetail(server, name, args)
	}
	if state == domain.LiveToolFailed {
		tool.Error = traceErrorText(errRaw, nil)
	}
	return s.publishTool(tool)
}

func (s *activitySink) publishTool(tool domain.ProviderToolActivity) error {
	if tool.Key == "" || len(tool.Key) > 256 {
		return nil
	}
	details := &tool.LiveToolDetails
	if s.token != "" {
		if strings.Contains(details.Name, s.token) {
			details.Name = ""
		}
		if strings.Contains(details.Summary, s.token) {
			details.Summary = ""
		}
	}
	if details.Detail != "" {
		details.Detail = redactInlineSecrets(details.Detail, s.token)
	}
	if details.Error != "" {
		details.Error = redactInlineSecrets(details.Error, s.token)
	}
	if !activityToolName.MatchString(details.Name) {
		details.Name = ""
	}
	phase := domain.LiveWorking
	if tool.State == domain.LiveToolPending {
		phase = ""
	}
	return s.emit(domain.ProviderActivity{Phase: phase, Tool: &tool})
}

var (
	activityToolName      = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_.]{0,39}$`)
	connectorIdentifier   = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]{0,79}$`)
	shellPrefix           = regexp.MustCompile(`^(?:[^\s]+/)?(?:bash|sh|zsh)[ \t]+-l?c[ \t]+`)
	changeDirectoryPrefix = regexp.MustCompile(`^cd[ \t]+(?:--[ \t]+)?(?:[\pL\pN_./~:+-]+|'[^'\r\n]+'|"[^"\r\n$\x60\\]+")[ \t]*(?:&&|;)[ \t]*`)
	secretBearerPattern   = regexp.MustCompile(`(?i)\bBearer\s+(?:'[^']*'|"[^"]*"|[^\s'",;]+)`)
	secretOpenAIPattern   = regexp.MustCompile(`\bsk-[A-Za-z0-9_-]{12,}`)
	secretGitHubPattern   = regexp.MustCompile(`\bgh[pous]_[A-Za-z0-9_]{12,}`)
	secretKeyValuePattern = regexp.MustCompile(`(?i)(api[_-]?key|token|secret|password|authorization)(\s*[:=]\s*)(?:(?i:bearer)\s+)?(?:'[^']*'|"[^"]*"|[^\s'",;]+)`)
)

func redactInlineSecrets(text, token string) string {
	if text == "" {
		return ""
	}
	if token != "" {
		text = redactDriverText(text, token)
	}
	text = secretBearerPattern.ReplaceAllString(text, "Bearer [已脱敏]")
	text = secretOpenAIPattern.ReplaceAllString(text, "[已脱敏]")
	text = secretGitHubPattern.ReplaceAllString(text, "[已脱敏]")
	text = secretKeyValuePattern.ReplaceAllString(text, "${1}${2}[已脱敏]")
	return text
}

func thoughtSummary(text string) string {
	if text == "" {
		return ""
	}
	text = redactInlineSecrets(text, "")
	if !utf8.ValidString(text) {
		text = strings.ToValidUTF8(text, "")
	}
	text = strings.ReplaceAll(strings.ReplaceAll(text, "\r\n", "\n"), "\r", "\n")
	for line := range strings.SplitSeq(text, "\n") {
		cleaned := cleanThoughtLine(line)
		if cleaned != "" {
			return capRunes(cleaned, 120)
		}
	}
	return ""
}

func cleanThoughtLine(line string) string {
	var b strings.Builder
	b.Grow(len(line))
	for _, r := range line {
		if r == '\t' {
			b.WriteByte(' ')
			continue
		}
		if unicode.IsControl(r) {
			continue
		}
		b.WriteRune(r)
	}
	s := strings.TrimSpace(b.String())
	for s != "" {
		before := s
		s = strings.TrimLeft(s, "#>")
		s = strings.TrimSpace(s)
		if rest, ok := strings.CutPrefix(s, "- "); ok {
			s = strings.TrimSpace(rest)
		} else if rest, ok := strings.CutPrefix(s, "* "); ok {
			s = strings.TrimSpace(rest)
		}
		if s == before {
			break
		}
	}
	s = strings.ReplaceAll(s, "**", "")
	s = strings.Join(strings.Fields(s), " ")
	if s == "-" || s == "*" {
		return ""
	}
	return s
}

func traceCommandDetail(command string) string {
	if len(command) > 4096 {
		command = truncateUTF8Bytes(command, 4096)
	}
	command = strings.TrimSpace(command)
	if command == "" {
		return ""
	}
	if prefix := shellPrefix.FindString(command); prefix != "" {
		unwrapped := strings.TrimSpace(command[len(prefix):])
		if len(unwrapped) >= 2 && (unwrapped[0] == '\'' || unwrapped[0] == '"') && unwrapped[0] == unwrapped[len(unwrapped)-1] {
			unwrapped = unwrapped[1 : len(unwrapped)-1]
		}
		command = unwrapped
	}
	command = strings.ReplaceAll(strings.ReplaceAll(command, "\r\n", "\n"), "\r", "\n")
	var line string
	for part := range strings.SplitSeq(command, "\n") {
		part = strings.TrimSpace(part)
		if part != "" {
			line = part
			break
		}
	}
	if line == "" {
		return ""
	}
	line = redactInlineSecrets(line, "")
	return capRunes(singleLineText(line), 160)
}

func searchToolDetail(pattern, relPath string) string {
	pattern = firstLineSnippet(pattern, 80)
	if pattern != "" && relPath != "" {
		return capRunes(pattern+" · "+relPath, 160)
	}
	if pattern != "" {
		return pattern
	}
	return relPath
}

func platformToolDetail(op domain.ToolName, rawArgs json.RawMessage) string {
	raw := unwrapJSONObject(rawArgs)
	if len(raw) == 0 {
		return ""
	}
	switch op {
	case domain.ToolReadHistory:
		var in struct {
			Query         string `json:"query"`
			Kind          string `json:"kind"`
			AfterSequence int64  `json:"after_sequence"`
			MessageID     string `json:"message_id"`
			SourceID      string `json:"source_id"`
		}
		if json.Unmarshal(raw, &in) != nil {
			return ""
		}
		if q := firstLineSnippet(in.Query, 60); q != "" {
			return "搜索「" + q + "」"
		}
		if k := firstLineSnippet(in.Kind, 40); k != "" {
			return "按类型 " + k
		}
		if in.AfterSequence > 0 {
			return "查看后续消息"
		}
		if strings.TrimSpace(in.MessageID) != "" || strings.TrimSpace(in.SourceID) != "" {
			return "回读指定记录"
		}
	case domain.ToolSearchSkills:
		var in struct {
			Query string `json:"query"`
		}
		if json.Unmarshal(raw, &in) == nil {
			if q := firstLineSnippet(in.Query, 60); q != "" {
				return "搜索「" + q + "」"
			}
		}
	case domain.ToolLoadSkill:
		var in struct {
			Resource   string `json:"resource"`
			SnapshotID string `json:"snapshot_id"`
		}
		if json.Unmarshal(raw, &in) == nil {
			if r := firstLineSnippet(in.Resource, 80); r != "" {
				return r
			}
			return firstLineSnippet(in.SnapshotID, 80)
		}
	case domain.ToolCreateSkillDraft:
		var in struct {
			Name string `json:"name"`
		}
		if json.Unmarshal(raw, &in) == nil {
			return firstLineSnippet(in.Name, 60)
		}
	case domain.ToolCreateTask:
		var in struct {
			Title string `json:"title"`
		}
		if json.Unmarshal(raw, &in) == nil {
			return firstLineSnippet(in.Title, 60)
		}
	case domain.ToolCoordinateTask:
		var in struct {
			Action     string `json:"action"`
			Correction string `json:"correction"`
		}
		if json.Unmarshal(raw, &in) == nil {
			var label string
			switch in.Action {
			case "append":
				label = "追加要求"
			case "pause":
				label = "暂停任务"
			case "resume":
				label = "继续任务"
			}
			corr := firstLineSnippet(in.Correction, 60)
			if label != "" && corr != "" {
				return label + " · " + corr
			}
			if label != "" {
				return label
			}
			return corr
		}
	case domain.ToolChannelTodos:
		var in struct {
			Action string `json:"action"`
			Title  string `json:"title"`
		}
		if json.Unmarshal(raw, &in) == nil {
			var label string
			switch in.Action {
			case "list":
				label = "查看列表"
			case "add":
				label = "添加"
			case "update":
				label = "更新"
			}
			title := firstLineSnippet(in.Title, 60)
			if label != "" && title != "" {
				return label + " · " + title
			}
			if label != "" {
				return label
			}
			return title
		}
	case domain.ToolSendMessage:
		var in struct {
			Content string `json:"content"`
		}
		if json.Unmarshal(raw, &in) == nil {
			return firstLineSnippet(in.Content, 60)
		}
	case domain.ToolDelegateWork:
		var in struct {
			Question string `json:"question"`
		}
		if json.Unmarshal(raw, &in) == nil {
			return firstLineSnippet(in.Question, 60)
		}
	case domain.ToolHandbackWork:
		var in struct {
			Report string `json:"report"`
		}
		if json.Unmarshal(raw, &in) == nil {
			return firstLineSnippet(in.Report, 60)
		}
	case domain.ToolProposeTaskDecision:
		var in struct {
			Question string `json:"question"`
			Items    []struct {
				Text string `json:"text"`
			} `json:"items"`
		}
		if json.Unmarshal(raw, &in) == nil {
			if q := firstLineSnippet(in.Question, 60); q != "" {
				return q
			}
			if len(in.Items) > 0 {
				return firstLineSnippet(in.Items[0].Text, 60)
			}
		}
	case domain.ToolPublishRunExplanation:
		var in struct {
			Text string `json:"text"`
		}
		if json.Unmarshal(raw, &in) == nil {
			return firstLineSnippet(in.Text, 60)
		}
	case domain.ToolCreateMember:
		var in struct {
			Name string `json:"name"`
		}
		if json.Unmarshal(raw, &in) == nil {
			return firstLineSnippet(in.Name, 60)
		}
	case domain.ToolReadAttachment:
		var in struct {
			AttachmentID string `json:"attachment_id"`
		}
		if json.Unmarshal(raw, &in) == nil {
			return firstLineSnippet(in.AttachmentID, 80)
		}
	}
	return ""
}

func connectorToolDetail(server, name string, rawArgs json.RawMessage) string {
	safeServer := safeConnectorIdentifier(server)
	safeName := safeConnectorIdentifier(name)
	var base string
	switch {
	case safeServer != "" && safeName != "":
		base = safeServer + "/" + safeName
	case safeServer != "":
		base = safeServer
	case safeName != "":
		base = safeName
	default:
		return ""
	}
	target := connectorTargetParam(rawArgs)
	if target != "" {
		return capRunes(base+" · "+target, 120)
	}
	return capRunes(base, 120)
}

func safeConnectorIdentifier(s string) string {
	s = strings.TrimSpace(s)
	if !connectorIdentifier.MatchString(s) {
		return ""
	}
	return s
}

func connectorTargetParam(rawArgs json.RawMessage) string {
	raw := unwrapJSONObject(rawArgs)
	if len(raw) == 0 {
		return ""
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil {
		return ""
	}
	for _, key := range []string{"query", "path", "url", "command", "title", "name"} {
		valRaw, ok := fields[key]
		if !ok {
			continue
		}
		var val string
		if json.Unmarshal(valRaw, &val) != nil {
			continue
		}
		val = strings.TrimSpace(val)
		if val == "" || redactInlineSecrets(val, "") != val {
			continue
		}
		if key == "path" && isSensitivePath(val) {
			continue
		}
		if key == "url" {
			if parsed, err := url.Parse(val); err == nil && parsed.User != nil {
				continue
			}
		}
		if snippet := firstLineSnippet(val, 60); snippet != "" {
			return snippet
		}
	}
	return ""
}

func traceErrorText(raw json.RawMessage, exitCode *int) string {
	msg := extractErrorMessage(raw, 0)
	if msg == "" && exitCode != nil && *exitCode != 0 {
		msg = fmt.Sprintf("退出码 %d", *exitCode)
	}
	if msg == "" {
		return ""
	}
	msg = redactInlineSecrets(msg, "")
	if !utf8.ValidString(msg) {
		msg = strings.ToValidUTF8(msg, "")
	}
	msg = strings.ReplaceAll(strings.ReplaceAll(msg, "\r\n", "\n"), "\r", "\n")
	var b strings.Builder
	b.Grow(len(msg))
	for _, r := range msg {
		switch {
		case r == '\n':
			b.WriteByte('\n')
		case r == '\t':
			b.WriteByte(' ')
		case unicode.IsControl(r):
			continue
		default:
			b.WriteRune(r)
		}
	}
	return capRunes(strings.TrimSpace(b.String()), 280)
}

func extractErrorMessage(raw json.RawMessage, depth int) string {
	if depth > 4 || len(raw) == 0 {
		return ""
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return ""
	}
	switch trimmed[0] {
	case '"':
		var s string
		if json.Unmarshal(trimmed, &s) == nil {
			return strings.TrimSpace(s)
		}
	case '[':
		var blocks []struct {
			Type    string          `json:"type"`
			Text    string          `json:"text"`
			Message string          `json:"message"`
			Content json.RawMessage `json:"content"`
		}
		if json.Unmarshal(trimmed, &blocks) == nil {
			var parts []string
			for _, blk := range blocks {
				var piece string
				switch {
				case blk.Type == "text" && strings.TrimSpace(blk.Text) != "":
					piece = strings.TrimSpace(blk.Text)
				case len(blk.Content) > 0:
					piece = extractErrorMessage(blk.Content, depth+1)
				case strings.TrimSpace(blk.Text) != "":
					piece = strings.TrimSpace(blk.Text)
				case strings.TrimSpace(blk.Message) != "":
					piece = strings.TrimSpace(blk.Message)
				}
				if piece != "" {
					parts = append(parts, piece)
				}
			}
			return strings.Join(parts, "\n")
		}
	case '{':
		var obj struct {
			Message json.RawMessage `json:"message"`
			Error   json.RawMessage `json:"error"`
			Text    json.RawMessage `json:"text"`
			Content json.RawMessage `json:"content"`
		}
		if json.Unmarshal(trimmed, &obj) == nil {
			for _, candidate := range []json.RawMessage{obj.Message, obj.Error, obj.Text, obj.Content} {
				if msg := extractErrorMessage(candidate, depth+1); msg != "" {
					return msg
				}
			}
		}
	}
	return ""
}

func unwrapJSONObject(raw json.RawMessage) json.RawMessage {
	if len(raw) == 0 || len(raw) > 64<<10 {
		return nil
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil
	}
	if trimmed[0] == '"' {
		var encoded string
		if json.Unmarshal(trimmed, &encoded) != nil {
			return nil
		}
		trimmed = bytes.TrimSpace([]byte(encoded))
	}
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return nil
	}
	return trimmed
}

func firstLineSnippet(text string, maxRunes int) string {
	if text == "" {
		return ""
	}
	text = redactInlineSecrets(text, "")
	text = strings.ReplaceAll(strings.ReplaceAll(text, "\r\n", "\n"), "\r", "\n")
	for part := range strings.SplitSeq(text, "\n") {
		cleaned := singleLineText(part)
		if cleaned != "" {
			return capRunes(cleaned, maxRunes)
		}
	}
	return ""
}

func singleLineText(text string) string {
	if !utf8.ValidString(text) {
		text = strings.ToValidUTF8(text, "")
	}
	var b strings.Builder
	b.Grow(len(text))
	for _, r := range text {
		switch r {
		case '\r', '\n', '\t':
			b.WriteByte(' ')
		default:
			if unicode.IsControl(r) {
				continue
			}
			b.WriteRune(r)
		}
	}
	return strings.Join(strings.Fields(b.String()), " ")
}

func capRunes(s string, maxRunes int) string {
	if maxRunes <= 0 {
		return ""
	}
	count := 0
	for i := range s {
		if count == maxRunes {
			return strings.TrimSpace(s[:i])
		}
		count++
	}
	return strings.TrimSpace(s)
}

func truncateUTF8Bytes(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	end := maxBytes
	for end > 0 && !utf8.RuneStart(s[end]) {
		end--
	}
	return s[:end]
}

func commandActivitySummary(command string) string {
	if len(command) > 4096 {
		return ""
	}
	command = strings.TrimSpace(command)
	if prefix := shellPrefix.FindString(command); prefix != "" {
		command = command[len(prefix):]
		if len(command) >= 2 && (command[0] == '\'' || command[0] == '"') && command[0] == command[len(command)-1] {
			command = command[1 : len(command)-1]
		}
	}
	command = strings.TrimPrefix(command, changeDirectoryPrefix.FindString(command))
	if end := strings.IndexAny(command, ";&|\n"); end >= 0 {
		command = command[:end]
	}
	words := strings.Fields(command)
	if len(words) == 0 {
		return ""
	}
	program := filepath.Base(words[0])
	switch program {
	case "go", "git", "npm", "pnpm", "yarn", "cargo", "uv", "pip", "pip3":
		if len(words) >= 2 {
			switch words[1] {
			case "test", "build", "install", "run", "status", "diff", "check", "lint", "fetch", "fmt", "vet", "list":
				return program + " " + words[1]
			}
		}
		return program
	case "python", "python3", "node", "ruby", "rg", "cat", "ls", "find", "head", "sed", "grep", "sleep", "make", "bash", "sh", "zsh":
		return program
	default:
		return ""
	}
}

func isSensitivePathSegment(part string) bool {
	lower := strings.ToLower(part)
	switch filepath.Ext(lower) {
	case ".pem", ".key", ".p12", ".pfx", ".env":
		return true
	}
	if strings.Contains(lower, "credential") || strings.Contains(lower, "secret") || strings.Contains(lower, "token") {
		return true
	}
	switch lower {
	case "", "auth.json", "id_rsa", "id_ed25519":
		return true
	}
	return strings.HasPrefix(part, ".")
}

func isSensitivePath(path string) bool {
	slash := filepath.ToSlash(strings.TrimSpace(path))
	slash = strings.TrimPrefix(slash, "/")
	if slash == "" {
		return true
	}
	for part := range strings.SplitSeq(slash, "/") {
		if part == "" {
			continue
		}
		if isSensitivePathSegment(part) {
			return true
		}
	}
	return false
}

func (s *activitySink) fileSummary(path string) string {
	if s.cwd == "" || path == "" || len(path) > 4096 {
		return ""
	}
	if !filepath.IsAbs(path) {
		path = filepath.Join(s.cwd, path)
	}
	relative, err := filepath.Rel(s.cwd, path)
	if err != nil || len(relative) > 96 {
		return ""
	}
	relative = filepath.ToSlash(relative)
	for part := range strings.SplitSeq(relative, "/") {
		if isSensitivePathSegment(part) {
			return ""
		}
	}
	return relative
}
