import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import type { BotMemory, MemoryAction, MemoryItem } from "../../api/botMemory";
import { SettingsExit } from "../../shell/settingsExit";
import { BotDocuments } from "./BotDocuments";

const bot = { id: "proofreader", name: "校对" };
const root = "/api/v1/bots/" + bot.id;
const path = root + "/memory";
const item: MemoryItem = { id: "m", content: "周报保留周末", origin: "disk", updated_at: "2026-12-26T01:00:00Z", source_revision: "v1" };
const memory: BotMemory = { bot_id: bot.id, revision: "v1", items: [item] };
const failure = (status: number) => Response.json({ error: { message: "请核对磁盘版本。" } }, { status });
const button = (name: string) => screen.getByRole("button", { name });
const click = (name: string) => fireEvent.click(button(name));
const change = (label: string, value: string) => fireEvent.change(screen.getByLabelText(label), { target: { value } });
const select = (name: string) => fireEvent.click(screen.getByRole("tab", { name }));
const beforeUnload = () => window.dispatchEvent(new Event("beforeunload", { cancelable: true }));

async function open(handle: (init: RequestInit) => Response | Promise<Response>, raw = () => memory,
  catalog?: (url: string) => Response | Promise<Response>) {
  const leave = vi.fn();
  const guard = { current: null as null | ((leave: () => void) => void) };
  vi.stubGlobal("fetch", async (url: string, init: RequestInit) => {
    if (url === path || url === path + "/actions") return handle(init);
    if (url.startsWith(path + "/candidates?")) return Response.json({ items: [], pending_count: 0 });
    if (url.startsWith("/api/v1/projects")) {
      if (catalog) return catalog(url);
      return Response.json({ items: url.includes("/channels?") ?
        [{ id: "c", project_id: "p", name: "写作" }, { id: "bad", project_id: "q", name: "异项目频道" },
          { id: "old", project_id: "p", name: "旧频道", archived_at: "2025-01-01" }] :
        [{ id: "p", name: "产品" }, { id: "q", name: "运营" }, { id: "old", name: "旧项目", archived_at: "2025-01-01" }] });
    }
    const kind = url.slice((root + "/documents/").length);
    const { revision, items } = raw();
    return Response.json({ ...item, kind, bot_id: kind === "user" ? undefined : bot.id,
      path: "/本机/" + kind + ".md", revision, content: items.map(entry => entry.content).join("\n") });
  });
  render(<SettingsExit.Provider value={guard}><BotDocuments bot={bot} close={leave} /></SettingsExit.Provider>);
  select("记忆");
  await screen.findByLabelText("MEMORY.md 内容");
  await act(async () => { click("管理记忆"); });
  return { leave, exit: () => act(() => guard.current?.(leave)) };
}

afterEach(() => {
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
  localStorage.clear();
});

it("手写记忆按项目和频道限制，保存前显示变更，保留来源与到期时间，回到原文读取最新文件", async () => {
  const writes: MemoryAction[] = [];
  let disk = memory;
  await open(init => {
    if (init.method === "POST") {
      const body = JSON.parse(String(init.body));
      writes.push(body);
      disk = { ...memory, revision: "v2", can_undo: true,
        items: [{ ...item, ...body, issue: "expired", origin: "editor", source_revision: "v2" }] };
    }
    return Response.json(disk);
  }, () => disk);
  const row = await screen.findByRole("article", { name: "记忆 1" });
  expect(row).toHaveTextContent("此 Bot 跨频道");
  expect(row).not.toHaveTextContent("长期有效");
  expect(row).toHaveTextContent(/磁盘编辑.*来源版本\s*v1/);
  click("编辑记忆");
  expect(screen.getByLabelText("记忆内容")).toHaveFocus();
  expect(screen.getByLabelText("适用频道")).toBeDisabled();
  await screen.findByRole("option", { name: "产品" });
  expect(screen.queryByRole("option", { name: "旧项目" })).toBeNull();
  change("适用项目", "p");
  await screen.findByRole("option", { name: "写作" });
  expect(screen.queryByRole("option", { name: "异项目频道" })).toBeNull();
  expect(screen.queryByRole("option", { name: "旧频道" })).toBeNull();
  change("适用频道", "c");
  change("到期时间", "2024-01-01T12:30");
  change("记忆内容", "  保留缩进  \n和空格  ");
  click("保存记忆");
  expect(writes).toEqual([]);
  expect(screen.getByLabelText("到期时间")).toBeDisabled();
  expect(screen.getByRole("alert")).toHaveTextContent(/此 Bot 跨频道.*项目 产品.*频道 写作/);
  click("确认保存");
  const saved = await screen.findByRole("article", { name: "记忆 1" });
  expect(saved).toHaveTextContent("已过期");
  expect(saved).toHaveTextContent("项目 产品 频道 写作");
  expect(writes).toEqual([{ action: "save", id: "m", base_revision: "v1", content: "  保留缩进  \n和空格  ",
    project_id: "p", channel_id: "c", expires_at: new Date("2024-01-01T12:30").toISOString() }]);
  click("编辑原文");
  expect(await screen.findByLabelText("MEMORY.md 内容")).toHaveValue("  保留缩进  \n和空格  ");
  change("MEMORY.md 内容", "原文草稿");
  expect(button("管理记忆")).toBeDisabled();
});

