import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import { DirectTeamCard } from "./DirectTeamCard";

const proposal = {
  chat_id: "chat-a", message_id: "reply", state: "pending", model: { provider_id: "test", model: "atlas" },
  bots: [{ name: "市场调研员", role: "调研顾客需求", avatar: { shape: "star", tint: "orange" } }],
};

const card = (readOnly = false) => <DirectTeamCard chat="chat-a" message="reply" revision={1} readOnly={readOnly} />;

afterEach(() => {
  vi.unstubAllGlobals();
  localStorage.clear();
});

it.each([["创建 1 个 Bot", "create", "created", "已创建"], ["忽略", "dismiss", "dismissed", "已忽略"]])(
  "在原消息%s后显示服务器回执，不在请求体里传入 Bot 配置", async (label, action, state, visible) => {
    const writes = vi.fn();
    vi.stubGlobal("fetch", vi.fn(async (url: string, init: RequestInit) => {
      if (init.method === "POST") {
        writes(url, JSON.parse(String(init.body)), new Headers(init.headers).has("Idempotency-Key"));
        return Response.json({ ...proposal, state });
      }
      return Response.json(proposal);
    }));
    render(card());
    expect(await screen.findByText("市场调研员")).toBeVisible();
    expect(screen.getByText("调研顾客需求")).toBeVisible();
    expect(writes).not.toHaveBeenCalled();
    fireEvent.click(screen.getByRole("button", { name: label }));
    expect(await screen.findByText(visible)).toBeVisible();
    expect(writes).toHaveBeenCalledExactlyOnceWith("/api/v1/direct-chats/chat-a/team-plans/reply", { action }, true);
    expect(screen.queryByRole("button", { name: label })).toBeNull();
    expect(localStorage.getItem("aw:v1:writes")).toBeNull();
  },
);

it("不展示别的私聊的方案，历史记录也不会留下可点击的确认入口", async () => {
  vi.stubGlobal("fetch", vi.fn(async () => Response.json({ ...proposal, chat_id: "other" })));
  const view = render(card());
  expect(await screen.findByText("无法核对组队方案。")).toBeVisible();
  expect(screen.queryByText("调研顾客需求")).toBeNull();
  view.unmount();
  vi.stubGlobal("fetch", vi.fn(async () => Response.json(proposal)));
  render(card(true));
  expect(await screen.findByText("市场调研员")).toBeVisible();
  expect(screen.queryByRole("button", { name: "创建 1 个 Bot" })).toBeNull();
});

it("操作响应丢失后读取服务端最终状态，不能自动重发", async () => {
  const writes = vi.fn();
  vi.stubGlobal("fetch", vi.fn(async (_url: string, init: RequestInit) => {
    if (init.method === "POST") {
      writes();
      throw new Error("响应丢失");
    }
    return Response.json({ ...proposal, state: writes.mock.calls.length ? "created" : "pending" });
  }));
  render(card());
  fireEvent.click(await screen.findByRole("button", { name: "创建 1 个 Bot" }));
  await waitFor(() => expect(screen.getByText("已创建")).toBeVisible());
  expect(writes).toHaveBeenCalledOnce();
  expect(screen.queryByRole("button", { name: "创建 1 个 Bot" })).toBeNull();
});
