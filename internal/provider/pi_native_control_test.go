package provider

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"

	"agentworkspace/internal/domain"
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

func configuredPiFixture(t *testing.T, endpoint string) piAccountBinding {
	t.Helper()
	source := t.TempDir()
	config := fmt.Sprintf(`{"providers":{"local":{"api":"openai-completions","baseUrl":%q,"models":[{"id":"group/deepseek"},{"id":"group/second"}]}}}`, endpoint)
	if err := os.WriteFile(filepath.Join(source, "models.json"), []byte(config), 0600); err != nil {
		t.Fatal(err)
	}
	catalog, err := readPiCatalog(source)
	if err != nil {
		t.Fatal(err)
	}
	return piAccountBinding{model: domain.PiModel{Provider: "local", Model: "group/deepseek"}, config: catalog.file, api: piMachineAPI, baseURL: endpoint, source: source}
}

func TestPiConfiguredGatewayRejectsOtherTargets(t *testing.T) {
	for _, endpoint := range []string{
		"http://127.0.0.1:0/v1", "http://127.0.0.1:65536/v1", "http://127.0.0.1:/v1", "http://0.0.0.0:11434/v1",
		"http://localhost.example:11434/v1", "http://[::]:8080/v1", "http://169.254.169.254:8080/v1", "http://[fe80::1]:8080/v1",
		"http://localhost:8080/../v1", "http://localhost:8080/v1?x", "http://localhost:8080/v1#redirect", "http://localhost:8080/admin//v1",
		"http://user@127.0.0.1:8080/v1", "http://127.0.0.1:8080/%2e/v1", "ftp://127.0.0.1:8080/v1",
	} {
		account := configuredPiFixture(t, endpoint)
		if _, err := account.localGateway(piMachineAPI, endpoint, false); err == nil {
			t.Errorf("accepted %s", endpoint)
		}
	}
	for _, host := range []string{"127.0.0.1", "localhost", "[::1]"} {
		account := configuredPiFixture(t, "http://"+host+":11434/v1")
		if _, err := account.localGateway(piMachineAPI, account.baseURL, false); err != nil {
			t.Fatal(err)
		}
		for _, other := range []string{"http://localhost:11435/v1", account.baseURL + "/changed", "https://vendor.example/v1"} {
			if _, err := account.localGateway(piMachineAPI, other, false); err == nil {
				t.Errorf("accepted replacement %q", other)
			}
		}
		account.model.Model = "unconfigured"
		if _, err := account.localGateway(piMachineAPI, account.baseURL, false); err == nil {
			t.Fatal("accepted unconfigured model")
		}
	}
}

