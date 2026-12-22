package platform_test

import (
	"testing"

	"agentworkspace/internal/provider"
)

func testBuiltinRegistry(t testing.TB, paths map[string]string, dir string) *provider.DriverRegistry {
	t.Helper()
	r, err := provider.NewProductionRegistry(paths, dir, "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := r.Close(); err != nil {
			t.Error(err)
		}
	})
	return r
}
