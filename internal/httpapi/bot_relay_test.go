package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"mime"
	"net/http"
	"strconv"
	"strings"
	"testing"

	"agentworkspace/internal/domain"
)

const relayURL = "/api/v1/direct-chats/room/relays/source"

type relayAPI struct {
	domain.Service
	calls, decisions, lookups int
	chat, id                  domain.ID
	step                      int
	input                     domain.HandoffDecision
	mutation                  domain.Mutation
	preview                   domain.RelayPreview
	receipt                   domain.RelayReceipt
	file                      domain.RelayFile
	err                       error
}

func (a *relayAPI) BotRelay(_ context.Context, chat, id domain.ID) (domain.RelayPreview, error) {
	a.calls++
	a.chat, a.id = chat, id
	return a.preview, a.err
}

func (a *relayAPI) DecideBotRelay(_ context.Context, chat, id domain.ID, in domain.HandoffDecision, m domain.Mutation) (domain.RelayReceipt, error) {
	a.calls++
	a.decisions++
	a.chat, a.id, a.input, a.mutation = chat, id, in, m
	return a.receipt, a.err
}

func (a *relayAPI) BotRelayReceipt(_ context.Context, chat, id domain.ID, in domain.HandoffDecision, m domain.Mutation) (domain.RelayReceipt, error) {
	a.calls++
	a.lookups++
	if chat != a.chat || id != a.id || m.Key != a.mutation.Key {
		return domain.RelayReceipt{}, domain.NotFound
	}
	if in.Action != a.input.Action || m.PayloadSHA256 != a.mutation.PayloadSHA256 {
		return domain.RelayReceipt{}, domain.Conflict
	}
	return a.receipt, a.err
}

func (a *relayAPI) BotRelayFile(_ context.Context, chat, id domain.ID, step int) (domain.RelayFile, error) {
	a.calls++
	a.chat, a.id, a.step = chat, id, step
	return a.file, a.err
}

func TestBotRelayOnlyLocalWorkbench(t *testing.T) {
	api := &relayAPI{}
	server := serverFor(t, api, DefaultAddress)
	origin := "http://" + server.Addr
	for _, request := range []struct{ method, path, body string }{
		{"GET", relayURL, ""},
		{"GET", relayURL + "/files/1", ""},
		{"POST", relayURL, `{"action":"confirm"}`},
		{"POST", relayURL, `{"action":"dismiss"}`},
		{"POST", relayURL + "/receipt", `{"action":"confirm"}`},
	} {
		for _, h := range []http.Header{
			{"Origin": {"https://other.invalid"}},
			{"Origin": {origin, origin}},
			{"Origin": {origin}, "Authorization": {"fixture"}},
			{"Origin": {origin}, "Proxy-Authorization": {"fixture"}},
			{"Origin": {origin}, "Forwarded": {"for=localhost"}},
			{"Origin": {origin}, "X-Forwarded-For": {"127.0.0.1"}},
			{"Sec-Fetch-Site": {"cross-site"}},
			{"Sec-Fetch-Site": {"same-site"}},
		} {
			h.Set("Idempotency-Key", "original")
			res := callHTTP(t, server, request.method, request.path, request.body, h)
			if res.Code != 403 || api.calls != 0 {
				t.Fatalf("%s %s 不可信来源进入接力，状态 %d", request.method, request.path, res.Code)
			}
		}
	}
	for _, routes := range [][]Route{remoteReadRoutes(api), append(remoteRoutes(api), remoteTeamGroups(api)...)} {
		h, err := routeHandler(routes)
		if err != nil {
			t.Fatal(err)
		}
		remote := &http.Server{Addr: "ct0x.internal", Handler: h}
		for _, p := range []string{relayURL, relayURL + "/receipt", relayURL + "/files/1"} {
			for _, method := range []string{"GET", "POST"} {
				if res := callHTTP(t, remote, method, p, "", nil); res.Code != 404 || api.calls != 0 {
					t.Fatal("配对设备暴露了本机接力入口", method, p, res.Code)
				}
			}
		}
	}
}

