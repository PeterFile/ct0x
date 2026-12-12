package provider

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"io"
	"mime"
	"net"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"agentworkspace/internal/domain"
)

var (
	piConfigChanged         = domain.Problem{Code: domain.PreconditionFailed, Message: "Pi 模型配置已变化，请重新检测后再试"}
	piEndpointDenied        = domain.Problem{Code: domain.Forbidden, Message: "Pi 模型连接受限，请检查本机网关的配置、协议、端口和路径"}
	piUnreachable           = domain.Problem{Code: domain.Unavailable, Message: "无法连接 Pi 本机模型服务，请检查网关是否正在运行"}
	piServiceUnknown        = domain.Problem{Code: domain.PreconditionFailed, Message: "无法确认 Pi 本机网关身份，请检查模型列表接口是否支持免登录读取和连接复用"}
	piServiceRejected       = domain.Problem{Code: domain.Unavailable, Message: "Pi 本机网关拒绝了模型请求，请检查模型服务和账户"}
	piStructuredUnavailable = domain.Problem{Code: domain.Unavailable, Message: "Pi 模型不支持本次结构化选人，普通聊天和指定成员接话仍可使用"}
)

type piLocalGateway struct {
	account       piAccountBinding
	base, address string
	structured    bool
	active        atomic.Bool
	verified      atomic.Bool
	failure       atomic.Pointer[domain.Problem]
}

func (account piAccountBinding) localGateway(api, endpoint string, structured bool) (*piLocalGateway, error) {
	if !account.current() {
		return nil, piConfigChanged
	}
	if account.baseURL != "" && (account.baseURL != endpoint || account.api != api) {
		return nil, piConfigChanged
	}
	if endpoint == "" || strings.HasPrefix(endpoint, "https://") {
		return nil, nil
	}
	u, err := url.Parse(endpoint)
	if err != nil || u.Scheme != "http" || api != piMachineAPI || u.User != nil || u.RawQuery != "" || u.ForceQuery ||
		u.RawPath != "" || u.Fragment != "" || u.EscapedPath() != u.Path || strings.ContainsAny(endpoint, "#\\") {
		return nil, piEndpointDenied
	}
	basePath := strings.TrimSuffix(u.Path, "/")
	if path.Clean(basePath) != basePath || !strings.HasSuffix(basePath, "/v1") {
		return nil, piEndpointDenied
	}
	host := u.Hostname()
	if host == "localhost" {
		host = "127.0.0.1"
	}
	port, err := strconv.ParseUint(u.Port(), 10, 16)
	if err != nil || port < 1024 || strconv.FormatUint(port, 10) != u.Port() || (host != "127.0.0.1" && host != "::1") {
		return nil, piEndpointDenied
	}
	file, err := piOptionalModelsJSON(account.source)
	if err != nil || file == "" || file != account.config.path || !account.model.Valid() {
		return nil, piEndpointDenied
	}
	catalog, err := readPiCatalog(account.source)
	if err != nil || catalog.file != account.config {
		return nil, piConfigChanged
	}
	selected, err := catalog.resolve(account.model)
	if err != nil || selected.ID == "" || selected.API != api || selected.BaseURL != endpoint {
		return nil, piEndpointDenied
	}
	return &piLocalGateway{account: account, base: strings.TrimSuffix(endpoint, "/"), address: net.JoinHostPort(host, u.Port()), structured: structured}, nil
}

func (e *nativeModelEgress) piProxy(address string) string {
	password := rand.Text()
	e.piAuth.Store("Basic " + base64.StdEncoding.EncodeToString([]byte("pi:"+password)))
	return "https://pi:" + password + "@" + address
}

func (g *piLocalGateway) verifyService(ctx context.Context, transport *http.Transport) *domain.Problem {
	get, err := http.NewRequestWithContext(ctx, http.MethodGet, g.base+"/models", nil)
	if err != nil {
		return &piEndpointDenied
	}
	catalog, err := transport.RoundTrip(get)
	if err != nil {
		return &piServiceUnknown
	}
	defer catalog.Body.Close()
	media, _, _ := mime.ParseMediaType(catalog.Header.Get("Content-Type"))
	if catalog.StatusCode != http.StatusOK || catalog.Close || media != "application/json" {
		return &piServiceUnknown
	}
	raw, err := io.ReadAll(io.LimitReader(catalog.Body, (4<<20)+1))
	var models struct{ Data []struct{ ID string } }
	if err != nil || len(raw) > 4<<20 || json.Unmarshal(raw, &models) != nil || models.Data == nil {
		return &piServiceUnknown
	}
	matches := 0
	for _, entry := range models.Data {
		if entry.ID == g.account.model.Model {
			matches++
		}
	}
	if matches != 1 {
		return &piModelMismatch
	}
	return nil
}

func (g *piLocalGateway) matchesModel(data []byte) bool {
	decoder := json.NewDecoder(bytes.NewReader(data))
	if token, err := decoder.Token(); err != nil || token != json.Delim('{') {
		return false
	}
	found := false
	var raw json.RawMessage
	for decoder.More() {
		key, err := decoder.Token()
		if err != nil || decoder.Decode(&raw) != nil {
			return false
		}
		name, ok := key.(string)
		if !ok {
			return false
		}
		if strings.EqualFold(name, "model") {
			var model string
			if found || key != "model" || json.Unmarshal(raw, &model) != nil || model != g.account.model.Model {
				return false
			}
			found = true
		}
	}
	if token, err := decoder.Token(); err != nil || token != json.Delim('}') {
		return false
	}
	_, err := decoder.Token()
	return found && err == io.EOF
}

