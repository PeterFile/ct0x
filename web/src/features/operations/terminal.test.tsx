import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import type { TerminalRun } from "../../api/types";
import { request } from "../../api/client";
import OperationsPanel from "./index";

vi.mock("@xterm/addon-fit", () => ({
  FitAddon: class { proposeDimensions() { return { rows: 30, cols: 90 }; } },
}));
vi.mock("@xterm/xterm", () => ({
  Terminal: class {
    readonly options = { disableStdin: true };
    readonly textarea = document.createElement("textarea");
    readonly parser = { registerOscHandler: () => ({ dispose() {} }) };
    rows = 24;
    cols = 80;
    output = document.createElement("pre");
    loadAddon() {}
    open(host: HTMLElement) { host.append(this.textarea, this.output); }
    resize(cols: number, rows: number) { this.cols = cols; this.rows = rows; }
    reset() { this.output.textContent = ""; }
    write(data: Uint8Array, done: () => void) { this.output.append(new TextDecoder().decode(data)); done(); }
    onData(receive: (data: string) => void) {
      const handler = () => { if (!this.options.disableStdin) receive(this.textarea.value); };
      this.textarea.addEventListener("input", handler);
      return { dispose: () => this.textarea.removeEventListener("input", handler) };
    }
    dispose() { this.textarea.remove(); this.output.remove(); }
  },
}));

afterEach(() => { vi.unstubAllGlobals(); localStorage.clear(); });

const p = "project-a";
const channel = "channel-a";
const base = (id: string) => `/api/v1/projects/${p}/channels/${id}/terminal-runs`;
const providers = [
  { id: "offline-agent", display_name: "对话程序", install: "installed", transport: "acp", capabilities: { terminal: false } },
  { id: "pty-installed", display_name: "受限终端程序", install: "installed", transport: "custom", capabilities: { terminal: true } },
  { id: "pty-incompatible", display_name: "不可用终端", install: "incompatible", transport: "pty", capabilities: { terminal: true } },
];
const startingRun: TerminalRun = {
  id: "opaque-terminal-uid", project_id: p, channel_id: channel, provider_id: "pty-installed",
  state: "starting", created_at: "2026-05-01T10:00:00Z", updated_at: "2026-05-01T10:00:00Z",
};
const running: TerminalRun = { ...startingRun, state: "running", updated_at: "2026-05-01T10:00:01Z" };
const panel = (scopeChannel = channel) => <OperationsPanel section="terminal" request={request}
  scope={{ project_id: p, channel_id: scopeChannel }} members={[]} revision={0} />;

function deferred<T>() {
  let resolve!: (value: T) => void;
  const promise = new Promise<T>(callback => { resolve = callback; });
  return { promise, resolve };
}

function feed() {
  let controller!: ReadableStreamDefaultController<Uint8Array>;
  const stream = new ReadableStream<Uint8Array>({ start(value) { controller = value; } });
  return {
    response: () => new Response(stream, { headers: { "Content-Type": "text/event-stream; charset=utf-8" } }),
    frame: (run: TerminalRun, offset: number, data = "", options: { gap?: boolean; input_sequence?: number } = {}) => {
      const record = JSON.stringify({ run, offset, next: offset + data.length, data: btoa(data), input_sequence: 0, ...options });
      controller.enqueue(new TextEncoder().encode(`id: ${offset + data.length}\r\nevent: terminal\r\ndata: ${record}\r\n\r\n`));
    },
    close: () => controller.close(),
  };
}