it("到期时间未通过原生校验时禁止保存，清除期限后回焦并恢复长期有效", async () => {
  await open(() => Response.json(memory));
  await screen.findByRole("article", { name: "记忆 1" });
  click("编辑记忆");
  const expiry = screen.getByLabelText("到期时间") as HTMLInputElement;
  expect(expiry).toHaveAttribute("type", "datetime-local");
  await waitFor(() => expect(button("保存记忆")).toBeEnabled());
  expiry.setCustomValidity("时间无效");
  change("到期时间", "2030-05-06T08:30");
  expect(expiry).toHaveAttribute("aria-invalid", "true");
  expect(screen.getByRole("alert")).toHaveTextContent("请填写有效的本地日期和时间");
  expect(button("保存记忆")).toBeDisabled();
  expiry.setCustomValidity("");
  click("清除期限");
  expect(expiry).toHaveFocus();
  expect(expiry).toHaveValue("");
  expect(expiry).toBeValid();
  expect(screen.queryByRole("alert")).toBeNull();
  expect(button("保存记忆")).toBeEnabled();
});

it("记忆草稿和未确认请求跨标签保留，设置退出与刷新有保护，原样重试且不写浏览器日志", async () => {
  const writes: RequestInit[] = [];
  const storage = vi.spyOn(Storage.prototype, "setItem");
  let disk: BotMemory = { ...memory, items: [] };
  const { exit, leave } = await open(init => {
    if (init.method === "GET") return Response.json(disk);
    writes.push(init);
    if (writes.length === 1) throw new TypeError();
    const saved: BotMemory = { ...memory, revision: "v2",
      items: [{ ...item, content: "个人经历", origin: "editor", source_revision: "v2" }] };
    if (writes.length === 2) return Response.json({ ...saved, bot_id: "other" });
    disk = saved;
    return Response.json(disk);
  });
  await screen.findByText(/暂无记忆/);
  click("新增记忆");
  change("记忆内容", "个人经历");
  expect(beforeUnload()).toBe(false);
  fireEvent.keyDown(screen.getByLabelText("记忆内容"), { key: "Escape", isComposing: true });
  expect(screen.queryByText("放弃草稿")).toBeNull();
  exit();
  expect(leave).not.toHaveBeenCalled();
  expect(button("继续编辑")).toHaveFocus();
  click("继续编辑");
  await waitFor(() => expect(screen.getByLabelText("记忆内容")).toHaveFocus());
  await waitFor(() => expect(button("保存记忆")).toBeEnabled());
  click("保存记忆");
  await screen.findByText("重试原请求");
  expect(button("重试原请求")).toHaveFocus();
  expect(screen.getByLabelText("记忆内容")).toBeDisabled();
  expect(button("编辑原文")).toBeDisabled();
  select("角色设定");
  await screen.findByLabelText("SOUL.md 内容");
  click("返回 Bot 列表");
  expect(screen.getByRole("alert")).toHaveTextContent(/记忆条目.*尚未确认/);
  click("继续编辑");
  select("记忆");
  expect(screen.getByLabelText("记忆内容")).toHaveValue("个人经历");
  expect(beforeUnload()).toBe(false);
  click("重试原请求");
  await screen.findByText(/记忆回执与原请求不符/);
  await act(async () => { click("重试原请求"); });
  await screen.findByText("记忆已保存");
  expect(button("新增记忆")).toHaveFocus();
  expect(writes).toHaveLength(3);
  const keys = writes.map(write => new Headers(write.headers).get("Idempotency-Key"));
  expect(keys[0]).toBeTruthy();
  expect(new Set(keys).size).toBe(1);
  expect(writes.map(write => JSON.parse(String(write.body))))
    .toEqual(Array(3).fill({ base_revision: "v1", action: "save", content: "个人经历" }));
  expect(JSON.stringify(storage.mock.calls)).not.toContain("个人经历");
  expect(beforeUnload()).toBe(true);
});

