package platform_test

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"agentworkspace/internal/coordination/routeproposal"
	"agentworkspace/internal/domain"
	"agentworkspace/internal/httpapi"
)

func attachmentAPI(scope domain.Scope, file domain.Attachment) string {
	return channelAPI(scope) + "/attachments/" + string(file.ID) + "/content"
}

func TestChatAttachmentUpload(t *testing.T) {
	f := newFixture(t)
	sibling := sliceChannel(t, f, false)
	other := sliceChannel(t, f, true)
	handler := sliceRoutes(t, f)
	content := bytes.Repeat([]byte{0xff, 0, 7, 10}, 512<<10)
	name := "原稿 [一].bin"

	upload := func(scope domain.Scope, query url.Values, mediaType, key string, data []byte, status int) domain.Attachment {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, "http://"+httpapi.DefaultAddress+channelAPI(scope)+"/attachments?"+query.Encode(), bytes.NewReader(data))
		req.Header.Set("Content-Type", mediaType)
		if key != "" {
			req.Header.Set("Idempotency-Key", key)
		}
		resp := httptest.NewRecorder()
		handler.ServeHTTP(resp, req)
		if resp.Code != status {
			t.Fatalf("upload status = %d, want %d: %s", resp.Code, status, resp.Body)
		}
		var file domain.Attachment
		if status == http.StatusCreated {
			if err := json.Unmarshal(resp.Body.Bytes(), &file); err != nil {
				t.Fatal(err)
			}
		}
		return file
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
	if first.ID == "" || first.ID != retry.ID || first.Name != name || first.MediaType != "application/octet-stream" ||
		first.AuthorID != domain.LocalUser || first.Scope != f.scope || first.SourceMessageID != "" || first.Size != int64(len(content)) {
		t.Fatalf("unexpected upload files: %+v / %+v", first, retry)
	}
	upload(f.scope, url.Values{"name": {"另一个文件.bin"}}, mediaType, "file", content, http.StatusConflict)
	upload(f.scope, query, mediaType, "file", []byte{0, 3}, http.StatusConflict)

	var stored domain.AttachmentContent
	sliceRequest(t, handler, http.MethodGet, attachmentAPI(f.scope, first), nil, "", http.StatusOK, &stored)
	decoded, err := base64.StdEncoding.DecodeString(stored.Content)
	if err != nil || stored.Encoding != "base64" || !bytes.Equal(decoded, content) {
		t.Fatalf("binary attachment round trip: encoding=%s length=%d error=%v", stored.Encoding, len(decoded), err)
	}
	sliceRequest(t, handler, http.MethodGet, attachmentAPI(sibling.scope, first), nil, "", http.StatusNotFound, nil)
	sliceRequest(t, handler, http.MethodGet, attachmentAPI(other.scope, first), nil, "", http.StatusNotFound, nil)
	independent := upload(sibling.scope, query, mediaType, "file", content, http.StatusCreated)
	if independent.ID == first.ID {
		t.Fatalf("the same key exposed another channel's file: %+v", independent)
	}
	for _, old := range []string{"/artifacts", "/artifact-read-grants", "/artifacts/a/versions/v/content"} {
		sliceRequest(t, handler, http.MethodGet, channelAPI(f.scope)+old, nil, "", http.StatusNotFound, nil)
	}

	message := domain.MessageInput{Content: "[原稿](" + attachmentAPI(f.scope, first) + ")", AttachmentIDs: []domain.ID{first.ID}}
	var original, replay domain.MessageResult
	sliceRequest(t, handler, http.MethodPost, channelAPI(f.scope)+"/messages", message, "attach", http.StatusCreated, &original)
	sliceRequest(t, handler, http.MethodPost, channelAPI(f.scope)+"/messages", message, "attach", http.StatusCreated, &replay)
	if original.Message.ID == "" || original.Message.ID != replay.Message.ID {
		t.Fatal("重复请求创建了新消息")
	}
	message.Content = "[原稿](" + attachmentAPI(other.scope, first) + ")"
	sliceRequest(t, handler, http.MethodPost, channelAPI(other.scope)+"/messages", message, "wrong channel", http.StatusNotFound, nil)
	message.Content = "无附件"
	sliceRequest(t, handler, http.MethodPost, channelAPI(f.scope)+"/messages", message, "missing attachment link", http.StatusBadRequest, nil)
	message.Content = "[原稿](" + attachmentAPI(f.scope, first) + ")"
	sliceRequest(t, handler, http.MethodPost, channelAPI(f.scope)+"/messages", message, "bind twice", http.StatusNotFound, nil)
	history, err := f.s.History(f.ctx, f.scope, domain.HistoryQuery{})
	if err != nil || len(history.Items) != 1 {
		t.Fatalf("附件绑定失败时应回滚消息：%v %+v", err, history)
	}
	sliceRequest(t, handler, http.MethodGet, attachmentAPI(f.scope, first), nil, "", http.StatusOK, &stored)
	if stored.Attachment.SourceMessageID != original.Message.ID {
		t.Fatal("附件未关联首次发送的消息")
	}

	archived := map[string]bool{"archived": true}
	restored := map[string]bool{"archived": false}
	project := "/api/v1/projects/" + string(f.scope.ProjectID)
	sliceRequest(t, handler, http.MethodPatch, channelAPI(f.scope), archived, "archive upload channel", http.StatusOK, nil)
	upload(f.scope, query, mediaType, "new-file", content, http.StatusConflict)
	if same := upload(f.scope, query, mediaType, "file", content, http.StatusCreated); same.ID != first.ID {
		t.Fatalf("archive changed completed upload: %+v", same)
	}
	sliceRequest(t, handler, http.MethodGet, attachmentAPI(f.scope, first), nil, "", http.StatusOK, nil)
	sliceRequest(t, handler, http.MethodPatch, channelAPI(f.scope), restored, "restore upload channel", http.StatusOK, nil)
	sliceRequest(t, handler, http.MethodPatch, project, archived, "archive upload project", http.StatusOK, nil)
	upload(f.scope, query, mediaType, "new-file", content, http.StatusConflict)
	sliceRequest(t, handler, http.MethodPatch, project, restored, "restore upload project", http.StatusOK, nil)
	if after := upload(f.scope, query, mediaType, "new-file", content, http.StatusCreated); after.ID == first.ID {
		t.Fatalf("restored upload reused prior file: %+v", after)
	}
}

