import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import { pendingWrites } from "../../api/client";
import { Bots } from "./Bots";

const bot = { id: "proofreader", name: "校对", role: "核对原文", avatar: { shape: "star", tint: "blue" } };
const root = "/api/v1/bots/" + bot.id + "/documents/";
const initial = { kind: "user", path: "/工作区/用户资料/USER.md", revision: "r1", content: "使用中文\r\n", origin: "initial",
  updated_at: "2026-12-26T01:00:00Z" };
const button = (name: string) => screen.getByRole("button", { name });
const click = (name: string) => fireEvent.click(button(name));
const select = (name: string) => fireEvent.click(screen.getByRole("tab", { name }));
const edit = (value: string, name = "USER.md") => fireEvent.change(screen.getByLabelText(name + " 内容"), { target: { value } });
const error = (status: number) => Response.json({ error: { message: "文档暂不可用" } }, { status });

async function open(handle: (path: string, init: RequestInit) => Response | Promise<Response>) {
  vi.stubGlobal("fetch", async (path: string, init: RequestInit) =>
    path.startsWith("/api/v1/bots?") ? Response.json({ items: [bot] }) : handle(path, init));
  const { unmount } = render(<Bots target={{ kind: "documents", id: bot.id }} providers={[]} revision={0}
    templateRevision={0} onMutation={vi.fn()} close={() => unmount()} />);
  return screen.findByLabelText<HTMLTextAreaElement>("USER.md 内容");
}

afterEach(() => {
  vi.useRealTimers();
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
  localStorage.clear();
});

it("切换文档只更新当前 Bot 的链接，不覆盖已跳转到其他 Bot 的记忆页", async () => {
  history.replaceState(null, "", "/#aw?page=bots&bot=proofreader&doc=user");
  try {
    await open(path => Response.json(path === root + "user" ? initial :
      { ...initial, kind: "soul", bot_id: bot.id, content: "角色" }));
    select("角色设定");
    await screen.findByLabelText("SOUL.md 内容");
    expect(location.hash).toBe("#aw?page=bots&bot=proofreader&doc=soul");
    const target = "#aw?page=bots&bot=writer&doc=memory&view=entries&memoryPage=2";
    history.replaceState(null, "", target);
    select("用户偏好");
    expect(screen.getByLabelText("USER.md 内容")).toHaveValue("使用中文\n");
    expect(location.hash).toBe(target);
  } finally {
    history.replaceState(null, "", "/");
  }
});

it("文档草稿按文件隔离，复制绝对路径，退出时列出未保存文件，放弃后关闭文档", async () => {
  const writeText = vi.fn();
  vi.stubGlobal("navigator", { clipboard: { writeText } });
  const user = await open(path => {
    const kind = path.slice(root.length);
    return Response.json(kind === "user" ? initial : { ...initial, kind, bot_id: bot.id, content: "只属于校对" });
  });
  expect(user).toHaveValue("使用中文\n");
  expect(screen.getByText(initial.path)).not.toBeVisible();
  fireEvent.click(screen.getByText("文件详情"));
  expect(screen.getByText(initial.path)).toBeVisible();
  click("复制路径");
  expect(writeText).toHaveBeenCalledWith(initial.path);
  expect(await screen.findByText("已复制路径")).toBeVisible();
  edit("用户草稿");
  expect(window.dispatchEvent(new Event("beforeunload", { cancelable: true }))).toBe(false);
  select("记忆");
  expect(await screen.findByLabelText("MEMORY.md 内容")).toHaveValue("只属于校对");
  edit("记忆草稿", "MEMORY.md");
  select("角色设定");
  await screen.findByLabelText("SOUL.md 内容");
  select("用户偏好");
  expect(screen.getByLabelText("USER.md 内容")).toHaveValue("用户草稿");
  fireEvent.keyDown(screen.getByLabelText("USER.md 内容"), { key: "Escape", isComposing: true });
  expect(screen.queryByText("放弃修改")).toBeNull();
  click("返回 Bot 列表");
  expect(screen.getByRole("alert")).toHaveTextContent(/USER.md.*MEMORY.md/);
  expect(button("继续编辑")).toHaveFocus();
  expect(button("放弃修改")).toHaveAttribute("data-variant", "destructive");
  click("继续编辑");
  select("记忆");
  expect(screen.getByLabelText("MEMORY.md 内容")).toHaveValue("记忆草稿");
  fireEvent.keyDown(screen.getByLabelText("MEMORY.md 内容"), { key: "Escape" });
  click("放弃修改");
  expect(screen.queryByRole("region", { name: "Bot 文档" })).toBeNull();
  expect(window.dispatchEvent(new Event("beforeunload", { cancelable: true }))).toBe(true);
});

