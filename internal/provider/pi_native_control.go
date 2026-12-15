//go:build linux || darwin

package provider

import (
	"net"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"agentworkspace/internal/domain"

	"golang.org/x/sys/unix"
)

func piModelEgressDestination(baseURL string) (string, error) {
	uri, err := url.Parse(strings.TrimSpace(baseURL))
	if err != nil || uri.Scheme != "https" || uri.Hostname() == "" || uri.User != nil ||
		uri.RawQuery != "" || uri.ForceQuery || uri.Fragment != "" {
		return "", piModelMismatch
	}
	port := uri.Port()
	if port != "" && port != "443" {
		return "", piModelMismatch
	}
	host := strings.ToLower(uri.Hostname())
	if host == "localhost" || strings.HasSuffix(host, ".localhost") || host == "auth.openai.com" || host == "oauth2.googleapis.com" {
		return "", piModelMismatch
	}
	dest := net.JoinHostPort(host, "443")
	if _, err := netip.ParseAddr(host); err == nil && !nativeModelPublicAddress(dest) {
		return "", piModelMismatch
	}
	return dest, nil
}

func piOptionalModelsJSON(source string) (string, error) {
	const maxModelsJSONBytes = 4 << 20
	if source == "" {
		return "", nil
	}
	candidate := filepath.Join(source, "models.json")
	if _, err := os.Lstat(candidate); os.IsNotExist(err) {
		return "", nil
	} else if err != nil {
		return "", err
	}
	canonical, err := filepath.EvalSymlinks(candidate)
	if err != nil {
		return "", err
	}
	var st unix.Stat_t
	if err := unix.Lstat(canonical, &st); err != nil {
		return "", err
	}
	if st.Mode&unix.S_IFMT != unix.S_IFREG || st.Mode&0077 != 0 || st.Nlink != 1 ||
		st.Uid != uint32(os.Geteuid()) || st.Size < 0 || st.Size > maxModelsJSONBytes {
		return "", domain.Forbidden
	}
	return canonical, nil
}
