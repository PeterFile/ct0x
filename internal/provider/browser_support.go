package provider

import (
	"crypto/sha256"
	"embed"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"agentworkspace/internal/domain"
)

//go:embed browser_support
var browserEvidence embed.FS

type browserSupport struct {
	driver, transport, platform, version string
	models                               []string
}

var verifiedBrowser = loadBrowserSupport()

func loadBrowserSupport() browserSupport {
	report, err := browserEvidence.ReadFile("browser_support/verified.json")
	digest, checkErr := browserEvidence.ReadFile("browser_support/verified.sha256")
	if err != nil || checkErr != nil {
		return browserSupport{}
	}
	return parseBrowserSupport(report, string(digest))
}

func parseBrowserSupport(report []byte, digest string) browserSupport {
	if fmt.Sprintf("%x\n", sha256.Sum256(report)) != digest {
		return browserSupport{}
	}
	var verified browserSupport
	var source string
	var boundary domain.TrustLevel
	var attempts int
	var tools *int
	var unchanged bool
	var observations []json.RawMessage
	if decodeExactJSONObject(report, map[string]any{
		"driver": &verified.driver, "transport": &verified.transport, "platform": &verified.platform, "version": &verified.version,
		"boundary": &boundary, "verified_by": &source, "model_attempts": &attempts, "tools": &tools, "auth_unchanged": &unchanged, "observations": &observations,
	}, false) != nil || verified.driver == "" || verified.transport == "" || verified.platform == "" || !versionPattern.MatchString(verified.version) ||
		boundary != domain.OSKernelSandbox || source != "TestBrowserInstalledCodexDoesNotRetry" || attempts != 1 || tools == nil || *tools != 0 || !unchanged {
		return browserSupport{}
	}
	required := []string{"browser-success", "browser-lost", "unauthorized"}
	redirects := append(slices.Clone(required), "not-modified", "redirect-307", "redirect-308")
	checkedRedirects := false
	for _, observation := range observations {
		var model string
		var cases []string
		if decodeExactJSONObject(observation, map[string]any{"model": &model, "cases": &cases}, false) != nil || !validDriverText(model) || slices.Contains(verified.models, model) {
			return browserSupport{}
		}
		if slices.Equal(cases, redirects) {
			checkedRedirects = true
		} else if !slices.Equal(cases, required) {
			return browserSupport{}
		}
		verified.models = append(verified.models, model)
	}
	if !checkedRedirects {
		return browserSupport{}
	}
	return verified
}

func (v browserSupport) allows(spec domain.DriverSpec, platform, version, model string) bool {
	caps := spec.Capabilities
	return caps.MachineModel && caps.Direct && caps.GatedLaunch && caps.Accounts && spec.ID == v.driver && spec.Transport == v.transport &&
		platform == v.platform && version == v.version && slices.Contains(v.models, model)
}

func (v browserSupport) unsupported(spec domain.DriverSpec) domain.Problem {
	if len(v.models) == 0 {
		return browserUnsupported
	}
	list := v.models[0]
	if n := len(v.models); n > 1 {
		list = strings.Join(v.models[:n-1], "、") + " 或 " + v.models[n-1]
	}
	return domain.Problem{Code: domain.Unavailable, Message: fmt.Sprintf("当前版本或模型无法核验无工具模式。网页分享仅支持 %s %s 的 %s", spec.DisplayName, v.version, list)}
}