it("未确认写入只留在内存，切换文件后仍可原样重试，保留换行与空格，拒绝错误回执", async () => {
  const writes: RequestInit[] = [];
  const saved = { ...initial, revision: "r2", origin: "editor", content: "保密偏好  \r\n第二行\r\n" };
  const storage = vi.spyOn(Storage.prototype, "setItem");
  await open((path, init) => {
    if (init.method === "GET") {
      if (path === root + "user") return Response.json(writes.length >= 3 ? saved : initial);
      return Response.json({ ...initial, kind: "soul", bot_id: bot.id, content: "另一份文档" });
    }
    writes.push(init);
    if (writes.length === 1) throw new TypeError();
    return Response.json(writes.length === 2 ? { ...saved, kind: "soul", bot_id: bot.id } : saved);
  });
  edit("保密偏好  \n第二行\n");
  click("保存文档");
  await screen.findByText("重试原请求");
  expect(screen.getByLabelText("USER.md 内容")).toHaveAttribute("readonly");
  select("角色设定");
  await screen.findByText("另一份文档");
  select("用户偏好");
  click("重试原请求");
  expect(await screen.findByRole("alert")).toHaveTextContent("回执");
  click("重试原请求");
  await screen.findByText("文档已保存");
  expect(button("保存文档")).toBeDisabled();
  expect(writes).toHaveLength(3);
  const keys = writes.map(write => new Headers(write.headers).get("Idempotency-Key"));
  expect(keys[0]).toBeTruthy();
  expect(new Set(keys).size).toBe(1);
  expect(writes.map(write => JSON.parse(String(write.body)))).toEqual(Array(3).fill({ base_revision: "r1", content: saved.content }));
  expect(pendingWrites()).toEqual([]);
  expect(JSON.stringify(storage.mock.calls)).not.toContain("保密偏好");
});

it("自动核对更新干净的文档，保留正在编辑的草稿，再次变更使合并确认失效", async () => {
  vi.useFakeTimers({ shouldAdvanceTime: true });
  const writes: unknown[] = [];
  let disk = initial;
  const editor = await open((_, init) => {
    if (init.method === "PUT") {
      const body = JSON.parse(String(init.body));
      writes.push(body);
      disk = { ...disk, content: body.content, revision: "r5", origin: "editor" };
    }
    return Response.json(disk);
  });
  disk = { ...initial, revision: "r2", origin: "disk", content: "磁盘来信" };
  await act(async () => { vi.advanceTimersByTime(1500); });
  await waitFor(() => expect(editor).toHaveValue("磁盘来信"));
  edit("本地改动");
  editor.focus();
  editor.setSelectionRange(2, 4);
  disk = { ...disk, revision: "r3", content: "磁盘再次改动" };
  fireEvent.focus(window);
  const comparison = await screen.findByLabelText<HTMLTextAreaElement>("磁盘内容");
  expect(comparison).toHaveValue("磁盘再次改动");
  expect(comparison).toHaveAttribute("readonly");
  expect(comparison.rows).toBe(10);
  expect(editor.rows).toBe(10);
  expect(editor).toHaveFocus();
  expect(editor.value.slice(editor.selectionStart, editor.selectionEnd)).toBe("改动");
  expect(editor).toHaveValue("本地改动");
  edit("对照合并");
  editor.setSelectionRange(0, 2);
  click("保存合并结果");
  expect(editor).toBeDisabled();
  expect(comparison).toBeDisabled();
  expect(writes).toEqual([]);
  disk = { ...disk, revision: "r4", content: "最后改动" };
  fireEvent.focus(window);
  await waitFor(() => expect(screen.getByLabelText("磁盘内容")).toHaveValue("最后改动"));
  expect(screen.queryByRole("button", { name: "确认合并" })).toBeNull();
  click("继续编辑");
  await waitFor(() => expect(editor).toHaveFocus());
  expect(editor.value.slice(editor.selectionStart, editor.selectionEnd)).toBe("对照");
  expect(editor).toHaveValue("对照合并");
  click("保存合并结果");
  expect(button("确认合并")).toHaveAttribute("data-variant", "primary");
  click("确认合并");
  await screen.findByText("文档已保存");
  expect(writes).toEqual([{ base_revision: "r4", content: "对照合并", resolve_conflict: true }]);
  expect(screen.queryByLabelText("磁盘内容")).toBeNull();
});

