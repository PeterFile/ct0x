import type { ComponentProps } from "react";
import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import type { Relay } from "../../api/botRelay";
import { request, restoreDirectReadReceipts } from "../../api/client";
import type { ConversationIndex, DirectChat } from "../../api/types";
import { setLocale } from "../../i18n";
import { stubDialogMethods } from "../../test/dialog";
import { BotLinks } from "./BotLink";
import { BotRelay, type RelayAccess } from "./BotRelay";

stubDialogMethods();

const avatar = { shape: "star", tint: "blue" };
const owner = { id: "owner", name: "小云", primary: true, primary_chat_id: "source", avatar };
const author = { id: "author", name: "文案", primary: false, avatar };
const editor = { id: "editor", name: "审稿人", primary: false, avatar };
const conversations: ConversationIndex = { items: [], bots: [owner, author, editor] };
const access: RelayAccess = { workspace: "local", revision: "v1", bots: conversations.bots };
const chat: DirectChat = {
  id: "source", title: "原聊", bot_id: owner.id, bot_name: owner.name, bot_avatar: avatar,
  created_at: "", updated_at: "", unread: 0,
};
const receiving = { ...chat, id: "delivery", bot_id: editor.id, bot_name: editor.name, handoff: true };
const list = { current: "source", open: vi.fn(), refresh: vi.fn(), chats: [chat, receiving] };
const proposal = {
  project_id: "", id: "proposal", relay_id: "user-message", direct_chat_id: chat.id, source_kind: "platform" as const,
  reply_to_message_id: "user-message", quoted_source_kind: "local_user_chat" as const,
  sequence: 2, sender_id: "platform", content: "请核对接力分工", created_at: "",
};
const steps = [
  { recipient_id: author.id, recipient_name: author.name, public_role: "撰写草稿",
    content: "写出草稿。原文保留 <b>审稿人</b>", output: "draft.md", state: "waiting" as const },
  { recipient_id: editor.id, recipient_name: editor.name, public_role: "审校和校对",
    content: "核实活动日程", input: "draft.md", output: "review.md", state: "waiting" as const },
];
const plan: Relay = { chat_id: chat.id, id: proposal.relay_id, state: "pending", steps };
const finished: Relay = { ...plan, state: "succeeded", steps: steps.map(step => ({ ...step, state: "succeeded" })) };
const path = "/api/v1/direct-chats/source/relays/user-message";
const filePath = path + "/files/2";
const profile = vi.fn();

function card(props: Partial<ComponentProps<typeof BotRelay>> = {}) {
  return <BotLinks bots={(props.access ?? access).bots} onOpen={profile}>
    <BotRelay direct={chat} proposal={proposal} access={access} active revision={1} list={list} {...props} />
  </BotLinks>;
}

function file(body: BodyInit = "# 标题\n<b>原文</b>", headers: Record<string, string> = {}, url = filePath) {
  const result = new Response(body, { headers: {
    "Content-Type": "text/plain; charset=utf-8", "Cache-Control": "no-store",
    "Content-Disposition": 'attachment; filename="review.md"', ...headers,
  } });
  Object.defineProperty(result, "url", { value: new URL(url, location.origin).href });
  return result;
}

afterEach(() => {
  localStorage.clear();
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
  vi.clearAllMocks();
});

it("按原始用户消息核对整单，只提交一次确认，状态必须重新读取", async () => {
  const calls = vi.fn();
  let result = plan;
  vi.stubGlobal("fetch", vi.fn(async (url: string, init: RequestInit) => {
    if (init.method === "POST") {
      calls(url, JSON.parse(String(init.body)), new Headers(init.headers).get("Idempotency-Key"));
      result = { ...plan, state: "running", steps: [{ ...steps[0], state: "running" }, steps[1]] };
      return Response.json({ id: plan.id, state: "running" });
    }
    return Response.json(result);
  }));
  render(card());
  const approve = await screen.findByRole("button", { name: "确认接力" });
  const panel = screen.getByRole("region", { name: "接力分工" });
  for (const step of steps) {
    expect(panel).toHaveTextContent(step.public_role);
    expect(panel).toHaveTextContent(step.content);
    expect(panel).toHaveTextContent(step.output);
  }
  expect(panel).toHaveTextContent("/workspace");
  expect(panel).toHaveTextContent("只读");
  fireEvent.click(screen.getByRole("button", { name: "查看 Bot 审稿人" }));
  expect(profile).toHaveBeenCalledExactlyOnceWith("editor");
  expect(calls).not.toHaveBeenCalled();
  fireEvent.click(approve);
  fireEvent.click(approve);
  expect(await screen.findByText("正在接力")).toBeVisible();
  expect(screen.getByText(/可能产生费用/)).toBeVisible();
  expect(screen.getByText("已派发")).toBeVisible();
  expect(screen.queryByText("执行中")).toBeNull();
  expect(calls).toHaveBeenCalledExactlyOnceWith(path, { action: "confirm" }, expect.stringMatching(/.+/));
  expect(screen.queryByRole("button", { name: "确认接力" })).toBeNull();
  expect(screen.queryByRole("button", { name: "查看 review.md" })).toBeNull();
  expect(localStorage.getItem("aw:v1:writes")).toBeNull();
});

