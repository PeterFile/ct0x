package platform_test

import (
	"context"
	"os"
	"slices"
	"sync"
	"testing"

	"agentworkspace/internal/domain"
)

type installationBrowserProvider struct {
	*selectionTestProvider
	mu      sync.Mutex
	current domain.ProviderBinary
	saved   []domain.ProviderBinary
}

func (p *installationBrowserProvider) UseProviderChoices(choices map[string]domain.ProviderChoice) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.current = choices["test"].ProviderBinary
}

func (p *installationBrowserProvider) ProbeProvider(_ context.Context, id string) (domain.ProviderStatus, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if id != "test" {
		return domain.ProviderStatus{}, domain.NotFound
	}
	p.saved = append(p.saved, p.current)
	if p.current.Path != "" {
		return domain.ProviderStatus{}, context.DeadlineExceeded
	}
	return p.selected.Load().(domain.ProviderStatus), nil
}

func (p *installationBrowserProvider) ProviderInstallations(context.Context) ([]domain.ProviderInstallations, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	row := domain.ProviderInstallations{
		ID: "test", Name: "Test", ConfiguredPath: "/provider/a",
		Candidates: []domain.ProviderCandidate{
			{ProviderBinary: domain.ProviderBinary{Path: "/provider/a", Version: "1"}, Install: domain.InstallPresent},
			{ProviderBinary: domain.ProviderBinary{Path: "/provider/b", Version: "2"}, Install: domain.InstallPresent},
		},
	}
	if selection := p.current; selection.Path != "" {
		row.Choice = &selection
	}
	return []domain.ProviderInstallations{row}, nil
}

func TestProviderChoiceBrowser(t *testing.T) {
	if os.Getenv("AW_RUN_PROVIDER_CHOICE_E2E") != "1" {
		t.Skip("设置 AW_RUN_PROVIDER_CHOICE_E2E=1 检查运行器版本选择与恢复")
	}
	p := &installationBrowserProvider{selectionTestProvider: &selectionTestProvider{
		statusTestProvider: &statusTestProvider{testProvider: &testProvider{}},
	}}
	status := installedProvider
	status.Capabilities.BinarySelection = true
	p.selected.Store(status)
	service, _ := openProviderStatusService(t, t.TempDir(), p)
	runChatBrowser(t, service, os.Getenv("AW_PROVIDER_CHOICE_EVIDENCE"), "provider-choice")
	p.mu.Lock()
	defer p.mu.Unlock()
	want := []domain.ProviderBinary{{Path: "/provider/b", Version: "2"}, {}}
	if !slices.Equal(p.saved, want) || p.current != (domain.ProviderBinary{}) {
		t.Fatalf("本地检测收到的选择与提交次序不符 %v", p.saved)
	}
}