it.each([409, 412])("过期写入 %i 后重读失败仍保留草稿，重试核对后可选用磁盘版本", async status => {
  let failRead: (response: Response) => void;
  const checking = new Promise<Response>(resolve => { failRead = resolve; });
  let finishRetry: (response: Response) => void;
  const retry = new Promise<Response>(resolve => { finishRetry = resolve; });
  let written = false;
  let offline = true;
  const editor = await open((_, init) => {
    if (init.method === "PUT") {
      written = true;
      return error(status);
    }
    if (!written) return Response.json(initial);
    return offline ? checking : retry;
  });
  edit("不要丢失");
  click("保存文档");
  await screen.findByText("正在核对最新磁盘版本…");
  expect(screen.queryByLabelText("磁盘内容")).toBeNull();
  expect(editor).toHaveValue("不要丢失");
  await act(async () => { failRead(error(503)); });
  await screen.findByText(/文档暂不可用/);
  expect(screen.queryByLabelText("磁盘内容")).toBeNull();
  fireEvent.click(screen.getByText("文件详情"));
  expect(screen.getByText("上次读取版本")).toBeVisible();
  expect(editor).toHaveValue("不要丢失");
  expect(button("使用磁盘内容")).toBeDisabled();
  expect(button("保存合并结果")).toBeDisabled();
  click("使用磁盘内容");
  expect(screen.queryByRole("button", { name: "确认使用磁盘内容" })).toBeNull();
  offline = false;
  click("重新读取文档");
  expect(editor).toHaveValue("不要丢失");
  expect(button("使用磁盘内容")).toBeDisabled();
  expect(button("保存合并结果")).toBeDisabled();
  expect(screen.queryByLabelText("磁盘内容")).toBeNull();
  await act(async () => { finishRetry(Response.json({ ...initial, revision: "r2", content: "磁盘修改", origin: "disk" })); });
  expect(await screen.findByLabelText("磁盘内容")).toHaveValue("磁盘修改");
  expect(screen.getByText("当前版本")).toBeVisible();
  expect(editor).toHaveValue("不要丢失");
  click("使用磁盘内容");
  expect(editor).toHaveValue("不要丢失");
  click("确认使用磁盘内容");
  expect(editor).toHaveValue("磁盘修改");
  expect(button("保存文档")).toBeDisabled();
});

it("历史重试只读当前页，空页可返回最新版本且保留文档草稿", async () => {
  const reads: string[] = [];
  const writes: string[] = [];
  const draft = await open((path, init) => {
    if (init.method !== "GET") writes.push(path);
    if (!path.startsWith(root + "user/versions?")) return Response.json(initial);
    reads.push(path);
    if (!path.includes("before=older")) return Response.json({ items: [initial], next_cursor: "older" });
    return reads.length === 2 ? error(403) : Response.json({ items: [] });
  });
  edit("尚未保存的修改");
  click("版本历史");
  fireEvent.click(await screen.findByRole("button", { name: "查看更早版本" }));
  expect(await screen.findByRole("alert")).toHaveTextContent("历史读取失败，文档暂不可用");
  expect(screen.queryByText("暂无历史版本")).toBeNull();
  click("重试读取历史");
  const empty = await screen.findByText("暂无历史版本");
  expect(empty.closest("[role=status]")).toBeNull();
  expect(screen.queryByRole("alert")).toBeNull();
  click("回到最新版本");
  expect(await screen.findByRole("button", { name: "查看版本 r1" })).toBeVisible();
  expect(reads).toEqual([reads[0], reads[1], reads[1], reads[0]]);
  expect(draft).toHaveValue("尚未保存的修改");
  expect(writes).toEqual([]);
});

it("翻页对照冲突副本，确认恢复前保留草稿，恢复使用历史版本号和最新磁盘版本号", async () => {
  const writes: unknown[] = [];
  const recovered = { ...initial, revision: "r0", content: "旧内容\n", origin: "conflict" };
  const restored = { ...recovered, revision: "r2", origin: "restore", restore_revision: "r0" };
  await open((path, init) => {
    if (path.startsWith(root + "user/versions?")) return Response.json(path.includes("before=older") ?
      { items: [recovered], next_cursor: "" } : { items: [initial], next_cursor: "older" });
    if (init.method === "PUT") {
      writes.push(JSON.parse(String(init.body)));
    }
    return Response.json(writes.length ? restored : { ...initial, conflict: true });
  });
  edit("暂存内容");
  click("版本历史");
  fireEvent.click(await screen.findByRole("button", { name: "查看更早版本" }));
  fireEvent.click(await screen.findByRole("button", { name: "查看版本 r0" }));
  expect(screen.getByText("冲突副本")).toBeVisible();
  expect(screen.getByLabelText("版本差异")).toHaveTextContent(/使用中文.*旧内容/);
  click("恢复此版本");
  expect(writes).toHaveLength(0);
  expect(screen.getByLabelText("USER.md 内容")).toHaveValue("暂存内容");
  click("确认恢复");
  await screen.findByText("已恢复历史版本");
  await act(async () => { fireEvent.focus(window); });
  expect(writes).toEqual([{ base_revision: "r1", restore_revision: "r0", resolve_conflict: true }]);
  expect(screen.getByLabelText("USER.md 内容")).toHaveValue("旧内容\n");
  expect(screen.getByText("恢复自")).toHaveTextContent("恢复自 r0");
});