func TestAttachmentRequiresDeliveryAndCurrentToolPermission(t *testing.T) {
	f := newFixture(t)
	reader := f.member(t, "读取成员", domain.Permanent)
	other := f.member(t, "旁观成员", domain.Permanent)
	file, err := f.s.UploadAttachment(f.ctx, f.scope, "样本.txt", strings.NewReader("样本内容"), "sent-file")
	if err != nil {
		t.Fatal(err)
	}
	draft, err := f.s.UploadAttachment(f.ctx, f.scope, "草稿.txt", strings.NewReader("尚未发送"), "draft")
	if err != nil {
		t.Fatal(err)
	}
	link := "[样本](" + attachmentAPI(f.scope, file) + ")"
	first := f.message(t, domain.MessageInput{Content: link, RecipientMemberIDs: []domain.ID{reader.ID}, AttachmentIDs: []domain.ID{file.ID}}, key("send"))
	f.message(t, domain.MessageInput{Content: link + " [草稿](" + attachmentAPI(f.scope, draft) + ")", RecipientMemberIDs: []domain.ID{other.ID}}, key("link only"))
	startConsoleProvider(t, f)
	one, two := nextConsoleRun(t, f), nextConsoleRun(t, f)
	if one.MemberID != reader.ID {
		one, two = two, one
	}
	if one.MemberID != reader.ID || two.MemberID != other.ID {
		t.Fatal("未启动正确的收件成员")
	}
	api := libraryAPI(t, f)
	read := func(who domain.ExecutionIdentity, attachment domain.ID, offset int64) (domain.AttachmentContent, error) {
		return policyMCP[domain.AttachmentContent](t, api, who.ClaimToken, domain.ToolReadAttachment, domain.ToolReadAttachmentInput{
			AttachmentID: attachment, Offset: offset, Length: 7,
		})
	}
	for _, id := range []domain.ID{file.ID, draft.ID} {
		if _, err := read(two, id, 0); !errors.Is(err, domain.Forbidden) {
			t.Fatalf("粘贴链接不应授权：%v", err)
		}
	}
	head, err := read(one, file.ID, 0)
	if err != nil || head.Attachment.SourceMessageID != first.Message.ID || head.Content != "样本" || head.Encoding != "utf-8" || head.NextOffset == nil || *head.NextOffset != 6 {
		t.Fatalf("附件第一页不符：%+v %v", head, err)
	}
	end, err := read(one, file.ID, *head.NextOffset)
	if err != nil || end.Content != "内容" || end.NextOffset != nil {
		t.Fatalf("附件续读不符：%+v %v", end, err)
	}
	reader.Tools = []domain.ToolName{domain.ToolReadHistory, domain.ToolReadWorkspaceFile, domain.ToolWriteWorkspaceFile}
	if _, err := f.s.SaveMember(f.ctx, f.scope, reader.ID, reader.MemberInput, key("disable attachment reads")); err != nil {
		t.Fatal(err)
	}
	if _, err := read(one, file.ID, 6); !errors.Is(err, domain.Forbidden) {
		t.Fatalf("取消附件工具后仍可读取：%v", err)
	}
}