func TestBotRelayPreviewScope(t *testing.T) {
	api := &relayAPI{}
	server := serverFor(t, api, DefaultAddress)
	api.preview = domain.RelayPreview{
		ID: "source", ChatID: "room", State: "stopping", DeliveryChatID: "inbox",
		Steps: []domain.RelayStep{{
			State: "running", RelayTask: domain.RelayTask{
				RecipientID: "peer", RecipientName: "编辑", PublicRole: "写作", Content: "核对原稿",
				Input: "research.md", Output: "draft.md",
			},
		}},
	}
	read := func() domain.RelayPreview {
		t.Helper()
		res := callHTTP(t, server, "GET", relayURL, "", http.Header{"Sec-Fetch-Site": {"same-origin"}})
		var got domain.RelayPreview
		if res.Code != 200 || res.Header().Get("Cache-Control") != "no-store" || json.Unmarshal(res.Body.Bytes(), &got) != nil ||
			api.chat != "room" || api.id != "source" || got.ChatID != "room" || got.ID != "source" {
			t.Fatal("未按原私聊与原消息读取接力", res.Code)
		}
		return got
	}
	if got := read(); got.State != "stopping" || len(got.Steps) != 1 || got.Steps[0].Content != "核对原稿" ||
		got.Steps[0].RecipientID != "peer" || got.Steps[0].Input != "research.md" || got.Steps[0].Output != "draft.md" || got.DeliveryChatID != "" {
		t.Fatal("停止中的分工、文件或核对入口不符")
	}
	api.preview.State = "unknown"
	if got := read(); got.State != "unknown" || got.DeliveryChatID != "inbox" {
		t.Fatal("未知执行无法回到已核实的收件聊天")
	}
	api.preview.State = "pending"
	api.preview.Blocked = true
	if got := read(); !got.Blocked || len(got.Steps) != 0 || got.DeliveryChatID != "" {
		t.Fatal("撤回后仍暴露收件人、正文或收件聊天")
	}
	h := http.Header{"Origin": {"http://" + server.Addr}, "Idempotency-Key": {"expired"}}
	api.err = domain.Problem{Code: domain.PreconditionFailed, Message: "核对原稿"}
	res := callHTTP(t, server, "POST", relayURL, `{"action":"confirm"}`, h)
	if res.Code != 412 || !strings.Contains(res.Body.String(), `"code":"precondition_failed"`) ||
		strings.Contains(res.Body.String(), "核对原稿") || strings.Contains(res.Body.String(), `"state"`) {
		t.Fatal("失效审批未返回明确拒绝或泄露原分工", res.Code)
	}
	api.err = nil
	api.receipt = domain.RelayReceipt{ID: "source", State: "dismissed"}
	h.Set("Idempotency-Key", "cancel-expired")
	res = callHTTP(t, server, "POST", relayURL, `{"action":"dismiss"}`, h)
	if res.Code != 200 || !strings.Contains(res.Body.String(), `"state":"dismissed"`) || api.input.Action != "dismiss" {
		t.Fatal("失效的申请不能由本人取消", res.Code)
	}
	api.preview.Blocked = false
	api.preview.ChatID = "another"
	if res := callHTTP(t, server, "GET", relayURL, "", nil); res.Code != 500 || strings.Contains(res.Body.String(), "核对原稿") {
		t.Fatal("另一私聊的分工进入当前私聊", res.Code)
	}
}

func TestBotRelayDecisionChanged(t *testing.T) {
	api := &relayAPI{err: domain.RelayDecisionConflict}
	server := serverFor(t, api, DefaultAddress)
	h := http.Header{"Origin": {"http://" + server.Addr}, "Idempotency-Key": {"other-window"}}
	res := callHTTP(t, server, "POST", relayURL, `{"action":"confirm"}`, h)
	if res.Code != 412 || !strings.Contains(res.Body.String(), `"code":"precondition_failed"`) || api.decisions != 1 {
		t.Fatal("同一申请已变化，缺少明确未接收的答复", res.Code)
	}
	api.err = domain.Conflict
	h.Set("Idempotency-Key", "conflict")
	res = callHTTP(t, server, "POST", relayURL, `{"action":"confirm"}`, h)
	if res.Code != 409 || !strings.Contains(res.Body.String(), `"code":"conflict"`) || api.decisions != 2 {
		t.Fatal("不能把未核实的冲突计为明确拒绝", res.Code)
	}
}