it("新授权版本已阻止旧卡时，迟到的可批准回复不能恢复旧内容", async () => {
  let finish!: (response: Response) => void;
  const late = new Promise<Response>(resolve => { finish = resolve; });
  const request = vi.fn<() => Promise<Response>>()
    .mockReturnValueOnce(late)
    .mockResolvedValueOnce(Response.json({ ...plan, blocked: true }));
  vi.stubGlobal("fetch", request);
  const view = render(card());
  view.rerender(card({ access: { ...access, revision: "v2" } }));
  expect(await screen.findByRole("button", { name: "取消接力" })).toBeVisible();
  await act(async () => { finish(Response.json(plan)); await late; });
  expect(screen.queryByRole("button", { name: "确认接力" })).toBeNull();
  expect(screen.queryByText(steps[0].content)).toBeNull();
});

it("本机目录省略职责时展示授权分工，目录有职责时仍须完全相符", async () => {
  const read = vi.fn(async () => Response.json(plan));
  vi.stubGlobal("fetch", read);
  const view = render(card());
  expect(await screen.findByText("审校和校对")).toBeVisible();
  expect(screen.getByRole("button", { name: "确认接力" })).toBeVisible();
  view.rerender(card({ access: { ...access, bots: [owner, author, { ...editor, public_role: "审校和校对" }] } }));
  expect(screen.getByRole("button", { name: "确认接力" })).toBeVisible();
  view.rerender(card({ access: { ...access, bots: [owner, author, { ...editor, public_role: "另一个公开职责" }] } }));
  expect(screen.queryByRole("button", { name: "确认接力" })).toBeNull();
  expect(screen.queryByText(/审校和校对|另一个公开职责|撰写草稿/)).toBeNull();
  expect(screen.queryByText(steps[0].content)).toBeNull();
  expect(read).toHaveBeenCalledTimes(1);
});

it.each([200, 403])("权限事件触发读取时先收起已完成的职责和文件，拒绝后不沿用缓存 %d", async status => {
  let finish!: (response: Response) => void;
  const next = new Promise<Response>(resolve => { finish = resolve; });
  vi.stubGlobal("fetch", vi.fn<() => Promise<Response>>()
    .mockResolvedValueOnce(Response.json(finished)).mockReturnValueOnce(next));
  const view = render(card());
  expect(await screen.findByRole("button", { name: "查看 review.md" })).toBeVisible();
  expect(screen.getByText("审校和校对")).toBeVisible();
  view.rerender(card({ access: { ...access, revision: "v2" } }));
  expect(screen.queryByText("审校和校对")).toBeNull();
  expect(screen.queryByRole("button", { name: /查看 Bot|下载|确认接力/ })).toBeNull();
  finish(status === 200 ? Response.json({ ...finished, blocked: true }) :
    Response.json({ error: { code: "forbidden", message: "不得展示旧内容" } }, { status }));
  expect(await screen.findByRole("alert")).toBeVisible();
  expect(screen.queryByText(/审校和校对|撰写草稿|不得展示旧内容/)).toBeNull();
  expect(screen.queryByText(steps[1].content)).toBeNull();
  expect(screen.queryByRole("button", { name: /查看 Bot|查看 review.md|下载|确认接力/ })).toBeNull();
});

it("收件人改名或职责撤回后遮挡整单，旧卡只可取消", async () => {
  const actions = vi.fn();
  let result: Relay = plan;
  vi.stubGlobal("fetch", vi.fn(async (url: string, init: RequestInit) => {
    if (init.method === "POST") {
      actions(url, JSON.parse(String(init.body)));
      result = { ...plan, state: "dismissed", steps: undefined };
      return Response.json({ id: plan.id, state: "dismissed" });
    }
    return Response.json(result);
  }));
  const view = render(card());
  expect(await screen.findByText(steps[0].content)).toBeVisible();
  view.rerender(card({ access: { ...access, bots: [owner, author, { ...editor, name: "新名字" }, { ...editor, id: "replacement" }] } }));
  expect(screen.queryByText(steps[0].content)).toBeNull();
  expect(screen.queryByRole("button", { name: /^查看 Bot/ })).toBeNull();
  view.rerender(card({ access: { ...access, bots: [owner, author, { ...editor, public_role: "" }] } }));
  expect(screen.queryByText(steps[1].content)).toBeNull();
  expect(screen.queryByRole("button", { name: "确认接力" })).toBeNull();
  result = { ...plan, blocked: true };
  view.rerender(card({ revision: 2 }));
  fireEvent.click(await screen.findByRole("button", { name: "取消接力" }));
  expect(await screen.findByText("已取消接力")).toBeVisible();
  expect(actions).toHaveBeenCalledExactlyOnceWith(path, { action: "dismiss" });
});

