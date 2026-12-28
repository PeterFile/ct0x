package httpapi

import (
	"errors"
	"net/http"
	"net/netip"
	"strconv"
	"strings"

	"agentworkspace/internal/domain"
)

type Config struct {
	Remote          http.Handler
	Address         string
	DevOrigin       string
	DataDir         string
	SQLiteSync      string
	UserVersion     int
	ExecutionNodeID domain.ExecutionNodeID
}

func ValidateDevOrigin(origin string) error {
	_, err := canonicalDevOrigin(origin)
	return err
}

func canonicalDevOrigin(origin string) (string, error) {
	if origin == "" {
		return "", nil
	}
	authority, ok := strings.CutPrefix(origin, "http://")
	if ok {
		if host, raw, found := strings.Cut(authority, ":"); found && strings.EqualFold(host, "localhost") {
			port, err := strconv.ParseUint(raw, 10, 16)
			if err == nil && port != 0 && raw == strconv.FormatUint(port, 10) {
				if port == 80 {
					return "http://localhost", nil
				}
				return "http://localhost:" + raw, nil
			}
		}
		addr, err := netip.ParseAddrPort(authority)
		if err == nil && addr.Addr().IsLoopback() && addr.Addr().Zone() == "" && !addr.Addr().Is4In6() && addr.Port() != 0 {
			authority = addr.String()
			if addr.Port() == 80 {
				authority = strings.TrimSuffix(authority, ":80")
			}
			return "http://" + authority, nil
		}
	}
	return "", errors.New("开发来源必须是包含明确非零端口的 HTTP 回环来源")
}
