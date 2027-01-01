import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import type { DirectChat } from "../../api/types";
import { setLocale } from "../../i18n";
import { BotLinks } from "./BotLink";
import { DirectRoutineCard, RoutineNotice } from "./DirectRoutineCard";

const chat: DirectChat = {
  id: "market", bot_id: "spring", title: "花店", bot_name: "茉莉", created_at: "", updated_at: "", unread: 0, bot_avatar: { shape: "star", tint: "orange" },
};
const task = { kind: "direct_chat", bot_id: chat.bot_id, direct_chat_id: chat.id, content: "汇总销售日报" };
const rule = { kind: "weekly", timezone: "America/New_York", time: "09:00", weekdays: [1, 2, 3, 4, 5] };
const next = "2099-03-09T13:00:00Z";
const plan = {
  chat_id: chat.id, message_id: "preview", source_id: "message", review_id: "review", state: "pending",
  title: "销售日报", target: task, rule, timezone: rule.timezone, next_at: next, expires_at: next,
};
const saved = { id: "entry", executor_bot_id: chat.bot_id, version: 1, state: "active", title: plan.title, target: task, rule, next_at: next };
const created = { ...plan, state: "created", saved, notice_id: "notice" };
const card = (revision = 1) => <DirectRoutineCard chat={chat} message="preview" revision={revision} />;

afterEach(async () => {
  vi.unstubAllGlobals();
  localStorage.clear();
  history.replaceState(null, "", "/");
  await setLocale("zh-CN", false);
});

it("定时方案的下一次目标时间与本地时间来自同一个时刻，确认只交回原提案，不把内容写入待确认清单", async () => {
  const writes = vi.fn();
  vi.stubGlobal("fetch", async (path: string, init: RequestInit) => {
    if (init.method !== "POST") return Response.json(plan);
    writes(path, JSON.parse(String(init.body)), new Headers(init.headers).has("Idempotency-Key"));
    return Response.json(created);
  });
  const view = render(card());
  expect(await screen.findByText("汇总销售日报")).toBeVisible();
  expect(screen.getByText("周一至周五 09:00")).toBeVisible();
  expect(screen.getByText("茉莉 · 花店")).toBeVisible();
  expect(Array.from(view.container.querySelectorAll("time")).map(time => time.dateTime)).toEqual([next, next]);
  expect(writes).not.toHaveBeenCalled();
  fireEvent.click(screen.getByRole("button", { name: "添加" }));
  expect(await screen.findByText("已确认")).toBeVisible();
  expect(writes).toHaveBeenCalledExactlyOnceWith("/api/v1/direct-chats/market/routines/preview", { action: "add", review_id: "review" }, true);
  expect(screen.queryByText("已创建定时工作")).toBeNull();
  expect(localStorage.getItem("aw:v1:writes")).toBeNull();
  view.unmount();
  await setLocale("en-US", false);
  render(<RoutineNotice content="已创建定时工作「销售日报」" />);
  expect(screen.getByText("Created routine")).toBeVisible();
  expect(screen.getByText("销售日报")).toBeVisible();
});

it("定时方案跨日或越过执行时刻需要重新预览，旧卡片不能直接添加", async () => {
  const writes = vi.fn();
  vi.stubGlobal("fetch", async (_path: string, init: RequestInit) => {
    if (init.method === "POST") writes(JSON.parse(String(init.body)));
    return Response.json(writes.mock.calls.length ? { ...plan, review_id: "renewed" } : { ...plan, expires_at: "2001-05-06T00:00:00Z" });
  });
  render(card());
  expect(await screen.findByText("已过期")).toBeVisible();
  expect(screen.queryByRole("button", { name: "添加" })).toBeNull();
  fireEvent.click(screen.getByRole("button", { name: "重新预览" }));
  await waitFor(() => expect(screen.getByRole("button", { name: "添加" })).toBeEnabled());
  expect(writes).toHaveBeenCalledExactlyOnceWith({ action: "refresh", review_id: plan.review_id });
});

