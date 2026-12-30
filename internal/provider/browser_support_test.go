package provider

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"slices"
	"testing"
)

func TestBrowserSupportOnlyVerifiedModels(t *testing.T) {
	spec := newCodexDriver(nil, "").spec
	const version = "0.172.0"
	models := []string{"gpt-5.4", "gpt-6.2", "gpt-6.2-sol"}
	if !slices.Equal(verifiedBrowser.models, models) {
		t.Fatal("unexpected browser models")
	}
	for _, model := range models {
		if !verifiedBrowser.allows(spec, "darwin", version, model) {
			t.Fatal("rejected verified model", model)
		}
	}
	for _, unknown := range []string{"", "0.171.0", "0.172.1", "0.172.0-beta", "0.172.0+local", "1.0.0"} {
		if verifiedBrowser.allows(spec, "darwin", unknown, models[0]) {
			t.Fatal("accepted an unverified executable")
		}
	}
	for _, model := range []string{"", "unknown", "gpt-5.5", "gpt-6.2-sol-extra"} {
		if verifiedBrowser.allows(spec, "darwin", version, model) {
			t.Fatal("accepted an unverified model")
		}
	}
	other, protocol, unconfined := spec, spec, spec
	other.ID = "other"
	protocol.Transport = "shell"
	unconfined.Capabilities.GatedLaunch = false
	if verifiedBrowser.allows(other, "darwin", version, models[0]) || verifiedBrowser.allows(protocol, "darwin", version, models[0]) ||
		verifiedBrowser.allows(unconfined, "darwin", version, models[0]) || verifiedBrowser.allows(spec, "linux", version, models[0]) {
		t.Fatal("accepted another driver, runtime or platform")
	}
	if verifiedBrowser.unsupported(spec).Message != "当前版本或模型无法核验无工具模式。网页分享仅支持 Codex 0.172.0 的 gpt-5.4、gpt-6.2 或 gpt-6.2-sol" {
		t.Fatal("unsupported message does not match the verified models")
	}
}

func TestBrowserSupportRejectsIncompleteRecords(t *testing.T) {
	raw, err := browserEvidence.ReadFile("browser_support/verified.json")
	if err != nil {
		t.Fatal(err)
	}
	digest := func(b []byte) string { return fmt.Sprintf("%x\n", sha256.Sum256(b)) }
	rejects := func(data []byte, checksum string) {
		t.Helper()
		if len(parseBrowserSupport(data, checksum).models) != 0 {
			t.Fatal("invalid browser verification evidence accepted")
		}
	}
	rejects(nil, "")
	rejects(raw, "")
	rejects(bytes.Replace(raw, []byte("gpt-5.4"), []byte("gpt-5.5"), 1), digest(raw))
	for _, pair := range [][2]string{
		{`"tools": 0,`, ""}, {`"tools": 0`, `"tools": 1`}, {`"tools": 0`, `"tools": 0, "tools": 0`},
		{`"model_attempts": 1`, `"model_attempts": 2`}, {`"auth_unchanged": true`, `"auth_unchanged": false`},
		{"os_kernel_sandbox", "trusted_local"}, {"TestBrowserInstalledCodexDoesNotRetry", "unknown"},
		{"gpt-6.2-sol", "gpt-6.2"}, {"unauthorized", "browser-success"}, {"redirect-307", "other"},
		{`"platform": "darwin"`, `"platform": "darwin","extra":true`},
	} {
		data := bytes.Replace(raw, []byte(pair[0]), []byte(pair[1]), 1)
		if bytes.Equal(data, raw) {
			t.Fatal("verification fixture did not change")
		}
		rejects(data, digest(data))
	}
}