it("停止请求到达 stopping 时只显示等待，不再给出确认、取消或文件", async () => {
  let result: Relay = { ...plan, state: "running" };
  const writes = vi.fn();
  vi.stubGlobal("fetch", vi.fn(async (_: string, init: RequestInit) => {
    if (init.method === "POST") {
      writes(JSON.parse(String(init.body)));
      result = { ...plan, state: "stopping" };
      return Response.json({ id: plan.id, state: "stopping" });
    }
    return Response.json(result);
  }));
  render(card());
  fireEvent.click(await screen.findByRole("button", { name: "取消接力" }));
  expect(await screen.findByText("正在停止")).toBeVisible();
  expect(screen.queryByRole("button")).toBeNull();
  expect(writes).toHaveBeenCalledExactlyOnceWith({ action: "dismiss" });
});

it.each([true, false])("明确拒绝旧授权后只读原卡并允许取消，重读的阻止标志为 %s", async blocked => {
  const calls = vi.fn();
  let result: Relay = plan;
  vi.stubGlobal("fetch", vi.fn(async (url: string, init: RequestInit) => {
    if (init.method !== "POST") return Response.json(result);
    const body = JSON.parse(String(init.body));
    calls(url, body);
    if (body.action === "confirm") {
      result = { ...plan, blocked };
      return Response.json({ error: { code: "precondition_failed", message: "原申请失效" } }, { status: 412 });
    }
    result = { ...plan, state: "dismissed", steps: undefined };
    return Response.json({ id: plan.id, state: "dismissed" });
  }));
  render(card());
  fireEvent.click(await screen.findByRole("button", { name: "确认接力" }));
  expect(await screen.findByText("分工不可用")).toBeVisible();
  expect(screen.queryByText(steps[0].content)).toBeNull();
  expect(screen.queryByRole("button", { name: "确认接力" })).toBeNull();
  expect(screen.queryByText(/已保留原请求/)).toBeNull();
  fireEvent.click(screen.getByRole("button", { name: "取消接力" }));
  expect(await screen.findByText("已取消接力")).toBeVisible();
  expect(calls.mock.calls).toEqual([[path, { action: "confirm" }], [path, { action: "dismiss" }]]);
});

it.each(["断线", "错单", "错状态", "服务异常", "错误码不符", "状态码不符"])("确认后%s只可回读，重开原聊不换键重投", async problem => {
  let key = "";
  const writes = vi.fn();
  vi.stubGlobal("fetch", vi.fn(async (_: string, init: RequestInit) => {
    if (init.method !== "POST") return Response.json(plan);
    key = new Headers(init.headers).get("Idempotency-Key") ?? "";
    writes();
    if (problem === "断线") throw new Error();
    if (problem === "服务异常" || problem === "错误码不符" || problem === "状态码不符") {
      return Response.json({ error: { code: problem === "错误码不符" ? "unavailable" : "precondition_failed", message: "无法核对" } },
        { status: problem === "服务异常" ? 503 : problem === "状态码不符" ? 409 : 412 });
    }
    return Response.json(problem === "错单" ? { id: "other", state: "running" } : { id: plan.id, state: "succeeded" });
  }));
  const view = render(card());
  fireEvent.click(await screen.findByRole("button", { name: "确认接力" }));
  expect(await screen.findByRole("alert")).toHaveTextContent("已保留原请求");
  expect(key).toBeTruthy();
  const saved = JSON.stringify(localStorage);
  expect(saved).toContain(key);
  expect(saved).not.toContain(steps[0].content);
  expect(saved).not.toContain(steps[1].public_role);
  fireEvent.click(screen.getByRole("button", { name: "重新读取" }));
  expect(await screen.findByRole("alert")).toHaveTextContent("不会再次发送");
  view.unmount();
  render(card());
  expect(await screen.findByRole("alert")).toHaveTextContent("不会再次发送");
  expect(screen.queryByRole("button", { name: /接力|下载/ })).toBeNull();
  expect(writes).toHaveBeenCalledOnce();
});

