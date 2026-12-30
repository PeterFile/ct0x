package platform_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

func artifactText(t *testing.T, f fixture, version domain.ID, resource string) string {
	t.Helper()
	content, err := f.s.ArtifactContent(f.ctx, f.scope.ProjectID, version, resource)
	if err != nil {
		t.Fatalf("读取 %s %s %v", version, resource, err)
	}
	var body bytes.Buffer
	if err := content.WriteRange(&body, 0, content.Size); err != nil {
		t.Fatal(err)
	}
	return body.String()
}

func artifactsByRun(t *testing.T, f fixture, run domain.ID) map[string]domain.ArtifactVersion {
	t.Helper()
	rows, err := f.s.ArtifactVersions(f.ctx, f.scope, domain.ArtifactQuery{RunID: run, PageQuery: domain.PageQuery{Limit: 100}})
	if err != nil {
		t.Fatal(err)
	}
	files := map[string]domain.ArtifactVersion{}
	for _, v := range rows.Items {
		if v.RunID != run || v.ID == "" || v.ArtifactID == "" || v.MemberID == "" || v.TriggerMessageID == "" {
			t.Fatalf("错误来源 %+v", v)
		}
		files[v.Path] = v
	}
	return files
}

func TestArtifactHistoryAcrossChatEdits(t *testing.T) {
	root := directProjectRoot(t)
	write := func(name, body string) {
		t.Helper()
		target := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(target), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(target, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("user.md", "existing")
	write("private.json", "private")
	write("site/.env.json", "private")
	write("site/assets/a.png", "image-v1")
	write("site/assets/other.json", "unreferenced")
	if err := os.Symlink("other.json", filepath.Join(root, "site/assets/alias.json")); err != nil {
		t.Fatal(err)
	}
	f := newFixtureWithRouter(t, testMessageRouter(fixtureDiscussion), root)
	member := f.member(t, "文档", domain.Permanent)
	runs := make(chan taskRun, 1)
	f.p.run = func(ctx context.Context, req domain.RunRequest, emit func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
		at := time.Now().UTC()
		if err := emit(domain.ProviderEvent{Process: &process, AcceptedAt: &at, NativeSessionID: "artifacts"}); err != nil {
			return domain.ExecutionReceipt{}, err
		}
		actor, err := f.s.AuthenticateMember(ctx, req.MCPToken)
		if err != nil {
			return domain.ExecutionReceipt{}, err
		}
		r := taskRun{identity: actor, outcome: make(chan domain.RunState, 1)}
		runs <- r
		select {
		case state := <-r.outcome:
			end := time.Now().UTC()
			return domain.ExecutionReceipt{State: state, Process: process, AcceptedAt: &at, FinishedAt: &end, NativeSessionID: "artifacts", Text: "完成本轮"}, nil
		case <-ctx.Done():
			return domain.ExecutionReceipt{}, ctx.Err()
		}
	}
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	run := func(text string, state domain.RunState, edit func()) map[string]domain.ArtifactVersion {
		t.Helper()
		msg := f.message(t, domain.MessageInput{Content: text, RecipientMemberIDs: []domain.ID{member.ID}}, key(text))
		var r taskRun
		select {
		case r = <-runs:
		case <-time.After(10 * time.Second):
			t.Fatal("没有开始修改")
		}
		edit()
		if got := artifactsByRun(t, f, r.identity.TurnID); len(got) != 0 {
			t.Fatalf("运行中已发布版本 %+v", got)
		}
		r.outcome <- state
		waitFor(t, func() bool {
			turn, err := f.s.AgentRun(f.ctx, r.identity.TurnID)
			return err == nil && turn.State == state
		})
		files := artifactsByRun(t, f, r.identity.TurnID)
		for _, v := range files {
			if v.TriggerMessageID != msg.Message.ID || v.MemberID != member.ID || v.Attribution != "observed" || v.Unavailable != "" {
				t.Fatalf("不正确的运行信息 %+v", v)
			}
		}
		return files
	}
	const page = `<link rel="canonical" href="assets/other.json"><link rel="alternate" href="assets/other.json"><img src="assets/other.json"><link rel="stylesheet" href="assets/a.css"><script type="module" src="assets/app.js"></script>`
	first := run("制作说明和网页，交付 dist/application.zip 和 build/manual.pdf", domain.RunSucceeded, func() {
		write("site/index.html", page)
		write("dist/application.zip", "contents")
		write("build/manual.pdf", "pdf")
		write("site/assets/a.css", `body {background: url("./a.png")}`)
		write("site/assets/app.js", `import { inc } from "./step.js"; fetch("./assets/orders.json"); fetch("../private.json"); fetch(".env.json"); fetch("assets/alias.json");`)
		write("site/assets/step.js", "export const inc=1")
		write("site/assets/orders.json", "[1]")
		write("site/.env.json", "another")
		write("manual.md", "中文说明")
		write("result.bin", "\x00\xff")
		write("node_modules/x/ignored.js", "ignored")
		write("task.log", "internal")
	})
	v1 := first["site/index.html"]
	if len(first) != 9 || first["build/manual.pdf"].Private || first["dist/application.zip"].Private || v1.Version != 1 || first["manual.md"].FileKey == "" {
		t.Fatalf("初始收录 %+v", first)
	}
	second := run("只改订单数据并移动说明", domain.RunSucceeded, func() {
		write("site/assets/orders.json", "[2]")
		if err := os.Rename(filepath.Join(root, "manual.md"), filepath.Join(root, "guide.md")); err != nil {
			t.Fatal(err)
		}
	})
	v2 := second["site/index.html"]
	if v2.ArtifactID != v1.ArtifactID || v2.Version != 2 || second["guide.md"].ArtifactID != first["manual.md"].ArtifactID || second["guide.md"].OldPath != "manual.md" {
		t.Fatalf("依赖或重命名丢失历史 %+v", second)
	}
	style := run("只改样式", domain.RunSucceeded, func() { write("site/assets/a.css", "body{color:red}") })
	pageWithCSS := style["site/index.html"]
	if pageWithCSS.ArtifactID != v1.ArtifactID || pageWithCSS.Version != 3 || artifactText(t, f, pageWithCSS.ID, "site/assets/a.css") != "body{color:red}" {
		t.Fatalf("未记录仅样式变化 %+v", style)
	}
	third := run("新增说明并删除原稿", domain.RunSucceeded, func() {
		write("other.md", "另一段")
		if err := os.Remove(filepath.Join(root, "guide.md")); err != nil {
			t.Fatal(err)
		}
		if err := os.Remove(filepath.Join(root, "site/assets/step.js")); err != nil {
			t.Fatal(err)
		}
	})
	if !third["guide.md"].Deleted || third["site/index.html"].Version != 4 {
		t.Fatalf("删除未留痕 %+v", third)
	}
	last := run("重建说明", domain.RunFailed, func() { write("guide.md", "中文说明") })
	if latest := last["guide.md"]; latest.Version != 1 || latest.ArtifactID == first["manual.md"].ArtifactID {
		t.Fatalf("失败前新增文件归属错误 %+v", last)
	}
	if err := os.RemoveAll(filepath.Join(root, "site")); err != nil {
		t.Fatal(err)
	}
	for i, v := range []domain.ArtifactVersion{v1, v2} {
		want := map[string]string{"": page, "site/assets/orders.json": fmt.Sprintf("[%d]", i+1), "site/assets/step.js": "export const inc=1", "site/assets/a.png": "image-v1"}
		for name, body := range want {
			if got := artifactText(t, f, v.ID, name); got != body {
				t.Fatalf("版本 %d %s 内容为 %q", v.Version, name, got)
			}
		}
		for _, name := range []string{"private.json", "site/.env.json", "site/assets/other.json", "site/assets/alias.json", "../private.json", "user.md"} {
			if _, err := f.s.ArtifactContent(f.ctx, f.scope.ProjectID, v.ID, name); !errors.Is(err, domain.NotFound) {
				t.Fatalf("资源越权 %s %v", name, err)
			}
		}
	}
	if got := artifactText(t, f, first["result.bin"].ID, ""); got != "\x00\xff" {
		t.Fatalf("二进制内容 %q", got)
	}
}

func TestArtifactPrivateSlotAndWorkspace(t *testing.T) {
	for _, bound := range []bool{true, false} {
		t.Run(fmt.Sprint(bound), func(t *testing.T) {
			f := collaborationSetup(t, bound)
			owner := f.next(t)
			r := owner.request
			if r.TaskArtifacts == nil || r.TaskArtifacts.WriteDir == "" {
				t.Fatal("没有私有产物空间")
			}
			writeProjectFile(t, r.TaskArtifacts.WriteDir, "sketch.md", "任务材料")
			writeProjectFile(t, r.CWD, "final.md", "正式成果")
			for _, dir := range []string{r.CWD, r.TaskArtifacts.WriteDir} {
				if err := os.Mkdir(filepath.Join(dir, "dist"), 0700); err != nil {
					t.Fatal(err)
				}
			}
			writeProjectFile(t, r.CWD, "dist/index.html", "网页")
			writeProjectFile(t, r.TaskArtifacts.WriteDir, "dist/index.html", "草稿")
			close(owner.release)
			f.waitForSettled(t, owner.identity.TurnID)
			files := artifactsByRun(t, f.fixture, owner.identity.TurnID)
			private, public := files[filepath.Base(r.TaskArtifacts.WriteDir)+"/sketch.md"], files["final.md"]
			if !private.Private || private.Source != "task" || private.TaskID != f.task.ID || public.Private || public.TaskID != f.task.ID || public.MemberID != f.owner.ID {
				t.Fatalf("正式与私有成果未区分 %+v", files)
			}
			draft := files[filepath.Base(r.TaskArtifacts.WriteDir)+"/dist/index.html"]
			site := files["dist/index.html"]
			if !draft.Private || draft.Source != "task" || site.Source == "task" || site.Private || artifactText(t, f.fixture, site.ID, "") != "网页" || artifactText(t, f.fixture, draft.ID, "") != "草稿" {
				t.Fatalf("不同来源的同名构建成果混淆 %+v", files)
			}
			if bound && (public.TreeID == "" || public.Source != "worktree") {
				t.Fatalf("工作树身份缺失 %+v", public)
			}
			writeProjectFile(t, r.TaskArtifacts.WriteDir, "sketch.md", "其他修改")
			if artifactText(t, f.fixture, private.ID, "") != "任务材料" || !strings.Contains(artifactText(t, f.fixture, public.ID, ""), "正式成果") {
				t.Fatal("历史内容发生变化")
			}
		})
	}
}

func TestArtifactFailedWorktreeDoesNotCreateSuccessSeal(t *testing.T) {
	f := newAnswerWorkspace(t, true)
	author := f.next(t)
	writeProjectFile(t, author.request.CWD, "unfinished.txt", "失败前写入")
	author.outcome <- domain.RunFailed
	run := awaitProjectReceipt(t, f.fixture, author.identity.TurnID)
	if run.State != domain.RunFailed || run.Receipt.State != domain.RunFailed {
		t.Fatalf("误判运行状态 %s", run.State)
	}
	v := artifactsByRun(t, f.fixture, author.identity.TurnID)["unfinished.txt"]
	if v.Source != "worktree" || v.TreeID != author.identity.AttemptID || artifactText(t, f.fixture, v.ID, "") != "失败前写入" {
		t.Fatalf("工作树失败时丢失成果 %+v", v)
	}
	if _, err := os.Stat(filepath.Join(f.root, "unfinished.txt")); !os.IsNotExist(err) {
		t.Fatalf("意外写回原目录 %v", err)
	}
}
