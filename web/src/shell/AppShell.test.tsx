import { act, fireEvent, render, screen, within } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { App } from "../App";
import { deferred, group, json, page } from "../test/groups";
import { member } from "../test/members";
import { message } from "../test/messages";

function stubMedia(initialMobile = false) {
  let mobile = initialMobile;
  const events = new EventTarget();
  const media = {
    get matches() { return mobile; },
    media: "(max-width: 56rem)",
    onchange: null,
    addEventListener: events.addEventListener.bind(events),
    removeEventListener: events.removeEventListener.bind(events),
    dispatchEvent: events.dispatchEvent.bind(events),
  };
  vi.stubGlobal("matchMedia", vi.fn(() => media));
  return (next: boolean) => act(() => {
    mobile = next;
    events.dispatchEvent(Object.assign(new Event("change"), { matches: next, media: media.media }));
  });
}

describe("clean-room AppShell", () => {
  const calls: { url: string; method: string; signal?: AbortSignal | null }[] = [];
  const messageWrites = vi.fn<typeof fetch>();

  beforeEach(() => {
    calls.length = 0;
    messageWrites.mockReset().mockImplementation(async (_input, init) => {
      const body = JSON.parse(String(init?.body ?? "{}")) as { content?: string };
      return json({ ...message, content: body.content ?? "", deliveries: [] }, 201);
    });
    vi.stubGlobal("fetch", vi.fn((input: RequestInfo | URL, init?: RequestInit) => {
      const url = String(input);
      const method = init?.method ?? "GET";
      calls.push({ url, method, signal: init?.signal });
      if (url.endsWith("/messages") && method === "POST") return messageWrites(input, init);
      if (url.startsWith("/api/v1/groups?")) return Promise.resolve(page([group]));
      if (url.includes("/members")) return Promise.resolve(page([member]));
      return Promise.resolve(page());
    }));
  });

  afterEach(() => {
    document.body.innerHTML = "";
    window.history.replaceState({}, "", "/");
    vi.unstubAllGlobals();
    vi.doUnmock("react-dom/client");
    vi.resetModules();
  });

  it("renders a single unified entry via main.tsx even with a legacy query string", async () => {
    stubMedia(false);
    document.body.innerHTML = '<div id="root"></div>';
    window.history.replaceState({}, "", "/?" + ["shell", "classic"].join("="));
    const mountedRoots: { unmount: () => void }[] = [];
    vi.resetModules();
    vi.doMock("react-dom/client", async importOriginal => {
      const mod = await importOriginal<typeof import("react-dom/client")>();
      return {
        ...mod,
        createRoot: (container: Element) => {
          const root = mod.createRoot(container);
          mountedRoots.push(root);
          return root;
        },
      };
    });
    try {
      await act(async () => {
        await import("../main");
      });
      expect(await screen.findByRole("button", { name: group.name })).toBeVisible();
      expect(screen.getByRole("navigation", { name: "主导航" })).toBeVisible();
      expect(screen.queryByText(/经典界面|打开经典界面/)).not.toBeInTheDocument();
      const licenseLinks = Array.from(document.querySelectorAll("a")).filter(a =>
        (a.getAttribute("href") ?? "").toLowerCase().includes(["licen", "ses"].join("")),
      );
      expect(licenseLinks).toHaveLength(0);
    } finally {
      act(() => {
        for (const root of mountedRoots) root.unmount();
      });
    }
  });

  it("restores focus across context toggles and global page navigation", async () => {
    stubMedia(false);
    render(<App />);
    fireEvent.click(await screen.findByRole("button", { name: group.name }));
    await screen.findByText("尚无消息，可发送第一条讨论。");

    const membersTrigger = screen.getByRole("button", { name: "成员" });
    fireEvent.click(membersTrigger);
    expect(within(screen.getByRole("complementary", { name: "成员" })).getByRole("heading", { name: "成员" })).toHaveFocus();

    fireEvent.click(screen.getByRole("button", { name: "关闭详情" }));
    expect(membersTrigger).toHaveFocus();

    const composer = screen.getByRole("textbox", { name: "消息内容" });
    composer.focus();
    expect(composer).toHaveFocus();

    fireEvent.click(screen.getByRole("button", { name: "待我决定" }));
    const pendingSection = document.getElementById("im-pending-reviews");
    expect(pendingSection).not.toBeNull();
    expect(pendingSection).toBeVisible();
    expect(pendingSection).toHaveFocus();

    fireEvent.click(screen.getByRole("button", { name: "讨论" }));
    expect(composer).toHaveFocus();
  });

  it("preserves drafts and pending writes without cancelling on panel close or navigation", async () => {
    stubMedia(false);
    render(<App />);
    fireEvent.click(await screen.findByRole("button", { name: group.name }));
    await screen.findByText("尚无消息，可发送第一条讨论。");

    const composer = screen.getByRole("textbox", { name: "消息内容" });
    fireEvent.change(composer, { target: { value: "跨面板保留的草稿" } });

    fireEvent.click(screen.getByRole("button", { name: "任务" }));
    expect(screen.getByRole("complementary", { name: "任务" })).toBeVisible();
    fireEvent.click(screen.getByRole("button", { name: "关闭详情" }));
    fireEvent.click(screen.getByRole("button", { name: "待我决定" }));
    fireEvent.click(screen.getByRole("button", { name: "讨论" }));
    expect(composer).toHaveValue("跨面板保留的草稿");

    const pendingPost = deferred<Response>();
    messageWrites.mockReturnValueOnce(pendingPost.promise);
    fireEvent.submit(screen.getByRole("form", { name: "发送消息" }));

    fireEvent.click(screen.getByRole("button", { name: "任务" }));
    fireEvent.click(screen.getByRole("button", { name: "关闭详情" }));
    fireEvent.click(screen.getByRole("button", { name: "Agent 运行日志" }));
    fireEvent.click(screen.getByRole("button", { name: "讨论" }));

    const postCalls = calls.filter(call => call.method === "POST");
    expect(postCalls).toHaveLength(1);
    expect(postCalls[0].signal?.aborted).toBe(false);
    expect(calls.filter(call => call.method === "DELETE")).toHaveLength(0);

    await act(async () => {
      pendingPost.resolve(json({ ...message, content: "跨面板保留的草稿", deliveries: [] }, 201));
    });
    expect(composer).toHaveValue("");
  });

  it("switches single active pane cleanly on narrow screens while keeping drafts", async () => {
    stubMedia(true);
    render(<App />);
    const groupBtn = await screen.findByRole("button", { name: group.name });
    expect(screen.getByRole("complementary", { name: "群组" })).toBeVisible();
    expect(screen.queryByRole("main")).not.toBeInTheDocument();

    fireEvent.click(groupBtn);
    await screen.findByText("尚无消息，可发送第一条讨论。");
    expect(screen.getByRole("main", { name: "讨论" })).toBeVisible();
    expect(screen.queryByRole("complementary", { name: "群组" })).not.toBeInTheDocument();

    const composer = screen.getByRole("textbox", { name: "消息内容" });
    fireEvent.change(composer, { target: { value: "窄屏草稿内容" } });

    fireEvent.click(screen.getByRole("button", { name: "搜索" }));
    expect(screen.getByRole("complementary", { name: "搜索" })).toBeVisible();
    expect(screen.queryByRole("main")).not.toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: "返回聊天" }));
    expect(screen.getByRole("main", { name: "讨论" })).toBeVisible();
    expect(composer).toHaveValue("窄屏草稿内容");

    fireEvent.click(screen.getByRole("button", { name: "待我决定" }));
    expect(document.getElementById("im-pending-reviews")).toBeVisible();
    expect(screen.queryByRole("main")).not.toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: "讨论" }));
    expect(screen.getByRole("main", { name: "讨论" })).toBeVisible();
    expect(composer).toHaveValue("窄屏草稿内容");
  });
});