it("仅可打开经核实的未知收件轮次，收件身份不符时立即移除入口", async () => {
  vi.stubGlobal("fetch", vi.fn(async () => Response.json({ ...plan, state: "unknown", delivery_chat_id: "delivery",
    steps: [{ ...steps[0], state: "succeeded" }, { ...steps[1], state: "unknown" }] })));
  const view = render(card());
  fireEvent.click(await screen.findByRole("button", { name: "核对原交接" }));
  expect(list.open).toHaveBeenCalledExactlyOnceWith("delivery");
  expect(screen.queryByText(steps[0].content)).toBeNull();
  expect(screen.queryByRole("button", { name: /接力|下载/ })).toBeNull();
  view.rerender(card({ list: { ...list, chats: [chat, { ...receiving, bot_id: author.id, bot_name: author.name }] } }));
  expect(screen.queryByRole("button", { name: "核对原交接" })).toBeNull();
});

it("旧消息、转述、只读、其他主机与错误聊天均不发起申请读取", () => {
  const fetch = vi.fn();
  vi.stubGlobal("fetch", fetch);
  const view = render(card({ active: false }));
  for (const change of [{ relay_id: undefined }, { relay_id: "../other" }, { source_kind: "member" as const },
    { reply_to_message_id: "another" }, { quoted_source_kind: "member" as const },
    { sender_id: "user" }, { direct_chat_id: "another" }, { inherited_author: "old" }, { project_id: "other" }]) {
    view.rerender(card({ proposal: { ...proposal, ...change } }));
  }
  for (const change of [{ read_only: true }, { handoff: true }, { team_host_id: "remote" }]) {
    view.rerender(card({ direct: { ...chat, ...change } }));
  }
  view.rerender(card({ list: { ...list, current: "another" } }));
  expect(fetch).not.toHaveBeenCalled();
});

it.each(["project-a", undefined])("主 Bot 的另一条原始私聊按本聊审批，项目为 %s", async project => {
  const source = { ...chat, id: "another-source", project_id: project };
  const present = { ...proposal, direct_chat_id: source.id, project_id: project ?? "" };
  const writes = vi.fn();
  let result: Relay = { ...plan, chat_id: source.id, steps: [{ ...steps[0], output: undefined }] };
  vi.stubGlobal("fetch", vi.fn(async (url: string, init: RequestInit) => {
    if (init.method === "POST") {
      writes(url, JSON.parse(String(init.body)));
      result = { ...result, state: "running" };
      return Response.json({ id: plan.id, state: "running" });
    }
    return Response.json(result);
  }));
  render(card({ direct: source, proposal: present, list: { ...list, current: source.id, chats: [chat, source] } }));
  expect(await screen.findByText(steps[0].content)).toBeVisible();
  expect(screen.queryByText(/\/workspace/)).toBeNull();
  fireEvent.click(screen.getByRole("button", { name: "确认接力" }));
  expect(await screen.findByText("正在接力")).toBeVisible();
  expect(writes).toHaveBeenCalledExactlyOnceWith("/api/v1/direct-chats/another-source/relays/user-message", { action: "confirm" });
});

it("纯文字单人分工先展开全文才允许确认，英文切换不改原指令", async () => {
  const content = "单人说明\n" + "核对原文".repeat(31);
  vi.stubGlobal("fetch", vi.fn(async () => Response.json({ ...plan, steps: [{ ...steps[0], content, output: undefined }] })));
  await setLocale("en-US", false);
  try {
    render(card());
    const expand = await screen.findByRole("button", { name: "Expand all instructions" });
    expect(screen.queryByRole("button", { name: "Confirm relay" })).toBeNull();
    fireEvent.click(expand);
    expect(screen.getByText(content, { normalizer: text => text })).toHaveFocus();
    expect(screen.getByRole("button", { name: "Confirm relay" })).toBeVisible();
    expect(screen.queryByText(/\/workspace/)).toBeNull();
    expect(screen.queryByText("Read only")).toBeNull();
    fireEvent.click(screen.getByRole("button", { name: "Collapse step 1" }));
    expect(screen.queryByRole("button", { name: "Confirm relay" })).toBeNull();
  } finally {
    await setLocale("zh-CN", false);
  }
});

