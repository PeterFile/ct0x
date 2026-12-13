package provider

import (
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/netip"
	"strings"
	"sync/atomic"
	"time"

	"agentworkspace/internal/domain"
)

const (
	openCodeProfile      = "opencode-local-model"
	openCodeAdapterName  = "OpenCode"
	openCodeModelPrefix  = "local/"
	openCodeModelRoute   = "/v1/chat/completions"
	openCodeUnreachable  = "无法连接已选择的 OpenCode 模型服务，请检查服务地址和运行状态"
	openCodeMaxRequest   = 1 << 20
	openCodeMaxResponse  = 8 << 20
	openCodeModelTimeout = 45 * time.Second
)

type openCodeLocalModel struct {
	*httpModelEndpoint
	id          string
	unreachable atomic.Bool
}

func (model *openCodeLocalModel) allows(id string) bool {
	return id == "" || id == model.id || id == openCodeModelPrefix+model.id
}

func parseOpenCodeLocalModel(endpoint, id string) (*openCodeLocalModel, error) {
	target, err := parseHTTPModelEndpoint(endpoint)
	if err != nil || len(id) == 0 || len(id) > 80 {
		return nil, domain.Invalid
	}
	for _, char := range id {
		if !(char >= 'a' && char <= 'z' || char >= 'A' && char <= 'Z' || char >= '0' && char <= '9' || strings.ContainsRune("-._", char)) {
			return nil, domain.Invalid
		}
	}
	if target.Path == "" {
		target.Path = "/v1"
	}
	return &openCodeLocalModel{httpModelEndpoint: target, id: id}, nil
}

func (model *openCodeLocalModel) broker(token string, delivered *atomic.Bool) (*http.Server, *http.Transport) {
	transport := &http.Transport{
		DialContext:            model.dial,
		DisableCompression:     true,
		DisableKeepAlives:      true,
		MaxConnsPerHost:        2,
		ResponseHeaderTimeout:  12 * time.Second,
		MaxResponseHeaderBytes: 32 << 10,
	}
	slots := make(chan struct{}, 2)
	handler := http.HandlerFunc(func(out http.ResponseWriter, in *http.Request) {
		if in.Method != http.MethodPost {
			http.Error(out, "请求方法不受支持", http.StatusMethodNotAllowed)
			return
		}
		auth := in.Header.Values("Authorization")
		if in.URL.IsAbs() || in.URL.EscapedPath() != openCodeModelRoute || in.URL.RawQuery != "" || in.URL.ForceQuery ||
			len(auth) != 1 || subtle.ConstantTimeCompare([]byte(auth[0]), []byte("Bearer "+token)) != 1 {
			http.Error(out, "请求不在本轮模型范围内", http.StatusForbidden)
			return
		}
		select {
		case slots <- struct{}{}:
			defer func() { <-slots }()
		default:
			http.Error(out, "本轮模型通道正忙", http.StatusServiceUnavailable)
			return
		}
		data, err := io.ReadAll(http.MaxBytesReader(out, in.Body, openCodeMaxRequest))
		if err != nil {
			http.Error(out, "模型请求超出长度限制", http.StatusBadRequest)
			return
		}
		var id string
		var stream bool
		if decodeExactJSONObject(data, map[string]any{"model": &id, "stream": &stream}, true) != nil || id != model.id || !stream {
			http.Error(out, "模型或流式设置与登记不匹配", http.StatusBadRequest)
			return
		}
		ctx, cancel := context.WithTimeout(in.Context(), openCodeModelTimeout)
		defer cancel()
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, model.String()+"/chat/completions", bytes.NewReader(data))
		if err != nil {
			http.Error(out, "无法构造登记的本地模型请求", http.StatusBadGateway)
			return
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "text/event-stream")
		response, err := transport.RoundTrip(req)
		if err != nil {
			http.Error(out, "登记的本地模型不可用", http.StatusBadGateway)
			return
		}
		defer response.Body.Close()
		media, _, err := mime.ParseMediaType(response.Header.Get("Content-Type"))
		if err != nil || response.StatusCode != http.StatusOK || media != "text/event-stream" {
			http.Error(out, "登记的本地模型未返回预期的流", http.StatusBadGateway)
			return
		}
		out.Header().Set("Content-Type", "text/event-stream")
		out.Header().Set("Cache-Control", "no-store")
		out.WriteHeader(http.StatusOK)
		controller := http.NewResponseController(out)
		if err := controller.Flush(); err != nil {
			return
		}
		var sent int
		buffer := make([]byte, 16<<10)
		for {
			n, err := response.Body.Read(buffer)
			sent += n
			if sent > openCodeMaxResponse {
				panic(http.ErrAbortHandler)
			}
			if n > 0 {
				if _, err := out.Write(buffer[:n]); err != nil || controller.Flush() != nil {
					return
				}
			}
			if err != nil {
				if !errors.Is(err, io.EOF) || sent == 0 {
					panic(http.ErrAbortHandler)
				}
				delivered.Store(true)
				return
			}
		}
	})
	return &http.Server{Handler: handler, ReadHeaderTimeout: 3 * time.Second, ReadTimeout: 5 * time.Second,
		WriteTimeout: openCodeModelTimeout + 5*time.Second, IdleTimeout: 5 * time.Second, MaxHeaderBytes: 32 << 10}, transport
}

func openCodeModelConfig(model string, port uint16, questions bool) []byte {
	base := netip.AddrPortFrom(netip.AddrFrom4([4]byte{127, 0, 0, 1}), port)
	permission := json.RawMessage(`{"*":"deny","read":"allow"}`)
	if questions {
		permission = json.RawMessage(`{"*":"deny","read":"allow","question":"allow"}`)
	}
	encoded, _ := json.Marshal(map[string]any{
		"model":      openCodeModelPrefix + model,
		"autoupdate": false,
		"share":      "disabled",
		"permission": permission,
		"providers": map[string]any{"local": map[string]any{
			"name":    "Local model",
			"package": "@opencode/ai/providers/openai-compatible",
			"env":     []string{"AW_OPENCODE_RUN_CAPABILITY"},
			"settings": map[string]any{
				"baseURL": "http://" + base.String() + "/v1",
				"timeout": int(openCodeModelTimeout.Milliseconds()),
			},
			"models": map[string]any{model: map[string]any{
				"name": model, "limit": map[string]int{"context": 16000, "output": 2000},
				"capabilities": map[string]bool{"toolCall": true},
			}},
		}},
	})
	return encoded
}
