import { act, fireEvent, render, renderHook, screen } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import { GeneralSettings, LanguagePicker } from "./GeneralSettings";
import { restoreLocale } from "../i18n";
import { restorePreferences, startPreferences } from "../preferences";
import { useEvents } from "../api/events";
import { useDecisionReminders } from "../features/inbox/Inbox";
import type { Decision } from "../api/types";

afterEach(() => {
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
  localStorage.clear();
  restoreLocale();
  act(restorePreferences);
});

it("无法访问本地存储时仍能切换语言，并提示偏好不会保存", async () => {
  vi.spyOn(Storage.prototype, "getItem").mockImplementation(() => { throw Error("denied"); });
  vi.spyOn(Storage.prototype, "setItem").mockImplementation(() => { throw Error("denied"); });
  restoreLocale();
  render(<LanguagePicker />);
  fireEvent.click(screen.getByRole("button", { name: "English" }));
  expect(await screen.findByRole("alert")).toHaveTextContent(/Could not save your language preference/);
  expect(screen.getByRole("group", { name: "Interface language" })).toBeVisible();
});

async function openSettings() {
  vi.stubGlobal("fetch", async () => Response.json({ enabled: true, version: 1 }));
  const view = render(<GeneralSettings botRevision={0} />);
  await screen.findByRole("switch", { name: "Bot 间互发消息" });
  return view;
}

const option = (name: string) => screen.getByRole("button", { name });
const toggle = (name: string) => screen.getByRole("switch", { name });

it("通用页切换主题、字号和发送键后重开仍生效，系统主题只在跟随时更新", async () => {
  const media = Object.assign(new EventTarget(), { matches: false });
  vi.stubGlobal("matchMedia", () => media);
  startPreferences();
  const view = await openSettings();
  expect(option("深色")).toHaveAttribute("aria-pressed", "true");
  expect(option("Enter")).toHaveAttribute("aria-pressed", "true");
  fireEvent.click(option("跟随系统"));
  media.matches = true;
  media.dispatchEvent(new Event("change"));
  expect(document.documentElement).toHaveAttribute("data-theme", "light");
  fireEvent.click(option("浅色"));
  media.matches = false;
  media.dispatchEvent(new Event("change"));
  expect(document.documentElement).toHaveAttribute("data-theme", "light");
  fireEvent.click(option("大"));
  fireEvent.click(option("Ctrl + Enter"));
  expect(document.documentElement).toHaveAttribute("data-font-size", "large");
  view.unmount();
  restorePreferences();
  await openSettings();
  for (const name of ["浅色", "大", "Ctrl + Enter"]) expect(option(name)).toHaveAttribute("aria-pressed", "true");
  expect(screen.getByText("按 Enter 换行。")).toBeVisible();
  fireEvent.click(option("English"));
  expect(await screen.findByRole("heading", { name: "Appearance" })).toBeVisible();
  expect(option("Light")).toHaveAttribute("aria-pressed", "true");
  expect(toggle("Desktop notifications")).not.toBeChecked();
});

it("保存失败保留窗口选项并告知用户，恢复存储后清除提示", async () => {
  const fail = vi.spyOn(Storage.prototype, "setItem").mockImplementation(() => { throw Error("full"); });
  await openSettings();
  fireEvent.click(option("小"));
  expect(document.documentElement).toHaveAttribute("data-font-size", "small");
  expect(screen.getByRole("alert")).toHaveTextContent("仅在当前窗口生效");
  fail.mockRestore();
  fireEvent.click(option("标准"));
  expect(screen.queryByRole("alert")).toBeNull();
});

it("不支持通知时不显示已授权，也不展开子项", async () => {
  vi.stubGlobal("Notification", undefined);
  await openSettings();
  expect(toggle("桌面通知")).toBeDisabled();
  expect(toggle("桌面通知")).not.toBeChecked();
  expect(toggle("桌面通知")).toHaveAccessibleDescription("当前浏览器不支持桌面通知。");
  expect(screen.queryByRole("switch", { name: "任务完成" })).toBeNull();
});