it("外部更新使保存确认失效，核对最新原文后按最新版本和原草稿解除冲突", async () => {
  let disk = memory;
  const writes: MemoryAction[] = [];
  await open(init => {
    if (init.method === "POST") {
      const body = JSON.parse(String(init.body));
      writes.push(body);
      disk = { ...memory, revision: "v3", items: [{ ...item, ...body, origin: "editor", source_revision: "v3" }] };
    }
    return Response.json(disk);
  });
  await screen.findByText("编辑记忆");
  click("编辑记忆");
  change("记忆内容", "只写工作日");
  click("保存记忆");
  expect(button("继续编辑")).toHaveFocus();
  disk = { ...memory, revision: "v2", items: [{ ...item, content: "外部修订", issue: "conflict" }] };
  fireEvent.focus(window);
  await screen.findByText(/文档已变更，草稿已保留/);
  expect(screen.queryByText("确认保存")).toBeNull();
  click("继续编辑");
  expect(screen.getByLabelText("记忆内容")).toHaveValue("只写工作日");
  expect(button("保存记忆")).toBeDisabled();
  expect(writes).toEqual([]);
  expect(screen.getByText("外部修订")).toBeVisible();
  expect(button("保存记忆")).toHaveAccessibleDescription("文档已变更，请先核对。");
  click("查看最新内容");
  expect(screen.getByText(/文档已变更，草稿已保留/)).toHaveFocus();
  expect(screen.getByLabelText("记忆内容")).toHaveValue("只写工作日");
  expect(writes).toEqual([]);
  click("保留草稿并按最新版本编辑");
  expect(screen.queryByText("查看最新内容")).toBeNull();
  expect(screen.getByLabelText("记忆内容")).toHaveFocus();
  click("保存记忆");
  click("确认保存");
  await screen.findByText("记忆已核对");
  expect(writes).toEqual([{ base_revision: "v2", action: "resolve", id: "m", content: "只写工作日" }]);
  expect(button("编辑记忆")).toHaveFocus();
});

it.each([409, 412])("写入 %i 后重新读取失败不丢草稿，重新读取后可放弃草稿，再核对变更条目", async status => {
  let attempted = false;
  let offline = true;
  const latest = { ...memory, revision: "v2", items: [{ ...item, id: "n", content: "另一来源", issue: "conflict" }] };
  await open(init => {
    if (init.method === "POST") {
      attempted = true;
      return failure(status);
    }
    return !attempted ? Response.json(memory) : offline ? failure(503) : Response.json(latest);
  });
  await screen.findByText("编辑记忆");
  click("编辑记忆");
  change("记忆内容", "草稿内容");
  click("保存记忆");
  click("确认保存");
  await screen.findByText(/记忆读取失败，请核对磁盘版本/);
  expect(screen.getByLabelText("记忆内容")).toHaveValue("草稿内容");
  expect(button("保存记忆")).toBeDisabled();
  offline = false;
  click("重新读取记忆");
  await screen.findByText(/找不到原条目/);
  expect(button("保存记忆")).toBeDisabled();
  fireEvent.keyDown(screen.getByLabelText("记忆内容"), { key: "Escape" });
  expect(button("继续编辑")).toHaveFocus();
  fireEvent.keyDown(button("继续编辑"), { key: "Escape" });
  expect(screen.getByLabelText("记忆内容")).toHaveFocus();
  click("取消编辑");
  click("放弃草稿");
  expect(button("新增记忆")).toHaveFocus();
  click("核对记忆");
  expect(screen.getByLabelText("记忆内容")).toHaveValue("另一来源");
});

it("删除和撤销需要核对，等待结果期间禁止重复写入，撤销恢复期限和范围", async () => {
  const original: BotMemory = { ...memory,
    items: [{ ...item, expires_at: "2022-02-02T08:00:00Z", project_id: "p", channel_id: "c", issue: "expired" }] };
  let disk = original;
  const writes: MemoryAction[] = [];
  let resolveDelete: (reply: Response) => void;
  const deleting = new Promise<Response>(resolve => { resolveDelete = resolve; });
  await open(init => {
    if (init.method === "GET") return Response.json(disk);
    const body = JSON.parse(String(init.body));
    writes.push(body);
    if (body.action === "remove") return deleting;
    disk = { ...original, revision: "v3" };
    return Response.json(disk);
  });
  await screen.findByText("项目 产品 频道 写作");
  click("删除记忆");
  expect(screen.getByRole("alert")).toHaveTextContent(/频道 写作.*周报保留周末/);
  expect(button("取消")).toHaveFocus();
  fireEvent.keyDown(button("取消"), { key: "Escape" });
  expect(button("删除记忆")).toHaveFocus();
  expect(writes).toEqual([]);
  click("删除记忆");
  click("确认删除");
  expect(button("返回 Bot 列表")).toBeDisabled();
  expect(beforeUnload()).toBe(false);
  disk = { ...memory, revision: "v2", items: [], can_undo: true };
  await act(async () => { resolveDelete(Response.json(disk)); });
  expect(writes).toEqual([{ base_revision: "v1", action: "remove", id: "m" }]);
  click("撤销上次操作");
  expect(screen.getByRole("alert")).toHaveTextContent(/v2.*适用范围、期限和来源/);
  click("确认撤销");
  const restored = await screen.findByRole("article");
  expect(within(restored).getByText("已过期")).toBeVisible();
  expect(restored).toHaveTextContent("项目 产品 频道 写作");
  expect(writes[1]).toEqual({ base_revision: "v2", action: "undo" });
});

