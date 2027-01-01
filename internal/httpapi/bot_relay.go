package httpapi

import (
	"bytes"
	"errors"
	"mime"
	"net/http"
	"regexp"
	"strconv"
	"unicode/utf8"

	"agentworkspace/internal/domain"
)

const botRelayPath = directChatPath + "/relays/{message}"

var (
	relayPathID       = regexp.MustCompile("^[a-zA-Z0-9_-]{1,160}$")
	relayDownloadName = regexp.MustCompile("^[a-zA-Z0-9_-]+[.](md|txt|csv)$")
)

func localRelayRoute(route Route) Route {
	handle := route.Handler
	route.Handler = func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && !localPromptRequest(r) || r.Method == http.MethodGet && forwardedOrAuthorized(r) {
			writeProblem(w, domain.Forbidden)
			return
		}
		if len(r.Header.Values("Origin")) == 0 && hasFetchMetadata(r.Header) {
			sites := r.Header.Values("Sec-Fetch-Site")
			if len(sites) != 1 || sites[0] != "same-origin" && sites[0] != "none" {
				writeProblem(w, domain.Forbidden)
				return
			}
		}
		if r.URL.EscapedPath() != r.URL.Path || r.URL.RawQuery != "" || r.URL.ForceQuery ||
			!relayPathID.MatchString(r.PathValue("chat")) || !relayPathID.MatchString(r.PathValue("message")) ||
			r.Method == http.MethodGet && r.ContentLength != 0 {
			writeProblem(w, domain.Invalid)
			return
		}
		handle(w, r)
	}
	return localAccountRoute(route)
}

func botRelayPreviewRoute(s domain.Service) Route {
	return localRelayRoute(read(botRelayPath, "", func(q request) (domain.RelayPreview, error) {
		chat, id := q.id("chat"), q.id("message")
		preview, err := s.BotRelay(q.ctx, chat, id)
		if err != nil {
			return domain.RelayPreview{}, resolveProblem(err).Code
		}
		if preview.ChatID != chat || preview.ID != id {
			return domain.RelayPreview{}, domain.Internal
		}
		if preview.Blocked {
			preview.Steps = nil
		}
		if preview.Blocked || preview.State != "unknown" {
			preview.DeliveryChatID = ""
		}
		return preview, nil
	}))
}

func botRelayDecisionRoute(s domain.Service) Route {
	return botRelayActionRoute("", func(q request, in domain.HandoffDecision, m domain.Mutation) (domain.RelayReceipt, error) {
		return s.DecideBotRelay(q.ctx, q.id("chat"), q.id("message"), in, m)
	})
}

func botRelayReceiptRoute(s domain.Service) Route {
	return botRelayActionRoute("/receipt", func(q request, in domain.HandoffDecision, m domain.Mutation) (domain.RelayReceipt, error) {
		return s.BotRelayReceipt(q.ctx, q.id("chat"), q.id("message"), in, m)
	})
}

func botRelayActionRoute(suffix string, call func(request, domain.HandoffDecision, domain.Mutation) (domain.RelayReceipt, error)) Route {
	actionHandler := func(q request, body map[string]string, m domain.Mutation) (domain.RelayReceipt, error) {
		action := body["action"]
		if m.Key == "" || len(body) != 1 || action != "confirm" && action != "dismiss" {
			return domain.RelayReceipt{}, domain.Invalid
		}
		id := q.id("message")
		receipt, err := call(q, domain.HandoffDecision{Action: action}, m)
		if suffix == "" && errors.Is(err, domain.RelayDecisionConflict) {
			return domain.RelayReceipt{}, domain.PreconditionFailed
		}
		if err != nil {
			return domain.RelayReceipt{}, resolveProblem(err).Code
		}
		if receipt.ID != id || action == "confirm" && receipt.State != "running" ||
			action == "dismiss" && receipt.State != "stopping" && receipt.State != "dismissed" {
			return domain.RelayReceipt{}, domain.Unavailable
		}
		return receipt, nil
	}
	return localRelayRoute(Route{http.MethodPost, botRelayPath + suffix, changeHandler(http.MethodPost, suffix, "", http.StatusOK, actionHandler)})
}

func botRelayFileRoute(s domain.Service) Route {
	return localRelayRoute(Route{http.MethodGet, botRelayPath + "/files/{step}", func(w http.ResponseWriter, r *http.Request) {
		q, err := readRequest(r, "")
		step := r.PathValue("step")
		if err != nil || len(step) != 1 || step[0] < '1' || step[0] > '4' {
			writeProblem(w, domain.Invalid)
			return
		}
		file, err := s.BotRelayFile(q.ctx, q.id("chat"), q.id("message"), int(step[0]-'0'))
		if err != nil {
			writeProblem(w, resolveProblem(err).Code)
			return
		}
		if len(file.Name) > 255 || !relayDownloadName.MatchString(file.Name) ||
			len(file.Data) > 1<<20 || len(bytes.TrimSpace(file.Data)) == 0 || !utf8.Valid(file.Data) || bytes.IndexByte(file.Data, 0) >= 0 {
			writeProblem(w, domain.Internal)
			return
		}
		h := w.Header()
		h.Set("Content-Type", "text/plain; charset=utf-8")
		h.Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": file.Name}))
		h.Set("Content-Length", strconv.Itoa(len(file.Data)))
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Cross-Origin-Resource-Policy", "same-origin")
		h.Set("Content-Security-Policy", "sandbox; default-src 'none'; frame-ancestors 'none'")
		_, _ = w.Write(file.Data)
	}})
}
