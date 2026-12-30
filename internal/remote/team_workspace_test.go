package remote_test

import (
	"encoding/json"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/httpapi"
	"agentworkspace/internal/platform"
	"agentworkspace/internal/provider"
	"agentworkspace/internal/remote"
	"agentworkspace/internal/store"
)

func teamHost(t *testing.T, team bool) (*platform.Service, http.Handler) {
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
	drivers := provider.NewDriverRegistry()
	t.Cleanup(func() {
		if err := drivers.Close(); err != nil {
			t.Error(err)
		}
	})
	service, err := platform.New(platform.Config{DataDir: dir}, db, drivers)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := service.Close(); err != nil {
			t.Error(err)
		}
	})
	if err := db.Update(t.Context(), func(tx domain.Transaction) error {
		w, err := tx.Workspace()
		if err != nil {
			return err
		}
		return tx.SaveBot(domain.Bot{ID: "existing", WorkspaceID: w.ID, Name: "项目助理",
			BotDefaults: domain.BotDefaults{Role: "不应出现在目录", Avatar: domain.BotAvatar{Shape: "egg", Tint: "red"}},
			CreatedAt:   time.Now().UTC(), UpdatedAt: time.Now().UTC()})
	}); err != nil {
		t.Fatal(err)
	}
	handler, err := httpapi.NewRemoteHandler(service)
	if err != nil {
		t.Fatal(err)
	}
	return service, handler
}

func teamCall(t *testing.T, device *http.Client, route, body string, want int) string {
	t.Helper()
	return teamCallWithKey(t, device, route, body, "open-on-this-device", want)
}

func teamCallWithKey(t *testing.T, device *http.Client, route, body, key string, want int) string {
	t.Helper()
	method := "GET"
	if body != "" {
		method = "POST"
	}
	req, err := http.NewRequestWithContext(t.Context(), method, "https://ct0x.internal/api/v1/"+route, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
		if key != "" {
			req.Header.Set("Idempotency-Key", key)
		}
	}
	res, err := device.Do(req)
	if err != nil {
		t.Fatalf("%s 设备连接失败", route)
	}
	defer res.Body.Close()
	payload, err := io.ReadAll(res.Body)
	if err != nil || res.StatusCode != want || strings.Contains(string(payload), "不应出现在目录") {
		t.Fatalf("%s 状态 %d，预期 %d，读取错误 %v", route, res.StatusCode, want, err)
	}
	return string(payload)
}