it("整份文档冲突和读取失败都不会当作空列表，也不能从条目覆盖原文", async () => {
  let offline = true;
  await open(() => offline ? failure(503) : Response.json({ ...memory, conflict: true, can_undo: true }));
  await screen.findByText("重新读取记忆");
  expect(screen.queryByText(/暂无记忆/)).toBeNull();
  offline = false;
  click("重新读取记忆");
  await screen.findByText(/MEMORY.md 有冲突/);
  for (const label of ["编辑记忆", "新增记忆", "撤销上次操作", "删除记忆"]) expect(button(label)).toBeDisabled();
  click("编辑原文");
  expect(await screen.findByLabelText("MEMORY.md 内容")).toHaveValue(item.content);
});

it("项目读取失败不能扩大范围，目录重试后区分重名项目，项目变更清空原频道", async () => {
  let offline = true;
  const disk = { ...memory, items: [{ ...item, project_id: "p", channel_id: "c" }] };
  await open(() => Response.json(disk), () => disk, url => {
    if (offline) return failure(503);
    if (url.includes("/channels?")) return Response.json({ items: url.includes("/p/") ?
      [{ id: "c", project_id: "p", name: "写作" }] : [] });
    return Response.json({ items: [{ id: "p", name: "产品" }, { id: "q", name: "产品" }] });
  });
  await screen.findByText("重新读取范围");
  click("编辑记忆");
  expect(button("保存记忆")).toBeDisabled();
  expect(screen.getByLabelText("适用项目")).toHaveValue("p");
  expect(screen.getByLabelText("适用频道")).toHaveValue("c");
  offline = false;
  click("重新读取范围");
  await screen.findByRole("option", { name: "产品（q）" });
  await screen.findByRole("option", { name: "写作" });
  change("适用项目", "q");
  await waitFor(() => expect(screen.getByLabelText("适用频道")).toBeEnabled());
  expect(screen.getByLabelText("适用频道")).toHaveValue("");
  expect(screen.queryByRole("option", { name: "写作" })).toBeNull();
  click("保存记忆");
  expect(screen.getByRole("alert")).toHaveTextContent(/产品（p）.*频道 写作.*产品（q）/);
});

it("一个项目的频道不可用时保留受限范围，允许修复其他项目的过期条目", async () => {
  let disk: BotMemory = { ...memory, items: [
    { ...item, project_id: "q", channel_id: "failed" },
    { ...item, id: "n", project_id: "p", channel_id: "c", issue: "expired", expires_at: "2020-03-01T00:00:00Z" },
  ] };
  const writes: MemoryAction[] = [];
  await open(init => {
    if (init.method === "POST") {
      const body = JSON.parse(String(init.body));
      writes.push(body);
      disk = { ...memory, revision: "v2", items: [disk.items[0], { ...item, ...body, origin: "editor", source_revision: "v2" }] };
    }
    return Response.json(disk);
  }, () => disk, url => url.includes("/q/") ? failure(503) :
    Response.json({ items: url.includes("/p/") ? [{ id: "c", name: "写作", project_id: "p" }] :
      [{ id: "p", name: "产品" }, { id: "q", name: "运营" }] }));
  await screen.findByText("重新读取范围");
  fireEvent.click(within(screen.getByRole("article", { name: "记忆 1" })).getByText("编辑记忆"));
  expect(screen.getByLabelText("适用项目")).toBeEnabled();
  expect(screen.getByLabelText("适用频道")).toHaveValue("failed");
  expect(button("保存记忆")).toBeDisabled();
  click("取消编辑");
  fireEvent.click(within(screen.getByRole("article", { name: "记忆 2" })).getByText("编辑记忆"));
  expect(screen.getByLabelText("适用频道")).toHaveValue("c");
  click("清除期限");
  expect(screen.getByLabelText("到期时间")).toHaveFocus();
  click("保存记忆");
  expect(screen.getByRole("alert")).toHaveTextContent(/到期.*长期有效/);
  click("确认保存");
  await screen.findByText("记忆已保存");
  expect(writes).toEqual([{ action: "save", base_revision: "v1", id: "n", content: item.content, project_id: "p", channel_id: "c" }]);
});