func TestBotRelayDecisionScope(t *testing.T) {
	api := &relayAPI{}
	server := serverFor(t, api, DefaultAddress)
	const confirm = `{"action":"confirm"}`
	origin := "http://" + server.Addr
	h := http.Header{"Origin": {origin}, "Idempotency-Key": {"original"}, "Content-Type": {"application/json"}}
	for _, path := range []string{relayURL, relayURL + "/receipt"} {
		for _, body := range []string{
			"", "{}", "null", "[]", `{"action":null}`, `{"action":1}`, `{"action":"approve"}`,
			`{"ACTION":"confirm"}`, `{"action":"confirm","action":"dismiss"}`, `{"action":"confirm","Action":"confirm"}`,
			`{"action":"confirm","recipient_id":"other"}`, `{"action":"confirm","steps":[]}`, `{"action":"dismiss","local_input":true}`, confirm + confirm,
		} {
			if res := callHTTP(t, server, "POST", path, body, h); res.Code != 400 || api.calls != 0 {
				t.Fatal("非法审批进入接力", body, res.Code)
			}
		}
		for _, tc := range []struct {
			headers http.Header
			code    int
		}{
			{http.Header{"Idempotency-Key": {"original"}}, 403},
			{http.Header{"Origin": {origin}}, 400},
			{http.Header{"Origin": {origin}, "Idempotency-Key": {"one", "two"}}, 400},
			{http.Header{"Origin": {origin}, "Idempotency-Key": {"a b"}}, 400},
			{http.Header{"Origin": {origin}, "Idempotency-Key": {"original"}, "Content-Type": {"text/plain"}}, 415},
		} {
			if res := callHTTP(t, server, "POST", path, confirm, tc.headers); res.Code != tc.code || api.calls != 0 {
				t.Fatal("缺失原键、来源或请求类型错误仍批准", res.Code)
			}
		}
	}
	var first string
	for i, tc := range []struct{ action, state, key string }{
		{"confirm", "running", "original"},
		{"confirm", "running", "original"},
		{"dismiss", "stopping", "cancel-active"},
		{"dismiss", "dismissed", "cancel-pending"},
	} {
		api.receipt = domain.RelayReceipt{ID: "source", State: tc.state}
		h.Set("Idempotency-Key", tc.key)
		res := callHTTP(t, server, "POST", relayURL, `{"action":"`+tc.action+`"}`, h)
		var result map[string]string
		if res.Code != 200 || res.Header().Get("Cache-Control") != "no-store" || json.Unmarshal(res.Body.Bytes(), &result) != nil ||
			len(result) != 2 || result["id"] != "source" || result["state"] != tc.state || api.chat != "room" || api.id != "source" ||
			api.calls != i+1 || api.input.Action != tc.action || api.mutation.Key != tc.key || len(api.mutation.PayloadSHA256) != 64 {
			t.Fatal("接力未绑定原请求或回执不符", tc.action, tc.state, res.Code)
		}
		if i == 0 {
			first = api.mutation.PayloadSHA256
		}
		if (tc.action == "confirm") != (api.mutation.PayloadSHA256 == first) {
			t.Fatal("相同审批未沿用原请求摘要或取消复用了确认摘要")
		}
	}
	for i, r := range []domain.RelayReceipt{{ID: "other", State: "running"}, {ID: "source", State: "dismissed"}} {
		api.receipt = r
		h.Set("Idempotency-Key", "mismatch-"+strconv.Itoa(i))
		if res := callHTTP(t, server, "POST", relayURL, confirm, h); res.Code != 503 || strings.Contains(res.Body.String(), `"state"`) {
			t.Fatal("其他接力或操作的回执被当作确认成功", res.Code)
		}
	}
}

func TestBotRelayReadBoundaries(t *testing.T) {
	api := &relayAPI{}
	server := serverFor(t, api, DefaultAddress)
	for _, step := range []string{"0", "5", "-1", "+1", "01", "1.0", "%31", "1%2F2", "1%20", "%EF%BC%91", "1?file=draft.md", strings.Repeat("9", 300)} {
		res := callHTTP(t, server, "GET", relayURL+"/files/"+step, "", nil)
		if res.Code != 400 || api.calls != 0 {
			t.Fatal("非法步骤进入文件读取", step, res.Code)
		}
	}
	local := http.Header{"Origin": {"http://" + server.Addr}, "Idempotency-Key": {"original"}}
	for _, tc := range []struct {
		method, path, body string
		code               int
	}{
		{"GET", relayURL + "?chat=elsewhere", "", 400},
		{"GET", relayURL, "{}", 400},
		{"GET", relayURL + "/files/2", "{}", 400},
		{"GET", relayURL + "%2fother", "", 400},
		{"POST", relayURL, "", 415},
		{"POST", relayURL + "?action=confirm", `{"action":"dismiss"}`, 400},
		{"POST", relayURL + "/files/1", `{"action":"confirm"}`, 405},
		{"HEAD", relayURL + "/files/1", "", 405},
		{"GET", relayURL + "/files/1/more", "", 404},
	} {
		if res := callHTTP(t, server, tc.method, tc.path, tc.body, local); res.Code != tc.code || api.calls != 0 {
			t.Fatal("越界请求触发接力操作", tc.method, tc.path, res.Code)
		}
	}
}