it.each([
  { chat_id: "other" }, { id: "other" }, { state: "incomplete" }, { blocked: true },
  { steps: [{ ...steps[0], public_role: undefined }, steps[1]] },
  { steps: [{ ...steps[0], recipient_name: "同名接管" }, steps[1]] },
  { steps: [{ ...steps[0], state: "running" }, steps[1]] }, { steps: [steps[0], steps[0]] },
  { steps: [{ ...steps[0], output: "../draft.md" }, steps[1]] },
  { steps: [steps[0], { ...steps[1], input: "other.txt" }] },
  { steps: [steps[0], { ...steps[1], output: "draft.md" }] },
])("拒绝范围、状态或清单不符的记录 %o", async difference => {
  vi.stubGlobal("fetch", vi.fn(async () => Response.json({ ...plan, ...difference })));
  render(card());
  expect(await screen.findByRole("alert")).toBeVisible();
  expect(screen.queryByText(steps[0].content)).toBeNull();
  expect(screen.queryByRole("button", { name: /确认接力|查看 Bot|下载/ })).toBeNull();
});

it("完成后才逐份获取纯文本，每次预览、下载重新鉴权并释放下载地址", async () => {
  let reads = 0;
  const files = vi.fn();
  const download = vi.fn();
  const create = vi.fn(() => "blob:file");
  const revoke = vi.fn();
  vi.stubGlobal("URL", class extends URL {
    static createObjectURL = create;
    static revokeObjectURL = revoke;
  });
  vi.spyOn(HTMLAnchorElement.prototype, "click").mockImplementation(function (this: HTMLAnchorElement) {
    download(this.download, this.href);
  });
  vi.stubGlobal("fetch", vi.fn(async (url: string, init: RequestInit) => {
    if (url === path) {
      reads++;
      return Response.json(finished);
    }
    files(url, init.cache, init.redirect);
    return file(undefined, { "Content-Disposition": "attachment" });
  }));
  const view = render(card());
  const preview = await screen.findByRole("button", { name: "查看 review.md" });
  expect(files).not.toHaveBeenCalled();
  fireEvent.click(preview);
  const text = await screen.findByText(/<b>原文<\/b>/);
  expect(text.textContent).toBe("# 标题\n<b>原文</b>");
  expect(text.querySelector("b")).toBeNull();
  fireEvent.click(screen.getByRole("button", { name: "关闭" }));
  expect(screen.queryByText(/<b>原文<\/b>/)).toBeNull();
  expect(preview).toHaveFocus();
  fireEvent.click(screen.getByRole("button", { name: "下载 review.md" }));
  await waitFor(() => expect(download).toHaveBeenCalledExactlyOnceWith("review.md", "blob:file"));
  expect(revoke).toHaveBeenCalledExactlyOnceWith("blob:file");
  expect(files.mock.calls).toEqual([[filePath, "no-store", "error"], [filePath, "no-store", "error"]]);
  expect(reads).toBe(3);
  view.rerender(card({ revision: 2 }));
  expect(reads).toBe(3);
});

it.each(["succeeded", "failed", "unknown", "stopping", "dismissed"])("整单 %s 有未完成步骤时不开放文件", async state => {
  vi.stubGlobal("fetch", vi.fn(async () => Response.json({ ...plan, state, steps: [
    { ...steps[0], state: "succeeded" }, { ...steps[1], state: "unknown" },
  ] })));
  render(card());
  await waitFor(() => expect(screen.getByRole("status")).not.toHaveTextContent("正在读取"));
  expect(screen.queryByRole("button", { name: /查看 .*\.md|下载|确认接力/ })).toBeNull();
});

it.each(["关闭", "撤权", "切换聊天", "切换原单"])("预览响应晚于%s时丢弃原单字节", async change => {
  let finish!: (response: Response) => void;
  const operation: { signal?: AbortSignal | null } = {};
  const pending = new Promise<Response>(resolve => { finish = resolve; });
  let result: Relay = finished;
  vi.stubGlobal("fetch", vi.fn(async (url: string, init: RequestInit) => {
    if (url === path) return Response.json(result);
    if (url !== filePath) return Response.json({ ...plan, id: "another", blocked: true });
    operation.signal = init.signal;
    return pending;
  }));
  const view = render(card());
  fireEvent.click(await screen.findByRole("button", { name: "查看 review.md" }));
  expect(screen.getByRole("dialog")).toBeVisible();
  if (change === "关闭") fireEvent.click(screen.getByRole("button", { name: "关闭" }));
  if (change === "切换聊天") view.rerender(card({ list: { ...list, current: "another" } }));
  if (change === "切换原单") view.rerender(card({ proposal: { ...proposal, id: "next", relay_id: "another", reply_to_message_id: "another" } }));
  if (change === "撤权") {
    result = { ...finished, blocked: true };
    view.rerender(card({ access: { ...access, revision: "v2" } }));
  }
  expect(operation.signal?.aborted).toBe(true);
  await act(async () => { finish(file("不应出现")); await pending; });
  expect(screen.queryByRole("dialog")).toBeNull();
  expect(screen.queryByText("不应出现")).toBeNull();
});

