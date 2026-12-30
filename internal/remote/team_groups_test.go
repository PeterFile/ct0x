package remote_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/httpapi"
	"agentworkspace/internal/platform"
	"agentworkspace/internal/remote"
	"agentworkspace/internal/store"
)

type groupDriver struct {
	calls   atomic.Int32
	offline atomic.Bool
}

func (d *groupDriver) Probe(context.Context) ([]domain.ProviderStatus, error) {
	if d.offline.Load() {
		return nil, nil
	}
	return []domain.ProviderStatus{{DriverSpec: domain.DriverSpec{ID: "test", Capabilities: domain.DriverCapabilities{Resume: true}}, Path: "/test", Version: "1",
		Install: domain.InstallPresent, Account: domain.AccountLoggedIn, Connectivity: domain.ConnectivityUnchecked, ObservedCapabilities: domain.AdapterCapabilities{Resume: true}, MCPToolRoute: true}}, nil
}

func (d *groupDriver) Run(_ context.Context, req domain.RunRequest, notify func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
	call := d.calls.Add(1)
	process := domain.ProcessIdentity{PID: 422, PGID: 422, StartedAt: "group", BootID: "test"}
	at := time.Now().UTC()
	native := "session-" + string(req.SessionID)
	if err := notify(domain.ProviderEvent{Process: &process}); err != nil {
		return domain.ExecutionReceipt{}, err
	}
	if err := notify(domain.ProviderEvent{AcceptedAt: &at, NativeSessionID: native}); err != nil {
		return domain.ExecutionReceipt{}, err
	}
	return domain.ExecutionReceipt{State: domain.RunSucceeded, Process: process, AcceptedAt: &at, FinishedAt: &at, NativeSessionID: native, Text: fmt.Sprintf("团队回复 %d", call)}, nil
}

func (*groupDriver) Compact(context.Context, domain.RunRequest) (domain.CompactionReceipt, error) {
	return domain.CompactionReceipt{}, domain.Unavailable
}

func (*groupDriver) Inspect(context.Context, string, domain.ProcessIdentity) (domain.ProcessState, error) {
	return domain.ProcessMatching, nil
}

func (*groupDriver) Cancel(context.Context, string, domain.ProcessIdentity, string) error { return nil }

type groupHost struct {
	service              *platform.Service
	driver               *groupDriver
	host                 domain.ExecutionNodeID
	bots                 []domain.TeamBotRef
	reader, writer, peer *http.Client
	revoke               func()
	pairReadOnly         func() *http.Client
}

func newGroupHost(t *testing.T, team bool) groupHost {
	t.Helper()
	dir := t.TempDir()
	db, err := store.OpenWithOptions(filepath.Join(dir, "workspace.db"), store.OpenOptions{TeamWorkspace: team})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	})
	f := groupHost{driver: &groupDriver{}}
	if err := db.Update(t.Context(), func(tx domain.Transaction) error {
		w, err := tx.Workspace()
		if err != nil {
			return err
		}
		f.host = w.TeamHostID
		at := time.Now().UTC()
		for i, name := range []string{"编辑", "研究员", "校对员", "摄影师", "策划", "翻译", "审阅员"} {
			bot := domain.Bot{ID: domain.ID(fmt.Sprintf("%032x", i+1)), WorkspaceID: w.ID, Name: name, CreatedAt: at, UpdatedAt: at,
				BotDefaults: domain.BotDefaults{Role: "不应出现在目录", PublicRole: "负责" + name + "工作", Avatar: domain.BotAvatar{Shape: "egg", Tint: []string{"red", "green", "blue", "orange", "violet", "cyan", "magenta"}[i]}, BotModel: domain.BotModel{ProviderID: "test"}}}
			if i == 6 {
				bot.Name += " 密码：fixture-private"
				bot.PublicRole += " 口令＝fixture-private"
			}
			if err := tx.SaveBot(bot); err != nil {
				return err
			}
			f.bots = append(f.bots, domain.TeamBotRef{TeamHostID: f.host, BotID: bot.ID, Name: domain.PublicBotText(bot.Name), PublicRole: domain.PublicBotText(bot.PublicRole)})
		}
		if err := tx.InsertExecutionNode("other-node"); err != nil {
			return err
		}
		if err := tx.InsertProject(domain.Project{ID: "elsewhere", WorkspaceID: w.ID, NodeID: "other-node", ProjectInput: domain.ProjectInput{Name: "其他节点"}, CreatedAt: at}); err != nil {
			return err
		}
		return tx.InsertChannel(domain.Channel{ID: "ordinary", ProjectID: "elsewhere", ChannelInput: domain.ChannelInput{Name: "普通频道"}, CreatedAt: at})
	}); err != nil {
		t.Fatal(err)
	}
	f.service, err = platform.New(platform.Config{DataDir: filepath.Join(dir, "data"), MaxActive: 2, MCPURL: "http://127.0.0.1:7310" + domain.MemberMCPPath}, db, f.driver)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := f.service.Close(); err != nil {
			t.Error(err)
		}
	})
	if err := f.service.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	handler, err := httpapi.NewRemoteHandler(f.service)
	if err != nil {
		t.Fatal(err)
	}
	f.reader, f.writer, f.peer, f.revoke, f.pairReadOnly = remote.PairTeamGroupDevices(t, handler, string(f.host))
	return f
}

func groupJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func (f groupHost) create(t *testing.T, n int, key string) (domain.TeamGroupReceipt, string) {
	t.Helper()
	body := groupJSON(t, domain.TeamGroupInput{GroupName: "团队选题", Bots: f.bots[:n]})
	raw := teamCallWithKey(t, f.writer, "bot-groups", body, key, 201)
	var receipt domain.TeamGroupReceipt
	if json.Unmarshal([]byte(raw), &receipt) != nil || !slices.Equal(receipt.Bots, f.bots[:n]) || receipt.GroupName != "团队选题" || receipt.ChannelID == "" || receipt.ProjectID == "" {
		t.Fatal("团队建群回执错误")
	}
	p, err := f.service.Project(t.Context(), receipt.ProjectID)
	if err != nil || p.NodeID != f.host || !p.Unassigned || p.RootPath != "" {
		t.Fatal("群聊没有保存在原团队主机")
	}
	if teamCallWithKey(t, f.writer, "bot-groups/receipt", body, key, 200) != raw || teamCallWithKey(t, f.writer, "bot-groups", body, key, 201) != raw {
		t.Fatal("原设备确认与幂等结果不符")
	}
	return receipt, "projects/" + string(receipt.ProjectID) + "/channels/" + string(receipt.ChannelID)
}

