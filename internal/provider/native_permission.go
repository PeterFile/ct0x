package provider

import (
	"context"
	"encoding/json"
	"path/filepath"
	"regexp"
	"strings"
	"unicode"

	"agentworkspace/internal/domain"
)

type commandOperation struct {
	command, cwd string
}

var privateOperation = regexp.MustCompile(`(?i)://|bearer|api[_-]?key|secret|token|credential|auth[._ -]|authorization|cookie|password|passphrase|private[_ -]?key|密[钥码]|口令|凭据|令牌|\.env\b|\.ssh\b|\b(?:sk-|gh[pousr]_|github_pat_|xox[baprs]-)|\b[A-Za-z_][A-Za-z0-9_]*=|(?:^| )-u\s`)

var opaqueArgument = regexp.MustCompile(`[a-zA-Z0-9_+-]{32,}`)

func (op commandOperation) prompt(ctx context.Context, open domain.OpenQuestion, session, key, provider string, secrets ...string) (domain.NativePrompt, error) {
	text := provider + " 请求执行一次命令\n工作目录 " + op.cwd + "\n命令 " + op.command
	if open == nil || !nativeID.MatchString(session) || ctx.Err() != nil || strings.TrimSpace(op.command) == "" || !filepath.IsAbs(op.cwd) || len(text) > 4096 ||
		privateOperation.MatchString(text) || opaqueArgument.MatchString(op.command) ||
		strings.IndexFunc(op.cwd+op.command, func(r rune) bool { return !unicode.IsPrint(r) || r == '\uFFFD' }) >= 0 {
		return domain.NativePrompt{}, domain.Forbidden
	}
	for _, secret := range secrets {
		if secret != "" && strings.Contains(text, secret) {
			return domain.NativePrompt{}, domain.Forbidden
		}
	}
	request := domain.NativeQuestion{Permission: true, Key: key, Text: text, NativeSessionID: session}
	if deadline, ok := ctx.Deadline(); ok {
		request.ExpiresAt = &deadline
	}
	return open(ctx, request)
}

func allowOnce(answer domain.NativeAnswer) bool {
	return answer.Permission == domain.AllowOnce && answer.Text == "" && len(answer.Answers) == 0
}

func shellInput(raw json.RawMessage, withDirectory bool) commandOperation {
	var op commandOperation
	var description string
	fields := map[string]any{"command": &op.command, "description": &description}
	if withDirectory {
		fields["cwd"] = &op.cwd
	}
	if decodeExactJSONObject(raw, fields, false) != nil || op.command == "" || withDirectory && op.cwd == "" {
		return commandOperation{}
	}
	return op
}
