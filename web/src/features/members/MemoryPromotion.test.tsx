import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import type { BotMemory, MemoryItem } from "../../api/botMemory";
import { SettingsExit } from "../../shell/settingsExit";
import { holdDialogExit, stubDialogMethods } from "../../test/dialog";
import { BotDocuments } from "./BotDocuments";

const bot = { id: "proof", name: "校对" };
const path = "/api/v1/bots/proof/memory";
const promote = path + "/promotions";
const notice = "已确认一条来自 Bot 记忆的项目经验。";
const item: MemoryItem = { id: "memo", content: "仅供核对的原文", source_revision: "r3", updated_at: "2026-12-26T01:00:00Z", origin: "disk" };
const scope = { project_id: "p", channel_id: "c" };
const fields = { problem: "汇报周期", decision: "每周一\n提交", component: "周报", applicable_version: "v1", conditions: "仅限本月" };
const preview = { base_revision: "r5", id: item.id, bot_id: bot.id, source_revision: item.source_revision,
  project_name: "研究", channel_name: "撰写", preview_id: "preview1", ...scope, ...fields };
const receipt = { id: "exp", ...scope, ...fields, original_message_id: "system",
  memory_source: { bot_id: bot.id, source_memory_id: item.id, source_revision: item.source_revision, system_receipt: true } };
const openLabel = "提升为项目经验";
const dialog = () => within(screen.getByRole("dialog", { name: openLabel }));
const button = (name: string) => dialog().getByRole("button", { name });
const click = (name: string) => fireEvent.click(button(name));
const change = (name: string, value: string) => fireEvent.change(dialog().getByLabelText(name), { target: { value } });
const beforeUnload = () => window.dispatchEvent(new Event("beforeunload", { cancelable: true }));
const failure = (status: number) => Response.json({ error: { message: "请核对最新版本。" } }, { status });

stubDialogMethods();
afterEach(() => {
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
  localStorage.clear();
});

async function open(items: MemoryItem[], reply: (url: string) => Response | Promise<Response>) {
  const disk: BotMemory = { bot_id: bot.id, revision: "r5", items };
  const posts: { path: string; body: unknown; key: string | null }[] = [];
  const leave = vi.fn();
  const guard = { current: null as null | ((action: () => void) => void) };
  vi.stubGlobal("fetch", async (url: string, init: RequestInit) => {
    if (init.method === "POST") {
      posts.push({ path: url, body: JSON.parse(String(init.body)), key: new Headers(init.headers).get("Idempotency-Key") });
      return reply(url);
    }
    if (url === path) return Response.json(disk);
    if (url.startsWith(path + "/candidates?")) return Response.json({ pending_count: 0, items: [] });
    if (url.startsWith("/api/v1/projects")) {
      return Response.json({ items: url.includes("/channels?") ?
        [{ ...scope, id: "c", name: "撰写" }, { ...scope, id: "archived", name: "归档频道", archived_at: "2025-01-01" },
          { ...scope, id: "c2", name: "校对" }, { id: "foreign", project_id: "q", name: "异项目" }] :
        [{ id: "p", name: "研究" }, { id: "q", name: "其他" }, { id: "old", name: "旧项目", archived_at: "2025-01-01" }] });
    }
    const kind = url.endsWith("/memory") ? "memory" : "user";
    return Response.json({ ...item, kind, bot_id: kind === "user" ? undefined : bot.id, revision: "r5", path: kind + ".md" });
  });
  render(<SettingsExit.Provider value={guard}><BotDocuments bot={bot} close={leave} /></SettingsExit.Provider>);
  fireEvent.click(screen.getByRole("tab", { name: "MEMORY.md" }));
  await screen.findByLabelText("MEMORY.md 内容");
  fireEvent.click(screen.getByRole("button", { name: "管理记忆" }));
  const trigger = await screen.findByRole("button", { name: openLabel });
  fireEvent.click(trigger);
  await dialog().findByRole("option", { name: "研究" });
  return { posts, trigger, disk, leave, back: () => act(() => guard.current?.(leave)) };
}

async function fill() {
  if (!dialog().getByLabelText("目标项目").matches(":disabled")) change("目标项目", "p");
  await dialog().findByRole("option", { name: "撰写" });
  if (!dialog().getByLabelText("目标频道").matches(":disabled")) change("目标频道", "c");
  change("问题", " " + fields.problem + " ");
  change("确认的结论", fields.decision);
  change("适用组件", fields.component);
  change("适用版本", fields.applicable_version);
  change("适用或失效条件", fields.conditions);
  await waitFor(() => expect(button("预览提升")).toBeEnabled());
  click("预览提升");
}

