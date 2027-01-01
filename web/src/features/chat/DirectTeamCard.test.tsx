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
  const view = render(card());
  fireEvent.click(await screen.findByRole("button", { name: "创建 1 个 Bot" }));
  await waitFor(() => expect(screen.getByText("已创建")).toBeVisible());
  expect(writes).toHaveBeenCalledOnce();
  expect(screen.queryByText(/写入结果未知|正在核对组队结果/)).toBeNull();
  expect(screen.queryByRole("button", { name: "创建 1 个 Bot" })).toBeNull();
  view.rerender(<DirectTeamCard chat="chat-a" message="reply" revision={1} fresh={false} readOnly={false} />);
  expect(screen.getByText("已创建")).toBeVisible();
  expect(screen.queryByText(/写入结果未知|正在核对组队结果/)).toBeNull();
});

const team = {
  ...proposal, review: "review-one", can_publish: true,
  bots: [...proposal.bots, { name: "文案助手", role: "撰写产品文案", avatar: { shape: "egg", tint: "cyan" } }],
};
const created = { ...team, state: "created", review: "review-two", bots: team.bots.map((bot, i) => ({ ...bot, bot_id: "member-" + i })) };
const group = { name: "发布团队", project_id: "project", channel_id: "channel" };
const grouped = { ...created, review: undefined, can_publish: false, group };
const list = () => ({
  botRevision: 1, projectRevision: 1, providerRevision: 1, refreshProjects: vi.fn(), refresh: vi.fn(),
  open: vi.fn(), openGroup: vi.fn(), manageBots: vi.fn(),
});

it.each([false, true])("一键建群时只提交原审核版本，额外公开职责由本人选择 %s", async publish => {
  const navigation = list();
  const writes = vi.fn();
  vi.stubGlobal("fetch", vi.fn(async (_url: string, init: RequestInit) => {
    if (init.method === "POST") writes(JSON.parse(String(init.body)));
    return Response.json(writes.mock.calls.length ? { ...grouped, roles_published: publish } : team);
  }));
  render(<DirectTeamCard chat="chat-a" message="reply" revision={1} readOnly={false} list={navigation} />);
  const control = await screen.findByRole("switch", { name: "向工作区公开以上职责" });
  expect(control).not.toBeChecked();
  expect(screen.getByText(/同一主机上的 2 到 6 个 Bot/)).toBeVisible();
  if (publish) fireEvent.click(control);
  expect(writes).not.toHaveBeenCalled();
  fireEvent.click(screen.getByRole("button", { name: "创建并建群" }));
  const open = await screen.findByRole("button", { name: "打开群聊" });
  expect(writes).toHaveBeenCalledExactlyOnceWith({ action: "create_group", review: "review-one", ...(publish ? { publish_roles: true } : {}) });
  expect(!!screen.queryByText("以上职责已向工作区公开。")).toBe(publish);
  fireEvent.click(open);
  expect(navigation.openGroup).toHaveBeenCalledExactlyOnceWith(group.project_id, group.channel_id);
  expect(localStorage.getItem("aw:v1:writes")).toBeNull();
});

it("直接创建的团队可以再建群，切换资料版本后必须重新授权公开", async () => {
  let snapshot = created;
  const writes = vi.fn();
  vi.stubGlobal("fetch", vi.fn(async (_url: string, init: RequestInit) => {
    if (init.method === "POST") {
      writes(JSON.parse(String(init.body)));
      throw new Error("响应丢失");
    }
    return Response.json(writes.mock.calls.length ? grouped : snapshot);
  }));
  const view = render(<DirectTeamCard chat="chat-a" message="reply" revision={1} readOnly={false} />);
  const consent = await screen.findByRole("switch");
  fireEvent.click(consent);
  expect(consent).toBeChecked();
  snapshot = { ...created, review: "rechecked" };
  view.rerender(<DirectTeamCard chat="chat-a" message="reply" revision={2} readOnly={false} />);
  await waitFor(() => expect(screen.getByRole("switch")).not.toBeChecked());
  fireEvent.click(screen.getByRole("button", { name: "为 2 个 Bot 建群" }));
  expect(await screen.findByText("群聊「发布团队」")).toBeVisible();
  expect(writes).toHaveBeenCalledExactlyOnceWith({ action: "group", review: "rechecked" });
  expect(screen.queryByRole("switch")).toBeNull();
});

it("错误的建群回执只回查原消息，不打开错群或复用公开许可", async () => {
  const navigation = list();
  const writes = vi.fn();
  vi.stubGlobal("fetch", vi.fn(async (_url: string, init: RequestInit) => {
    if (init.method !== "POST") return Response.json(created);
    writes();
    return Response.json({ ...grouped, bots: grouped.bots.slice().reverse() });
  }));
  render(<DirectTeamCard chat="chat-a" message="reply" revision={1} readOnly={false} list={navigation} />);
  fireEvent.click(await screen.findByRole("switch"));
  fireEvent.click(screen.getByRole("button", { name: "为 2 个 Bot 建群" }));
  expect(await screen.findByText("正在核对组队结果，请稍候。")).toBeVisible();
  expect(writes).toHaveBeenCalledOnce();
  expect(navigation.openGroup).not.toHaveBeenCalled();
  expect(screen.queryByRole("button", { name: "打开群聊" })).toBeNull();
  expect(screen.getByRole("switch")).not.toBeChecked();
});

