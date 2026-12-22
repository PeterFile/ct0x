package platform_test

import (
	"context"
	"os"
	"slices"
	"sync"
	"testing"

	"agentworkspace/internal/domain"
)

type piConnectionBrowserProvider struct {
	*selectionTestProvider
	mu     sync.Mutex
	choice domain.PiModel
	checks []domain.PiModel
}

func (p *piConnectionBrowserProvider) ConfigureConnection(_ string, choice domain.PiModel) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.choice = choice
}

func (p *piConnectionBrowserProvider) ProbeProvider(_ context.Context, id string) (domain.ProviderStatus, error) {
	if id != "pi" {
		return domain.ProviderStatus{}, domain.NotFound
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.checks = append(p.checks, p.choice)
	status := p.selected.Load().(domain.ProviderStatus)
	status.PiModel = p.choice
	if p.choice != (domain.PiModel{}) {
		status.PiResolvedModel = p.choice
	}
	return status, nil
}

func TestPiConnectionBrowser(t *testing.T) {
	if os.Getenv("AW_RUN_PI_CONNECTION_E2E") != "1" {
		t.Skip("设置 AW_RUN_PI_CONNECTION_E2E=1 核对 Pi 的指定模型和恢复自动")
	}
	p := &piConnectionBrowserProvider{selectionTestProvider: &selectionTestProvider{
		statusTestProvider: &statusTestProvider{testProvider: &testProvider{}},
	}}
	standard := domain.PiModel{Provider: "local", Model: "basic/text"}
	chosen := domain.PiModel{Provider: "fixture", Model: "family/large/v2"}
	manual := domain.PiModel{Provider: "manual", Model: "group/item"}
	status := installedProvider
	status.ID, status.DisplayName = "pi", "Pi"
	status.PiDefaultModel, status.PiResolvedModel = standard, standard
	status.PiModels = []domain.PiModelCandidate{
		{PiModel: standard, LocalHTTP: true}, {PiModel: chosen},
	}
	p.selected.Store(status)
	service, _ := openProviderStatusService(t, t.TempDir(), p)
	runChatBrowser(t, service, os.Getenv("AW_PI_CONNECTION_EVIDENCE"), "pi-connection")
	p.mu.Lock()
	defer p.mu.Unlock()
	if !slices.Equal(p.checks, []domain.PiModel{{}, chosen, manual, {}}) || p.choice != (domain.PiModel{}) {
		t.Fatalf("Pi 本地核对次序或最后选择不符 %v", p.checks)
	}
}