it("原文待确认时禁止切换，重试成功后重新读取条目，丢弃迟到的旧读取", async () => {
  let disk = memory, writes = 0;
  let finish: (response: Response) => void;
  const delayed = new Promise<Response>(resolve => { finish = resolve; });
  const raw = { kind: "memory", path: "/本机/memory.md", bot_id: bot.id };
  vi.stubGlobal("fetch", async (url: string, init: RequestInit) => {
    if (url === path) return Response.json(disk);
    if (url.startsWith(path + "/candidates?")) return Response.json({ items: [], pending_count: 0 });
    if (init.method === "PUT") {
      if (++writes === 1) throw new TypeError();
      disk = { ...memory, revision: "v2", items: [{ ...item, origin: "editor", source_revision: "v2", content: "修改后的偏好" }] };
    }
    if (url.endsWith("/user")) return delayed;
    if (url.startsWith("/api/v1/projects")) return Response.json({ items: [] });
    return Response.json({ ...raw, revision: disk.revision, ...disk.items[0] });
  });
  render(<BotDocuments bot={bot} close={vi.fn()} />);
  select("记忆");
  await screen.findByLabelText("MEMORY.md 内容");
  change("MEMORY.md 内容", "修改后的偏好");
  click("保存文档");
  await screen.findByText("重试原请求");
  expect(button("管理记忆")).toBeDisabled();
  click("重试原请求");
  await screen.findByText("文档已保存");
  click("管理记忆");
  const row = await screen.findByRole("article");
  await act(async () => { finish(failure(503)); });
  expect(row).toHaveTextContent(/修改后的偏好.*来源版本\s*v2/);
  expect(screen.queryByRole("alert")).toBeNull();
});

it("新增记忆时不重复提交，迟到的旧列表不能覆盖保存回执，同版本到期时更新状态", async () => {
  const writes: MemoryAction[] = [];
  let finishRead: (reply: Response) => void;
  let finishSave: (reply: Response) => void;
  const delayed = new Promise<Response>(resolve => { finishRead = resolve; });
  const receipt = new Promise<Response>(resolve => { finishSave = resolve; });
  const saved: MemoryItem = { ...item, content: "回顾日期", origin: "editor", source_revision: "v2", expires_at: "2030-01-01T00:00:00Z" };
  let next: Response | Promise<Response> = Response.json({ ...memory, items: [] });
  await open(init => {
    if (init.method === "GET") return next;
    writes.push(JSON.parse(String(init.body)));
    return receipt;
  });
  await screen.findByText(/暂无记忆/);
  next = delayed;
  fireEvent.focus(window);
  click("新增记忆");
  change("记忆内容", saved.content);
  const date = new Date(saved.expires_at!);
  change("到期时间", new Date(date.getTime() - date.getTimezoneOffset() * 60000).toISOString().slice(0, 16));
  click("保存记忆");
  click("保存记忆");
  expect(writes).toHaveLength(1);
  expect(button("保存记忆")).toBeDisabled();
  expect(beforeUnload()).toBe(false);
  const updated = { ...memory, revision: "v2", items: [saved] };
  await act(async () => { finishSave(Response.json(updated)); });
  await act(async () => { finishRead(Response.json(memory)); });
  expect(screen.getByRole("article")).toHaveTextContent("回顾日期");
  expect(button("新增记忆")).toHaveFocus();
  expect(screen.queryByText("已过期")).toBeNull();
  next = Response.json({ ...updated, items: [{ ...saved, issue: "expired" }] });
  fireEvent.focus(window);
  await screen.findByText("已过期");
});

const approved = { ...item, project_id: "p", channel_id: "c", source: {
  candidate_id: "proposal", project_id: "p", channel_id: "c", member_id: "writer", turn_id: "turn",
  source: "首次核对的出处", created_at: item.updated_at,
} };
const batch: BotMemory = { ...memory, items: [
  { ...item, id: "old", content: "旧格式", issue: "expired", expires_at: "2020-03-01T00:00:00Z" },
  approved, { ...approved, id: "copy", source: { ...approved.source, candidate_id: "other", source: "另一条独立出处" } },
  { ...approved, id: "more", source: undefined },
], organization: [{ id: "old", reason: "expired" }, { id: "copy", reason: "duplicate", keep_id: "m" },
  { id: "more", reason: "duplicate", keep_id: "m" }] };
const checkbox = (name: string) => screen.getByRole("checkbox", { name: "移出" + name });

