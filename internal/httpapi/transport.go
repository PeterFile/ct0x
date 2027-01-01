package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/netip"
	"sort"
	"strings"
	"time"

	"agentworkspace/internal/domain"
)

const DefaultAddress = "127.0.0.1:7310"

const (
	restRequestTimeout    = 10 * time.Second
	restWriteTimeout      = 15 * time.Second
	longMutationTimeout   = 30 * time.Second
	messageRequestTimeout = 25 * time.Second
	worktreePatchTimeout  = 90 * time.Second
)

// Route uses a path-only ServeMux pattern and one explicit method.
// Handlers must keep GET, HEAD, and OPTIONS free of side effects.
type Route struct {
	Method  string
	Pattern string
	Handler http.HandlerFunc
}

func NewServerWithConfig(config Config, service domain.Service, assets http.Handler) (*http.Server, error) {
	devOrigin, err := canonicalDevOrigin(config.DevOrigin)
	if err != nil {
		return nil, err
	}
	listener, err := netip.ParseAddrPort(config.Address)
	if err != nil || !listener.Addr().IsLoopback() || listener.Addr().Zone() != "" || listener.Addr().Is4In6() || listener.Port() == 0 {
		return nil, errors.New("监听地址必须是带有明确非零端口的回环 IP 地址")
	}
	authority := listener.String()
	defaultAuthority := authority
	if listener.Port() == 80 {
		defaultAuthority = strings.TrimSuffix(authority, ":80")
	}

	routes := append(restRoutes(service), localReceiptRoutes(service)...)
	if nodes, ok := service.(interface{ DefaultExecutionNode() domain.ExecutionNodeID }); ok {
		config.ExecutionNodeID = nodes.DefaultExecutionNode()
	}
	var specs []domain.DriverSpec
	if drivers, ok := service.(driverSpecSource); ok {
		specs, _ = drivers.DriverSpecs()
	}
	if terminals, ok := service.(domain.TerminalService); ok {
		routes = append(routes, terminalRoutes(terminals, service, false)...)
	}
	routes = append(routes,
		directoryRoute(config.DataDir, config.ExecutionNodeID, specs),
		Route{http.MethodGet, "/healthz", func(w http.ResponseWriter, r *http.Request) {
			WriteJSON(w, http.StatusOK, struct {
				Status      string `json:"status"`
				SQLiteSync  string `json:"sqlite_sync"`
				UserVersion int    `json:"user_version"`
			}{"ok", config.SQLiteSync, config.UserVersion})
		}},
		Route{http.MethodGet, eventsPath, events(service)},
		Route{http.MethodPost, domain.MemberMCPPath, memberMCP(service)},
	)
	if assets != nil {
		routes = append(routes, Route{http.MethodGet, "/", assets.ServeHTTP}, Route{http.MethodHead, "/", assets.ServeHTTP})
	}
	if config.Remote != nil {
		manage := remoteSettings(config.Remote, authority, defaultAuthority)
		routes = append(routes, Route{http.MethodGet, remotePath, manage}, Route{http.MethodPost, remotePath, manage})
	}
	dispatch, err := routeHandler(routes)
	if err != nil {
		return nil, err
	}
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Forwarded headers never determine local authority or origin.
		if r.Host != authority && r.Host != defaultAuthority {
			WriteError(w, http.StatusForbidden, "forbidden", "请求主机与本地监听地址不匹配")
			return
		}
		browserOrigin := len(r.Header.Values("Origin")) != 0
		write := r.Method != http.MethodGet && r.Method != http.MethodHead
		origin := devOrigin
		if r.URL.Path == domain.MemberMCPPath {
			origin = ""
		}
		if (write || browserOrigin) && !sameOrigin(r, authority, defaultAuthority, origin) {
			WriteError(w, http.StatusForbidden, "forbidden", "仅允许同源浏览器写入请求或本地客户端请求")
			return
		}
		if r.RequestURI == "*" || strings.Contains(r.URL.EscapedPath(), "//") || strings.ContainsAny(r.URL.Path, "\\\x00") {
			WriteError(w, http.StatusNotFound, "not_found", "接口不存在")
			return
		}
		dispatch.ServeHTTP(w, r)
	})
	return &http.Server{
		Addr: authority, Handler: handler,
		// Otherwise net/http answers OPTIONS * before our Host guard.
		DisableGeneralOptionsHandler: true,
		ReadHeaderTimeout:            5 * time.Second,
		ReadTimeout:                  10 * time.Second,
		WriteTimeout:                 restWriteTimeout,
		IdleTimeout:                  60 * time.Second,
		MaxHeaderBytes:               16 << 10,
	}, nil
}

