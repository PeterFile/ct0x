package provider

import (
	"bufio"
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
	openCodeMaxRequest   = 1 << 20
	openCodeMaxResponse  = 8 << 20
	openCodeModelTimeout = 45 * time.Second
)

type openCodeLocalModel struct {
	*httpModelEndpoint
	id string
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

func (model *openCodeLocalModel) broker(token string, delivered *atomic.Bool, protected ...string) (*http.Server, *http.Transport) {
	transport := &http.Transport{
		DialContext:            model.dial,
		DisableCompression:     true,
		DisableKeepAlives:      true,
		MaxConnsPerHost:        2,
		ResponseHeaderTimeout:  12 * time.Second,
		MaxResponseHeaderBytes: 32 << 10,
	}
	slots := make(chan struct{}, 2)
	secrets := append([]string{token}, protected...)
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
		for _, secret := range secrets {
			if secret != "" && bytes.Contains(data, []byte(secret)) {
				http.Error(out, "模型请求包含本轮凭据", http.StatusForbidden)
				return
			}
		}
		var id string
		var stream bool
		if decodeExactJSONObject(data, map[string]any{"model": &id, "stream": &stream}, true) != nil || id != model.id || !stream {
			http.Error(out, "模型或流式设置与登记不匹配", http.StatusBadRequest)
			return
		}
		delivered.Store(false)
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
		reader := bufio.NewReader(io.LimitReader(response.Body, openCodeMaxResponse+1))
		var sent int
		var dataLine, terminal, complete bool
		for {
			line, err := reader.ReadBytes('\n')
			sent += len(line)
			if sent > openCodeMaxResponse {
				panic(http.ErrAbortHandler)
			}
			if len(line) > 0 {
				if _, err := out.Write(line); err != nil || controller.Flush() != nil {
					return
				}
				field := bytes.TrimRight(line, "\r\n")
				if len(field) == 0 && dataLine {
					complete, dataLine = terminal, false
				} else if value, ok := bytes.CutPrefix(field, []byte("data:")); ok {
					terminal = !dataLine && bytes.Equal(bytes.TrimSpace(value), []byte("[DONE]"))
					dataLine, complete = true, false
				}
			}
			if err != nil {
				if !errors.Is(err, io.EOF) || sent == 0 {
					panic(http.ErrAbortHandler)
				}
				delivered.Store(complete)
				return
			}
		}
	})
	return &http.Server{Handler: handler, ReadHeaderTimeout: 3 * time.Second, ReadTimeout: 5 * time.Second,
		WriteTimeout: openCodeModelTimeout + 5*time.Second, IdleTimeout: 5 * time.Second, MaxHeaderBytes: 32 << 10}, transport
}

type openCodeTools struct {
	questions, workspace, network, member bool
	configuredMCP                         *acpMCPServer
}

func openCodeModelConfig(model string, port uint16, tools openCodeTools) []byte {
	base := netip.AddrPortFrom(netip.AddrFrom4([4]byte{127, 0, 0, 1}), port)
	permission := map[string]string{"*": "deny", "read": "allow"}
	if tools.questions {
		permission["question"] = "allow"
	}
	if tools.workspace {
		permission["glob"], permission["grep"], permission["edit"] = "allow", "allow", "allow"
	}
	if tools.network {
		permission["webfetch"] = "allow"
	}
	if tools.member {
		permission[domain.MemberMCPName+"_*"] = "allow"
	}
	config := map[string]any{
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
	}
	if tools.configuredMCP != nil {
		config["mcp"] = openCodeMCPConfig(tools.configuredMCP)
	}
	encoded, _ := json.Marshal(config)
	return encoded
}