it.each([false, true])("定时方案的操作响应丢失后只读原卡，写入已完成 %s", async complete => {
  const writes = vi.fn();
  vi.stubGlobal("fetch", async (_path: string, init: RequestInit) => {
    if (init.method === "POST") {
      writes();
      throw new Error("连接关闭");
    }
    return Response.json(complete && writes.mock.calls.length ? created : plan);
  });
  render(card());
  fireEvent.click(await screen.findByRole("button", { name: "添加" }));
  await screen.findByText(complete ? "已确认" : "提交结果待核对，请重新读取原方案。");
  expect(screen.queryByRole("button", { name: "添加" })).toBeNull();
  expect(writes).toHaveBeenCalledOnce();
});

it("定时方案失败时拒绝跨项目和旧身份正文，忽略后保留状态", async () => {
  let current = plan;
  vi.stubGlobal("fetch", async (_path: string, init: RequestInit) => {
    if (init.method === "POST") return Response.json({ ...current, state: "dismissed" });
    return Response.json(current);
  });
  const view = render(card());
  expect(await screen.findByText(task.content)).toBeVisible();
  current = { ...plan, target: { ...task, direct_chat_id: "other" } };
  view.rerender(card(2));
  expect(await screen.findByText("定时方案与当前私聊不符。")).toBeVisible();
  expect(screen.queryByText(task.content)).toBeNull();
  current = plan;
  fireEvent.click(screen.getByRole("button", { name: "重新读取" }));
  fireEvent.click(await screen.findByRole("button", { name: "忽略" }));
  expect(await screen.findByText("已忽略")).toBeVisible();
});

it("定时方案修改保留原计划身份，未确认的版本不能显示成功", async () => {
  const change = { ...plan, previous: { ...saved, state: "paused", next_at: undefined, rule: { ...rule, time: "11:00" } } };
  vi.stubGlobal("fetch", async (_path: string, init: RequestInit) =>
    Response.json(init.method === "POST" ? { ...change, state: "updated", notice_id: "notice", saved: { ...saved, version: 7 } } : change));
  render(card());
  expect(await screen.findByText("周一至周五 11:00 · America/New_York")).toBeVisible();
  expect(screen.getByText(/仍将暂停/)).toBeVisible();
  fireEvent.click(screen.getByRole("button", { name: "确认修改" }));
  expect(await screen.findByText("提交结果待核对，请重新读取原方案。")).toBeVisible();
  expect(screen.queryByText("已确认")).toBeNull();
});

it.each([true, false])("跨日的单次定时方案按实际时刻决定能否再次预览，仍可执行 %s", async future => {
  const at = future ? next : "2002-01-02T10:00:00Z";
  vi.stubGlobal("fetch", async () => Response.json({ ...plan, state: "expired", rule: { kind: "once", at },
    expires_at: "2001-01-01T00:00:00Z", next_at: at }));
  render(card());
  await screen.findByText("已过期");
  if (future) expect(screen.getByRole("button", { name: "重新预览" })).toBeEnabled();
  else {
    expect(screen.getByText("执行时刻已过，请重新指定将来的时间。")).toBeVisible();
    expect(screen.queryByRole("button", { name: "重新预览" })).toBeNull();
  }
});

it("丢失的定时方案提交在过期后也能核对，不能把其他来源的已保存结果当作本次成功", async () => {
  let reads = 0;
  const writes = vi.fn();
  vi.stubGlobal("fetch", async (_path: string, init: RequestInit) => {
    if (init.method === "POST") {
      writes();
      throw new Error("连接关闭");
    }
    return Response.json([plan, { ...plan, state: "expired" }, { ...created, source_id: "another-message" }][reads++]);
  });
  render(card());
  fireEvent.click(await screen.findByRole("button", { name: "添加" }));
  await screen.findByText("已过期");
  expect(screen.queryByRole("button", { name: "重新预览" })).toBeNull();
  fireEvent.click(screen.getByRole("button", { name: "重新读取" }));
  expect(await screen.findByText("定时方案与当前私聊不符。")).toBeVisible();
  expect(screen.queryByText("已确认")).toBeNull();
  expect(writes).toHaveBeenCalledOnce();
});