it("整理预览列出双方来源，只预选重复项，可取消、部分整理并整批撤销", async () => {
  let disk = batch;
  const writes: MemoryAction[] = [];
  await previewBatch(init => {
    if (init.method === "POST") {
      writes.push(JSON.parse(String(init.body)));
      disk = writes.length === 1 ? { ...batch, revision: "v2", can_undo: true, items: [approved, batch.items[3]],
        organization: [{ id: "more", reason: "duplicate", keep_id: "m" }] } : { ...batch, revision: "v3" };
    }
    return Response.json(disk);
  });
  expect(button("取消整理")).toHaveFocus();
  expect(button("编辑原文")).toBeDisabled();
  expect(checkbox("重复记忆 3")).toBeChecked();
  expect(checkbox("重复记忆 4")).toBeChecked();
  expect(checkbox("过期记忆 1")).not.toBeChecked();
  const copy = screen.getByRole("article", { name: "重复记忆 3" });
  expect(copy).toHaveTextContent("保留记忆 2");
  for (const source of within(copy).getAllByText("查看来源")) fireEvent.click(source);
  expect(within(copy).getByText("首次核对的出处")).toBeVisible();
  expect(within(copy).getByText("另一条独立出处")).toBeVisible();
  expect(copy).toHaveTextContent("项目 产品 频道 写作");
  expect(screen.getByRole("region", { name: "整理预览" })).toHaveTextContent("审核记录");
  fireEvent.click(checkbox("重复记忆 3"));
  fireEvent.click(checkbox("重复记忆 4"));
  expect(button("确认整理")).toBeDisabled();
  fireEvent.keyDown(checkbox("重复记忆 3"), { key: "Escape" });
  expect(button("整理记忆")).toHaveFocus();
  click("整理记忆");
  fireEvent.click(checkbox("重复记忆 4"));
  fireEvent.click(checkbox("过期记忆 1"));
  select("角色设定");
  await screen.findByLabelText("SOUL.md 内容");
  select("记忆");
  expect(checkbox("重复记忆 4")).not.toBeChecked();
  expect(checkbox("过期记忆 1")).toBeChecked();
  expect(writes).toEqual([]);
  await waitFor(() => expect(button("确认整理")).toBeEnabled());
  click("确认整理");
  await screen.findByText("已整理 2 条记忆，可撤销上次操作。");
  expect(button("撤销上次操作")).toHaveFocus();
  expect(writes).toEqual([{ base_revision: "v1", action: "organize", selections: [
    { id: "old", reason: "expired" }, { id: "copy", reason: "duplicate", keep_id: "m" },
  ] }]);
  expect(screen.getAllByRole("article")).toHaveLength(2);
  click("撤销上次操作");
  click("确认撤销");
  await screen.findByText("已撤销上次操作");
  expect(screen.getAllByRole("article")).toHaveLength(4);
  expect(writes[1]).toEqual({ base_revision: "v2", action: "undo" });
});

async function previewBatch(handle: (init: RequestInit) => Response | Promise<Response>) {
  await open(handle);
  await waitFor(() => expect(button("整理记忆")).toBeEnabled());
  click("整理记忆");
}

it("同版本到期使旧整理预览失效，旧选择仅供核对，重新预览的过期项都要手动勾选", async () => {
  const timed = batch.items.map(entry => ({ ...entry, expires_at: entry.expires_at ?? "2030-01-01T10:00:00Z" }));
  let disk: BotMemory = { ...batch, items: timed };
  const writes: RequestInit[] = [];
  await previewBatch(init => {
    if (init.method === "POST") writes.push(init);
    return Response.json(disk);
  });
  fireEvent.click(checkbox("重复记忆 3"));
  disk = { ...batch, items: timed.map(entry => ({ ...entry, issue: "expired" })),
    organization: timed.map(({ id }) => ({ id, reason: "expired" })) };
  fireEvent.focus(window);
  await screen.findByText(/已保留原选择/);
  expect(checkbox("重复记忆 3")).not.toBeChecked();
  expect(checkbox("重复记忆 4")).toBeChecked();
  expect(checkbox("重复记忆 4")).toBeDisabled();
  expect(button("确认整理")).toBeDisabled();
  click("确认整理");
  click("取消整理");
  click("整理记忆");
  expect(screen.getAllByRole("checkbox", { name: /移出过期记忆/, checked: false })).toHaveLength(4);
  expect(button("确认整理")).toBeDisabled();
  expect(writes).toEqual([]);
});

it("网络恢复后继续整理选择，同版本建议撤回时不能提交，也不会覆盖其他文档草稿", async () => {
  let disk = batch;
  let offline = false;
  await previewBatch(() => offline ? failure(503) : Response.json(disk));
  fireEvent.click(checkbox("过期记忆 1"));
  offline = true;
  fireEvent.focus(window);
  await screen.findByText("重新读取记忆");
  expect(button("确认整理")).toBeDisabled();
  offline = false;
  click("重新读取记忆");
  await waitFor(() => expect(button("确认整理")).toBeEnabled());
  expect(checkbox("过期记忆 1")).toBeChecked();
  select("角色设定");
  await screen.findByLabelText("SOUL.md 内容");
  change("SOUL.md 内容", "仍在编辑的角色");
  disk = { ...batch, organization: undefined };
  select("记忆");
  await screen.findByText(/已保留原选择/);
  expect(button("确认整理")).toBeDisabled();
  expect(checkbox("过期记忆 1")).toBeChecked();
  click("取消整理");
  expect(screen.queryByRole("button", { name: "整理记忆" })).toBeNull();
  expect(button("新增记忆")).toHaveFocus();
  select("角色设定");
  expect(screen.getByLabelText("SOUL.md 内容")).toHaveValue("仍在编辑的角色");
});

