package platform_test

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/png"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/httpapi"
	"agentworkspace/internal/webassets"
)

func TestLiveChatBrowser(t *testing.T) {
	if os.Getenv("AW_RUN_LIVE_CHAT_E2E") != "1" {
		t.Skip("set AW_RUN_LIVE_CHAT_E2E=1 to run the local Chromium flow")
	}
	f := newFixture(t)
	recipient := f.member(t, "导出开发", domain.Permanent)
	source, err := f.s.CreateChannel(f.ctx, f.scope.ProjectID, domain.ChannelInput{Name: "授权成果来源"}, key("browser artifact source"))
	if err != nil {
		t.Fatal(err)
	}
	sourceScope := domain.Scope{ProjectID: f.scope.ProjectID, ChannelID: source.ID}
	pinnedText := "跨频道固定版本内容"
	pinned, err := f.s.PublishArtifact(f.ctx, sourceScope, domain.PublishInput{Name: "跨频道说明.txt", Content: &pinnedText}, key("browser artifact pinned"))
	if err != nil {
		t.Fatal(err)
	}
	newerText := "不应出现在预览中的新版本"
	if _, err := f.s.PublishArtifact(f.ctx, sourceScope, domain.PublishInput{
		ArtifactID: pinned.ArtifactID, Name: "跨频道说明.txt", Content: &newerText, ExpectedVersionID: pinned.ID,
	}, key("browser artifact newer")); err != nil {
		t.Fatal(err)
	}
	seed := f.message(t, domain.MessageInput{Content: "浏览器回归主话题", Routing: domain.RoutePublic}, key("browser main topic"))
	if _, err := f.s.GrantArtifactRead(f.ctx, f.scope, domain.ArtifactReadGrantInput{
		SourceChannel: domain.SourceChannel{SourceProjectID: sourceScope.ProjectID, SourceChannelID: sourceScope.ChannelID},
		ThreadID:      seed.Message.ThreadID, RecipientMemberID: recipient.ID, ArtifactID: pinned.ArtifactID, VersionID: pinned.ID,
	}, key("browser artifact grant")); err != nil {
		t.Fatal(err)
	}
	content := "空导出应保留表头。"
	artifact, err := f.s.PublishArtifact(f.ctx, f.scope, domain.PublishInput{Name: "导出说明.txt", Content: &content}, key("live export attachment"))
	if err != nil {
		t.Fatal(err)
	}
	var imageBuffer bytes.Buffer
	if err := png.Encode(&imageBuffer, image.NewRGBA(image.Rect(0, 0, 3, 2))); err != nil {
		t.Fatal(err)
	}
	imageContent := imageBuffer.String()
	if _, err := f.s.PublishArtifact(f.ctx, f.scope, domain.PublishInput{Name: "导出截图.png", Content: &imageContent}, key("live export image")); err != nil {
		t.Fatal(err)
	}
	attachment := fmt.Sprintf("/api/v1/projects/%s/channels/%s/artifacts/%s/versions/%s/content",
		f.scope.ProjectID, f.scope.ChannelID, artifact.ArtifactID, artifact.ID)
	advance := make(chan struct{})
	var advanced sync.Once
	f.p.run = func(ctx context.Context, request domain.RunRequest, emit func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
		started := time.Now().UTC()
		result := domain.ExecutionReceipt{State: domain.RunUnknown, Process: process, NativeSessionID: "fixture"}
		tool := domain.ProviderToolActivity{Key: "fixture-tool-key", Kind: domain.LiveCommand, State: domain.LiveToolRunning,
			LiveToolDetails: domain.LiveToolDetails{Name: "bash", Summary: "go test"}}
		for _, event := range []domain.ProviderEvent{
			{Process: &process}, {NativeSessionID: "fixture", AcceptedAt: &started},
			{Activity: &domain.ProviderActivity{Text: "先核对导出路径", Phase: domain.LiveThinking}},
			{Activity: &domain.ProviderActivity{Tool: &tool, Phase: domain.LiveWorking}},
		} {
			if err := emit(event); err != nil {
				return result, err
			}
		}
		result.AcceptedAt = &started
		if strings.Contains(request.Prompt, "本轮模拟故障") {
			result.State = domain.RunFailed
			result.Reason = "合成验证工具失败"
			if strings.Contains(request.Prompt, "隐藏技术诊断") {
				result.Reason = "无法访问 /private/host/synthetic-secret"
			}
		} else {
			select {
			case <-advance:
			case <-ctx.Done():
				return result, ctx.Err()
			}
			tool.State = domain.LiveToolSucceeded
			if err := emit(domain.ProviderEvent{Activity: &domain.ProviderActivity{
				Text: "，已经完成验证。", Phase: domain.LiveResponding, Tool: &tool,
			}}); err != nil {
				return result, err
			}
			result.State = domain.RunSucceeded
			result.Text = "已完成 `go test`。 [导出说明.txt](" + attachment + ")\n\n```bash\ngo test ./...\n```"
			if strings.Contains(request.Prompt, "离线直接投递") {
				result.Text = "已收到明确发给我的消息"
			}
		}
		end := time.Now().UTC()
		result.FinishedAt = &end
		return result, nil
	}
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	assets, err := webassets.Open("../../web/dist")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = assets.Close() })
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	server, err := httpapi.NewServerWithConfig(httpapi.Config{Address: listener.Addr().String()}, f.s, assets)
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	handler := server.Handler
	var routeUnavailable atomic.Bool
	mux.Handle("/", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		name := "导出开发"
		if routeUnavailable.Load() {
			name = "未注册的测试成员"
		}
		routeFixtureHTTP(handler, fixtureRouteSpec{SpeakerNames: []string{name}}).ServeHTTP(w, r)
	}))
	mux.HandleFunc("POST /__fixture/advance", func(w http.ResponseWriter, _ *http.Request) {
		advanced.Do(func() { close(advance) })
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("POST /__fixture/route-unavailable", func(w http.ResponseWriter, _ *http.Request) {
		routeUnavailable.Store(true)
		w.WriteHeader(http.StatusNoContent)
	})
	server.Handler = mux
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(func() { _ = server.Close() })
	evidence := os.Getenv("AW_LIVE_CHAT_E2E_EVIDENCE")
	if evidence == "" {
		evidence = t.TempDir()
	}
	if err := os.MkdirAll(evidence, 0700); err != nil {
		t.Fatal(err)
	}
	root, err := filepath.Abs("../../web/e2e")
	if err != nil {
		t.Fatal(err)
	}
	command := exec.CommandContext(t.Context(), "bash", filepath.Join(root, "live-chat.sh"), "http://"+listener.Addr().String(), root)
	command.Dir = evidence
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("聊天浏览器验收失败：%v\n%s", err, output)
	}
	t.Logf("聊天浏览器验收通过，证据目录 %s", evidence)
}
