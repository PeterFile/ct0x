//go:build darwin || linux

package provider

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"agentworkspace/internal/domain"
	"golang.org/x/sys/unix"
)

var piModelEnvironment = map[string][]string{
	"ant-ling":                      {"ANT_LING_API_KEY"},
	"anthropic":                     {"ANTHROPIC_AUTH_TOKEN", "ANTHROPIC_OAUTH_TOKEN", "ANTHROPIC_API_KEY"},
	"azure":                         {"AZURE_OPENAI_API_KEY", "AZURE_OPENAI_BASE_URL", "AZURE_OPENAI_RESOURCE_NAME", "AZURE_OPENAI_API_VERSION", "AZURE_OPENAI_DEPLOYMENT_NAME_MAP"},
	"baseten":                       {"BASETEN_API_KEY"},
	"cerebras":                      {"CEREBRAS_API_KEY"},
	"cloudflare-ai-gateway":         {"CLOUDFLARE_API_KEY", "CLOUDFLARE_ACCOUNT_ID", "CLOUDFLARE_GATEWAY_ID"},
	"cloudflare-workers-ai":         {"CLOUDFLARE_API_KEY", "CLOUDFLARE_ACCOUNT_ID"},
	"deepseek":                      {"DEEPSEEK_API_KEY"},
	"fireworks":                     {"FIREWORKS_API_KEY"},
	"github-copilot":                {"COPILOT_GITHUB_TOKEN"},
	"google":                        {"GEMINI_API_KEY"},
	"google-vertex":                 {"GOOGLE_CLOUD_API_KEY", "GOOGLE_CLOUD_PROJECT", "GCLOUD_PROJECT", "GOOGLE_CLOUD_LOCATION"},
	"groq":                          {"GROQ_API_KEY"},
	"huggingface":                   {"HF_TOKEN"},
	"kimi-coding":                   {"KIMI_API_KEY"},
	"meta":                          {"META_API_KEY"},
	"minimax":                       {"MINIMAX_API_KEY"},
	"minimax-cn":                    {"MINIMAX_CN_API_KEY"},
	"mistral":                       {"MISTRAL_API_KEY"},
	"moonshotai":                    {"MOONSHOT_API_KEY"},
	"moonshotai-cn":                 {"MOONSHOT_API_KEY"},
	"nvidia":                        {"NVIDIA_API_KEY"},
	"openai":                        {"OPENAI_API_KEY"},
	"opencode":                      {"OPENCODE_API_KEY"},
	"opencode-go":                   {"OPENCODE_API_KEY"},
	"openrouter":                    {"OPENROUTER_API_KEY"},
	"qwen-token-plan":               {"QWEN_TOKEN_PLAN_API_KEY"},
	"qwen-token-plan-cn":            {"QWEN_TOKEN_PLAN_CN_API_KEY"},
	"qwen-token-plan-individual":    {"QWEN_TOKEN_PLAN_API_KEY"},
	"qwen-token-plan-individual-cn": {"QWEN_TOKEN_PLAN_CN_API_KEY"},
	"radius":                        {"RADIUS_API_KEY"},
	"together":                      {"TOGETHER_API_KEY"},
	"typesafe":                      {"TYPESAFE_API_KEY"},
	"vercel-ai-gateway":             {"AI_GATEWAY_API_KEY"},
	"xai":                           {"XAI_API_KEY"},
	"xiaomi":                        {"XIAOMI_API_KEY"},
	"xiaomi-token-plan-ams":         {"XIAOMI_TOKEN_PLAN_AMS_API_KEY"},
	"xiaomi-token-plan-cn":          {"XIAOMI_TOKEN_PLAN_CN_API_KEY"},
	"xiaomi-token-plan-sgp":         {"XIAOMI_TOKEN_PLAN_SGP_API_KEY"},
	"zai":                           {"ZAI_API_KEY"},
	"zai-coding-cn":                 {"ZAI_CODING_CN_API_KEY"},
}

var piEnvironmentReference = regexp.MustCompile(`\$[\$!]|\$\{([A-Za-z_][A-Za-z0-9_]*)\}|\$([A-Za-z_][A-Za-z0-9_]*)`)
var piEnvironmentName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

type piModelEnvironmentConfig struct {
	APIKey  string
	Headers map[string]string
}

func ordinaryPiEnvironment(home string, model domain.PiModel) ([]string, error) {
	if !model.Valid() {
		return nil, nil
	}
	names := make(map[string]struct{})
	for _, name := range piModelEnvironment[model.Provider] {
		names[name] = struct{}{}
	}
	if err := piConfiguredEnvironment(home, model, names); err != nil {
		return nil, err
	}
	var env []string
	for name := range names {
		if value := os.Getenv(name); value != "" {
			env = append(env, name+"="+value)
		}
	}
	return env, nil
}

func piConfiguredEnvironment(home string, model domain.PiModel, names map[string]struct{}) error {
	path, err := filepath.EvalSymlinks(filepath.Join(home, "models.json"))
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return domain.Unavailable
	}
	identity, err := routeAuthIdentity(path)
	if err != nil {
		return domain.Unavailable
	}
	handle, err := unix.Open(path, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		return domain.Unavailable
	}
	file := os.NewFile(uintptr(handle), path)
	defer file.Close()
	var stat unix.Stat_t
	if unix.Fstat(handle, &stat) != nil || executableFileFromStat(path, stat) != identity {
		return domain.Unavailable
	}
	const maxModels = 4 << 20
	data, err := io.ReadAll(io.LimitReader(file, maxModels+1))
	var config struct {
		Providers map[string]struct {
			piModelEnvironmentConfig
			Models []struct {
				ID string
				piModelEnvironmentConfig
			}
			ModelOverrides map[string]piModelEnvironmentConfig
		}
	}
	if err != nil || len(data) > maxModels ||
		json.Unmarshal(bytes.TrimPrefix(data, []byte("\uFEFF")), &config) != nil {
		return domain.Unavailable
	}
	provider := config.Providers[model.Provider]
	provider.piModelEnvironmentConfig.addNames(names)
	provider.ModelOverrides[model.Model].addNames(names)
	for _, entry := range provider.Models {
		if entry.ID == model.Model {
			entry.piModelEnvironmentConfig.addNames(names)
		}
	}
	return nil
}

func (config piModelEnvironmentConfig) addNames(names map[string]struct{}) {
	refs := func(value string) {
		if strings.HasPrefix(value, "!") {
			return
		}
		for _, match := range piEnvironmentReference.FindAllStringSubmatch(value, -1) {
			name := match[1] + match[2]
			if ordinaryPiEnvironmentName(name) {
				names[name] = struct{}{}
			}
		}
	}
	refs(config.APIKey)
	for _, value := range config.Headers {
		refs(value)
	}
}

func ordinaryPiEnvironmentName(name string) bool {
	if !piEnvironmentName.MatchString(name) {
		return false
	}
	name = strings.ToUpper(name)
	switch name {
	case "PATH", "HOME", "TMPDIR", "TMP", "TEMP", "SHELL", "ENV", "BASH_ENV",
		"HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY", "NO_PROXY", "DO_NOT_TRACK", "SSLKEYLOGFILE":
		return false
	}
	for _, prefix := range []string{"AW_MEMBER_", "AW_PI_NATIVE_", "BUN_", "DYLD_", "LD_", "LC_", "NODE_", "PI_", "XDG_"} {
		if strings.HasPrefix(name, prefix) {
			return false
		}
	}
	return true
}
