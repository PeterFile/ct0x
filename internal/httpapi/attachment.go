package httpapi

import (
	"net/http"
	"strings"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/remote"
)

func attachmentUploadRoute(s domain.Service, path string) Route {
	return Route{http.MethodPost, path + "/attachments", func(w http.ResponseWriter, r *http.Request) {
		q, err := readRequest(r, "name")
		if err != nil {
			writeProblem(w, err)
			return
		}
		name := q.query.Get("name")
		keys := r.Header.Values("Idempotency-Key")
		if strings.TrimSpace(name) == "" || strings.ContainsAny(name, "/\\") || len(keys) != 1 || !validKey(keys[0]) {
			writeProblem(w, domain.Invalid)
			return
		}
		types := r.Header.Values("Content-Type")
		if len(types) != 1 || !strings.EqualFold(types[0], "application/octet-stream") {
			WriteError(w, http.StatusUnsupportedMediaType, "invalid", "上传附件需要使用 application/octet-stream 内容类型")
			return
		}
		var attachment domain.Attachment
		if path == directChatPath {
			attachment, err = s.UploadDirectAttachment(q.ctx, q.id("chat"), name, r.Body, keys[0])
		} else {
			attachment, err = s.UploadAttachment(q.ctx, q.scope, name, r.Body, keys[0])
		}
		if err != nil && remote.DeviceID(q.ctx) != "" {
			err = resolveProblem(err).Code
		}
		respond(w, http.StatusCreated, attachment, err)
	}}
}