func routeHandler(routes []Route) (http.Handler, error) {
	methods := make(map[string]map[string]http.HandlerFunc)
	for _, route := range routes {
		if methods[route.Pattern] == nil {
			methods[route.Pattern] = make(map[string]http.HandlerFunc)
		}
		if _, exists := methods[route.Pattern][route.Method]; exists {
			return nil, errors.New("HTTP 路由与方法重复")
		}
		methods[route.Pattern][route.Method] = route.Handler
	}
	mux := http.NewServeMux()
	channelNames := http.NewServeMux()
	notFound := func(w http.ResponseWriter, _ *http.Request) {
		writeProblem(w, domain.NotFound)
	}
	mux.HandleFunc("/api", notFound)
	mux.HandleFunc("/api/", notFound)
	if methods["/"] == nil {
		mux.HandleFunc("/", notFound)
	}
	for pattern, handlers := range methods {
		allowed := make([]string, 0, len(handlers))
		for method := range handlers {
			allowed = append(allowed, method)
		}
		sort.Strings(allowed)
		allow := strings.Join(allowed, ", ")
		destination := mux
		if pattern == channelByNamePath {
			destination = channelNames
		}
		destination.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
			if handler := handlers[r.Method]; handler != nil {
				handler.ServeHTTP(w, r)
				return
			}
			w.Header().Set("Allow", allow)
			WriteError(w, http.StatusMethodNotAllowed, "invalid", "此接口不支持该请求方法")
		})
	}

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		timeout := restRequestTimeout
		if r.Method == http.MethodGet {
			_, pattern := mux.Handler(r)
			if r.URL.Path == eventsPath || pattern == terminalEventsPath || pattern == workspaceChangesStreamPath {
				mux.ServeHTTP(w, r)
				return
			}
			if pattern == artifactContentPath || pattern == worktreePatchPath || pattern == worktreeThreeWayPath || pattern == worktreeThreeWayDiffPath || pattern == worktreeDiscardPath || pattern == worktreePublicationPath {
				timeout = worktreePatchTimeout
			}
		}
		if r.Method == http.MethodPost {
			_, pattern := mux.Handler(r)
			switch pattern {
			case attemptPath + "/reconcile", domain.MemberMCPPath, "/api/v1/skill-imports/preview", "/api/v1/skill-imports":
				timeout = longMutationTimeout
			case attemptPath + "/apply-worktree":
				timeout = worktreePatchTimeout
			case inspectionPath:
				timeout = 90 * time.Second
			case messagesPath:
				timeout = messageRequestTimeout
			case worktreeDiscardPath, worktreeSyncPath, worktreePublicationPath:
				timeout = worktreePatchTimeout
			}
		}
		if r.Method == http.MethodDelete {
			_, pattern := mux.Handler(r)
			switch pattern {
			case projectPath, channelPath:
				timeout = longMutationTimeout
			}
		}
		ctx, cancel := context.WithTimeout(r.Context(), timeout)
		defer cancel()
		if timeout > restRequestTimeout {
			deadline, _ := ctx.Deadline()
			if err := http.NewResponseController(w).SetWriteDeadline(deadline.Add(restWriteTimeout - restRequestTimeout)); err != nil && !errors.Is(err, http.ErrNotSupported) {
				writeProblem(w, err)
				return
			}
		}
		r = r.WithContext(ctx)
		if _, pattern := channelNames.Handler(r); pattern != "" {
			channelNames.ServeHTTP(w, r)
			return
		}
		mux.ServeHTTP(w, r)
	}), nil
}

func sameOrigin(r *http.Request, authority, defaultAuthority, devOrigin string) bool {
	origins := r.Header.Values("Origin")
	if len(origins) == 0 {
		// Only clients without browser Fetch Metadata may omit Origin. This is
		// a browser CSRF boundary, not authentication: local software can forge
		// these headers. Member tools need a separate run-bound capability.
		return !hasFetchMetadata(r.Header)
	}
	development := devOrigin != "" && len(origins) == 1 && origins[0] == devOrigin
	sites := r.Header.Values("Sec-Fetch-Site")
	if len(sites) > 1 {
		return false
	}
	if len(sites) == 1 && sites[0] != "same-origin" && sites[0] != "none" && !(development && (sites[0] == "same-site" || sites[0] == "cross-site")) {
		return false
	}
	// Exact serialized origins reject URL decorations, null, and origin lists.
	return len(origins) == 1 && (development || origins[0] == "http://"+authority || origins[0] == "http://"+defaultAuthority)
}

func hasFetchMetadata(headers http.Header) bool {
	for key := range headers {
		if strings.HasPrefix(strings.ToLower(key), "sec-fetch-") {
			return true
		}
	}
	return false
}

func WriteError(w http.ResponseWriter, status int, code, message string) {
	WriteJSON(w, status, struct {
		Error domain.Problem `json:"error"`
	}{domain.Problem{Code: domain.Code(code), Message: message}})
}

func WriteJSON(w http.ResponseWriter, status int, value any) {
	_ = writeJSON(w, status, value)
}

func writeJSON(w http.ResponseWriter, status int, value any) bool {
	body, encodeErr := json.Marshal(value)
	if encodeErr != nil {
		status = http.StatusInternalServerError
		body = []byte(`{"error":{"code":"internal","message":"响应编码失败"}}`)
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(status)
	body = append(body, '\n')
	n, err := w.Write(body)
	if encodeErr != nil || err != nil || n != len(body) {
		return false
	}
	if err := http.NewResponseController(w).Flush(); err != nil && !errors.Is(err, http.ErrNotSupported) {
		return false
	}
	return true
}