it("下载期间权限撤回，即使原请求返回成功也不生成文件", async () => {
  const downloaded = vi.spyOn(HTMLAnchorElement.prototype, "click").mockImplementation(() => {});
  let revoked = false;
  vi.stubGlobal("fetch", vi.fn(async (url: string) => {
    if (url === path) return Response.json({ ...finished, blocked: revoked });
    revoked = true;
    return file();
  }));
  render(card());
  fireEvent.click(await screen.findByRole("button", { name: "下载 review.md" }));
  expect(await screen.findByText(/无法核对收件人、分工或当前权限/)).toBeVisible();
  expect(screen.queryByText(steps[0].content)).toBeNull();
  expect(screen.queryByRole("button", { name: "查看 review.md" })).toBeNull();
  expect(downloaded).not.toHaveBeenCalled();
});

it.each([
  () => file("旧文", {}, path + "/files/1"),
  () => file("旧文", { "Content-Disposition": "attachment; filename=old.md" }),
  () => file("旧文", { "Content-Disposition": "inline" }),
  () => file("旧文", { "Content-Type": "text/html" }),
  () => file("旧文", { "Cache-Control": "private" }),
  () => file("旧文", { "Content-Length": "1" }),
  () => file(new Uint8Array([0xff])),
  () => file(""),
  () => file("x".repeat(1024 * 1024 + 1)),
])("文件身份、响应头或字节无效时拒绝预览 %#", async invalid => {
  vi.stubGlobal("fetch", vi.fn(async (url: string) => url === path ? Response.json(finished) : invalid()));
  render(card());
  fireEvent.click(await screen.findByRole("button", { name: "查看 review.md" }));
  expect(await screen.findByText(/无法核对文件/)).toBeVisible();
  expect(screen.queryByRole("dialog")).toBeNull();
  expect(screen.queryByText("旧文")).toBeNull();
});

const slot = "aw:v1:relay:local:" + path;
const receiptPath = path + "/receipt";

it.each([
  { action: "confirm", button: "确认接力", before: "pending", receipt: "running", after: "succeeded", status: "全部完成" },
  { action: "dismiss", button: "取消接力", before: "pending", receipt: "dismissed", after: "dismissed", status: "已取消接力" },
  { action: "dismiss", button: "取消接力", before: "running", receipt: "stopping", after: "stopping", status: "正在停止" },
])("原 $action 响应丢失后手动核对 $receipt 原键，只读回执并重新读原申请", async sample => {
  const calls: { url: string; method?: string; body?: string; key: string | null; cache?: string }[] = [];
  let found = false;
  const unrelated = JSON.stringify([{ path: "/api/v1/direct-chats/side/read", method: "POST", key: "other",
    body: { through_message_id: "untouched" } }]);
  localStorage.setItem("aw:v1:writes", unrelated);
  vi.stubGlobal("fetch", vi.fn(async (url: string, init: RequestInit) => {
    const key = new Headers(init.headers).get("Idempotency-Key");
    calls.push({ url, method: init.method, body: init.body ? String(init.body) : undefined, key, cache: init.cache });
    if (url === path && init.method === "POST") throw new Error();
    if (url === receiptPath) {
      found = true;
      return Response.json({ id: plan.id, state: sample.receipt });
    }
    if (!found) return Response.json({ ...plan, state: sample.before });
    return Response.json({ ...finished, state: sample.after });
  }));
  const view = render(card());
  fireEvent.click(await screen.findByRole("button", { name: sample.button }));
  expect(await screen.findByRole("alert")).toHaveTextContent("已保留原请求");
  const original = calls.find(call => call.method === "POST")!;
  expect(original.url).toBe(path);
  expect(original.key).toBeTruthy();
  expect(original.body).toBe(JSON.stringify({ action: sample.action }));
  expect(JSON.parse(localStorage.getItem(slot)!)).toEqual({ key: original.key, action: sample.action });
  view.unmount();
  render(card());
  const check = await screen.findByRole("button", { name: "核对原回执" });
  expect(calls.filter(call => call.method === "POST")).toEqual([original]);
  expect(screen.queryByRole("button", { name: "下载 review.md" })).toBeNull();
  const prior = calls.length;
  fireEvent.click(check);
  fireEvent.click(check);
  expect(await screen.findByText(sample.status)).toBeVisible();
  expect(calls.slice(prior)).toEqual([
    { url: receiptPath, method: "POST", key: original.key, body: original.body, cache: "no-store" },
    { url: path, method: "GET", key: null, body: undefined, cache: "no-store" },
  ]);
  expect(calls.filter(call => call.method === "POST" && call.url === path)).toHaveLength(1);
  expect(localStorage.getItem(slot)).toBeNull();
  expect(localStorage.getItem("aw:v1:writes")).toBe(unrelated);
  expect(screen.queryByRole("button", { name: "确认接力" })).toBeNull();
  expect(screen.queryByRole("button", { name: "核对原回执" })).toBeNull();
  if (sample.after === "succeeded") expect(screen.getByRole("button", { name: "下载 review.md" })).toBeVisible();
  else expect(screen.queryByRole("button", { name: "下载 review.md" })).toBeNull();
});