func TestAttachmentRequiresTaskSource(t *testing.T) {
	f := newFixture(t)
	owner := f.member(t, "负责人", domain.Permanent)
	files := make(map[domain.ID]domain.Attachment)
	for _, name := range []string{"甲", "乙"} {
		file, err := f.s.UploadAttachment(f.ctx, f.scope, name+".txt", strings.NewReader(name), name)
		if err != nil {
			t.Fatal(err)
		}
		out := f.routedMessage(t, domain.MessageInput{
			Content:       "请开始执行样本" + name + "的核对。\n[" + name + "](" + attachmentAPI(f.scope, file) + ")",
			AttachmentIDs: []domain.ID{file.ID},
		}, key("start-"+name), fixtureRouteSpec{Intent: routeproposal.NewWork, Goal: "核对样本" + name, SpeakerNames: []string{owner.Name}})
		if out.Task == nil {
			t.Fatalf("未分配任务：%+v", out)
		}
		files[out.Task.ID] = file
	}
	startConsoleProvider(t, f)
	identity := nextConsoleRun(t, f)
	if files[identity.TaskID].ID == "" {
		t.Fatal("未取得任务执行身份")
	}
	for task, file := range files {
		result, err := f.s.CallMemberTool(f.ctx, identity, domain.MemberCall{Name: domain.ToolReadAttachment, Input: domain.ToolReadAttachmentInput{AttachmentID: file.ID}})
		if task == identity.TaskID {
			if err != nil || result.(domain.AttachmentContent).Attachment.ID != file.ID {
				t.Fatalf("读取任务来源附件：%+v %v", result, err)
			}
		} else if !errors.Is(err, domain.NotFound) {
			t.Fatalf("未拦截同一成员的其他任务附件：%v", err)
		}
	}
}

