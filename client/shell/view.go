package shell

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"errors"
	"io/fs"
	"net"
	"net/http"
	"path"
	"strings"
	"time"
)

type View struct {
	server  *http.Server
	session string
	cancel  context.CancelFunc
	remote  *upstream
	state   storage
}

func Open(assets fs.FS, profile *Profile, local ...http.Handler) (*View, error) {
	index, err := fs.ReadFile(assets, "index.html")
	if err != nil || !bytes.Contains(index, []byte("<head>")) {
		return nil, errors.New("无法打开客户端页面，请重新构建网页")
	}
	index = bytes.Replace(index, []byte("<head>"), []byte(`<head><meta name="ct0x-client" content="1">`), 1)
	files := http.FileServerFS(assets)
	v := &View{session: rand.Text(), state: storage{values: map[string]string{}}}
	if profile != nil {
		v.remote, err = connect(profile, &v.state)
		if err != nil {
			return nil, err
		}
	}
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return nil, errors.New("无法启动客户端本地页面")
	}
	ctx, cancel := context.WithCancel(context.Background())
	v.cancel = cancel
	v.server = &http.Server{
		Addr: listener.Addr().String(), ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout: 30 * time.Second, IdleTimeout: 60 * time.Second, MaxHeaderBytes: 16 << 10,
		DisableGeneralOptionsHandler: true,
		BaseContext:                  func(net.Listener) context.Context { return ctx },
	}
	v.server.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "same-origin")
		w.Header().Set("Content-Security-Policy", "default-src 'none'; frame-ancestors 'none'; base-uri 'none'; form-action 'none'")
		if r.Context().Err() != nil || !v.accept(r) {
			http.Error(w, "客户端会话无效", http.StatusForbidden)
			return
		}
		r.Header.Del("Cookie")
		p := r.URL.Path
		switch {
		case p == "/_client/state":
			v.state.ServeHTTP(w, r)
		case strings.HasPrefix(p, "/_client/control/") && len(local) == 1 && local[0] != nil:
			local[0].ServeHTTP(w, r)
		case strings.HasPrefix(p, "/api/v1/") && v.remote != nil:
			v.remote.ServeHTTP(w, r)
		case r.Method != http.MethodGet && r.Method != http.MethodHead:
			http.Error(w, "此接口不可用", http.StatusForbidden)
		case p == "/":
			w.Header().Set("Content-Security-Policy", "default-src 'none'; script-src "+v.URL()+"assets/; connect-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data: blob:; font-src 'self' data:; frame-ancestors 'none'; base-uri 'none'; form-action 'none'")
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.Write(index)
		case strings.HasPrefix(p, "/assets/") || strings.HasPrefix(p, "/brands/"):
			info, err := fs.Stat(assets, p[1:])
			if err != nil || !info.Mode().IsRegular() || strings.HasSuffix(p, "/index.html") {
				http.NotFound(w, r)
				return
			}
			files.ServeHTTP(w, r)
		default:
			http.Error(w, "页面不存在", http.StatusNotFound)
		}
	})
	go v.server.Serve(listener)
	return v, nil
}

func (v *View) URL() string { return "http://" + v.server.Addr + "/" }

func (v *View) Cookie() *http.Cookie {
	return &http.Cookie{Name: "ct0x_session", Value: v.session, Domain: "127.0.0.1", Path: "/", HttpOnly: true, SameSite: http.SameSiteStrictMode}
}

func (v *View) Close() error {
	v.cancel()
	err := v.server.Close()
	v.state.mu.Lock()
	v.state.values = nil
	v.state.mu.Unlock()
	if v.remote != nil && v.remote.fixed != nil {
		v.remote.fixed.Close()
	}
	return err
}

func (v *View) accept(r *http.Request) bool {
	p := r.URL.Path
	if r.Host != v.server.Addr || r.URL.IsAbs() || !strings.HasPrefix(p, "/") || path.Clean(p) != p || strings.ContainsAny(p, "\\\x00") || strings.Contains(strings.ToLower(r.URL.EscapedPath()), "%2f") {
		return false
	}
	cookies := r.CookiesNamed(v.Cookie().Name)
	if len(cookies) != 1 || subtle.ConstantTimeCompare([]byte(cookies[0].Value), []byte(v.session)) != 1 {
		return false
	}
	origin := strings.TrimSuffix(v.URL(), "/")
	read := r.Method == http.MethodGet || r.Method == http.MethodHead
	sites := r.Header.Values("Sec-Fetch-Site")
	if len(sites) > 1 || len(sites) == 1 && sites[0] != "same-origin" && !(read && sites[0] == "none") {
		return false
	}
	origins := r.Header.Values("Origin")
	return read && len(origins) == 0 || len(origins) == 1 && origins[0] == origin
}