it.each([
  { label: "未找到", reply: () => Response.json({ error: { code: "not_found" } }, { status: 404 }) },
  { label: "回查的 412 不等于首次审批被拒", reply: () => Response.json({ error: { code: "precondition_failed" } }, { status: 412 }) },
  { label: "断线", reply: () => { throw new Error(); } },
  { label: "服务错误", reply: () => Response.json({ error: { code: "unavailable" } }, { status: 503 }) },
  { label: "未确认状态码", reply: () => Response.json({ id: plan.id, state: "running" }, { status: 202 }) },
  { label: "空响应", reply: () => new Response(null, { status: 204 }) },
  { label: "错原单", reply: () => Response.json({ id: "another", state: "running" }) },
  { label: "混用取消回执", reply: () => Response.json({ id: plan.id, state: "dismissed" }) },
  { label: "带额外字段", reply: () => Response.json({ id: plan.id, state: "running", steps }) },
])("回执$label 时保留未决，即使原申请读到成功也不得交付", async ({ reply }) => {
  const saved = JSON.stringify({ key: "original-key", action: "confirm" });
  localStorage.setItem(slot, saved);
  const posted = vi.fn();
  vi.stubGlobal("fetch", vi.fn(async (url: string, init: RequestInit) => {
    if (init.method === "GET") return Response.json(finished);
    posted(url, new Headers(init.headers).get("Idempotency-Key"), JSON.parse(String(init.body)));
    return reply();
  }));
  render(card());
  fireEvent.click(await screen.findByRole("button", { name: "核对原回执" }));
  expect(await screen.findByRole("alert")).toHaveTextContent("未核实原回执");
  expect(screen.queryByRole("button", { name: /接力|下载|查看 review/ })).toBeNull();
  expect(localStorage.getItem(slot)).toBe(saved);
  expect(posted).toHaveBeenCalledExactlyOnceWith(receiptPath, "original-key", { action: "confirm" });
});

it.each(["原申请未推进", "申请已换聊", "重新读取失败", "读取时换键"])("有效回执后%s不能解除当前未决", async problem => {
  const first = JSON.stringify({ key: "first", action: "confirm" });
  const second = JSON.stringify({ key: "second", action: "dismiss" });
  localStorage.setItem(slot, first);
  const seen: string[] = [];
  vi.stubGlobal("fetch", vi.fn(async (url: string, init: RequestInit) => {
    seen.push(init.method + " " + url);
    if (url === receiptPath) return Response.json({ id: plan.id, state: "running" });
    if (seen.length === 1) return Response.json(plan);
    if (problem === "读取时换键") localStorage.setItem(slot, second);
    if (problem === "重新读取失败") throw new Error();
    if (problem === "申请已换聊") return Response.json({ ...finished, chat_id: "other" });
    return Response.json(problem === "原申请未推进" ? plan : finished);
  }));
  render(card());
  fireEvent.click(await screen.findByRole("button", { name: "核对原回执" }));
  expect(await screen.findByRole("alert")).toHaveTextContent("已保留原请求");
  expect(seen).toEqual(["GET " + path, "POST " + receiptPath, "GET " + path]);
  expect(localStorage.getItem(slot)).toBe(problem === "读取时换键" ? second : first);
  expect(screen.queryByRole("button", { name: /接力|查看 review|下载/ })).toBeNull();
});

it("切出原聊后迟到的原键回执不能解除未决或泄露内容", async () => {
  const saved = JSON.stringify({ key: "first", action: "confirm" });
  localStorage.setItem(slot, saved);
  let finish!: (value: Response) => void;
  const late = new Promise<Response>(resolve => { finish = resolve; });
  const calls: string[] = [];
  vi.stubGlobal("fetch", vi.fn(async (url: string) => {
    calls.push(url);
    return url === receiptPath ? late : Response.json(finished);
  }));
  const view = render(card());
  fireEvent.click(await screen.findByRole("button", { name: "核对原回执" }));
  view.rerender(card({ list: { ...list, current: "another" } }));
  await act(async () => { finish(Response.json({ id: plan.id, state: "running" })); await late; });
  expect(calls).toEqual([path, receiptPath]);
  expect(localStorage.getItem(slot)).toBe(saved);
  expect(screen.queryByText(steps[0].content)).toBeNull();
  expect(screen.queryByRole("button", { name: /接力|下载|查看 review/ })).toBeNull();
});