it("未满足人数、已移除群聊和只读历史无建群入口", async () => {
  for (const [item, readOnly] of [
    [{ ...proposal, state: "created", review: "single" }, false],
    [{ ...grouped, group: { project_id: "" } }, false],
    [team, true],
    [grouped, true],
  ] as const) {
    vi.stubGlobal("fetch", vi.fn(async () => Response.json(item)));
    const view = render(<DirectTeamCard chat="chat-a" message="reply" revision={1} readOnly={readOnly} list={list()} />);
    await screen.findByRole("region", { name: "Bot 团队方案" });
    if (item.bots.length === 1) expect(screen.getByText(/建群需要同一主机/)).toBeVisible();
    if (!readOnly && "group" in item) expect(screen.getByText("群聊已归档或移除。")).toBeVisible();
    expect(screen.queryByRole("switch")).toBeNull();
    expect(screen.queryByRole("button", { name: /建群|打开群聊/ })).toBeNull();
    view.unmount();
  }
});

it("一人撤回公开职责时，回查期间立即移除公开声明并保留原分工", async () => {
  const before = { ...grouped, roles_published: true };
  let resolve!: (value: Response) => void;
  const pending = new Promise<Response>(done => { resolve = done; });
  const reads = vi.fn().mockResolvedValueOnce(Response.json(before)).mockReturnValueOnce(pending);
  vi.stubGlobal("fetch", reads);
  const renderCard = (botRevision: number) =>
    <DirectTeamCard chat="chat-a" message="reply" revision={1} fresh readOnly={false} list={{ ...list(), botRevision }} />;
  const view = render(renderCard(1));
  expect(await screen.findByText("以上职责已向工作区公开。")).toBeVisible();
  view.rerender(renderCard(2));
  expect(screen.queryByText("以上职责已向工作区公开。")).toBeNull();
  expect(screen.getByText("调研顾客需求")).toBeVisible();
  expect(screen.queryByRole("button", { name: "打开群聊" })).toBeNull();
  resolve(Response.json(grouped));
  expect(await screen.findByRole("button", { name: "打开群聊" })).toBeEnabled();
  expect(screen.queryByText("以上职责已向工作区公开。")).toBeNull();
  expect(reads).toHaveBeenCalledTimes(2);
});

it("失去连接时停止显示旧公开声明，重连须等同一方案的新回执", async () => {
  const before = { ...grouped, roles_published: true };
  let resolve!: (value: Response) => void;
  const pending = new Promise<Response>(done => { resolve = done; });
  const reads = vi.fn().mockResolvedValueOnce(Response.json(before)).mockReturnValueOnce(pending);
  vi.stubGlobal("fetch", reads);
  const renderCard = (fresh: boolean) =>
    <DirectTeamCard chat="chat-a" message="reply" revision={1} fresh={fresh} readOnly={false} list={list()} />;
  const view = render(renderCard(true));
  expect(await screen.findByText("以上职责已向工作区公开。")).toBeVisible();
  view.rerender(renderCard(false));
  expect(screen.queryByText("以上职责已向工作区公开。")).toBeNull();
  expect(screen.getByText("撰写产品文案")).toBeVisible();
  expect(screen.queryByRole("button")).toBeNull();
  expect(reads).toHaveBeenCalledOnce();
  view.rerender(renderCard(true));
  expect(screen.queryByText("以上职责已向工作区公开。")).toBeNull();
  resolve(Response.json(before));
  expect(await screen.findByText("以上职责已向工作区公开。")).toBeVisible();
  expect(reads).toHaveBeenCalledTimes(2);
});

it.each(["拒绝", "断线"])("其他窗口先建群不能替代本次公开授权，保留%s提示", async reason => {
  const writes = vi.fn();
  vi.stubGlobal("fetch", vi.fn(async (_url: string, init: RequestInit) => {
    if (init.method === "POST") {
      writes(JSON.parse(String(init.body)));
      if (reason === "断线") throw new Error("响应丢失");
      return Response.json({ error: { code: "conflict", message: "组队方案已处理，请查看最新结果" } }, { status: 409 });
    }
    return Response.json(writes.mock.calls.length ? grouped : team);
  }));
  render(<DirectTeamCard chat="chat-a" message="reply" revision={1} readOnly={false} list={list()} />);
  fireEvent.click(await screen.findByRole("switch"));
  fireEvent.click(screen.getByRole("button", { name: "创建并建群" }));
  expect(await screen.findByRole("button", { name: "打开群聊" })).toBeVisible();
  expect(writes).toHaveBeenCalledExactlyOnceWith({ action: "create_group", review: "review-one", publish_roles: true });
  expect(screen.queryByText("以上职责已向工作区公开。")).toBeNull();
  expect(screen.getByText(reason === "断线" ? /写入结果未知/ : "组队方案已处理，请查看最新结果")).toBeVisible();
});
