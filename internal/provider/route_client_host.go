package provider

import (
	"bytes"
	"context"
	"os"
	"path/filepath"

	"agentworkspace/internal/domain"
	"golang.org/x/sys/unix"
)

const restrictedCodexConfig = `cli_auth_credentials_store = "file"
web_search = "disabled"
analytics.enabled = false
notify = []
project_doc_max_bytes = 0

[features]
apps = false
respect_system_proxy = false
system_proxy_fallback = false
shell_tool = false
browser_use = false
browser_use_external = false
in_app_browser = false
plugins = false
hooks = false
skill_search = false
`

const routeControlConfig = "model_reasoning_effort = \"low\"\n" + restrictedCodexConfig

const routeControlEnvironments = "default = \"none\"\ninclude_local = false\n"

const browserModelProvider = "ct0x_browser"

func browserConfig(address string) string {
	return `model_provider = "` + browserModelProvider + `"
` + restrictedCodexConfig + `
view_image = false
goals = false
default_mode_request_user_input = false
image_generation = false
tool_suggest = false
incremental_tools = false
code_mode_host = false
multi_agent = false
in_app_local_automation = false

[tools.experimental_request_user_input]
enabled = false

[model_providers.` + browserModelProvider + `]
name = "ChatGPT"
base_url = "https://` + address + `/backend-api/codex"
env_http_headers = { "X-Ct0x-Channel" = "CT0X_BROWSER_CHANNEL" }
wire_api = "responses"
requires_openai_auth = true
supports_websockets = false
request_max_retries = 0
stream_max_retries = 0
`
}

type routeHost struct {
	browserModel string
	executable   *executableBinding
	auth         string
	current      func() bool
}

func (p *codexDriver) prepareProtectedModel(ctx context.Context) (routeLaunch, error) {
	host, err := p.messageRouteHost(ctx)
	if err != nil {
		return routeLaunch{}, err
	}
	return prepareProtectedHost(ctx, host)
}

func (p *codexDriver) messageRouteHost(ctx context.Context) (routeHost, error) {
	choice := p.choice()
	path, _, err := p.installation(choice)
	if err != nil || ctx.Err() != nil {
		return routeHost{}, domain.Unavailable
	}
	binding := inspectExecutable("codex", path)
	if choice.Path != "" {
		binding, _ = p.observedExecutable()
		if binding == nil || binding.selection.Path != path || binding.contentSHA256 != choice.ContentSHA256 ||
			binding.version != choice.Version {
			return routeHost{}, domain.Unavailable
		}
	}
	if binding == nil || !binding.current() {
		return routeHost{}, domain.Unavailable
	}

	source := filepath.Join(hostDir("CODEX_HOME", ".codex"), "auth.json")
	auth, err := filepath.EvalSymlinks(source)
	if err != nil {
		return routeHost{}, domain.Unavailable
	}
	identity, err := routeAuthIdentity(auth)
	if err != nil {
		return routeHost{}, err
	}
	current := func() bool {
		pinned, err := filepath.EvalSymlinks(source)
		if err != nil || pinned != auth || p.choice() != choice || !binding.current() {
			return false
		}
		state, err := routeAuthIdentity(auth)
		return err == nil && state == identity
	}
	return routeHost{executable: binding, auth: auth, current: current}, nil
}

func routeAuthIdentity(path string) (executableFile, error) {
	var stat unix.Stat_t
	if err := unix.Stat(path, &stat); err != nil {
		return executableFile{}, err
	}
	if stat.Mode&unix.S_IFMT != unix.S_IFREG || int(stat.Uid) != os.Getuid() {
		return executableFile{}, domain.Unavailable
	}
	return executableFileFromStat(path, stat), nil
}

type boundedLoginResult struct{ text bytes.Buffer }

func (r *boundedLoginResult) Write(data []byte) (int, error) {
	if left := 1024 - r.text.Len(); left > 0 {
		_, _ = r.text.Write(data[:min(left, len(data))])
	}
	return len(data), nil
}