it("仅可用条目显示入口，预览只包含修改后的字段，取消、返回设置与输入法退出均不写入", async () => {
  const { trigger, posts, back, leave } = await open([item, { ...item, id: "bad", issue: "conflict" },
    { ...item, id: "expired", issue: "expired" }, { ...item, id: "revoked", revoked: true },
    { ...item, id: "archived", project_id: "old" }, { ...item, id: "off", project_id: "p", channel_id: "archived" }],
  () => Response.json({ ...preview, notice }));
  expect(dialog().getByLabelText("确认的结论")).toHaveValue(item.content);
  for (const name of ["问题", "确认的结论", "适用组件", "适用版本"]) {
    expect(dialog().getByRole("textbox", { name })).toBeRequired();
  }
  expect(dialog().getByRole("textbox", { name: "适用或失效条件" })).not.toBeRequired();
  expect(dialog().getByLabelText("适用或失效条件（选填）")).toHaveAttribute("rows", "2");
  expect(dialog().getByLabelText("确认的结论")).toHaveAttribute("rows", "4");
  expect(button("预览提升")).toBeDisabled();
  expect(beforeUnload()).toBe(true);
  change("目标项目", "p");
  await dialog().findByRole("option", { name: "撰写" });
  expect(dialog().queryByRole("option", { name: /异项目|归档频道|旧项目/ })).toBeNull();
  change("目标频道", "c");
  fireEvent.keyDown(dialog().getByRole("option", { name: "校对" }), { key: "Escape" });
  expect(dialog().getByLabelText("目标频道")).toHaveValue("c");
  change("目标项目", "q");
  expect(dialog().getByLabelText("目标频道")).toHaveValue("");
  change("问题", "保留的草稿");
  fireEvent.keyDown(dialog().getByLabelText("问题"), { key: "Escape", isComposing: true });
  expect(dialog().queryByText("放弃草稿")).toBeNull();
  back();
  expect(leave).not.toHaveBeenCalled();
  expect(button("继续编辑")).toHaveFocus();
  fireEvent.keyDown(button("继续编辑"), { key: "Escape" });
  expect(dialog().getByLabelText("问题")).toHaveValue("保留的草稿");
  expect(beforeUnload()).toBe(false);
  await fill();
  await dialog().findByText(notice);
  expect(button("返回编辑")).toHaveFocus();
  expect(dialog().getByText(item.source_revision)).not.toBeVisible();
  fireEvent.click(dialog().getByText("查看来源与目标标识"));
  for (const value of [bot.id, item.id, item.source_revision, scope.project_id, scope.channel_id]) {
    expect(dialog().getByText(value)).toBeVisible();
  }
  expect(dialog().queryByText(item.content)).toBeNull();
  expect(screen.getByRole("dialog")).toHaveTextContent(/研究.*撰写.*汇报周期.*每周一 提交.*周报.*v1.*仅限本月/);
  click("取消");
  click("放弃草稿");
  expect(screen.queryByRole("dialog", { name: openLabel })).toBeNull();
  expect(trigger).toHaveFocus();
  expect(beforeUnload()).toBe(true);
  expect(posts).toEqual([{ path: promote + "/preview", key: expect.any(String),
    body: { base_revision: "r5", id: item.id, ...scope, ...fields } }]);
});

it("频道记忆只允许原频道，复用真实触发消息，失败后按同一请求和键重试且不写入浏览器存储", async () => {
  const storage = vi.spyOn(Storage.prototype, "setItem");
  const origin = { ...scope, message_id: "original", source: "外部说明", candidate_id: "proposal", member_id: "proof",
    turn_id: "turn", created_at: item.updated_at };
  const response = { ...preview, original_message_id: "original" };
  let attempt = 0;
  const { posts } = await open([{ ...item, ...scope, source: origin }], url => {
    if (url.endsWith("/preview")) return Response.json(response);
    if (++attempt === 1) throw new TypeError();
    return Response.json({ ...receipt, original_message_id: "original",
      memory_source: { ...receipt.memory_source, system_receipt: false } }, { status: 201 });
  });
  expect(dialog().getByLabelText("目标项目")).toBeDisabled();
  expect(dialog().getByLabelText("目标频道")).toBeDisabled();
  expect(dialog().queryByRole("option", { name: "其他" })).toBeNull();
  await fill();
  await dialog().findByText(/复用原始消息/);
  expect(dialog().queryByText(notice)).toBeNull();
  expect(dialog().queryByText(origin.source)).toBeNull();
  click("确认提升");
  await dialog().findByText("重试原请求");
  expect(button("重试原请求")).toHaveFocus();
  expect(beforeUnload()).toBe(false);
  click("取消");
  expect(dialog().getByRole("alert")).toHaveTextContent("退出后无法重试原请求");
  click("继续编辑");
  click("重试原请求");
  await dialog().findByText(/已提升为项目经验/);
  expect(posts).toHaveLength(3);
  expect(posts[1]).toEqual({ path: promote, body: { ...response, confirm: true }, key: expect.any(String) });
  expect(posts[1].key).not.toBe(posts[0].key);
  expect(posts[2]).toEqual(posts[1]);
  expect(JSON.stringify(storage.mock.calls)).not.toContain(fields.problem);
  await waitFor(() => expect(beforeUnload()).toBe(true));
  click("完成");
  expect(screen.queryByRole("dialog", { name: openLabel })).toBeNull();
});

