package provider

import (
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestPiModelEgressDestinationAndTarget(t *testing.T) {
	for _, tc := range []struct {
		url, want string
		ok        bool
	}{
		{"https://chatgpt.com/backend-api", "chatgpt.com:443", true},
		{"https://api.anthropic.com", "api.anthropic.com:443", true},
		{"https://generativelanguage.googleapis.com/v1beta", "generativelanguage.googleapis.com:443", true},
		{"https://custom-gateway.example:443/v1", "custom-gateway.example:443", true},
		{"http://api.openai.com/v1", "", false},
		{"https://chatgpt.com:8443/v1", "", false},
		{"https://auth.openai.com/oauth/token", "", false},
		{"https://oauth2.googleapis.com/token", "", false},
		{"https://127.0.0.1/v1", "", false},
		{"https://10.0.0.1/v1", "", false},
		{"https://user@api.openai.com/v1", "", false},
		{"", "", false},
	} {
		got, err := piModelEgressDestination(tc.url)
		if (err == nil) != tc.ok || got != tc.want {
			t.Fatalf("piModelEgressDestination(%q) = (%q, %v), want (%q, ok=%t)", tc.url, got, err, tc.want, tc.ok)
		}
	}

	var target piModelTarget
	req := &http.Request{
		Method:     http.MethodConnect,
		Proto:      "HTTP/1.1",
		Host:       "API.Anthropic.com:443",
		RequestURI: "API.Anthropic.com:443",
		URL:        &url.URL{Host: "API.Anthropic.com:443"},
	}
	if got := target.destination(req); got != "" {
		t.Fatalf("unarmed piModelTarget allowed %q", got)
	}
	target.allow("api.anthropic.com:443")
	if got := target.destination(req); got != "api.anthropic.com:443" {
		t.Fatalf("armed piModelTarget = %q, want api.anthropic.com:443", got)
	}
}

func TestPiOptionalModelsJSON(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if path, err := piOptionalModelsJSON(root); err != nil || path != "" {
		t.Fatalf("absent models.json = (%q, %v)", path, err)
	}
	models := filepath.Join(root, "models.json")
	if err := os.WriteFile(models, []byte(`{"providers":{}}`), 0600); err != nil {
		t.Fatal(err)
	}
	if path, err := piOptionalModelsJSON(root); err != nil || path != models {
		t.Fatalf("private models.json = (%q, %v)", path, err)
	}
	if err := os.Chmod(models, 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := piOptionalModelsJSON(root); err == nil {
		t.Fatal("world-readable models.json was accepted")
	}
}

func TestProviderSupportsPiVerification(t *testing.T) {
	p := New("", "", t.TempDir())
	switch runtime.GOOS {
	case "linux", "darwin":
		if !p.SupportsNativeVerification("pi") {
			t.Fatal("Pi should support native verification on Darwin and Linux")
		}
		if got := p.SupportsDarwinVerification("pi"); got != (runtime.GOOS == "darwin") {
			t.Fatalf("SupportsDarwinVerification(pi) = %t, want %t", got, runtime.GOOS == "darwin")
		}
	}
}