it("starts an installed terminal and restricts playback to the selected channel without cancelling on leave", async () => {
  const source = feed();
  let streamSignal: AbortSignal | null | undefined;
  const fetcher = vi.fn(async (url: string, init?: RequestInit) => {
    if (url === "/api/v1/providers") return Response.json(providers);
    if (url === base(channel) && init?.method === "POST") return Response.json(startingRun, { status: 201 });
    if (url === base(channel) || url === base("channel-b")) return Response.json([]);
    if (url === `${base(channel)}/${startingRun.id}/events?after=0`) {
      streamSignal = init?.signal;
      return source.response();
    }
    if (url.endsWith("/size")) return new Response(null, { status: 204 });
    throw new Error("Unexpected route");
  });
  vi.stubGlobal("fetch", fetcher);
  const view = render(panel());
  await act(() => vi.dynamicImportSettled());
  const choices = await screen.findByRole("combobox", { name: "终端程序" });
  expect(within(choices).getByRole("option", { name: "受限终端程序" })).toBeInTheDocument();
  expect(within(choices).queryByText("对话程序")).toBeNull();
  expect(within(choices).queryByText("不可用终端")).toBeNull();
  fireEvent.click(screen.getByRole("button", { name: "启动终端" }));
  expect(await screen.findByText("准备中", { selector: "[role=status]" })).toBeInTheDocument();
  const start = fetcher.mock.calls.find(([url, init]) => url === base(channel) && init?.method === "POST")?.[1];
  expect(start?.headers).toHaveProperty("Idempotency-Key", expect.any(String));
  expect(JSON.parse(String(start?.body))).toEqual({ provider_id: "pty-installed", rows: 24, cols: 80 });
  act(() => source.frame(running, 0, "fixture output"));
  expect(await screen.findByText("fixture output")).toBeVisible();
  expect(await screen.findByText("运行中", { selector: "[role=status]" })).toBeVisible();
  expect(screen.queryByText(startingRun.id)).toBeNull();

  view.rerender(panel("channel-b"));
  expect(await screen.findByText("本频道暂无终端运行。")).toBeVisible();
  expect(screen.queryByText("fixture output")).toBeNull();
  expect(streamSignal?.aborted).toBe(true);
  expect(fetcher.mock.calls.some(([url]) => url.endsWith("/cancel"))).toBe(false);
  source.close();
});

it("serializes nonpersistent keyboard input, sends fitted dimensions and waits for a proven exit", async () => {
  const source = feed();
  const firstInput = deferred<Response>();
  const reconciled: TerminalRun = { ...running, state: "exited", exit_code: 7, updated_at: "2026-05-01T10:00:04Z" };
  const fetcher = vi.fn(async (url: string, init?: RequestInit) => {
    if (url === "/api/v1/providers") return Response.json(providers);
    if (url === base(channel)) return Response.json([running]);
    if (url.includes("/events?after=")) return source.response();
    if (url.endsWith("/size")) return new Response(null, { status: 204 });
    if (url.endsWith("/input")) {
      const input = JSON.parse(String(init?.body));
      return input.sequence === 8 ? firstInput.promise : new Response(null, { status: 204 });
    }
    if (url.endsWith("/reconcile")) return Response.json(reconciled);
    throw new Error("Unexpected route");
  });
  vi.stubGlobal("fetch", fetcher);
  render(panel());
  await act(() => vi.dynamicImportSettled());
  const input = await screen.findByRole("textbox", { name: "终端输入" });
  act(() => source.frame(running, 80, "latest", { gap: true, input_sequence: 7 }));
  expect(await screen.findByText("较早的终端输出已截断。")).toBeVisible();
  expect(await screen.findByText("latest")).toBeVisible();
  fireEvent.input(input, { target: { value: "fixture private keys" } });
  fireEvent.input(input, { target: { value: "\x1b[A" } });
  const writes = () => fetcher.mock.calls.filter(([url]) => url.endsWith("/input"));
  await waitFor(() => expect(writes()).toHaveLength(1));
  expect(localStorage.getItem("aw:v1:writes")).toBeNull();
  expect(writes()[0]?.[1]?.headers).not.toHaveProperty("Idempotency-Key");
  firstInput.resolve(new Response(null, { status: 204 }));
  await waitFor(() => expect(writes()).toHaveLength(2));
  expect(writes().map(([, init]) => {
    const message = JSON.parse(String(init?.body));
    return [message.sequence, atob(message.data)];
  })).toEqual([[8, "fixture private keys"], [9, "\x1b[A"]]);
  await waitFor(() => expect(fetcher.mock.calls.some(([url, init]) => url.endsWith("/size") &&
    init?.method === "PUT" && init.body === '{"rows":30,"cols":90}')).toBe(true));

  act(() => {
    source.frame({ ...running, state: "unknown", updated_at: "2026-05-01T10:00:03Z" }, 86, "", { input_sequence: 9 });
    source.close();
  });
  expect(await screen.findByText("待对账", { selector: "[role=status]" })).toBeVisible();
  expect(await screen.findByText("终端连接中断，正在重连…")).toBeVisible();
  expect(screen.queryByText(/已退出/)).toBeNull();
  fireEvent.click(screen.getByRole("button", { name: "核对退出状态" }));
  expect(await screen.findByText("已退出 · 退出码 7")).toBeVisible();
  expect(fetcher.mock.calls.find(([url]) => url.endsWith("/reconcile"))?.[1]?.headers).toHaveProperty("Idempotency-Key", expect.any(String));
});