it("接力回执必须携带原键，恢复私聊已读只查已读回执", async () => {
  const saved = JSON.stringify({ key: "relay", action: "confirm" });
  localStorage.setItem(slot, saved);
  const readPath = "/api/v1/direct-chats/source/read";
  localStorage.setItem("aw:v1:writes", JSON.stringify([{ method: "POST", path: readPath, key: "only-read",
    body: { through_message_id: "last" } }]));
  const fetch = vi.fn(async (url: string, init: RequestInit) => {
    expect(url).toBe(readPath + "/receipt");
    expect(new Headers(init.headers).get("Idempotency-Key")).toBe("only-read");
    return Response.json({ id: chat.id, through_message_id: "last" });
  });
  vi.stubGlobal("fetch", fetch);
  await expect(request(receiptPath, { method: "POST", body: { action: "confirm" } })).rejects.toMatchObject({ status: 400 });
  expect(fetch).not.toHaveBeenCalled();
  await restoreDirectReadReceipts(new AbortController().signal);
  expect(fetch).toHaveBeenCalledOnce();
  expect(localStorage.getItem(slot)).toBe(saved);
  expect(JSON.parse(localStorage.getItem("aw:v1:writes")!)).toEqual([]);
});

it.each(["审校和校对", ""])("悬浮名片启用时接力卡仍只显示获准职责“%s”，同名收件人只打开原资料", async role => {
  const recipient = { ...editor, role: "仅供个人的角色标记", provider_id: "private-provider", model: "private-model" };
  const bots = [owner, author, { ...editor, id: "other" }, recipient];
  const contact = vi.fn();
  const mention = vi.fn();
  const fetch = vi.fn(async (_url: string, _init: RequestInit) => Response.json({
    ...plan, steps: [steps[0], { ...steps[1], public_role: role }],
  }));
  vi.stubGlobal("fetch", fetch);
  render(<BotLinks bots={bots} onOpen={profile} onMessage={contact} onMention={mention}>
    <BotRelay direct={chat} proposal={proposal} access={{ ...access, bots }} list={list} active revision={1} />
  </BotLinks>);
  const trigger = await screen.findByRole("button", { name: "查看 Bot 审稿人 editor" });
  expect(screen.getByText(role || "尚未公开职责。")).toBeVisible();
  vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout", "Date"] });
  try {
    fireEvent.pointerEnter(trigger, { pointerType: "mouse", buttons: 0, clientX: 10, clientY: 10 });
    act(() => { vi.advanceTimersByTime(400); });
    expect(screen.queryByRole("dialog")).toBeNull();
    expect(document.body).not.toHaveTextContent(/仅供个人的角色标记|private-provider|private-model/);
    fireEvent.click(trigger);
  } finally {
    vi.useRealTimers();
  }
  expect(profile).toHaveBeenCalledExactlyOnceWith(editor.id);
  expect(contact).not.toHaveBeenCalled();
  expect(mention).not.toHaveBeenCalled();
  expect(fetch.mock.calls.map(([url, init]) => [url, init.method])).toEqual([[path, "GET"]]);
});

it.each(["succeeded", "unknown"] as const)("旧窗口的审批被明确拒绝后按原申请核实 %s", async state => {
  let current: Relay = plan;
  const writes = vi.fn();
  vi.stubGlobal("fetch", vi.fn(async (url: string, init: RequestInit) => {
    if (init.method !== "POST") return Response.json(current);
    writes(url, JSON.parse(String(init.body)));
    current = state === "succeeded" ? finished : {
      ...plan, state, delivery_chat_id: receiving.id,
      steps: [{ ...steps[0], state: "succeeded" }, { ...steps[1], state: "unknown" }],
    };
    return Response.json({ error: { code: "precondition_failed" } }, { status: 412 });
  }));
  render(card());
  fireEvent.click(await screen.findByRole("button", { name: "确认接力" }));
  if (state === "succeeded") {
    expect(await screen.findByRole("button", { name: "查看 review.md" })).toBeVisible();
    expect(screen.queryByRole("button", { name: "核对原交接" })).toBeNull();
  } else {
    fireEvent.click(await screen.findByRole("button", { name: "核对原交接" }));
    expect(list.open).toHaveBeenCalledExactlyOnceWith(receiving.id);
    expect(screen.queryByRole("button", { name: /下载|查看 review/ })).toBeNull();
  }
  expect(writes).toHaveBeenCalledExactlyOnceWith(path, { action: "confirm" });
  expect(screen.queryByRole("button", { name: "确认接力" })).toBeNull();
});