func TestTeamGroupPairing(t *testing.T) {
	f, other, personal := newGroupHost(t, true), newGroupHost(t, true), newGroupHost(t, false)
	if f.host == other.host || f.host == "" || other.host == "" {
		t.Fatal("团队主机身份重复")
	}
	input := func(bots ...domain.TeamBotRef) string {
		return groupJSON(t, domain.TeamGroupInput{GroupName: "团队选题", Bots: bots})
	}
	body := input(f.bots[:2]...)
	for _, device := range []*http.Client{f.reader, personal.writer} {
		if strings.Contains(teamCall(t, device, "remote-access", "", 200), "team_groups") || strings.Contains(teamCall(t, device, "conversations", "", 200), "public_role") {
			t.Fatal("向个人或只读设备投影了团队名册")
		}
		for _, route := range []string{"bot-groups", "bot-groups/receipt", "projects/elsewhere/channels/ordinary/bot-group/members", "projects/elsewhere/channels/ordinary/bot-group/members/receipt"} {
			teamCall(t, device, route, body, 404)
		}
	}
	if !strings.Contains(teamCall(t, f.writer, "remote-access", "", 200), `"team_groups":true`) || !strings.Contains(teamCall(t, f.writer, "conversations", "", 200), "负责研究员工作") {
		t.Fatal("可操作设备未获得团队能力和公开职责")
	}
	for _, route := range []string{"bot-groups", "bot-groups/receipt"} {
		teamCall(t, other.writer, route, body, 403)
		teamCall(t, f.writer, route, input(f.bots[0], other.bots[1]), 403)
		teamCall(t, f.writer, route, input(personal.bots[0], f.bots[1]), 403)
		teamCall(t, f.writer, route, input(f.bots[0]), 403)
		teamCall(t, f.writer, route, input(f.bots...), 403)
		teamCallWithKey(t, f.writer, route, body, "", 400)
		for _, extra := range []string{`"root_path":"/tmp"`, `"project_id":"elsewhere"`, `"node_id":"other-node"`, `"role":"特权"`, `"model":"任意"`, `"account_policy":{}`, `"tools":[]`, `"shared":true`} {
			teamCall(t, f.writer, route, strings.TrimSuffix(body, "}")+","+extra+"}", 400)
		}
	}
	teamCall(t, f.writer, "quick-channels", body, 404)
	teamCall(t, f.writer, "bot-groups", input(f.bots[0], f.bots[0]), 400)
	teamCall(t, f.writer, "bot-groups", strings.Replace(body, "负责研究员工作", "替代职责", 1), 412)
	teamCall(t, f.writer, "bot-groups", strings.Replace(body, string(f.bots[0].BotID), "missing", 1), 404)
	teamCall(t, f.writer, "projects/elsewhere/channels/ordinary/bot-group/members", groupJSON(t, f.bots[2]), 403)
	if projects, err := f.service.Projects(t.Context(), domain.PageQuery{}); err != nil || len(projects.Items) != 1 {
		t.Fatal("无效请求留下新项目")
	}
	for _, route := range []string{"conversations", "bots"} {
		if body := teamCall(t, f.writer, route, "", 200); strings.Contains(body, "fixture-private") || !strings.Contains(body, "审阅员") || !strings.Contains(body, "负责审阅员工作") {
			t.Fatal("团队目录未脱敏")
		}
	}
	group, path := f.create(t, 2, "initial")
	if !strings.Contains(teamCall(t, f.writer, "conversations", "", 200), `"bot_group":true`) {
		t.Fatal("会话目录丢失团队群标记")
	}
	teamCallWithKey(t, f.peer, "bot-groups/receipt", body, "initial", 409)
	teamCallWithKey(t, f.writer, "bot-groups/receipt", input(f.bots[:3]...), "initial", 409)
	teamCallWithKey(t, f.writer, "bot-groups/receipt", body, "unknown", 404)
	add := path + "/bot-group/members"
	ref := groupJSON(t, f.bots[2])
	teamCall(t, f.reader, add, ref, 404)
	teamCall(t, f.writer, path+"/members", ref, 405)
	teamCall(t, f.writer, add, groupJSON(t, other.bots[2]), 403)
	teamCall(t, f.writer, add, groupJSON(t, f.bots[0]), 409)
	teamCall(t, f.writer, add, strings.TrimSuffix(ref, "}")+`,"role":"任意"}`, 400)
	joined := teamCall(t, f.writer, add, ref, 201)
	if !strings.Contains(joined, `"member_id":`) || teamCall(t, f.writer, add+"/receipt", ref, 200) != joined || teamCall(t, f.writer, add, ref, 201) != joined {
		t.Fatal("加人结果未绑定相同回执")
	}
	teamCall(t, f.peer, add+"/receipt", ref, 409)
	teamCall(t, f.writer, add+"/receipt", groupJSON(t, f.bots[3]), 409)
	if team, err := f.service.Members(t.Context(), group.Scope, domain.PageQuery{}); err != nil || len(team.Items) != 3 {
		t.Fatal("重复写入导致人数错误")
	}
	legacy := groupJSON(t, f.bots[6])
	if strings.Contains(legacy, "fixture-private") {
		t.Fatal("旧公开字段未脱敏")
	}
	for _, route := range []string{add, add + "/receipt", path + "/members", path + "/messages"} {
		var got string
		if strings.HasPrefix(route, add) {
			status := 201
			if route != add {
				status = 200
			}
			got = teamCallWithKey(t, f.writer, route, legacy, "legacy", status)
		} else {
			got = teamCall(t, f.writer, route, "", 200)
		}
		if !strings.Contains(got, "审阅员") || strings.Contains(got, "fixture-private") {
			t.Fatal("旧名称或职责进入群聊及回执")
		}
	}
	var member domain.TeamGroupReceipt
	if json.Unmarshal([]byte(joined), &member) != nil || member.MemberID == "" {
		t.Fatal("加入回执成员 ID 无效")
	}
	change := func(key string) domain.Mutation {
		return domain.Mutation{Key: key, PayloadSHA256: strings.Repeat("a", 64)}
	}
	if _, err := f.service.LeaveMember(t.Context(), group.Scope, member.MemberID, change("remove")); err != nil {
		t.Fatal(err)
	}
	teamCall(t, f.writer, add+"/receipt", ref, 412)
	teamCall(t, f.writer, add, ref, 412)
	archived := true
	if _, err := f.service.UpdateChannel(t.Context(), group.Scope, domain.ScopeUpdate{Archived: &archived}, change("archive")); err != nil {
		t.Fatal(err)
	}
	teamCallWithKey(t, f.writer, "bot-groups/receipt", body, "initial", 409)
	teamCallWithKey(t, f.writer, "bot-groups", body, "initial", 409)
	teamCallWithKey(t, f.writer, add, groupJSON(t, f.bots[3]), "archive", 409)
	f.revoke()
	if r, err := f.writer.Get("https://ct0x.internal/api/v1/remote-access"); err == nil {
		r.Body.Close()
		t.Fatal("旧设备未撤权")
	}
	downgraded := f.pairReadOnly()
	for _, route := range []string{"bot-groups", "bot-groups/receipt", add, add + "/receipt"} {
		in, key := body, "initial"
		if strings.HasPrefix(route, add) {
			in, key = ref, "open-on-this-device"
		}
		teamCallWithKey(t, downgraded, route, in, key, 404)
	}
	teamCall(t, downgraded, path+"/messages", `{"content":"降权后发送"}`, 405)
	if personal.driver.calls.Load() != 0 || other.driver.calls.Load() != 0 || f.driver.calls.Load() != 0 {
		t.Fatal("未发送消息却调用了模型")
	}
}