function notificationApi(answer: NotificationPermission) {
  const display = vi.fn();
  class Notices {
    static permission: NotificationPermission = "default";
    static requestPermission = vi.fn(async () => Notices.permission = answer);
    get silent() { return false; }
    constructor(title: string, options: NotificationOptions) { display(title, options); }
  }
  vi.stubGlobal("Notification", Notices);
  return { Notices, display };
}

it.each(["denied", "default"] as const)("主动开启才请求通知授权，授权结果为 %s 时仍为关闭", async answer => {
  const { Notices } = notificationApi(answer);
  await openSettings();
  expect(Notices.requestPermission).not.toHaveBeenCalled();
  fireEvent.click(toggle("桌面通知"));
  await screen.findByText(answer === "denied" ? /已被阻止/ : /尚未获得通知权限/);
  expect(Notices.requestPermission).toHaveBeenCalledOnce();
  expect(toggle("桌面通知")).not.toBeChecked();
  expect(screen.queryByRole("switch", { name: "任务完成" })).toBeNull();
});

it("保留通知子项，只在真实完成和新待办出现时提醒，授权撤销立即停用", async () => {
  const { display, Notices } = notificationApi("granted");
  startPreferences();
  await openSettings();
  fireEvent.click(toggle("桌面通知"));
  await screen.findByRole("switch", { name: "任务完成" });
  fireEvent.click(toggle("通知声音"));
  fireEvent.click(toggle("需要我确认"));
  fireEvent.click(toggle("桌面通知"));
  expect(screen.queryByRole("switch", { name: "需要我确认" })).toBeNull();
  act(restorePreferences);
  fireEvent.click(toggle("桌面通知"));
  expect(toggle("需要我确认")).not.toBeChecked();
  expect(toggle("通知声音")).not.toBeChecked();
  expect(Notices.requestPermission).toHaveBeenCalledOnce();

  const source = new EventTarget();
  vi.stubGlobal("EventSource", class extends EventTarget {
    constructor() { super(); return source; }
  });
  Object.assign(source, { close: vi.fn() });
  const hidden = vi.spyOn(document, "hidden", "get").mockReturnValue(true);
  renderHook(() => useEvents());
  const send = (id: string, completed: boolean) => act(() => {
    source.dispatchEvent(new MessageEvent("task", { data: JSON.stringify({ type: "task", id, task_completed: completed }) }));
  });
  send("update", false);
  expect(display).not.toHaveBeenCalled();
  send("done", true);
  send("done", true);
  expect(display).toHaveBeenCalledExactlyOnceWith("ct0x", expect.objectContaining({ body: "有任务已完成，请在工作区查看结果。", silent: true }));
  hidden.mockRestore();
  fireEvent.click(toggle("任务完成"));
  send("another", true);
  const item: Decision = {
    project_id: "p", channel_id: "c", id: "one", author_member_id: "a", source_message_id: "m",
    kind: "decision", relay: "task_owner", version: 1, status: "open", created_at: "2026-12-01T00:00:00Z",
    question: { text: "不应显示在通知中的正文" },
  };
  const waiting = new Set<string>();
  const { rerender } = renderHook((items: Decision[]) => useDecisionReminders(items, waiting, false), { initialProps: [item] });
  rerender([{ ...item, id: "two" }]);
  expect(display).toHaveBeenCalledOnce();
  fireEvent.click(toggle("需要我确认"));
  rerender([{ ...item, id: "three" }]);
  rerender([{ ...item, id: "three" }]);
  expect(display).toHaveBeenCalledTimes(2);
  expect(display).toHaveBeenLastCalledWith("ct0x", expect.objectContaining({ body: "有新事项需要你确认，请查看收件箱。", silent: true }));
  Notices.permission = "denied";
  act(() => { window.dispatchEvent(new Event("focus")); });
  expect(toggle("桌面通知")).not.toBeChecked();
  rerender([{ ...item, id: "four" }]);
  expect(display).toHaveBeenCalledTimes(2);
});