it("重新预览丢失回执后核对到新版本，允许用户另行确认该版本", async () => {
  let version = "old";
  const writes = vi.fn();
  vi.stubGlobal("fetch", async (_path: string, init: RequestInit) => {
    if (init.method === "POST") {
      const body = JSON.parse(String(init.body));
      writes(body);
      if (body.action === "refresh") {
        version = "new";
        throw new Error("重新预览回执丢失");
      }
      return Response.json({ ...created, review_id: version });
    }
    return Response.json({ ...plan, review_id: version, state: version === "old" ? "expired" : "pending" });
  });
  render(card());
  fireEvent.click(await screen.findByRole("button", { name: "重新预览" }));
  fireEvent.click(await screen.findByRole("button", { name: "添加" }));
  expect(await screen.findByText("已确认")).toBeVisible();
  expect(writes.mock.calls).toEqual([[{ action: "refresh", review_id: "old" }], [{ action: "add", review_id: "new" }]]);
});

it("定时方案按当前私聊的 ID 显示目标头像与资料，缺少目录、同名和正文引用都不能接管", async () => {
  const current = { ...chat, project_id: "project", project_name: "订花" };
  const bot = { id: current.bot_id, name: current.bot_name, avatar: current.bot_avatar };
  const other = { ...bot, id: "other", avatar: { ...bot.avatar, shape: "cloud" } };
  const open = vi.fn();
  const message = vi.fn();
  const writes = vi.fn();
  const content = "茉莉和销售专员核对明细";
  vi.stubGlobal("fetch", async (_path: string, init: RequestInit) => {
    if (init.method === "POST") writes();
    return Response.json({ ...plan, target: { ...task, project_id: current.project_id, content } });
  });
  const show = (bots?: typeof bot[]) => <BotLinks bots={bots} onOpen={open} onMessage={message}>
    <DirectRoutineCard chat={current} message="preview" revision={1} />
  </BotLinks>;
  const view = render(show());
  const destination = (await screen.findByText("发送至")).nextElementSibling;
  expect(destination).toHaveTextContent("茉莉 · 花店 · 订花");
  expect(destination?.querySelector("svg")).toHaveAttribute("data-shape", "star");
  expect(screen.queryByRole("button", { name: /查看 Bot/ })).toBeNull();
  view.rerender(show([other]));
  expect(screen.queryByRole("button", { name: /查看 Bot/ })).toBeNull();
  expect(destination?.querySelector("svg")).toHaveAttribute("data-shape", "star");
  view.rerender(show([{ ...bot, name: "新名称" }, other]));
  expect(screen.queryByRole("button", { name: /查看 Bot/ })).toBeNull();
  expect(destination).toHaveTextContent("茉莉 · 花店 · 订花");
  view.rerender(show([bot, other]));
  const link = screen.getByRole("button", { name: "查看 Bot 茉莉 spring" });
  expect(link).toHaveTextContent("茉莉");
  expect(link.querySelector("svg")).toHaveAttribute("data-shape", "star");
  expect(destination).toHaveTextContent("茉莉 · 花店 · 订花");
  expect(screen.getByText(content).querySelector("button")).toBeNull();
  fireEvent.click(link);
  expect(open.mock.calls).toEqual([[current.bot_id]]);
  expect(message).not.toHaveBeenCalled();
  expect(writes).not.toHaveBeenCalled();
  expect(screen.getByRole("button", { name: "添加" })).toBeEnabled();
  view.rerender(show([other]));
  expect(screen.queryByRole("button", { name: /查看 Bot/ })).toBeNull();
});