func TestBotRelayFileDownload(t *testing.T) {
	api := &relayAPI{}
	server := serverFor(t, api, DefaultAddress)
	for i, file := range []domain.RelayFile{
		{Name: "data.csv", Data: []byte("项目,数量\r\n图册,2\r\n")},
		{Name: "draft.md", Data: []byte("# 原稿\n<script>纯文本</script>\n")},
		{Name: "review.md", Data: []byte("已核实\n")},
		{Name: "step-4.txt", Data: bytes.Repeat([]byte("x"), 1<<20)},
	} {
		api.file = file
		res := callHTTP(t, server, "GET", relayURL+"/files/"+strconv.Itoa(i+1), "", nil)
		h := res.Header()
		disposition, meta, err := mime.ParseMediaType(h.Get("Content-Disposition"))
		if res.Code != 200 || api.calls != i+1 || api.chat != "room" || api.id != "source" || api.step != i+1 ||
			err != nil || disposition != "attachment" || meta["filename"] != file.Name || h.Get("Content-Type") != "text/plain; charset=utf-8" ||
			h.Get("Content-Length") != strconv.Itoa(len(file.Data)) || h.Get("Cache-Control") != "no-store" ||
			h.Get("X-Content-Type-Options") != "nosniff" || h.Get("Cross-Origin-Resource-Policy") != "same-origin" ||
			!bytes.Equal(res.Body.Bytes(), file.Data) {
			t.Fatal("文件读取未绑定原步骤、文件名、纯文本或完整字节", i+1, res.Code)
		}
	}
	api.err = domain.Problem{Code: domain.Forbidden, Message: "已撤回的内容"}
	api.file = domain.RelayFile{Name: "review.md", Data: []byte("已撤回的内容")}
	api.preview.Reason = "已撤回的内容"
	api.receipt = domain.RelayReceipt{ID: "source", State: "running"}
	h := http.Header{"Origin": {"http://" + server.Addr}, "Idempotency-Key": {"original"}}
	for i, tc := range []struct{ method, path, body string }{
		{"GET", relayURL + "/files/3", ""},
		{"GET", relayURL, ""},
		{"POST", relayURL, `{"action":"confirm"}`},
	} {
		res := callHTTP(t, server, tc.method, tc.path, tc.body, h)
		if api.calls != 5+i || res.Code != 403 || res.Header().Get("Content-Disposition") != "" || res.Header().Get("Cache-Control") != "no-store" ||
			!strings.Contains(res.Body.String(), `"code":"forbidden"`) || strings.Contains(res.Body.String(), "已撤回的内容") || strings.Contains(res.Body.String(), `"state"`) {
			t.Fatal("撤回后没有重新核权或暴露原材料", tc.method, tc.path, res.Code)
		}
	}
}

func TestBotRelayFileRejectsInvalidContent(t *testing.T) {
	api := &relayAPI{}
	server := serverFor(t, api, DefaultAddress)
	for _, file := range []domain.RelayFile{
		{Name: "../private.md", Data: []byte("内容")},
		{Name: "a\\private.txt", Data: []byte("内容")},
		{Name: "hidden\r\nx:header.csv", Data: []byte("内容")},
		{Name: "page.html", Data: []byte("内容")},
		{Name: "report.html.md", Data: []byte("内容")},
		{Name: ".hidden.md", Data: []byte("内容")},
		{Name: "empty.txt"},
		{Name: "empty.txt", Data: []byte("\r\n \t")},
		{Name: "binary.txt", Data: []byte{0xff}},
		{Name: "binary.md", Data: []byte("内容\x00")},
		{Name: "huge.csv", Data: bytes.Repeat([]byte("x"), 1<<20+1)},
	} {
		api.file = file
		res := callHTTP(t, server, "GET", relayURL+"/files/1", "", nil)
		if res.Code != 500 || res.Header().Get("Content-Disposition") != "" || res.Header().Get("Cache-Control") != "no-store" ||
			!strings.Contains(res.Body.String(), `"code":"internal"`) || strings.Contains(res.Body.String(), "内容") {
			t.Fatal("文件异常时返回了下载结果", res.Code)
		}
	}
}

