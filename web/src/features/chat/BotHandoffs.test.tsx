import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import { setLocale } from "../../i18n";
import { errorMessage } from "../../i18n/remote";
import { BotMessaging, HandoffApproval } from "./BotHandoffs";

afterEach(() => {
  vi.unstubAllGlobals();
  localStorage.clear();
});

const item = { id: "one", recipient_id: "a", recipient_name: "小圆", content: "核对名单" };

it("确认仅绑定当前交接，不允许从旧数据转发或把交接正文写入本机重试记录", async () => {
  const refresh = vi.fn();
  const view = (fresh: boolean) => <HandoffApproval chat="source" item={item} fresh={fresh} refresh={refresh} />;
  const writes: { path: string; body: unknown }[] = [];
  vi.stubGlobal("fetch", vi.fn(async (path: string, init: RequestInit) => {
    writes.push({ path, body: JSON.parse(String(init.body)) });
    return Response.json({ id: "one", state: "sent" });
  }));
  const { rerender } = render(view(false));
  const confirm = screen.getByRole("button", { name: "仅这一次" });
  expect(confirm).toBeDisabled();
  expect(screen.getByText("核对名单")).toBeVisible();
  expect(screen.getByText("发送给 小圆？")).toBeVisible();
  rerender(view(true));
  fireEvent.click(confirm);
  await waitFor(() => expect(refresh).toHaveBeenCalledOnce());
  expect(writes).toEqual([{ path: "/api/v1/direct-chats/source/handoffs/one", body: { action: "confirm" } }]);
  expect(screen.queryByRole("group", { name: "确认交接" })).toBeNull();
  expect(localStorage.getItem("aw:v1:writes")).toBeNull();
});

it("取消时不采信其他交接的成功回执", async () => {
  vi.stubGlobal("fetch", vi.fn(async () => Response.json({ id: "other", state: "dismissed" })));
  render(<HandoffApproval chat="source" item={item} fresh refresh={vi.fn()} />);
  fireEvent.click(screen.getByRole("button", { name: "取消交接" }));
  expect(await screen.findByText("交接回执不符，请核对原消息。")).toBeVisible();
});

it("敏感的旧交接只允许取消，不展示原文或提交确认", async () => {
  const writes: unknown[] = [];
  vi.stubGlobal("fetch", vi.fn(async (_: string, init: RequestInit) => {
    writes.push(JSON.parse(String(init.body)));
    return Response.json({ id: item.id, state: "dismissed" });
  }));
  render(<HandoffApproval chat="source" item={{ ...item, blocked: true }} fresh refresh={vi.fn()} />);
  expect(screen.getByText("交接含有敏感内容，已隐藏。请取消后重新填写。")).toBeVisible();
  expect(screen.queryByText(item.content)).toBeNull();
  expect(screen.queryByRole("button", { name: "仅这一次" })).toBeNull();
  fireEvent.click(screen.getByRole("button", { name: "取消交接" }));
  await waitFor(() => expect(screen.queryByRole("group", { name: "确认交接" })).toBeNull());
  expect(writes).toEqual([{ action: "dismiss" }]);
});

it("收件人无法核实时只允许取消，不展示旧名和正文", async () => {
  const writes: unknown[] = [];
  vi.stubGlobal("fetch", vi.fn(async (_: string, init: RequestInit) => {
    writes.push(JSON.parse(String(init.body)));
    return Response.json({ id: item.id, state: "dismissed" });
  }));
  render(<HandoffApproval chat="source" item={{ ...item, recipient_changed: true }} fresh refresh={vi.fn()} />);
  expect(screen.getByText("无法核实交接内容、收件人或当前权限，未发送。请取消后重新核对。")).toBeVisible();
  expect(screen.queryByText(item.content)).toBeNull();
  expect(screen.queryByText(/小圆/)).toBeNull();
  expect(screen.queryByRole("button", { name: "仅这一次" })).toBeNull();
  fireEvent.click(screen.getByRole("button", { name: "取消交接" }));
  await waitFor(() => expect(screen.queryByRole("group", { name: "确认交接" })).toBeNull());
  expect(writes).toEqual([{ action: "dismiss" }]);
});

it("英文界面说明整单没有发出", async () => {
  await setLocale("en-US", false);
  try {
    expect(errorMessage("多人分工或共享文件需要整份确认，未发送。单人交接请只写一位收件人的文字任务。"))
      .toBe("Multiple recipients or shared files require review of the whole request. Nothing was sent. Enter a text task for one recipient.");
  } finally {
    await setLocale("zh-CN", false);
  }
});

it("工作区互发开关以服务端版本提交，写后重新读取", async () => {
  let settings = { enabled: true, version: 4 };
  let reads = 0;
  const writes: unknown[] = [];
  vi.stubGlobal("fetch", vi.fn(async (path: string, init: RequestInit) => {
    if (path !== "/api/v1/me/bot-messaging") throw Error(path);
    if (init.method === "PUT") {
      writes.push(JSON.parse(String(init.body)));
      settings = { enabled: false, version: 5 };
    } else {
      reads++;
    }
    return Response.json(settings);
  }));
  render(<BotMessaging revision={0} />);
  const toggle = await screen.findByRole("switch", { name: "Bot 间互发消息" });
  expect(toggle).toHaveAttribute("aria-checked", "true");
  fireEvent.click(toggle);
  await waitFor(() => expect(toggle).toHaveAttribute("aria-checked", "false"));
  expect(writes).toEqual([{ enabled: false, version: 4 }]);
  expect(reads).toBeGreaterThan(1);
});