it("核对提交结果时查看目标 Bot 不会再发起写入或解除锁定", async () => {
  const open = vi.fn();
  const writes = vi.fn();
  let disconnect!: () => void;
  vi.stubGlobal("fetch", async (_path: string, init: RequestInit) => {
    if (init.method !== "POST") return Response.json(plan);
    writes();
    return new Promise((_, reject) => {
      disconnect = () => reject(new Error("连接已断开"));
    });
  });
  const view = (hidden: boolean) => <BotLinks bots={[{ id: chat.bot_id, name: chat.bot_name, avatar: chat.bot_avatar }]} onOpen={open}>
    <div hidden={hidden}>{card()}</div>
  </BotLinks>;
  const root = render(view(false));
  fireEvent.click(await screen.findByRole("button", { name: "添加" }));
  await waitFor(() => expect(writes).toHaveBeenCalledOnce());
  fireEvent.click(screen.getByRole("button", { name: "查看 Bot 茉莉" }));
  root.rerender(view(true));
  disconnect();
  root.rerender(view(false));
  const warning = await screen.findByText("提交结果待核对，请重新读取原方案。");
  fireEvent.click(screen.getByRole("button", { name: "查看 Bot 茉莉" }));
  root.rerender(view(true));
  root.rerender(view(false));
  expect(warning).toBeVisible();
  expect(screen.queryByRole("button", { name: "添加" })).toBeNull();
  expect(open.mock.calls).toEqual([[chat.bot_id], [chat.bot_id]]);
  expect(writes).toHaveBeenCalledOnce();
});

it("原方案与通知都定位确认过的计划，通知读取失败或错配不跳转，不重写", async () => {
  const reads: [string, string | undefined][] = [];
  let notice = 0;
  vi.stubGlobal("fetch", async (path: string, init: RequestInit) => {
    reads.push([path, init.method]);
    if (path.endsWith("/notice")) {
      if (++notice === 1) throw Error("连接失败");
      if (notice === 2) return Response.json({ ...created, notice_id: "other" });
    }
    return Response.json(created);
  });
  const view = render(card());
  fireEvent.click(await screen.findByRole("button", { name: "查看计划" }));
  const locationAfter = location.hash;
  expect(new URLSearchParams(locationAfter.slice(4)).get("page")).toBe("automation");
  expect(new URLSearchParams(locationAfter.slice(4)).get("schedule")).toBe(saved.id);
  expect(new URLSearchParams(locationAfter.slice(4)).get("direct")).toBe(chat.id);
  view.unmount();
  history.replaceState(null, "", "/");
  render(<RoutineNotice content="已创建定时工作「销售日报」" chat={chat} message="notice" />);
  const button = screen.getByRole("button", { name: "查看计划「销售日报」" });
  expect(reads).toHaveLength(1);
  fireEvent.click(button);
  await screen.findByText("暂时无法读取计划，请重试。");
  expect(location.hash).toBe("");
  fireEvent.click(button);
  await screen.findByText("定时方案与当前私聊不符。");
  expect(location.hash).toBe("");
  fireEvent.click(button);
  await waitFor(() => expect(location.hash).toBe(locationAfter));
  expect(reads).toEqual([
    ["/api/v1/direct-chats/market/routines/preview", "GET"],
    ...Array(3).fill(["/api/v1/direct-chats/market/routines/notice", "GET"]),
  ]);
});

it("通知读取期间已离开对话，后到的结果不改变当前位置", async () => {
  let finish!: (response: Response) => void;
  vi.stubGlobal("fetch", () => new Promise<Response>(resolve => { finish = resolve; }));
  const view = render(<RoutineNotice content="已更新定时工作「销售日报」" chat={chat} message="notice" />);
  fireEvent.click(screen.getByRole("button", { name: "查看计划「销售日报」" }));
  view.unmount();
  history.replaceState(null, "", "/#aw?page=skills");
  finish(Response.json(created));
  await new Promise(resolve => setTimeout(resolve, 0));
  expect(location.hash).toBe("#aw?page=skills");
});

it.each([[403, "你没有查看此计划的权限。"], [404, "找不到原计划，请到「自动化」查看现有计划。"]] as const)(
  "通知查询返回 %i 时说明原因且不显示内部标识", async (status, description) => {
    vi.stubGlobal("fetch", async () => Response.json({ error: { code: "unavailable", message: "technical-reference" } }, { status }));
    render(<RoutineNotice content="已创建定时工作「销售日报」" chat={chat} message="notice" />);
    fireEvent.click(screen.getByRole("button", { name: "查看计划「销售日报」" }));
    expect(await screen.findByRole("alert")).toHaveTextContent(description);
    expect(screen.queryByText(/technical-reference/)).toBeNull();
    expect(location.hash).toBe("");
  },
);
