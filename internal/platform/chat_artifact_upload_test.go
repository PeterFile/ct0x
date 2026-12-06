package platform_test

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/httpapi"
)

func TestChatArtifactUpload(t *testing.T) {
	f := newFixture(t)
	sibling := sliceChannel(t, f, false)
	other := sliceChannel(t, f, true)
	handler := sliceRoutes(t, f)
	content := bytes.Repeat([]byte{0xff, 0, 7, 10}, 512<<10)
	name := "原稿 [一].bin"

	upload := func(scope domain.Scope, query url.Values, mediaType, key string, data []byte, status int) domain.ArtifactVersion {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, "http://"+httpapi.DefaultAddress+channelAPI(scope)+"/artifacts/uploads?"+query.Encode(), bytes.NewReader(data))
		req.Header.Set("Content-Type", mediaType)
		if key != "" {
			req.Header.Set("Idempotency-Key", key)
		}
		resp := httptest.NewRecorder()
		handler.ServeHTTP(resp, req)
		if resp.Code != status {
			t.Fatalf("upload status = %d, want %d: %s", resp.Code, status, resp.Body)
		}
		var version domain.ArtifactVersion
		if status == http.StatusCreated {
			if err := json.Unmarshal(resp.Body.Bytes(), &version); err != nil {
				t.Fatal(err)
			}
		}
		return version
	}
	query := url.Values{"name": {name}}
	mediaType := "application/octet-stream"
	upload(f.scope, query, mediaType, "", content, http.StatusBadRequest)
	upload(f.scope, query, "multipart/form-data;boundary=x", "file", content, http.StatusUnsupportedMediaType)
	upload(f.scope, url.Values{"name": {"../" + name}}, mediaType, "file", content, http.StatusBadRequest)
	upload(f.scope, url.Values{"name": {name}, "channel_id": {string(other.scope.ChannelID)}}, mediaType, "file", content, http.StatusBadRequest)
	upload(domain.Scope{ProjectID: f.scope.ProjectID, ChannelID: other.scope.ChannelID}, query, mediaType, "file", content, http.StatusNotFound)

	first := upload(f.scope, query, mediaType, "file", content, http.StatusCreated)
	retry := upload(f.scope, query, mediaType, "file", content, http.StatusCreated)
	if first.ID == "" || first.ID != retry.ID || first.ArtifactID != retry.ArtifactID ||
		first.AuthorID != domain.LocalUser || !first.Applied || first.Size != int64(len(content)) {
		t.Fatalf("unexpected upload versions: %+v / %+v", first, retry)
	}
	upload(f.scope, url.Values{"name": {"另一个文件.bin"}}, mediaType, "file", content, http.StatusConflict)
	upload(f.scope, query, mediaType, "file", []byte{0, 3}, http.StatusConflict)

	var stored domain.ArtifactContent
	sliceRequest(t, handler, http.MethodGet, versionAPI(f.scope, first), nil, "", http.StatusOK, &stored)
	decoded, err := base64.StdEncoding.DecodeString(stored.Content)
	if err != nil || stored.Encoding != "base64" || !bytes.Equal(decoded, content) {
		t.Fatalf("binary attachment round trip: encoding=%s length=%d error=%v", stored.Encoding, len(decoded), err)
	}
	sliceRequest(t, handler, http.MethodGet, versionAPI(sibling.scope, first), nil, "", http.StatusNotFound, nil)
	sliceRequest(t, handler, http.MethodGet, versionAPI(other.scope, first), nil, "", http.StatusNotFound, nil)
	independent := upload(sibling.scope, query, mediaType, "file", content, http.StatusCreated)
	if independent.ID == first.ID || independent.ArtifactID == first.ArtifactID {
		t.Fatalf("the same key exposed another channel's version: %+v", independent)
	}
	var listed domain.Page[domain.Artifact]
	sliceRequest(t, handler, http.MethodGet, channelAPI(f.scope)+"/artifacts", nil, "", http.StatusOK, &listed)
	if len(listed.Items) != 1 || listed.Items[0].Name != name || listed.Items[0].CurrentVersionID != first.ID {
		t.Fatalf("unexpected artifact list: %+v", listed.Items)
	}

	archived := map[string]bool{"archived": true}
	restored := map[string]bool{"archived": false}
	project := "/api/v1/projects/" + string(f.scope.ProjectID)
	sliceRequest(t, handler, http.MethodPatch, channelAPI(f.scope), archived, "archive upload channel", http.StatusOK, nil)
	upload(f.scope, query, mediaType, "new-file", content, http.StatusConflict)
	if same := upload(f.scope, query, mediaType, "file", content, http.StatusCreated); same.ID != first.ID {
		t.Fatalf("archive changed completed upload: %+v", same)
	}
	sliceRequest(t, handler, http.MethodGet, versionAPI(f.scope, first), nil, "", http.StatusOK, nil)
	sliceRequest(t, handler, http.MethodPatch, channelAPI(f.scope), restored, "restore upload channel", http.StatusOK, nil)
	sliceRequest(t, handler, http.MethodPatch, project, archived, "archive upload project", http.StatusOK, nil)
	upload(f.scope, query, mediaType, "new-file", content, http.StatusConflict)
	sliceRequest(t, handler, http.MethodPatch, project, restored, "restore upload project", http.StatusOK, nil)
	if after := upload(f.scope, query, mediaType, "new-file", content, http.StatusCreated); after.ID == first.ID {
		t.Fatalf("restored upload reused prior version: %+v", after)
	}
}