func TestBotRelayReceiptLookupOnly(t *testing.T) {
	t.Run("missing", func(t *testing.T) {
		api := &relayAPI{}
		server := serverFor(t, api, DefaultAddress)
		h := http.Header{"Origin": {"http://" + server.Addr}, "Idempotency-Key": {"unconfirmed"}}
		res := callHTTP(t, server, "POST", relayURL+"/receipt", `{"action":"confirm"}`, h)
		if res.Code != 404 || api.decisions != 0 || api.lookups != 1 || api.calls != 1 || strings.Contains(res.Body.String(), `"state"`) {
			t.Fatal("找不到原回执时产生了新审批或返回了状态", res.Code)
		}
	})
	for _, tc := range []struct{ action, state string }{
		{"confirm", "running"},
		{"dismiss", "stopping"},
		{"dismiss", "dismissed"},
	} {
		t.Run(tc.state, func(t *testing.T) {
			api := &relayAPI{receipt: domain.RelayReceipt{ID: "source", State: tc.state}}
			server := serverFor(t, api, DefaultAddress)
			h := http.Header{"Origin": {"http://" + server.Addr}, "Idempotency-Key": {"original"}}
			body := `{"action":"` + tc.action + `"}`
			written := callHTTP(t, server, "POST", relayURL, body, h)
			if written.Code != 200 || api.decisions != 1 || api.lookups != 0 || api.mutation.Key != "original" {
				t.Fatal("未取得原审批回执", written.Code)
			}
			api.preview.State = "succeeded"
			for i := 1; i <= 2; i++ {
				res := callHTTP(t, server, "POST", relayURL+"/receipt", `{ "action" : "`+tc.action+`" }`, h)
				var got map[string]string
				if res.Code != 200 || res.Header().Get("Cache-Control") != "no-store" || !bytes.Equal(res.Body.Bytes(), written.Body.Bytes()) ||
					json.Unmarshal(res.Body.Bytes(), &got) != nil || len(got) != 2 || got["id"] != "source" || got["state"] != tc.state ||
					api.decisions != 1 || api.lookups != i || api.calls != i+1 {
					t.Fatal("核对没有返回原审批回执，或产生额外操作", res.Code, api.decisions, api.lookups)
				}
			}
		})
	}
}

func TestBotRelayReceiptRejectsMismatches(t *testing.T) {
	const path = relayURL + "/receipt"
	const body = `{"action":"confirm"}`
	api := &relayAPI{receipt: domain.RelayReceipt{ID: "source", State: "running"}}
	server := serverFor(t, api, DefaultAddress)
	h := http.Header{"Origin": {"http://" + server.Addr}, "Idempotency-Key": {"original"}}
	if res := callHTTP(t, server, "POST", relayURL, body, h); res.Code != 200 || api.decisions != 1 {
		t.Fatal("审批准备失败", res.Code)
	}
	for _, tc := range []struct {
		method, path, body, key string
		code                    int
		lookup                  bool
	}{
		{"POST", path, body, "other", 404, true},
		{"POST", path, `{"action":"dismiss"}`, "original", 409, true},
		{"POST", "/api/v1/direct-chats/other/relays/source/receipt", body, "original", 404, true},
		{"POST", "/api/v1/direct-chats/room/relays/other/receipt", body, "original", 404, true},
		{"POST", path + "?action=dismiss", body, "original", 400, false},
		{"POST", path + "/receipt", body, "original", 404, false},
		{"POST", relayURL + "%2Fextra/receipt", body, "original", 400, false},
		{"GET", path, "", "original", 405, false},
	} {
		wantLookups := api.lookups
		if tc.lookup {
			wantLookups++
		}
		h.Set("Idempotency-Key", tc.key)
		res := callHTTP(t, server, tc.method, tc.path, tc.body, h)
		if res.Code != tc.code || strings.Contains(res.Body.String(), `"state"`) || api.decisions != 1 ||
			api.lookups != wantLookups || api.calls != api.lookups+1 {
			t.Fatal("原回执范围或操作错误", tc.path, res.Code, api.decisions, api.lookups)
		}
	}
	h.Set("Idempotency-Key", "original")
	for _, tc := range []struct {
		id    domain.ID
		state string
		err   error
		code  int
	}{
		{"other", "running", nil, 503},
		{"source", "stopping", nil, 503},
		{"source", "succeeded", nil, 503},
		{"source", "running", domain.Problem{Code: domain.Forbidden, Message: "失效的私聊内容"}, 403},
		{"source", "running", domain.PreconditionFailed, 412},
	} {
		api.receipt = domain.RelayReceipt{ID: tc.id, State: tc.state}
		api.err = tc.err
		before := api.lookups
		res := callHTTP(t, server, "POST", path, body, h)
		if res.Code != tc.code || res.Header().Get("Cache-Control") != "no-store" || strings.Contains(res.Body.String(), `"state"`) ||
			strings.Contains(res.Body.String(), "失效的私聊内容") || api.decisions != 1 || api.lookups != before+1 || api.calls != api.lookups+1 {
			t.Fatal("错误、撤权或身份不符时返回了旧结果，或再次审批", res.Code, api.decisions, api.lookups)
		}
	}
}