func TestTeamGroupConcurrentLastSeat(t *testing.T) {
	f := newGroupHost(t, true)
	group, path := f.create(t, 5, "five")
	start := make(chan struct{})
	statuses := make(chan int, 2)
	for i, device := range []*http.Client{f.writer, f.peer} {
		body := groupJSON(t, f.bots[5+i])
		req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, "https://ct0x.internal/api/v1/"+path+"/bot-group/members", strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Idempotency-Key", fmt.Sprintf("last-%d", i))
		go func() {
			<-start
			res, err := device.Do(req)
			if err != nil {
				statuses <- 0
				return
			}
			res.Body.Close()
			statuses <- res.StatusCode
		}()
	}
	close(start)
	got := []int{<-statuses, <-statuses}
	slices.Sort(got)
	if !slices.Equal(got, []int{201, 409}) {
		t.Fatalf("同时加人状态 %v", got)
	}
	members, err := f.service.Members(t.Context(), group.Scope, domain.PageQuery{})
	if err != nil || len(members.Items) != 6 {
		t.Fatal("并发增员后人数不符")
	}
	history, err := f.service.History(t.Context(), group.Scope, domain.HistoryQuery{})
	if err != nil || len(history.Items) != 6 {
		t.Fatal("加人通知数量不符")
	}
	for _, m := range members.Items {
		if !slices.ContainsFunc(history.Items, func(msg domain.Message) bool {
			return msg.SourceKind == domain.SourcePlatform && msg.SenderID == m.ID && msg.Content == domain.PublicBotText(m.Name)+" 加入了群聊"
		}) {
			t.Fatal("加入通知与成员不匹配")
		}
	}
	f.create(t, 6, "six")
}

