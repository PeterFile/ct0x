package skills

import (
	"context"
	"crypto/rand"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"strings"
	"time"

	"agentworkspace/internal/domain"
)

var gitHost = regexp.MustCompile(`^([a-zA-Z0-9-]+\.)+[a-zA-Z][a-zA-Z0-9-]*$`)

func validGitURL(location string) bool {
	u, err := url.Parse(location)
	if err != nil || u.Scheme != "https" || u.User != nil || !gitHost.MatchString(u.Hostname()) ||
		u.Host != u.Hostname() && u.Host != u.Hostname()+":443" || strings.ContainsAny(location, "?#%\\") {
		return false
	}
	name := strings.TrimSuffix(u.Path, "/")
	return name != "" && path.Clean(name) == name && strings.HasPrefix(name, "/") && !strings.ContainsAny(name, " \t")
}

func (s gitStage) fetch(location, ref string, transport http.RoundTripper) error {
	if transport == nil {
		return invalid("当前工作区不允许访问公网 Git 仓库")
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return err
	}
	token := "/" + rand.Text()
	ctx, cancel := context.WithCancelCause(s.ctx)
	defer cancel(nil)
	s.ctx = ctx
	handler := s.fetchHandler(token, location, transport, cancel)
	server := http.Server{Handler: handler, ReadTimeout: 10 * time.Second, WriteTimeout: 25 * time.Second}
	go func() { _ = server.Serve(listener) }()
	defer server.Close()
	_, err = s.run("", 4096, "-c", "protocol.http.allow=always", "-c", "protocol.version=0",
		"-c", "fetch.unpackLimit=1", "-c", "fetch.fsckObjects=true",
		"fetch", "--quiet", "--depth=1", "--no-tags", "--no-recurse-submodules", "--no-auto-maintenance", "--",
		"http://"+listener.Addr().String()+token, ref)
	if err != nil && context.Cause(ctx) != nil {
		return context.Cause(ctx)
	}
	return err
}

func (s gitStage) fetchHandler(token, location string, transport http.RoundTripper, cancel context.CancelCauseFunc) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		suffix, ok := strings.CutPrefix(r.RequestURI, token)
		if !ok {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		contentType := "application/x-git-upload-pack-advertisement"
		limit := int64(4 << 20)
		switch {
		case r.Method == http.MethodGet && suffix == "/info/refs?service=git-upload-pack":
		case r.Method == http.MethodPost && suffix == "/git-upload-pack":
			contentType = "application/x-git-upload-pack-result"
			limit = maxGitBytes
		default:
			w.WriteHeader(http.StatusForbidden)
			return
		}
		upstream, err := http.NewRequestWithContext(s.ctx, r.Method, strings.TrimSuffix(location, "/")+suffix, nil)
		if err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if r.Method == http.MethodPost {
			upstream.Body = http.MaxBytesReader(w, r.Body, 1<<20)
			upstream.ContentLength = r.ContentLength
			upstream.Header.Set("Content-Type", "application/x-git-upload-pack-request")
		}
		result, err := transport.RoundTrip(upstream)
		if err != nil {
			if errors.Is(err, domain.Forbidden) {
				cancel(domain.Problem{Code: domain.Forbidden, Message: "网络策略禁止连接这个 Git 仓库，请检查地址或选择本地目录"})
			}
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		defer result.Body.Close()
		if result.StatusCode != http.StatusOK || result.Header.Get("Content-Type") != contentType || result.ContentLength > limit {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		w.Header().Set("Content-Type", contentType)
		if n, err := io.Copy(w, io.LimitReader(result.Body, limit+1)); err != nil || n > limit {
			panic(http.ErrAbortHandler)
		}
	})
}