it("磁盘改动让确认失效，核对新版本时保留草稿并收紧范围，删除后不改用同文记忆", async () => {
  const { disk, posts } = await open([{ ...item, project_id: "p" }], () => Response.json({ ...preview, notice,
    base_revision: disk.revision, source_revision: disk.items[0].source_revision }));
  expect(dialog().getByLabelText("目标项目")).toBeDisabled();
  await fill();
  await dialog().findByText(notice);
  disk.revision = "r6";
  disk.items = [{ ...item, ...scope, content: "新版本原文", source_revision: "r6" }];
  fireEvent.focus(window);
  await dialog().findByText(/新版本原文/);
  expect(button("确认提升")).toBeDisabled();
  click("保留草稿并按最新版本编辑");
  expect(dialog().getByLabelText("目标频道")).toBeDisabled();
  expect(dialog().getByLabelText("问题")).toHaveValue(" " + fields.problem + " ");
  expect(dialog().getByLabelText("确认的结论")).toHaveValue(fields.decision);
  await waitFor(() => expect(button("预览提升")).toBeEnabled());
  click("预览提升");
  await dialog().findByText(notice);
  expect(posts[1].body).toMatchObject({ base_revision: "r6", ...fields });
  disk.revision = "r7";
  disk.items = [{ ...disk.items[0], id: "different" }];
  fireEvent.focus(window);
  await dialog().findByText(/原条目已不可用/);
  expect(button("确认提升")).toBeDisabled();
  expect(dialog().queryByText("保留草稿并按最新版本编辑")).toBeNull();
  click("返回编辑");
  expect(dialog().getByLabelText("确认的结论")).toHaveValue(fields.decision);
  expect(button("预览提升")).toBeDisabled();
  expect(posts.map(post => post.path)).toEqual([promote + "/preview", promote + "/preview"]);
});

it("预览失败或确认时目标已变更，保留输入并要求重新预览，迟到的请求不会绕过取消", async () => {
  let attempt = 0;
  let release!: (response: Response) => void;
  const { posts } = await open([item], () => {
    if (++attempt === 1) return failure(503);
    if (attempt === 2) return Response.json({ ...preview, notice });
    if (attempt === 3) return failure(412);
    return new Promise(resolve => { release = resolve; });
  });
  await fill();
  await dialog().findByText(/草稿已保留/);
  expect(dialog().getByLabelText("适用或失效条件")).toHaveValue(fields.conditions);
  click("预览提升");
  await dialog().findByText(notice);
  click("确认提升");
  await dialog().findByText(/请核对最新版本/);
  expect(dialog().queryByText("确认提升")).toBeNull();
  expect(dialog().getByLabelText("问题")).toHaveValue(" " + fields.problem + " ");
  await waitFor(() => expect(button("预览提升")).toBeEnabled());
  click("预览提升");
  click("取消");
  click("继续编辑");
  await act(async () => release(Response.json({ ...preview, notice })));
  expect(dialog().queryByText("确认提升")).toBeNull();
  expect(dialog().getByLabelText("确认的结论")).toHaveValue(fields.decision);
  expect(posts.filter(post => post.path === promote)).toHaveLength(1);
});

it("提升窗口退场中从同一条记忆重开，退出回焦及时且旧回调不清空新草稿", async () => {
  const { trigger, posts } = await open([item], () => Response.json({ ...preview, notice }));
  const first = screen.getByRole("dialog", { name: openLabel });
  const finish = holdDialogExit(first);
  click("取消");
  expect(first).toBeInTheDocument();
  expect(trigger).toHaveFocus();
  fireEvent.click(trigger);
  change("问题", "下一份草稿");
  await act(async () => finish());
  expect(dialog().getByLabelText("问题")).toHaveValue("下一份草稿");
  expect(screen.getAllByRole("dialog")).toHaveLength(1);
  expect(posts).toEqual([]);
});
