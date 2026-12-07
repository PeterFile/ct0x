//go:build linux || darwin

package provider

import (
	"net/netip"
	"slices"
	"testing"
)

func TestPublicEgressHelpers(t *testing.T) {
	wantEnv := []string{
		"HTTPS_PROXY=https://127.0.0.1:31808",
		"HTTP_PROXY=https://127.0.0.1:31808",
		"https_proxy=https://127.0.0.1:31808",
		"http_proxy=https://127.0.0.1:31808",
		"AW_PUBLIC_EGRESS_CA=/ca.pem",
		"NODE_EXTRA_CA_CERTS=/ca.pem",
		"GIT_PROXY_SSL_CAINFO=/ca.pem",
	}
	if got := publicEgressEnv("https://127.0.0.1:31808", "/ca.pem"); !slices.Equal(got, wantEnv) {
		t.Fatalf("publicEgressEnv = %v, want %v", got, wantEnv)
	}

	for raw, want := range map[string]string{
		"API.OpenAI.COM":            "api.openai.com.",
		"packages.example.invalid.": "packages.example.invalid.",
	} {
		got, ok := publicEgressDNSName(raw)
		if !ok || got != want {
			t.Fatalf("publicEgressDNSName(%q) = (%q, %t), want (%q, true)", raw, got, ok, want)
		}
	}
	for _, rejected := range []string{
		"localhost", "app.localhost", "box.local", "svc.internal", "1.0.0.127.in-addr.arpa",
		"singlelabel", "-bad.com", "bad-.com", "bad_name.com",
	} {
		if got, ok := publicEgressDNSName(rejected); ok {
			t.Fatalf("publicEgressDNSName(%q) unexpectedly accepted as %q", rejected, got)
		}
	}

	for _, allowed := range []string{"151.101.0.223", "2606:4700::1111"} {
		if !publicEgressAddress(netip.MustParseAddr(allowed)) {
			t.Fatalf("publicEgressAddress(%s) = false, want true", allowed)
		}
	}
	for _, blocked := range []string{
		"127.0.0.1", "10.0.0.1", "100.64.0.1", "169.254.169.254", "192.0.2.1",
		"::1", "fe80::1", "::ffff:151.101.0.223", "64:ff9b::a00:1", "2002:a00:1::1", "2001:db8::1",
	} {
		if publicEgressAddress(netip.MustParseAddr(blocked)) {
			t.Fatalf("publicEgressAddress(%s) = true, want false", blocked)
		}
	}

	contained, err := hostInterfaceContains(netip.MustParseAddr("127.0.0.1"))
	if err != nil || !contained {
		t.Fatalf("hostInterfaceContains(127.0.0.1) = (%t, %v), want (true, nil)", contained, err)
	}
	contained, err = hostInterfaceContains(netip.MustParseAddr("198.51.100.77"))
	if err != nil || contained {
		t.Fatalf("hostInterfaceContains(198.51.100.77) = (%t, %v), want (false, nil)", contained, err)
	}
}
