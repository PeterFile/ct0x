import { act, fireEvent, render, renderHook, screen } from "@testing-library/react";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { eventKey, useEvents } from "../../api/events";
import { MessageContent } from "./MessageContent";
import { LiveActivity } from "./LiveActivity";
import { applyLiveActivity } from "../../api/liveActivity";

class BrowserStream extends EventTarget {
  static connections: BrowserStream[] = [];
  onopen: (() => void) | null = null;
  onmessage: ((event: MessageEvent<string>) => void) | null = null;
  onerror: (() => void) | null = null;
  constructor(readonly url: string) {
    super();
    BrowserStream.connections.push(this);
  }
  close() {}
  send(type: string, id: string, value: object) {
    this.dispatchEvent(new MessageEvent(type, { lastEventId: id, data: JSON.stringify(value) }));
  }
}

beforeEach(() => {
  BrowserStream.connections = [];
  localStorage.clear();
});

afterEach(() => {
  vi.unstubAllGlobals();
  vi.useRealTimers();
});

it("applies scoped live increments without advancing or dropping the durable cursor", () => {
  vi.stubGlobal("EventSource", BrowserStream);
  vi.useFakeTimers();
  const firstScope = { project_id: "p1", channel_id: "c1" };
  const nextScope = { project_id: "p1", channel_id: "c2" };
  const { result, rerender } = renderHook(scope => useEvents(scope), { initialProps: firstScope });
  const first = BrowserStream.connections[0];
  const initial = { ...firstScope, turn_id: "t1", member_id: "m1", sequence: 1, replace: true, text: "报告" };
  act(() => {
    first.onopen?.();
    first.send("message", "durable-1", { type: "message", ...firstScope });
    first.send("activity", "durable-1", initial);
    first.send("activity", "durable-1", { ...initial, ...nextScope, text: "其它频道" });
    first.send("activity", "durable-1", { ...initial, sequence: 2, base_sequence: 1, replace: false, text: "已生成" });
  });
  expect(result.current.activity.get("t1")?.text).toBe("报告已生成");
  rerender(nextScope);
  expect(result.current.activity.size).toBe(0);
  const second = BrowserStream.connections.at(-1)!;
  expect(second.url).toContain("after=durable-1");
  const selected = new URL(second.url, "https://fixture.invalid").searchParams;
  expect(selected.get("activity_channel_id")).toBe("c2");
  act(() => {
    second.onopen?.();
    first.send("activity", "durable-1", { ...initial, sequence: 3, text: "旧连接" });
    second.send("activity", "durable-1", { ...initial, ...nextScope, sequence: 7, closed: true, state: "unknown" });
    vi.advanceTimersByTime(40);
  });
  expect(result.current.activity.get("t1")).toMatchObject({ closed: true, state: "unknown", text: "" });
  expect(result.current.changes.events.get(eventKey("message", firstScope))).toBeDefined();
  expect(localStorage.getItem("aw:v1:event-cursor")).toBe('"durable-1"');
});

it("renders markdown and only offers preview for the selected channel's artifact versions", () => {
  const path = "/api/v1/projects/p1/channels/c1";
  const attachment = path + "/artifacts/a1/versions/v1/content";
  const open = vi.fn();
  const content = [
    "**测试完成**",
    "`go test`",
    "```javascript\nconst passed = true\n```",
    `[测试记录](${attachment})`,
    `[别的频道](${attachment.replace("channels/c1", "channels/c2")})`,
    "![外部媒体](https://fixture.invalid/pixel.png)",
    "[危险协议](javascript:alert%281%29)",
    "[参考](https://example.com/report)",
  ].join("\n\n");
  const { container } = render(<MessageContent content={content} path={path} onPreview={open} />);
  expect(screen.getByText("测试完成").tagName).toBe("STRONG");
  expect(container.querySelector(".hljs-keyword")?.textContent).toBe("const");
  fireEvent.click(screen.getByRole("button", { name: "测试记录" }));
  expect(open).toHaveBeenCalledWith({ name: "测试记录", url: attachment });
  expect(screen.queryByRole("button", { name: "别的频道" })).toBeNull();
  expect(screen.queryByRole("img")).toBeNull();
  expect(screen.queryByRole("link", { name: "危险协议" })).toBeNull();
  expect(screen.getByRole("link", { name: "参考" })).toHaveAttribute("rel", "noopener noreferrer");
});

it("shows non-interactive receipt checks and the terminal reason in chat", () => {
  const frame = { project_id: "p1", channel_id: "c1", turn_id: "t1", member_id: "m1", state: "starting", replace: true };
  let activity = applyLiveActivity(new Map(), JSON.stringify({ ...frame, phase: "awaiting_receipt", sequence: 1 }), "p1", "c1");
  const props = { fresh: true, path: "/api/v1/projects/p1/channels/c1", names: new Map(), onPreview: vi.fn() };
  const { rerender } = render(<LiveActivity activity={activity} {...props} />);
  expect(screen.getByRole("status")).toHaveTextContent("执行中，等待提供方回执");
  expect(screen.getByRole("button", { name: "停止运行" })).toBeEnabled();

  activity = applyLiveActivity(activity, JSON.stringify({ ...frame, phase: "checking_receipt", sequence: 2 }), "p1", "c1");
  rerender(<LiveActivity activity={activity} {...props} />);
  expect(screen.getByRole("status")).toHaveTextContent("正在核对执行回执");

  activity = applyLiveActivity(activity, JSON.stringify({
    ...frame, state: "failed", closed: true, sequence: 3, reason: "提供方报告执行失败",
  }), "p1", "c1");
  rerender(<LiveActivity activity={activity} {...props} />);
  expect(screen.getByRole("status")).toHaveTextContent("运行失败");
  expect(screen.getByText("提供方报告执行失败")).toBeVisible();
  expect(screen.queryByRole("button", { name: "停止运行" })).toBeNull();
});
