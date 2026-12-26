package platform

import (
	"strings"
	"testing"
)

func TestPublicationSensitivePrefixes(t *testing.T) {
	for _, value := range []string{"acme/task-manager", "acme/disk-utils", "feature/task-123", "Keep task-manager and disk-utils."} {
		if publicationText(value) != value {
			t.Errorf("redacted ordinary name %q", value)
		}
	}
	for _, value := range []string{"sk-fixtureOnly", "授权 sk-fixtureOnly", "测试：sk-fixtureOnly", "/sk-fixtureOnly", "ghp_fixtureOnly", "github_pat_fixtureOnly"} {
		if strings.Contains(publicationText(value), "fixtureOnly") {
			t.Error("credential marker survived")
		}
	}
}
