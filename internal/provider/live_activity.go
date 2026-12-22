package provider

import (
	"path/filepath"
	"regexp"
	"strings"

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
	pending string
}

func (r *activityRedaction) apply(activity *domain.ProviderActivity, token string) {
	if activity.Phase == domain.LiveThinking {
		activity.Text, activity.ReplaceText = "", false
		return
	}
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
	tool := domain.ProviderToolActivity{Key: key, Kind: domain.LiveConnector, State: state}
	if op := domain.ToolName(name); server == domain.MemberMCPName && op.Valid() {
		tool.Operation = op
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
	if !activityToolName.MatchString(details.Name) {
		details.Name = ""
	}
	phase := domain.LiveWorking
	if tool.State == domain.LiveToolPending {
		phase = ""
	}
	return s.emit(domain.ProviderActivity{Phase: phase, Tool: &tool})
}

var activityToolName = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_.]{0,39}$`)

var shellPrefix = regexp.MustCompile(`^(?:[^\s]+/)?(?:bash|sh|zsh)[ \t]+-l?c[ \t]+`)
var changeDirectoryPrefix = regexp.MustCompile(`^cd[ \t]+(?:--[ \t]+)?(?:[\pL\pN_./~:+-]+|'[^'\r\n]+'|"[^"\r\n$\x60\\]+")[ \t]*(?:&&|;)[ \t]*`)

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
		lower := strings.ToLower(part)
		switch filepath.Ext(lower) {
		case ".pem", ".key", ".p12", ".pfx", ".env":
			return ""
		}
		if strings.Contains(lower, "credential") || strings.Contains(lower, "secret") || strings.Contains(lower, "token") {
			return ""
		}
		switch lower {
		case "", "auth.json", "id_rsa", "id_ed25519":
			return ""
		}
		if strings.HasPrefix(part, ".") {
			return ""
		}
	}
	return relative
}