func TestSharedExperienceDoesNotGrantAttachmentAccess(t *testing.T) {
	f := newFixture(t)
	member := f.member(t, "经验接收人", domain.Permanent)
	file, err := f.s.UploadAttachment(f.ctx, f.scope, "原样本.txt", strings.NewReader("仅原收件人可见"), "sample-file")
	if err != nil {
		t.Fatal(err)
	}
	source := storedSourceMessage(t, f, domain.MessageInput{
		Content: "导出样本 [原样本.txt](" + attachmentAPI(f.scope, file) + ")", AttachmentIDs: []domain.ID{file.ID},
	}, key("sample-source"))
	confirmation := storedSourceMessage(t, f, domain.MessageInput{Content: "确认保留旧版导出方式。", ReplyToMessageID: source.ID}, key("confirm"))
	api := libraryAPI(t, f)
	item := libraryResponse[domain.ProjectExperience](t, libraryRequest(t, api, http.MethodPost, experiencePath(f), "save", "",
		experienceInput(source, confirmation, "核对导出样本")), http.StatusCreated)
	libraryResponse[domain.MessageResult](t, libraryRequest(t, api, http.MethodPost, experiencePath(f)+"/"+string(item.ID)+"/share", "share", "",
		domain.ShareExperienceInput{RecipientMemberID: member.ID}), http.StatusCreated)
	startConsoleProvider(t, f)
	run := nextConsoleRun(t, f)
	items, err := policyMCP[domain.Page[domain.HistoryRecord]](t, api, run.ClaimToken, domain.ToolReadHistory, domain.ToolReadHistoryInput{Kind: "experience"})
	if err != nil || run.MemberID != member.ID || len(items.Items) != 1 || items.Items[0].OriginalMessageID != source.ID {
		t.Fatalf("未取得分享的经验及原消息引用：%+v %v", items, err)
	}
	if _, err := policyMCP[domain.AttachmentContent](t, api, run.ClaimToken, domain.ToolReadAttachment,
		domain.ToolReadAttachmentInput{AttachmentID: file.ID}); !errors.Is(err, domain.Forbidden) {
		t.Fatalf("分享经验不应授予原消息附件的读取权限：%v", err)
	}
}

func TestRetiredToolsCannotBroadenPermissions(t *testing.T) {
	f := newFixture(t)
	member, err := f.s.SaveMember(f.ctx, f.scope, "", domain.MemberInput{Name: "限定成员", ProviderID: "test", Tools: []domain.ToolName{domain.ToolReadHistory}}, key("restricted member"))
	if err != nil {
		t.Fatal(err)
	}
	profile, err := f.s.SaveProfile(f.ctx, "", domain.ProfileInput{Name: "限定档案", Role: "只读", ProviderID: "test", Tools: []domain.ToolName{domain.ToolReadHistory}}, key("restricted profile"))
	if err != nil {
		t.Fatal(err)
	}
	for _, tools := range [][]domain.ToolName{{"read_artifact"}, {"publish_artifact"}, {domain.ToolReadAttachment, "read_artifact"}, {domain.ToolReadHistory, "unknown_tool"}} {
		m, p := member.MemberInput, profile.ProfileInput
		m.Tools, p.Tools = tools, tools
		name := string(tools[0])
		if _, err := f.s.SaveMember(f.ctx, f.scope, member.ID, m, key("member "+name)); !errors.Is(err, domain.Invalid) {
			t.Fatalf("成员接受了未知工具 %v, %v", tools, err)
		}
		if _, err := f.s.SaveProfile(f.ctx, profile.ID, p, key("profile "+name)); !errors.Is(err, domain.Invalid) {
			t.Fatalf("档案接受了未知工具 %v, %v", tools, err)
		}
		if err := f.db.View(f.ctx, func(r domain.Reader) error {
			savedMember, err := r.Member(f.scope, member.ID)
			if err != nil {
				return err
			}
			savedProfile, err := r.Profile(profile.ID)
			if err != nil {
				return err
			}
			for _, saved := range [][]domain.ToolName{savedMember.Tools, savedProfile.Tools} {
				if len(saved) != 1 || saved[0] != domain.ToolReadHistory {
					t.Fatalf("拒绝未知工具后权限变化 %v", saved)
				}
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
}

func chatWithAttachment(t *testing.T, f fixture, worker domain.Member, text, content string) (domain.MessageInput, domain.Attachment) {
	t.Helper()
	file, err := f.s.UploadAttachment(f.ctx, f.scope, "样本.txt", strings.NewReader(content), "context-input")
	if err != nil {
		t.Fatal(err)
	}
	return domain.MessageInput{Content: text + " [样本](" + attachmentAPI(f.scope, file) + ")",
		RecipientMemberIDs: []domain.ID{worker.ID}, AttachmentIDs: []domain.ID{file.ID}}, file
}