func (g *piLocalGateway) serve(w http.ResponseWriter, req *http.Request) {
	fail := func(reason *domain.Problem) {
		g.failure.CompareAndSwap(nil, reason)
		http.Error(w, reason.Message, http.StatusBadRequest)
	}
	if !g.active.Load() || req.Method != http.MethodPost || req.RequestURI != g.base+"/chat/completions" ||
		req.Host != req.URL.Host || req.Header.Get("Content-Encoding") != "" {
		fail(&piEndpointDenied)
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, req.Body, 32<<20))
	var payload struct {
		Stream bool
		Tools  []json.RawMessage
		Format struct{ Type string } `json:"response_format"`
	}
	if err != nil || json.Unmarshal(body, &payload) != nil || !g.matchesModel(body) {
		fail(&piModelMismatch)
		return
	}
	if g.structured && (len(payload.Tools) != 0 || payload.Format.Type != "json_schema") {
		fail(&piStructuredUnavailable)
		return
	}
	if !g.account.current() {
		fail(&piConfigChanged)
		return
	}
	ctx, cancel := context.WithTimeout(req.Context(), 8*time.Second)
	defer cancel()
	conn, err := (&net.Dialer{}).DialContext(ctx, "tcp", g.address)
	if err != nil {
		fail(&piUnreachable)
		return
	}
	defer conn.Close()
	var dialed atomic.Bool
	transport := &http.Transport{DialContext: func(context.Context, string, string) (net.Conn, error) {
		if !dialed.CompareAndSwap(false, true) {
			return nil, piServiceUnknown
		}
		return conn, nil
	}, DisableCompression: true}
	defer transport.CloseIdleConnections()
	if issue := g.verifyService(ctx, transport); issue != nil {
		fail(issue)
		return
	}
	if !g.active.Load() || !g.account.current() {
		fail(&piConfigChanged)
		return
	}
	post, err := http.NewRequestWithContext(req.Context(), http.MethodPost, g.base+"/chat/completions", bytes.NewReader(body))
	if err != nil {
		fail(&piEndpointDenied)
		return
	}
	post.Header.Set("Content-Type", "application/json")
	for _, key := range []string{"Authorization", "Accept", "X-Api-Key"} {
		if value := req.Header.Get(key); value != "" {
			post.Header.Set(key, value)
		}
	}
	response, err := transport.RoundTrip(post)
	if err != nil {
		fail(&piUnreachable)
		return
	}
	defer response.Body.Close()
	switch {
	case response.StatusCode >= 300 && response.StatusCode < 400:
		fail(&piEndpointDenied)
		return
	case g.structured && (response.StatusCode == 400 || response.StatusCode == 422):
		fail(&piStructuredUnavailable)
		return
	case response.StatusCode != http.StatusOK:
		fail(&piServiceRejected)
		return
	}
	media, _, _ := mime.ParseMediaType(response.Header.Get("Content-Type"))
	if !payload.Stream && media == "application/json" {
		result, err := io.ReadAll(io.LimitReader(response.Body, (32<<20)+1))
		if err != nil || len(result) > 32<<20 || !g.matchesModel(result) {
			fail(&piModelMismatch)
			return
		}
		g.verified.Store(true)
		w.Header().Set("Content-Type", media)
		_, _ = w.Write(result)
		return
	}
	if !payload.Stream || media != "text/event-stream" {
		fail(&piServiceRejected)
		return
	}
	g.stream(w, response.Body)
}

func (g *piLocalGateway) stream(w http.ResponseWriter, body io.Reader) {
	w.Header().Set("Content-Type", "text/event-stream")
	scan := bufio.NewScanner(body)
	scan.Buffer(nil, 4<<20)
	started := false
	for scan.Scan() {
		line := scan.Text()
		if line == "" || strings.HasPrefix(line, ":") {
			continue
		}
		value, ok := strings.CutPrefix(line, "data:")
		value = strings.TrimSpace(value)
		done := value == "[DONE]"
		if !ok || (done && !started) || (!done && !g.matchesModel([]byte(value))) {
			g.failure.CompareAndSwap(nil, &piModelMismatch)
			if !started {
				http.Error(w, piModelMismatch.Message, http.StatusBadRequest)
			}
			return
		}
		if done {
			g.verified.Store(true)
		}
		if _, err := io.WriteString(w, "data: "+value+"\n\n"); err != nil {
			return
		}
		if http.NewResponseController(w).Flush() != nil || done {
			return
		}
		started = true
	}
	g.failure.CompareAndSwap(nil, &piUnreachable)
}

func (run *piRun) warmGateway(cmdEnv []string, mcp string) ([]string, error) {
	cert, ca, err := nativeControlTLS()
	if err != nil {
		return nil, err
	}
	file := filepath.Join(run.dir, "pi-proxy.pem")
	if err := os.WriteFile(file, ca, 0400); err != nil {
		return nil, err
	}
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	egress := modelEgressOnListener(context.Background(), tls.NewListener(listener, &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12}), "", func(*http.Request) string { return "" }, nativeModelDialer())
	run.egress = egress
	proxy := egress.piProxy(listener.Addr().String())
	endpoint, _ := url.Parse(mcp)
	egress.piBypass = []string{endpoint.Host}
	return append(cmdEnv, "NO_PROXY="+endpoint.Host, "no_proxy="+endpoint.Host, "HTTP_PROXY="+proxy, "http_proxy="+proxy, "HTTPS_PROXY="+proxy, "https_proxy="+proxy, "NODE_EXTRA_CA_CERTS="+file), nil
}
