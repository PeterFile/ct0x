package provider

import (
	"context"
	"os"
	"testing"
)

func TestNativeProbe(t *testing.T) {
	if os.Getenv("AW_TEST_NATIVE_PROBE") == "" {
		t.Skip("仅按需验证本机 CLI")
	}
	p := testRegistry(t, nil, t.TempDir())
	out, err := p.Probe(context.Background())
	t.Logf("status: %+v; error: %v", out, err)
	for _, s := range out {
		if !s.ObservedCapabilities.Resume {
			t.Errorf("%s 未通过本机协议握手", s.DisplayName)
		}
	}
}