it("renders all retained output after the first proven terminal state", async () => {
  const source = feed();
  const exited: TerminalRun = { ...running, state: "exited", exit_code: 0, updated_at: "2026-05-01T10:00:03Z" };
  const fetcher = vi.fn(async (url: string) => {
    if (url === "/api/v1/providers") return Response.json(providers);
    if (url === base(channel)) return Response.json([running]);
    if (url.includes("/events?after=")) return source.response();
    throw new Error("Unexpected route");
  });
  vi.stubGlobal("fetch", fetcher);
  render(panel());
  await act(() => vi.dynamicImportSettled());
  await screen.findByRole("textbox", { name: "终端输入" });
  act(() => {
    source.frame(exited, 0, "remaining ");
    source.frame(exited, 10, "output");
    source.close();
  });
  const current = screen.getByRole("region", { name: "当前终端" });
  expect(await within(current).findByText("已退出 · 退出码 0")).toBeVisible();
  expect(await within(current).findByText("remaining output")).toBeVisible();
  expect(screen.queryByText("终端连接中断，正在重连…")).toBeNull();
});

it("只读频道隐藏启动、取消与对账按钮并阻断终端输入提交", async () => {
  const source = feed();
  const unknownRun: TerminalRun = { ...running, state: "unknown", updated_at: "2026-05-01T10:00:02Z" };
  const fetcher = vi.fn(async (url: string, _init?: RequestInit) => {
    if (url === "/api/v1/providers") return Response.json(providers);
    if (url === base(channel)) return Response.json([running, unknownRun]);
    if (url.includes("/events?after=")) return source.response();
    throw new Error("Unexpected write in read-only channel: " + url);
  });
  vi.stubGlobal("fetch", fetcher);
  render(<OperationsPanel section="terminal" request={request} scope={{ project_id: p, channel_id: channel }} members={[]} revision={0} readOnly />);
  await act(() => vi.dynamicImportSettled());
  expect(await screen.findByText("已归档，终端只读，无法启动、操作或输入。")).toBeVisible();
  expect(screen.queryByRole("button", { name: "启动终端" })).toBeNull();
  expect(screen.queryByRole("button", { name: "取消运行" })).toBeNull();
  expect(screen.queryByRole("button", { name: "核对退出状态" })).toBeNull();

  const input = await screen.findByRole("textbox", { name: "终端输入" });
  expect(input).toHaveAttribute("readonly");
  act(() => source.frame(running, 0, "readonly playback"));
  expect(await screen.findByText("readonly playback")).toBeVisible();
  fireEvent.input(input, { target: { value: "ls\n" } });
  await act(async () => { await new Promise(resolve => setTimeout(resolve, 150)); });
  expect(fetcher.mock.calls.some(([url, init]) =>
    url.endsWith("/input") || url.endsWith("/size") || url.endsWith("/cancel") || url.endsWith("/reconcile") || init?.method === "POST",
  )).toBe(false);
  source.close();
});

it("终端程序与运行记录读取失败时显示重试按钮并可重新读取", async () => {
  let providerAttempts = 0;
  let runAttempts = 0;
  const fetcher = vi.fn(async (url: string, _init?: RequestInit) => {
    if (url === "/api/v1/providers") {
      if (++providerAttempts === 1) return Response.json({ error: { code: "internal", message: "目录暂不可用" } }, { status: 500 });
      return Response.json(providers);
    }
    if (url === base(channel)) {
      if (++runAttempts === 1) return Response.json({ error: { code: "internal", message: "记录读取超时" } }, { status: 500 });
      return Response.json([]);
    }
    throw new Error("Unexpected route: " + url);
  });
  vi.stubGlobal("fetch", fetcher);
  render(panel());
  await act(() => vi.dynamicImportSettled());

  expect(await screen.findByText(/终端程序读取失败/)).toBeVisible();
  expect(await screen.findByText(/终端运行记录读取失败/)).toBeVisible();

  fireEvent.click(screen.getByRole("button", { name: "重新读取终端程序" }));
  fireEvent.click(screen.getByRole("button", { name: "重新读取终端运行记录" }));

  expect(await screen.findByRole("button", { name: "启动终端" })).toBeVisible();
  expect(await screen.findByText("本频道暂无终端运行。")).toBeVisible();
  expect(providerAttempts).toBe(2);
  expect(runAttempts).toBe(2);
});