func TestTeamGroupMessages(t *testing.T) {
	f, personal := newGroupHost(t, true), newGroupHost(t, false)
	group, path := f.create(t, 2, "first")
	second, _ := f.create(t, 2, "second")
	members := func(scope domain.Scope) []domain.ID {
		t.Helper()
		team, err := f.service.Members(t.Context(), scope, domain.PageQuery{})
		if err != nil || len(team.Items) != 2 {
			t.Fatal("初始成员错误")
		}
		return []domain.ID{team.Items[0].ID, team.Items[1].ID}
	}
	ids, others := members(group.Scope), members(second.Scope)
	messages := path + "/messages"
	input := func(text string, ids []domain.ID, reply domain.ID) string {
		return groupJSON(t, map[string]any{"team_host_id": f.host, "content": text, "recipient_member_ids": ids, "reply_to_message_id": reply})
	}
	teamCall(t, f.writer, messages, `{"content":"漏传主机"}`, 403)
	teamCall(t, f.writer, messages, `{"content":"其他主机","team_host_id":"other"}`, 403)
	teamCall(t, f.writer, messages, input("跨群", others, ""), 404)
	teamCall(t, f.writer, messages, input("重复", []domain.ID{ids[0], ids[0]}, ""), 400)
	teamCall(t, f.writer, messages, input("请推送", ids, ""), 403)
	teamCall(t, f.writer, "projects/elsewhere/channels/ordinary/messages", input("其他节点", ids, ""), 403)
	send := func(key, body string) domain.Message {
		t.Helper()
		got := teamCallWithKey(t, f.writer, messages, body, key, 201)
		var result struct {
			Host    domain.ExecutionNodeID `json:"team_host_id"`
			Message domain.Message         `json:"message"`
		}
		if json.Unmarshal([]byte(got), &result) != nil || result.Host != f.host || result.Message.Scope != group.Scope || result.Message.SenderID != domain.LocalUser {
			t.Fatal("消息回执来源或范围不符")
		}
		if teamCallWithKey(t, f.writer, messages+"/receipt", body, key, 200) != got {
			t.Fatal("消息回执变化")
		}
		teamCallWithKey(t, f.peer, messages+"/receipt", body, key, 409)
		return result.Message
	}
	wait := func(msg domain.Message, want []domain.ID) []domain.Message {
		t.Helper()
		deadline := time.Now().Add(30 * time.Second)
		var status domain.MessageRouteStatus
		for time.Now().Before(deadline) {
			history, err := f.service.History(t.Context(), group.Scope, domain.HistoryQuery{PageQuery: domain.PageQuery{Limit: 50}})
			if err != nil {
				t.Fatal(err)
			}
			var replies []domain.Message
			for _, m := range history.Items {
				if m.ID == msg.ID && m.Route != nil {
					status = m.Route.Status
				}
				if m.SourceKind == domain.SourceMember && m.Sequence > msg.Sequence {
					if !slices.Contains(want, m.SenderID) || !strings.HasPrefix(m.Content, "团队回复 ") {
						t.Fatal("非预期成员接话")
					}
					replies = append(replies, m)
				}
			}
			if len(want) == 0 && status == domain.MessageRouteUnavailable {
				return nil
			}
			if len(want) > 0 && status == domain.MessageRouteResolved && len(replies) == len(want) {
				for _, id := range want {
					if !slices.ContainsFunc(replies, func(reply domain.Message) bool { return reply.SenderID == id }) {
						t.Fatal("回复人遗漏或重复")
					}
				}
				return replies
			}
			time.Sleep(20 * time.Millisecond)
		}
		t.Fatalf("未收到目标成员的回复，路由状态 %s", status)
		return nil
	}
	first := send("all", input("@everyone 请读选题", nil, ""))
	if len(first.RecipientMemberIDs) != 2 {
		t.Fatal("群发未绑定发送时的名单")
	}
	teamCall(t, f.writer, path+"/bot-group/members", groupJSON(t, f.bots[2]), 201)
	replies := wait(first, ids)
	wait(send("quote", input("接着聊", nil, replies[0].ID)), []domain.ID{replies[0].SenderID})
	wait(send("pair", input("请核对", ids, "")), ids)
	repeated := send("twice", input("@编辑 @编辑 请查看", nil, ""))
	if len(repeated.RecipientMemberIDs) != 1 {
		t.Fatal("连续点名同一成员没有去重")
	}
	wait(repeated, repeated.RecipientMemberIDs)
	raw := teamCallWithKey(t, f.writer, path+"/bot-group/members", groupJSON(t, f.bots[6]), "legacy", 201)
	var legacy domain.TeamGroupReceipt
	if json.Unmarshal([]byte(raw), &legacy) != nil || legacy.MemberID == "" {
		t.Fatal("旧成员加入回执有误")
	}
	target := []domain.ID{legacy.MemberID}
	wait(send("legacy", input("请审阅", target, "")), target)
	for _, route := range []string{"me/agent-runs?project_id=" + string(group.ProjectID) + "&channel_id=" + string(group.ChannelID) + "&limit=20", path + "/inbox"} {
		got := teamCall(t, f.writer, route, "", 200)
		if strings.Contains(got, "fixture-private") || !strings.Contains(got, "审阅员") {
			t.Fatalf("%s 未正确投影旧资料", route)
		}
	}

	if f.driver.calls.Load() != 7 || personal.driver.calls.Load() != 0 {
		t.Fatal("调用次数或执行主机错误")
	}
	f.driver.offline.Store(true)
	if _, err := f.service.ReprobeProviders(t.Context()); err != nil {
		t.Fatal(err)
	}
	wait(send("offline", input("暂停服务后", ids[:1], "")), nil)
	if f.driver.calls.Load() != 7 || personal.driver.calls.Load() != 0 {
		t.Fatal("驱动离线后改投其他主机")
	}
}