it.each([409, 412])("服务拒绝旧整理预览 %i 后保留原勾选，必须重新预览", async status => {
  const writes: RequestInit[] = [];
  await previewBatch(init => {
    if (init.method === "GET") return Response.json(status === 412 && writes.length ? { ...batch, revision: "v2" } : batch);
    writes.push(init);
    return failure(status);
  });
  fireEvent.click(checkbox("重复记忆 4"));
  click("确认整理");
  await screen.findByText(/已保留原选择/);
  expect(button("取消整理")).toHaveFocus();
  expect(checkbox("重复记忆 3")).toBeChecked();
  expect(checkbox("重复记忆 4")).not.toBeChecked();
  expect(button("确认整理")).toBeDisabled();
  click("确认整理");
  expect(writes).toHaveLength(1);
});

it("断线或整理回执丢失来源时原样重试，不在浏览器记录选择和出处", async () => {
  const writes: RequestInit[] = [];
  const storage = vi.spyOn(Storage.prototype, "setItem");
  const saved: BotMemory = { ...batch, revision: "v2", can_undo: true, items: [batch.items[0], approved],
    organization: [{ id: "old", reason: "expired" }] };
  await previewBatch(init => {
    if (init.method === "GET") return Response.json(writes.length ? saved : batch);
    writes.push(init);
    if (writes.length === 1) throw new TypeError();
    if (writes.length === 2) return Response.json({ ...saved, items: [batch.items[0], { ...approved, source: undefined }] });
    return Response.json(saved);
  });
  click("确认整理");
  await screen.findByText("重试原请求");
  expect(button("重试原请求")).toHaveFocus();
  expect(checkbox("重复记忆 3")).toBeDisabled();
  expect(button("编辑原文")).toBeDisabled();
  expect(beforeUnload()).toBe(false);
  expect(screen.queryByText("确认整理")).toBeNull();
  click("重试原请求");
  await screen.findByText(/记忆回执与原请求不符/);
  expect(checkbox("重复记忆 3")).toBeChecked();
  click("重试原请求");
  await screen.findByText("已整理 2 条记忆，可撤销上次操作。");
  expect(button("撤销上次操作")).toHaveFocus();
  expect(beforeUnload()).toBe(true);
  const keys = writes.map(write => new Headers(write.headers).get("Idempotency-Key"));
  expect(keys[0]).toBeTruthy();
  expect(new Set(keys).size).toBe(1);
  expect(writes.map(write => JSON.parse(String(write.body)))).toEqual(Array(3).fill({
    action: "organize", base_revision: "v1", selections: [
      { id: "copy", reason: "duplicate", keep_id: "m" }, { id: "more", reason: "duplicate", keep_id: "m" },
    ],
  }));
  expect(storage).not.toHaveBeenCalled();
});

it("长记忆按原文编号翻页，编辑后回到原条目，跨页整理保留全部勾选并按原序提交", async () => {
  const copies = Array.from({ length: 51 }, (_, index) => ({ ...item, id: "copy-" + (index + 1) }));
  const duplicates = copies.map(({ id }) => ({ id, reason: "duplicate" as const, keep_id: item.id }));
  const expired = { id: "old", reason: "expired" as const };
  const disk = { ...memory, items: [item, ...copies, batch.items[0]], organization: [...duplicates, expired] };
  const saved: BotMemory = { ...memory, revision: "v2", can_undo: true,
    items: [item, copies[1]], organization: [duplicates[1]] };
  const writes: MemoryAction[] = [];
  await open(init => {
    if (init.method === "GET") return Response.json(writes.length ? saved : disk);
    writes.push(JSON.parse(String(init.body)));
    return Response.json(saved);
  });
  const next = await screen.findByText("下一页");
  expect(screen.getAllByRole("article")).toHaveLength(50);
  expect(screen.getByText("上一页")).toBeDisabled();
  fireEvent.click(next);
  expect(screen.getByText("第 2 / 2 页，共 53 条")).toHaveFocus();
  expect(next).toBeDisabled();
  const edit = () => within(screen.getByRole("article", { name: "记忆 52" })).getByText("编辑记忆");
  fireEvent.click(edit());
  expect(screen.getByLabelText("记忆内容")).toHaveFocus();
  click("取消编辑");
  expect(edit()).toHaveFocus();
  click("整理记忆");
  expect(screen.getByText("第 1 / 2 页，共 52 条")).toBeVisible();
  expect(screen.getByText("已选 51 条")).toBeVisible();
  fireEvent.click(checkbox("重复记忆 3"));
  fireEvent.click(screen.getByText("下一页"));
  expect(checkbox("重复记忆 52")).toBeChecked();
  expect(screen.getByText("保留记忆 1")).toBeVisible();
  expect(checkbox("过期记忆 53")).not.toBeChecked();
  fireEvent.click(checkbox("过期记忆 53"));
  fireEvent.click(screen.getByText("上一页"));
  expect(checkbox("重复记忆 3")).not.toBeChecked();
  expect(screen.getByText("已选 51 条")).toBeVisible();
  expect(writes).toEqual([]);
  click("确认整理");
  await screen.findByText("已整理 51 条记忆，可撤销上次操作。");
  expect(writes).toEqual([{ action: "organize", base_revision: "v1",
    selections: [duplicates[0], ...duplicates.slice(2), expired] }]);
  expect(button("撤销上次操作")).toHaveFocus();
  expect(screen.queryByText("下一页")).toBeNull();
  expect(screen.getAllByRole("article")).toHaveLength(2);
});

