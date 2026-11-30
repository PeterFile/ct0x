package provider

import (
	"context"
	"encoding/json"
	"os"
	"regexp"
	"strings"
	"time"
)

const protocolProbeConfirmedReason = "协议能力已确认"

// Probe accepts only fixed read-only commands. It never establishes connectivity
// or model capabilities. Account and protocol checks require supported versions.
func (r Runner) Probe(ctx context.Context, p Provider, kind ProbeType) Provider {
	reason := "不支持此只读探针"
	switch kind {
	case VersionProbe:
		p.Version = ""
	case AccountProbe:
		p.Account = AccountUnknown
	case ProtocolProbe:
	default:
		kind = "unsupported"
	}
	if (p.Name == Pi || p.Name == Codex) && (kind == VersionProbe || kind == AccountProbe || kind == ProtocolProbe) {
		args, env := []string{"--version"}, []string{}
		if p.Name == Pi {
			env = []string{"PI_OFFLINE=1"}
		}
		switch kind {
		case AccountProbe:
			args = []string{"login", "status"}
			if p.Name == Pi {
				args = []string{"auth", "check", "--provider", "openai-codex", "--json", "--no-refresh"}
			}
		case ProtocolProbe:
			args = []string{"app-server", "--help"}
			if p.Name == Pi {
				args = []string{"--offline", "--no-extensions", "--help"}
			}
		}
		_, federation := os.LookupEnv("OPENAI_FEDERATION_RULE_ID")
		_, identityFile := os.LookupEnv("OPENAI_IDENTITY_TOKEN_FILE")
		versionOK := (p.Name == Pi && SupportsPiVersion(p.Version)) || (p.Name == Codex && SupportsCodexVersion(p.Version))
		if kind == AccountProbe && p.Name == Codex && (federation || identityFile) {
			reason = "工作负载身份可能交换凭据，已跳过账户探测"
		} else if (kind == AccountProbe || kind == ProtocolProbe) && !versionOK {
			if kind == ProtocolProbe {
				reason = "此版本尚未满足最低协议版本要求"
			} else {
				reason = "此版本尚未验证只读账户探针"
			}
		} else {
			probeRunner := r
			if kind == ProtocolProbe && probeRunner.OutputLimit == 0 {
				probeRunner.OutputLimit = 32768
			}
			result := probeRunner.Run(ctx, p.Path, args, env)
			reason = map[Failure]string{
				"": "输出无法识别", StartFailure: "无法启动进程", ExitFailure: "进程退出失败",
				TimedOut: "探测超时", Cancelled: "探测已取消", IncompleteOutput: "输出管道未关闭",
			}[result.Failure]
			if result.Truncated {
				reason = "输出超过限制"
			}
			if kind == VersionProbe && result.Failure == "" && !result.Truncated {
				prefix := ""
				if p.Name == Codex {
					prefix = "codex-cli "
				}
				match := regexp.MustCompile("^" + prefix + `([0-9]{1,4}\.[0-9]{1,4}\.[0-9]{1,4})$`).FindStringSubmatch(strings.TrimSpace(result.Stdout))
				if len(match) == 2 && isCanonicalVersionFormat(match[1]) {
					p.Version, reason = match[1], "版本已确认"
				}
			}
			if kind == AccountProbe {
				p.Account = accountStatus(p.Name, result)
				if p.Account == Authenticated {
					reason = "账户已登录"
				} else if p.Account == Unauthenticated {
					reason = "账户未登录"
				} else {
					reason = "无法确认账户状态：" + reason
				}
			}
			if kind == ProtocolProbe && result.Failure == "" && result.Exited && result.ExitCode == 0 && !result.Truncated {
				if protocolHelpSupported(p.Name, result.Stdout+"\n"+result.Stderr) {
					reason = protocolProbeConfirmedReason
				} else {
					reason = "CLI 协议参数检查未通过"
				}
			}
		}
	}
	p.Evidence = append(append([]Evidence{}, p.Evidence...), Evidence{time.Now().UTC(), kind, reason})
	return p
}

func isCanonicalVersionFormat(raw string) bool {
	_, ok := parseCanonicalSemver(raw)
	return ok
}

func protocolHelpSupported(name, output string) bool {
	switch name {
	case Pi:
		return strings.Contains(output, "--mode") &&
			(strings.Contains(output, "--extension") || strings.Contains(output, "-e")) &&
			strings.Contains(output, "--no-builtin-tools") &&
			strings.Contains(output, "--tools")
	case Codex:
		return strings.Contains(output, "--listen") && strings.Contains(output, "stdio://")
	default:
		return false
	}
}

func ProtocolProbeOK(p Provider) bool {
	for i := len(p.Evidence) - 1; i >= 0; i-- {
		if p.Evidence[i].Type == ProtocolProbe {
			return p.Evidence[i].Reason == protocolProbeConfirmedReason
		}
	}
	return false
}

var maskedAPIKeyStatus = regexp.MustCompile(`^Logged in using an API key - (?:\*{3}|[!-~]{8}\*{3}[!-~]{5})$`)

func accountStatus(name string, result Result) Account {
	if result.Truncated || !result.Exited {
		return AccountUnknown
	}
	ready, absent := false, false
	if name == Pi {
		var status struct{ Status, Provider, AuthType, Reason string }
		if json.Unmarshal([]byte(result.Stdout), &status) != nil || status.Provider != "openai-codex" {
			return AccountUnknown
		}
		ready = status.Status == "ready" && (status.AuthType == "oauth" || status.AuthType == "api_key")
		absent = status.Status == "not_ready" && status.Reason == "credentials_not_configured"
	} else {
		if result.Stdout != "" && result.Stderr != "" {
			return AccountUnknown
		}
		status := result.Stdout
		if status == "" {
			status = result.Stderr
		}
		status = strings.TrimSuffix(status, "\n")
		switch status {
		case "Logged in using ChatGPT", "Logged in using access token", "Logged in using personal access token",
			"Logged in using Amazon Bedrock API key", "Logged in using Amazon Bedrock AWS access keys":
			ready = true
		default:
			ready = maskedAPIKeyStatus.MatchString(status)
		}
		absent = status == "Not logged in"
	}
	if ready && result.Failure == "" && result.ExitCode == 0 {
		return Authenticated
	}
	if absent && result.Failure == ExitFailure && result.ExitCode == 1 {
		return Unauthenticated
	}
	return AccountUnknown
}