func TestTeamWorkspacePairing(t *testing.T) {
	const open = "bots/existing/primary-chat"
	const receipt = open + "/receipt"
	for _, name := range []string{"专用团队主机", "个人主机"} {
		t.Run(name, func(t *testing.T) {
			team := name == "专用团队主机"
			service, handler := teamHost(t, team)
			var teamHostID string
			if team {
				teamHostID = string(service.DefaultExecutionNode())
			}
			reader, writer, peer, revoke := remote.PairTeamDevices(t, handler, teamHostID)
			access := func(device *http.Client, write bool) domain.ExecutionNodeID {
				t.Helper()
				var grant struct {
					Workspace bool                   `json:"workspace"`
					Team      bool                   `json:"team_workspace"`
					Host      domain.ExecutionNodeID `json:"team_host_id"`
				}
				raw := teamCall(t, device, "remote-access", "", 200)
				if json.Unmarshal([]byte(raw), &grant) != nil || grant.Workspace != write || grant.Team != team || (grant.Host != "") != (write && team) {
					t.Fatal("设备工作区授权或主机引用错误")
				}
				return grant.Host
			}
			access(reader, false)
			host := access(writer, true)
			if team && host != service.DefaultExecutionNode() {
				t.Fatal("目录与执行节点未绑定")
			}
			if body := teamCall(t, reader, "conversations", "", 200); strings.Contains(body, "bots") || strings.Contains(body, "team_host_id") {
				t.Fatal("只读设备获得了可操作目录")
			}
			teamCall(t, reader, "bots", "", 404)
			teamCall(t, reader, open, "{}", 404)
			teamCall(t, reader, receipt, "{}", 404)
			dir := teamCall(t, writer, "conversations", "", 200)
			var index struct {
				Team domain.ExecutionNodeID `json:"team_host_id"`
				Bots []struct {
					ID   string                 `json:"id"`
					Host domain.ExecutionNodeID `json:"team_host_id"`
					Name string                 `json:"name"`
				} `json:"bots"`
			}
			if json.Unmarshal([]byte(dir), &index) != nil || strings.Contains(dir, `"shape":"egg"`) != team || index.Team != host || len(index.Bots) != 1 || index.Bots[0].ID != "existing" || index.Bots[0].Host != host || index.Bots[0].Name != "项目助理" {
				t.Fatal("主机未返回本实例的共享 Bot 目录")
			}
			bots := teamCall(t, writer, "bots", "", 200)
			if !strings.Contains(bots, "项目助理") || strings.Contains(bots, "team_host_id") != team {
				t.Fatal("Bot 目录与工作区来源不一致")
			}
			valid := "{}"
			if team {
				valid = `{"team_host_id":"` + string(host) + `"}`
				teamCall(t, writer, open, "{}", 403)
				teamCall(t, writer, receipt, "{}", 403)
			}
			for _, route := range []string{open, receipt, "direct-chats/branches", "direct-chats/branches/receipt"} {
				teamCall(t, writer, route, `{"team_host_id":"other"}`, 403)
				teamCall(t, writer, route, `{"team_workspace":true,"node_id":"forged"}`, 400)
			}
			if team {
				teamCall(t, writer, "bot-groups", "{}", 403)
			} else {
				teamCall(t, writer, "bot-groups", "{}", 404)
			}
			teamCall(t, writer, "quick-channels", "{}", 404)
			teamCall(t, writer, "me/accounts", "", 404)
			teamCall(t, writer, receipt, valid, 404)
			created := teamCall(t, writer, open, valid, 200)
			if strings.Contains(created, "team_host_id") != team || !strings.Contains(created, `"bot_id":"existing"`) {
				t.Fatal("私聊回执主机或 Bot 不符")
			}
			teamCall(t, peer, receipt, valid, 409)
			if teamCall(t, writer, receipt, valid, 200) != created || teamCall(t, writer, open, valid, 200) != created {
				t.Fatal("原设备回执与实际私聊不一致")
			}
			teamCall(t, writer, receipt, `{"team_host_id":"other"}`, 403)
			chats, err := service.DirectChats(t.Context(), domain.PageQuery{Limit: 10})
			if err != nil || len(chats.Items) != 1 || chats.Items[0].BotID != "existing" || chats.Items[0].NodeID != service.DefaultExecutionNode() {
				t.Fatal("私聊未在正确的工作区执行一次")
			}
			direct := "direct-chats/" + string(chats.Items[0].ID)
			teamCall(t, writer, direct+"/messages", `{"content":"创建两个 Bot","local_input":true}`, 400)
			teamCall(t, writer, direct+"/messages/receipt", `{"content":"创建两个 Bot","local_input":true}`, 400)
			teamCall(t, writer, direct+"/team-plans/reply", "", 404)
			teamCall(t, writer, direct+"/team-plans/reply", `{"action":"create"}`, 404)
			teamCall(t, writer, direct+"/team-plans/reply/receipt", `{"action":"create"}`, 404)
			teamCall(t, writer, direct+"/memory/preview", `{"content":"你这次调用了哪些记忆？"}`, 404)
			teamCall(t, writer, direct+"/memory/actions", "{}", 404)
			revoke()
			if res, err := writer.Get("https://ct0x.internal/api/v1/conversations"); err == nil {
				res.Body.Close()
				t.Fatal("已移除设备仍可连接团队主机")
			}
			access(peer, true)
		})
	}
}