func TestPiGatewayVerifiesEndpointAndModelBeforeForwarding(t *testing.T) {
	var others atomic.Int32
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { others.Add(1) }))
	defer other.Close()
	for _, tc := range []struct {
		name           string
		want           *domain.Problem
		lookups, posts int32
	}{
		{"ordinary", nil, 1, 1}, {"stream", nil, 1, 1},
		{"other-port", &piEndpointDenied, 0, 0}, {"other-path", &piEndpointDenied, 0, 0},
		{"request-mismatch", &piModelMismatch, 0, 0}, {"duplicate-model", &piModelMismatch, 0, 0}, {"response-mismatch", &piModelMismatch, 1, 1},
		{"stream-mismatch", &piModelMismatch, 1, 1}, {"catalog-mismatch", &piModelMismatch, 1, 0},
		{"unrelated", &piServiceUnknown, 1, 0}, {"catalog-redirect", &piServiceUnknown, 1, 0},
		{"redirect", &piEndpointDenied, 1, 1}, {"connection-close", nil, 1, 1},
		{"no-catalog", nil, 1, 1}, {"private-catalog", nil, 1, 1}, {"unsupported-method", nil, 1, 1},
		{"refused", &piUnreachable, 0, 0}, {"config-replaced", &piConfigChanged, 0, 0},
		{"unarmed", &piEndpointDenied, 0, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var lookups, posts atomic.Int32
			var client atomic.Value
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("Proxy-Authorization") != "" || r.Header.Get("Cookie") != "" || r.Header.Get("X-Private") != "" {
					t.Error("forwarded unrelated header")
				}
				w.Header().Set("Content-Type", "application/json")
				if r.Method == http.MethodGet && r.RequestURI == "/v1/models" {
					client.Store(r.RemoteAddr)
					lookups.Add(1)
					if r.Header.Get("Authorization") != "" {
						t.Error("credentials sent to unverified service")
					}
					switch tc.name {
					case "unrelated":
						fmt.Fprint(w, `{"ok":true}`)
						return
					case "catalog-redirect":
						http.Redirect(w, r, other.URL, 307)
						return
					case "catalog-mismatch":
						fmt.Fprint(w, `{"data":[{"id":"group/other"}]}`)
						return
					case "no-catalog":
						http.NotFound(w, r)
						return
					case "private-catalog":
						w.WriteHeader(http.StatusUnauthorized)
						return
					case "unsupported-method":
						w.WriteHeader(http.StatusMethodNotAllowed)
						return
					case "connection-close":
						w.Header().Set("Connection", "close")
					}
					fmt.Fprint(w, `{"data":[{"id":"group/deepseek"}]}`)
					return
				}
				if (tc.name == "ordinary" && client.Load() != r.RemoteAddr) || r.Method != "POST" || r.RequestURI != "/v1/chat/completions" || r.Header.Get("Authorization") != "Bearer synthetic" {
					t.Error("wrong connection, destination or credential")
				}
				posts.Add(1)
				switch tc.name {
				case "redirect":
					http.Redirect(w, r, other.URL, 307)
				case "response-mismatch":
					fmt.Fprint(w, `{"model":"other","content":"unexpected"}`)
				case "stream", "stream-mismatch":
					w.Header().Set("Content-Type", "text/event-stream")
					model := "group/deepseek"
					if tc.name == "stream-mismatch" {
						model = "unexpected"
					}
					fmt.Fprintf(w, "data: {\"model\":%q}\n\ndata: [DONE]\n\n", model)
				default:
					fmt.Fprint(w, `{"model":"group/deepseek"}`)
				}
			}))
			defer srv.Close()
			account := configuredPiFixture(t, srv.URL+"/v1")
			gateway, err := account.localGateway(account.api, account.baseURL, false)
			if err != nil {
				t.Fatal(err)
			}
			gateway.active.Store(tc.name != "unarmed")
			target := srv.URL + "/v1/chat/completions"
			model := account.model.Model
			switch tc.name {
			case "other-port":
				target = other.URL + "/v1/chat/completions"
			case "other-path":
				target = srv.URL + "/v1/files"
			case "request-mismatch":
				model = "unknown"
			case "refused":
				srv.Close()
			case "config-replaced":
				if err := os.WriteFile(account.config.path, []byte("{}"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			req := httptest.NewRequest("POST", target, strings.NewReader(fmt.Sprintf(`{"model":%q,"stream":%t}`, model, strings.HasPrefix(tc.name, "stream"))))
			if tc.name == "duplicate-model" {
				req = httptest.NewRequest("POST", target, strings.NewReader(`{"model":"other","model":"group/deepseek"}`))
			}
			req.Header.Set("Authorization", "Bearer synthetic")
			req.Header.Set("Proxy-Authorization", "synthetic")
			req.Header.Set("Cookie", "synthetic")
			req.Header.Set("X-Private", "synthetic")
			rec := httptest.NewRecorder()
			gateway.serve(rec, req)
			if gateway.failure.Load() != tc.want || lookups.Load() != tc.lookups || posts.Load() != tc.posts || gateway.verified.Load() != (tc.want == nil) || strings.Contains(rec.Body.String(), "unexpected") {
				t.Fatalf("failure=%v lookups=%d posts=%d verified=%v", gateway.failure.Load(), lookups.Load(), posts.Load(), gateway.verified.Load())
			}
			if tc.want == nil && !strings.Contains(rec.Body.String(), "group/deepseek") {
				t.Fatal("missing model response")
			}
		})
	}
	if others.Load() != 0 {
		t.Fatal("non-target server received requests")
	}
}

func TestPiConfiguredHTTPModelEndpoints(t *testing.T) {
	for _, endpoint := range []string{
		"http://localhost", "http://127.0.0.1:80/", "http://127.0.0.2:11434/compatible",
		"http://10.0.0.1:8080/custom/api/", "http://[fc00::1]:8080/v1", "http://203.0.113.15/v1",
	} {
		account := configuredPiFixture(t, endpoint)
		gateway, err := account.localGateway(piMachineAPI, endpoint, false)
		if err != nil || gateway == nil {
			t.Errorf("%s: %v", endpoint, err)
			continue
		}
		if endpoint == "http://127.0.0.1:80/" {
			gateway.active.Store(true)
			req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1/chat/completions", strings.NewReader(`{"model":"other"}`))
			gateway.serve(httptest.NewRecorder(), req)
			if gateway.failure.Load() != &piModelMismatch {
				t.Error("default port was rejected before checking the model")
			}
		}
	}
}