it("保存期间忽略迟到的旧读取和重复点击，长文档按 UTF-8 字节限制，允许清空文件", async () => {
  let finishRead: (response: Response) => void;
  let finishSave: (response: Response) => void;
  const delayed = new Promise<Response>(resolve => { finishRead = resolve; });
  const receipt = new Promise<Response>(resolve => { finishSave = resolve; });
  let first = true;
  const writes: unknown[] = [];
  const editor = await open((_, init) => {
    if (init.method === "PUT") {
      writes.push(JSON.parse(String(init.body)));
      return receipt;
    }
    if (!first) return delayed;
    first = false;
    return Response.json(initial);
  });
  fireEvent.focus(window);
  edit("中".repeat(22000));
  expect(editor).toBeInvalid();
  expect(editor).toHaveAccessibleDescription("文档不能超过 64 KiB，请缩短内容。");
  expect(button("保存文档")).toBeDisabled();
  expect(screen.getByRole("alert")).toHaveTextContent("64 KiB");
  edit("");
  expect(editor).toBeValid();
  click("保存文档");
  click("保存文档");
  await act(async () => { finishSave(Response.json({ ...initial, revision: "r2", origin: "editor", content: "" })); });
  await act(async () => { finishRead(Response.json({ ...initial, revision: "earlier", content: "旧读取" })); });
  expect(editor).toHaveValue("");
  expect(screen.getByText("文档已保存")).toBeVisible();
  expect(writes).toEqual([{ base_revision: "r1", content: "" }]);
});

it("保留有冲突的磁盘删除状态，确认时不把删除转换为空文件", async () => {
  const writes: unknown[] = [];
  const missing = { ...initial, content: "", missing: true, conflict: true, origin: "disk" };
  await open((_, init) => {
    if (init.method === "PUT") {
      writes.push(JSON.parse(String(init.body)));
      return Response.json({ ...missing, revision: "r2", conflict: false, origin: "restore", restore_revision: initial.revision });
    }
    return Response.json(missing);
  });
  click("使用磁盘内容");
  expect(screen.getByText(/保留删除状态/)).toBeVisible();
  click("确认使用磁盘内容");
  await waitFor(() => expect(screen.queryByLabelText("磁盘内容")).toBeNull());
  expect(writes).toEqual([{ base_revision: "r1", restore_revision: "r1", resolve_conflict: true }]);
  expect(screen.getByText("文件已删除")).toBeVisible();
});

it("拒绝不属于当前 Bot 的读取和版本，错误不会伪装成空文件", async () => {
  let rejected = true;
  const wrong = { ...initial, kind: "memory", bot_id: "other", content: "其他 Bot 的秘密" };
  await open(path => {
    if (path.endsWith("/user")) return Response.json(initial);
    if (path.includes("/versions?")) return Response.json({ items: [wrong] });
    return Response.json(rejected ? wrong : { ...wrong, bot_id: bot.id, content: "本 Bot 的记忆" });
  });
  select("记忆");
  expect(await screen.findByRole("alert")).toHaveTextContent("文档与所选文件不符");
  expect(screen.queryByLabelText("MEMORY.md 内容")).toBeNull();
  rejected = false;
  click("重新读取文档");
  expect(await screen.findByLabelText("MEMORY.md 内容")).toHaveValue("本 Bot 的记忆");
  click("版本历史");
  expect(await screen.findByRole("alert")).toHaveTextContent("版本与所选文档不符");
  expect(screen.queryByText("其他 Bot 的秘密")).toBeNull();
  expect(screen.queryByText("恢复此版本")).toBeNull();
});

it("旧文件副本无法写入历史时仍可编辑主文件并找到异常副本", async () => {
  const backup = "/工作区/用户资料/.USER.md.swap-123";
  const input = await open(() => Response.json({ ...initial, invalid_backup: backup }));
  expect(screen.getByRole("alert")).toHaveTextContent(backup);
  expect(input).toHaveValue("使用中文\n");
  edit("核对新资料");
  expect(button("保存文档")).toBeEnabled();
});