it("跨页搜索只匹配记忆正文，保留原编号、适用范围、编辑回焦和删除确认", async () => {
  const writes: RequestInit[] = [];
  const items = [
    ...Array.from({ length: 50 }, (_, index) => ({ ...item, id: String(index), content: "例行核对" })),
    { ...item, id: "last", content: "Weekly 核对", project_id: "p", channel_id: "c" },
  ];
  const storage = vi.spyOn(Storage.prototype, "setItem");
  await open(init => {
    if (init.method !== "GET") writes.push(init);
    return Response.json({ ...memory, items });
  }, () => ({ ...memory, items }));
  const search = await screen.findByRole("searchbox", { name: "搜索记忆" });
  expect(screen.queryByRole("switch", { name: "暂停记忆" })).toBeNull();
  expect(screen.queryByText("Weekly 核对")).toBeNull();
  fireEvent.change(search, { target: { value: " weekly " } });
  const last = screen.getByRole("article", { name: "记忆 51" });
  await within(last).findByText("项目 产品 频道 写作");
  expect(screen.getByText("匹配 1 条，共 51 条")).toBeVisible();
  expect(screen.queryByText("下一页")).toBeNull();
  click("编辑记忆");
  expect(screen.getByLabelText("记忆内容")).toHaveValue("Weekly 核对");
  click("取消编辑");
  expect(button("编辑记忆")).toHaveFocus();
  expect(screen.getByRole("searchbox")).toHaveValue(" weekly ");
  click("删除记忆");
  expect(screen.getByRole("alert")).toHaveTextContent(/项目 产品.*频道 写作.*Weekly 核对/);
  click("取消");
  expect(button("删除记忆")).toHaveFocus();
  change("搜索记忆", "写作");
  expect(screen.getByText("未找到匹配的记忆")).toBeVisible();
  expect(screen.queryByRole("article")).toBeNull();
  change("搜索记忆", "");
  fireEvent.click(screen.getByText("下一页"));
  expect(screen.getByText("Weekly 核对")).toBeVisible();
  change("搜索记忆", "核对");
  expect(screen.getByText("第 1 / 2 页，共 51 条")).toBeVisible();
  expect(screen.getByRole("article", { name: "记忆 1" })).toHaveTextContent("例行核对");
  expect(writes).toEqual([]);
  expect(JSON.stringify(storage.mock.calls)).not.toContain("weekly");
});

it("保密条目只能用于私聊，解除保密时须明确确认范围", async () => {
  const writes: MemoryAction[] = [];
  const privateMemory = { ...memory, items: [{ ...item, private: true }] };
  await open(init => {
    if (init.method !== "POST") return Response.json(privateMemory);
    writes.push(JSON.parse(String(init.body)));
    return Response.json({ ...memory, revision: "v2", items: [{ ...item, origin: "editor", source_revision: "v2" }] });
  }, () => privateMemory);
  const row = await screen.findByRole("article", { name: "记忆 1" });
  expect(row).toHaveTextContent("仅限私聊");
  expect(within(row).queryByRole("button", { name: "提升为项目经验" })).not.toBeInTheDocument();
  click("编辑记忆");
  const toggle = screen.getByRole("switch", { name: "保密，仅供此 Bot 私聊参考" });
  expect(toggle).toBeChecked();
  fireEvent.click(toggle);
  click("保存记忆");
  expect(screen.getByRole("alert")).toHaveTextContent("解除保密后");
  click("确认保存");
  await waitFor(() => expect(writes).toEqual([{ action: "save", id: "m", private: false, base_revision: "v1", content: item.content }]));
});
