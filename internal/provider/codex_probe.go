package provider

import (
	"context"
	"encoding/json"
	"os"
	"time"

	"agentworkspace/internal/domain"
)

const codexOptionalProbeTimeout = time.Second

func (probe *cliProbe) probeCodex(ctx context.Context, path string, binding *executableBinding, s *domain.ProviderStatus) {
	root, dir, ok := probeDirectory(s)
	if !ok {
		return
	}
	defer os.RemoveAll(root)
	req := domain.RunRequest{ProviderID: s.ID, SessionID: "probe", CWD: root}
	cmd, err := codexCommand(path, dir, root, req)
	if err != nil {
		s.Evidence = "无法准备只读探测环境"
		return
	}
	cmd.Env = append(cmd.Env, "TMPDIR="+dir)
	w := startProbeWire(ctx, cmd, root, binding, s)
	if w == nil {
		return
	}
	defer w.close()
	c := codexProtocol{w: w}
	if err := c.initialize(); err != nil {
		s.Evidence = "Codex 未返回有效握手"
		return
	}
	s.Install, s.MCPToolRoute = domain.InstallPresent, true
	s.Models = codexModels()
	s.Evidence = "Codex 本地 App Server 已握手，模型服务未探测"
	s.Account, binding.codexChatGPT = codexLoginEvidence(&c)
	if s.Account != domain.AccountUnknown && ctx.Err() == nil {
		probe.verifiedBeforeTimeout = true
	}
	capabilityCtx, cancelCapabilities := context.WithTimeout(ctx, codexOptionalProbeTimeout)
	defer cancelCapabilities()
	w.ctx = capabilityCtx
	if data, err := c.call("thread/list", map[string]any{"limit": 1}, nil); err == nil {
		var result struct{ Data []json.RawMessage }
		if json.Unmarshal(data, &result) == nil && result.Data != nil {
			s.ObservedCapabilities.Resume = true
		}
	}
	if s.ObservedCapabilities.Resume {
		s.ObservedCapabilities.AppendInput = probeCodexSteer(&c)
	}
}
