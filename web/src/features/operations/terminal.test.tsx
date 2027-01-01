import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import type { TerminalControl, TerminalRun } from "../../api/types";
import { checkRemoteWrite, pendingWrites, request } from "../../api/client";
import { AppShell } from "../../shell/AppShell";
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

const catalog = { can_control: true, providers: [providers[1]] };

function control(generation: number, mine = false, stream = "first"): TerminalControl {
  return { generation, stream_id: stream, mine, controlled: generation > 0, can_control: true,
    expires_at: new Date(Date.now() - 300_000).toISOString() };
}

function feed() {
  let controller!: ReadableStreamDefaultController<Uint8Array>;
  const cancel = vi.fn();
  const stream = new ReadableStream<Uint8Array>({ start(value) { controller = value; }, cancel });
  return {
    cancel,
    response: () => new Response(stream, { headers: { "Content-Type": "text/event-stream; charset=utf-8" } }),
    frame: (run: TerminalRun, offset: number, data = "", options: { gap?: boolean; input_sequence?: number; control?: TerminalControl } = {}) => {
      const record = JSON.stringify({ run, offset, next: offset + data.length, data: btoa(data), input_sequence: 0, ...options });
      controller.enqueue(new TextEncoder().encode(`id: ${offset + data.length}\r\nevent: terminal\r\ndata: ${record}\r\n\r\n`));
    },
    close: () => controller.close(),
  };
}

it("打开设置断开终端控制，返回时重新旁观原运行", async () => {
  const streams = [feed(), feed()];
  const windows: string[] = [];
  const fetcher = vi.fn(async (url: string, init?: RequestInit) => {
    if (url.endsWith("/terminal-runs/options")) return Response.json(catalog);
    if (url === base(channel)) return Response.json([running]);
    if (url.includes("/events?after=")) {
      windows.push(new Headers(init?.headers).get("X-CT0X-Terminal-Window")!);
      return streams[windows.length - 1].response();
    }
    throw new Error("Unexpected route");
  });
  vi.stubGlobal("fetch", fetcher);
  const shell = (pageId?: string) => <AppShell layout="full" pane="chat" status="live" navigation={[]}
    projectsVisible projects={null} chat={null} context={panel()} contextId="terminal"
    pageId={pageId} page={null} onChat={vi.fn()} onNavigate={vi.fn()} />;
  const view = render(shell());
  await act(() => vi.dynamicImportSettled());
  await waitFor(() => expect(windows).toHaveLength(1));
  act(() => streams[0].frame(running, 0, "before", { control: control(1) }));
  expect(await screen.findByText("before")).toBeVisible();
  view.rerender(shell("providers"));
  await waitFor(() => expect(streams[0].cancel).toHaveBeenCalledOnce());
  view.rerender(shell());
  await waitFor(() => expect(windows).toHaveLength(2));
  expect(windows[1]).not.toBe(windows[0]);
  act(() => streams[1].frame(running, 0, "after", { control: control(1) }));
  expect(await screen.findByText("after")).toBeVisible();
  expect(screen.getByLabelText("终端输入")).toHaveProperty("readOnly", true);
  expect(fetcher.mock.calls.some(([, init]) => init?.method === "POST")).toBe(false);
});

it("starts an installed terminal and restricts playback to the selected channel without cancelling on leave", async () => {
  const source = feed();
  let streamSignal: AbortSignal | null | undefined;
  const fetcher = vi.fn(async (url: string, init?: RequestInit) => {
    if (url.endsWith("/terminal-runs/options")) return Response.json(catalog);
    if (url === base(channel) + "/control") return Response.json(control(1));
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
  fireEvent.click(screen.getByRole("button", { name: "接管并启动" }));
  expect(await screen.findByText("准备中", { selector: "[role=status]" })).toBeInTheDocument();
  const start = fetcher.mock.calls.find(([url, init]) => url === base(channel) && init?.method === "POST")?.[1];
  const prepare = fetcher.mock.calls.find(([url]) => url.endsWith("/control"))?.[1];
  const permission = JSON.parse(String(prepare?.body));
  expect(permission).toMatchObject({ action: "prepare", window_id: expect.any(String) });
  expect(start?.headers).toMatchObject({
    "Idempotency-Key": expect.any(String), "X-CT0X-Terminal-Window": permission.window_id,
    "X-CT0X-Terminal-Stream": "first", "X-CT0X-Terminal-Generation": "1",
  });
  expect(JSON.parse(String(start?.body))).toEqual({ provider_id: "pty-installed", rows: 24, cols: 80 });
  act(() => source.frame(running, 0, "fixture output", { control: control(1, true) }));
  expect(await screen.findByText("fixture output")).toBeVisible();
  expect(await screen.findByText("运行中", { selector: "[role=status]" })).toBeVisible();
  expect(screen.queryByText(startingRun.id)).toBeNull();
  expect(screen.getByText("本窗口控制中")).toBeVisible();
  const stream = fetcher.mock.calls.find(([url]) => url.includes("/events?"))!;
  expect(stream[1]?.headers).toHaveProperty("X-CT0X-Terminal-Window", permission.window_id);

  view.rerender(panel("channel-b"));
  expect(await screen.findByText("本频道暂无终端运行。")).toBeVisible();
  expect(screen.queryByText("fixture output")).toBeNull();
  expect(streamSignal?.aborted).toBe(true);
  expect(fetcher.mock.calls.some(([url]) => url.endsWith("/cancel"))).toBe(false);
  expect(source.cancel).toHaveBeenCalledTimes(1);
});

it("serializes nonpersistent keyboard input, sends fitted dimensions and waits for a proven exit", async () => {
  const source = feed();
  const firstInput = deferred<Response>();
  const second = feed();
  const join = deferred<Response>();
  const reconciled: TerminalRun = { ...running, state: "exited", exit_code: 7, updated_at: "2026-05-01T10:00:04Z" };
  const fetcher = vi.fn(async (url: string, init?: RequestInit) => {
    if (url.endsWith("/terminal-runs/options")) return Response.json(catalog);
    if (url === base(channel)) return Response.json([running]);
    if (url.endsWith("/events?after=86")) return second.response();
    if (url.includes("/events?after=")) return source.response();
    if (url.endsWith("/control")) {
      const proof = JSON.parse(String(init?.body));
      return proof.stream_id === "second" ? Response.json(control(5, true, "second")) : join.promise;
    }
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
  act(() => source.frame(running, 80, "latest", { gap: true, input_sequence: 7, control: control(2) }));
  expect(await screen.findByText("较早的终端输出已截断。")).toBeVisible();
  expect(await screen.findByText("latest")).toBeVisible();
  expect(input).toHaveAttribute("readonly");
  expect(screen.queryByRole("button", { name: "取消运行" })).toBeNull();
  fireEvent.input(input, { target: { value: "不得进入终端" } });
  await act(async () => { await new Promise(resolve => setTimeout(resolve, 145)); });
  expect(fetcher.mock.calls.some(([url]) => url.endsWith("/input") || url.endsWith("/size"))).toBe(false);
  fireEvent.click(screen.getByRole("button", { name: "接管终端" }));
  act(() => source.frame(running, 86, "", { input_sequence: 7, control: control(3, true) }));
  await act(async () => {});
  expect(input).toHaveAttribute("readonly");
  join.resolve(Response.json(control(3, true)));
  await waitFor(() => expect(input).not.toHaveAttribute("readonly"));
  fireEvent.input(input, { target: { value: "fixture private keys" } });
  fireEvent.input(input, { target: { value: "\x1b[A" } });
  const writes = () => fetcher.mock.calls.filter(([url]) => url.endsWith("/input"));
  await waitFor(() => expect(writes()).toHaveLength(1));
  expect(localStorage.getItem("aw:v1:writes")).toBeNull();
  expect(writes()[0]?.[1]?.headers).not.toHaveProperty("Idempotency-Key");
  expect(writes()[0]?.[1]?.headers).toHaveProperty("X-CT0X-Terminal-Generation", "3");
  firstInput.resolve(new Response(null, { status: 204 }));
  await waitFor(() => expect(writes()).toHaveLength(2));
  expect(writes().map(([, init]) => {
    const message = JSON.parse(String(init?.body));
    return [message.sequence, atob(message.data)];
  })).toEqual([[8, "fixture private keys"], [9, "\x1b[A"]]);
  await waitFor(() => expect(fetcher.mock.calls.some(([url, init]) => url.endsWith("/size") &&
    init?.method === "PUT" && init.body === '{"rows":30,"cols":90}')).toBe(true));

  const unknown: TerminalRun = { ...running, state: "unknown", updated_at: "2026-05-01T10:00:03Z" };
  act(() => {
    source.frame(unknown, 86, "", { input_sequence: 9, control: control(3, true) });
    source.close();
  });
  expect(await screen.findByText("结果待确认", { selector: "[role=status]" })).toBeVisible();
  expect(await screen.findByText("终端连接中断，正在重连…")).toBeVisible();
  expect(screen.queryByText(/已退出/)).toBeNull();
  expect(screen.queryByRole("button", { name: "核对退出状态" })).toBeNull();
  act(() => second.frame(unknown, 86, "end", { input_sequence: 9, control: control(4, false, "second") }));
  expect(await screen.findByText("latestend")).toBeVisible();
  fireEvent.click(await screen.findByRole("button", { name: "接管终端" }));
  act(() => second.frame(unknown, 89, "", { input_sequence: 9, control: control(5, true, "second") }));
  fireEvent.click(await screen.findByRole("button", { name: "核对退出状态" }));
  expect(await screen.findByText("已退出 退出码 7")).toBeVisible();
  expect(fetcher.mock.calls.find(([url]) => url.endsWith("/reconcile"))?.[1]?.headers).toHaveProperty("Idempotency-Key", expect.any(String));
});

it("renders all retained output after the first proven terminal state", async () => {
  const source = feed();
  const exited: TerminalRun = { ...running, state: "exited", exit_code: 0, updated_at: "2026-05-01T10:00:03Z" };
  const fetcher = vi.fn(async (url: string) => {
    if (url.endsWith("/terminal-runs/options")) return Response.json(catalog);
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
  expect(await within(current).findByText("已退出 退出码 0")).toBeVisible();
  expect(await within(current).findByText("remaining output")).toBeVisible();
  expect(screen.queryByText("终端连接中断，正在重连…")).toBeNull();
});

it("只读频道隐藏启动、取消与对账按钮并阻断终端输入提交", async () => {
  const source = feed();
  const unknownRun: TerminalRun = { ...running, id: "other-terminal", state: "unknown", updated_at: "2026-05-01T10:00:02Z" };
  const fetcher = vi.fn(async (url: string, _init?: RequestInit) => {
    if (url.endsWith("/terminal-runs/options")) return Response.json(catalog);
    if (url === base(channel)) return Response.json([running, unknownRun]);
    if (url.includes("/events?after=")) return source.response();
    throw new Error("Unexpected write in read-only channel: " + url);
  });
  vi.stubGlobal("fetch", fetcher);
  render(<OperationsPanel section="terminal" request={request} scope={{ project_id: p, channel_id: channel }} members={[]} revision={0} readOnly />);
  await act(() => vi.dynamicImportSettled());
  expect(await screen.findByText("已归档，终端只读，无法启动、操作或输入。")).toBeVisible();
  expect(screen.queryByRole("button", { name: "接管并启动" })).toBeNull();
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
    if (url.endsWith("/terminal-runs/options")) {
      if (++providerAttempts === 1) return Response.json({ error: { code: "internal", message: "目录暂不可用" } }, { status: 500 });
      return Response.json(catalog);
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

  expect(await screen.findByRole("button", { name: "接管并启动" })).toBeVisible();
  expect(await screen.findByText("本频道暂无终端运行。")).toBeVisible();
  expect(providerAttempts).toBe(2);
  expect(runAttempts).toBe(2);
});

function livePanel(handle: (body: { action: string; generation: number; stream_id: string }) => Promise<Response>,
  onInput: () => Promise<Response> = async () => new Response(null, { status: 204 }),
  onCancel = async () => Response.json({ ...running, state: "cancel_requested" })) {
  const streams = [feed(), feed(), feed()];
  let i = 0;
  const fetcher = vi.fn(async (url: string, init?: RequestInit) => {
    if (url.endsWith("/options")) return Response.json(catalog);
    if (url === base(channel)) return Response.json([running]);
    if (url.includes("/events?after=")) return streams[i++].response();
    if (url.endsWith("/control")) return handle(JSON.parse(String(init?.body)));
    if (url.endsWith("/input")) return onInput();
    if (url.endsWith("/size")) return new Response(null, { status: 204 });
    if (url.endsWith("/cancel")) return onCancel();
    throw new Error("非预期请求");
  });
  vi.stubGlobal("fetch", fetcher);
  const view = render(panel());
  const filter = (part: string) => fetcher.mock.calls.filter(([url]) => url.includes(part));
  return { streams, view, filter };
}

it("切换代次时丢弃排队按键，晚到的原输入确认不影响接管的新窗口", async () => {
  const first = deferred<Response>();
  const { streams, filter } = livePanel(async proof => Response.json(control(proof.generation + 1, true)), () => first.promise);
  await act(() => vi.dynamicImportSettled());
  const input = await screen.findByLabelText("终端输入");
  const [source] = streams;
  act(() => source.frame(running, 0, "start", { control: control(0) }));
  fireEvent.click(await screen.findByRole("button", { name: "接管终端" }));
  act(() => source.frame(running, 5, "", { control: control(1, true) }));
  await screen.findByRole("button", { name: "放弃控制" });
  fireEvent.input(input, { target: { value: "one" } });
  fireEvent.input(input, { target: { value: "two" } });
  act(() => source.frame(running, 5, "end", { input_sequence: 1, control: control(2) }));
  expect(await screen.findByText("startend")).toBeVisible();
  expect(filter("/input")).toHaveLength(1);
  expect(filter("/input")[0][1]?.signal?.aborted).toBe(true);
  expect(screen.getByText(/终端输入未得到确认/)).toBeVisible();
  expect(input).toHaveAttribute("readonly");
  act(() => source.frame(running, 8, "", { input_sequence: 1, control: control(1, true) }));
  await act(async () => first.resolve(new Response(null, { status: 204 })));
  fireEvent.input(input, { target: { value: "three" } });
  expect(filter("/input")).toHaveLength(1);
  expect(screen.queryByRole("button", { name: "取消运行" })).toBeNull();
  expect(screen.getByRole("button", { name: "收回控制" })).toBeEnabled();
});

it("输入回执中断后不从序号推断消费，重建流只旁观并保留已绘制偏移", async () => {
  const { streams, filter } = livePanel(async () => Response.json(control(2, true)), async () => { throw new TypeError("断流"); });
  await act(() => vi.dynamicImportSettled());
  const input = await screen.findByLabelText("终端输入");
  act(() => streams[0].frame(running, 0, "abc", { control: control(1) }));
  fireEvent.click(await screen.findByRole("button", { name: "接管终端" }));
  act(() => streams[0].frame(running, 3, "", { control: control(2, true) }));
  await screen.findByRole("button", { name: "放弃控制" });
  await waitFor(() => expect(filter("/size")).toHaveLength(1));
  expect(filter("/size")[0][1]?.headers).toHaveProperty("X-CT0X-Terminal-Generation", "2");
  fireEvent.input(input, { target: { value: "first" } });
  fireEvent.input(input, { target: { value: "second" } });
  expect(await screen.findByText(/终端输入未得到确认/)).toBeVisible();
  act(() => streams[1].frame(running, 3, "def", { control: control(3, true, "new"), input_sequence: 1 }));
  expect(await screen.findByText("abcdef")).toBeVisible();
  expect(input).toHaveAttribute("readonly");
  expect(filter("/events?after=3")).toHaveLength(1);
  expect(filter("/input")).toHaveLength(1);
  expect(filter("/control")).toHaveLength(1);
  expect(filter("/size")).toHaveLength(1);
});

it("网络掉线后立即停写，重新连接不会用旧流授权", async () => {
  const reply = deferred<Response>();
  const { streams, filter } = livePanel(() => reply.promise);
  await act(() => vi.dynamicImportSettled());
  const input = await screen.findByLabelText("终端输入");
  act(() => streams[0].frame(running, 0, "abc", { control: control(1) }));
  fireEvent.click(await screen.findByRole("button", { name: "接管终端" }));
  fireEvent(window, new Event("offline"));
  expect(filter("/control")[0][1]?.signal?.aborted).toBe(true);
  fireEvent(window, new Event("online"));
  act(() => streams[1].frame(running, 3, "d", { control: control(3, false, "next") }));
  await screen.findByText("abcd");
  await act(async () => reply.resolve(Response.json(control(2, true))));
  fireEvent.input(input, { target: { value: "unknown" } });
  expect(filter("/control")).toHaveLength(1);
  expect(filter("/input")).toHaveLength(0);
  expect(input).toHaveAttribute("readonly");
});

it("迟到的接管回执不覆盖主机收回后的代次", async () => {
  const reply = deferred<Response>();
  const { streams, filter } = livePanel(() => reply.promise);
  await act(() => vi.dynamicImportSettled());
  const input = await screen.findByLabelText("终端输入");
  act(() => streams[0].frame(running, 0, "", { control: control(1) }));
  fireEvent.click(await screen.findByRole("button", { name: "接管终端" }));
  act(() => {
    streams[0].frame(running, 0, "", { control: control(2, true) });
    streams[0].frame(running, 0, "done", { control: control(3) });
  });
  await screen.findByText("done");
  await act(async () => reply.resolve(Response.json(control(2, true))));
  fireEvent.input(input, { target: { value: "unused" } });
  expect(filter("/input")).toHaveLength(0);
  expect(filter("/size")).toHaveLength(0);
  expect(screen.queryByRole("button", { name: "取消运行" })).toBeNull();
  expect(input).toHaveAttribute("readonly");
});

it("后台立即取消输入和续租，回前台仅恢复已有画面", async () => {
  const first = deferred<Response>();
  const { streams, filter } = livePanel(async proof =>
    Response.json(control(proof.action === "renew" ? proof.generation : proof.generation + 1, true)), () => first.promise);
  await act(() => vi.dynamicImportSettled());
  const input = await screen.findByLabelText("终端输入");
  act(() => streams[0].frame(running, 0, "abc", { control: control(1) }));
  const take = await screen.findByRole("button", { name: "接管终端" });
  const hidden = vi.spyOn(document, "hidden", "get");
  vi.useFakeTimers();
  try {
    fireEvent.click(take);
    await act(async () => {
      streams[0].frame(running, 3, "", { control: control(2, true) });
      await vi.advanceTimersByTimeAsync(10_100);
    });
    expect(filter("/control").map(([, init]) => JSON.parse(String(init?.body)).action)).toEqual(["take", "renew"]);
    fireEvent.input(input, { target: { value: "first" } });
    fireEvent.input(input, { target: { value: "second" } });
    hidden.mockReturnValue(true);
    fireEvent(document, new Event("visibilitychange"));
    expect(input).toHaveAttribute("readonly");
    expect(filter("/input")[0]?.[1]?.signal?.aborted).toBe(true);
    await act(async () => {
      first.resolve(new Response(null, { status: 204 }));
      await vi.advanceTimersByTimeAsync(60_000);
    });
    expect(filter("/events?")).toHaveLength(1);
    expect(filter("/control")).toHaveLength(2);
    expect(filter("/input")).toHaveLength(1);
    hidden.mockReturnValue(false);
    fireEvent(document, new Event("visibilitychange"));
    await act(async () => {
      streams[1].frame(running, 3, "def", { input_sequence: 1, control: control(3, false, "new") });
      await vi.advanceTimersByTimeAsync(1000);
    });
    expect(screen.getByText("abcdef")).toBeVisible();
    expect(input).toHaveAttribute("readonly");
    expect(filter("/control")).toHaveLength(2);
    expect(filter("/input")).toHaveLength(1);
  } finally {
    hidden.mockRestore();
    vi.useRealTimers();
  }
});

it("开关关闭后即刻停止输入，重新允许时仍需点击接管", async () => {
  const { streams, filter } = livePanel(async () => Response.json(control(2, true)));
  await act(() => vi.dynamicImportSettled());
  const input = await screen.findByLabelText("终端输入");
  act(() => streams[0].frame(running, 0, "", { control: control(1) }));
  fireEvent.click(await screen.findByRole("button", { name: "接管终端" }));
  act(() => streams[0].frame(running, 0, "", { control: control(2, true) }));
  await screen.findByRole("button", { name: "放弃控制" });
  act(() => streams[0].frame(running, 0, "watch", { control: { ...control(3), can_control: false, controlled: false } }));
  await screen.findByText("watch");
  expect(screen.queryByRole("button", { name: "取消运行" })).toBeNull();
  expect(screen.queryByRole("button", { name: "接管终端" })).toBeNull();
  act(() => streams[0].frame(running, 5, "", { control: control(4) }));
  await screen.findByRole("button", { name: "接管终端" });
  fireEvent.input(input, { target: { value: "not-yet" } });
  expect(input).toHaveAttribute("readonly");
  expect(filter("/control")).toHaveLength(1);
  expect(filter("/input")).toHaveLength(0);
});

it("续租迟迟未返回时按本地已耗时停写，迟到结果和反复的旧帧不延长控制", async () => {
  const late = deferred<Response>();
  const { streams, filter } = livePanel(async p => p.action === "renew" ? late.promise : Response.json(control(2, true)));
  await act(() => vi.dynamicImportSettled());
  const input = await screen.findByLabelText("终端输入");
  act(() => streams[0].frame(running, 0, "", { control: control(1) }));
  const take = await screen.findByRole("button", { name: "接管终端" });
  vi.useFakeTimers();
  try {
    fireEvent.click(take);
    await act(async () => {
      streams[0].frame(running, 0, "ok", { control: control(2, true) });
      await vi.advanceTimersByTimeAsync(15_000);
    });
    expect(input).not.toHaveAttribute("readonly");
    expect(filter("/control")).toHaveLength(2);
    await act(async () => {
      streams[0].frame(running, 2, "late", { control: control(2, true) });
      await vi.advanceTimersByTimeAsync(15_100);
      late.resolve(Response.json(control(2, true)));
    });
    expect(input).toHaveAttribute("readonly");
    expect(filter("/control")[1][1]?.signal?.aborted).toBe(true);
    fireEvent.input(input, { target: { value: "discard" } });
    expect(filter("/input")).toHaveLength(0);
    expect(filter("/control")).toHaveLength(2);
  } finally {
    vi.useRealTimers();
  }
});

it("主事件流轮换期间禁用新启动，保持当前仍在线的终端与控制", async () => {
  const { streams, filter, view } = livePanel(async () => Response.json(control(2, true)));
  await act(() => vi.dynamicImportSettled());
  const input = await screen.findByLabelText("终端输入");
  act(() => streams[0].frame(running, 0, "old", { control: control(1) }));
  fireEvent.click(await screen.findByRole("button", { name: "接管终端" }));
  act(() => streams[0].frame(running, 3, "", { control: control(2, true) }));
  await screen.findByRole("button", { name: "放弃控制" });
  view.rerender(<OperationsPanel section="terminal" request={request} terminalOffline
    scope={{ project_id: p, channel_id: channel }} members={[]} revision={0} />);
  expect(screen.getByRole("button", { name: "接管并启动" })).toBeDisabled();
  expect(input).not.toHaveAttribute("readonly");
  view.rerender(panel());
  act(() => streams[0].frame(running, 3, "new", { control: control(2, true) }));
  await screen.findByText("oldnew");
  expect(filter("/events?")).toHaveLength(1);
  expect(filter("/control")).toHaveLength(1);
});

it.each([
  { suffix: "", body: { provider_id: startingRun.provider_id, rows: 24, cols: 80 }, run: startingRun },
  { suffix: "/" + running.id + "/cancel", body: {}, run: { ...running, state: "cancel_requested" } },
  { suffix: "/" + running.id + "/reconcile", body: {}, run: { ...running, state: "failed" } },
])("本机核对 $suffix 使用原键和请求，回执错位时保留待核记录", async ({ suffix, body, run }) => {
  const path = base(channel) + suffix;
  const fetcher = vi.fn().mockRejectedValueOnce(new TypeError("断流"))
    .mockResolvedValueOnce(Response.json({ ...run, channel_id: "other" }))
    .mockResolvedValueOnce(Response.json(run));
  vi.stubGlobal("fetch", fetcher);
  const signal = new AbortController().signal;
  const terminal = { window_id: "new", stream_id: "here", generation: 1 };
  await expect(request(path, { method: "POST", body, terminal, key: "original" })).rejects.toThrow();
  const [write] = pendingWrites();
  await expect(checkRemoteWrite(write, signal)).rejects.toThrow(/终端回执/);
  expect(pendingWrites()).toEqual([write]);
  await expect(request(path, { method: "POST", body, terminal, key: write.key })).rejects.toThrow(/待确认/);
  await expect(checkRemoteWrite(write, signal)).resolves.toEqual(run);
  expect(pendingWrites()).toEqual([]);
  expect(fetcher.mock.calls.map(([url]) => url)).toEqual([path, path + "/receipt", path + "/receipt"]);
  expect(fetcher.mock.calls[2][1].headers).toEqual({ Accept: "application/json", "Content-Type": "application/json", "Idempotency-Key": write.key });
  expect(fetcher.mock.calls[2][1].body).toEqual(JSON.stringify(body));
});

it("启动结果未知时必须先核对，只有查无回执并确认运行记录后才能用新键另启终端", async () => {
  const path = base(channel);
  const source = feed();
  let starts = 0;
  let checks = 0;
  const fetcher = vi.fn(async (url: string, init?: RequestInit) => {
    if (url === path + "/options") return Response.json(catalog);
    if (url === path + "/control") return Response.json(control(1));
    if (url === path + "/receipt") {
      checks++;
      return new Response(null, { status: checks === 1 ? 409 : 404 });
    }
    if (url === path && init?.method === "POST") {
      if (++starts === 1) throw new TypeError("启动回执丢失");
      return Response.json(startingRun, { status: 201 });
    }
    if (url === path) return Response.json([]);
    if (url.includes("/events?after=")) return source.response();
    throw new Error("非预期请求");
  });
  vi.stubGlobal("fetch", fetcher);
  render(panel());
  await act(() => vi.dynamicImportSettled());
  fireEvent.click(await screen.findByRole("button", { name: "接管并启动" }));
  const check = await screen.findByRole("button", { name: "核对启动结果" });
  const [original] = pendingWrites();
  expect(screen.queryByRole("button", { name: "接管并启动" })).toBeNull();
  fireEvent.click(check);
  await waitFor(() => expect(check).toBeEnabled());
  expect(screen.queryByRole("button", { name: "另启新终端" })).toBeNull();
  fireEvent.click(check);
  const confirm = await screen.findByRole("checkbox", { name: /核对终端运行记录/ });
  expect(starts).toBe(1);
  fireEvent.click(confirm);
  fireEvent.click(screen.getByRole("button", { name: "另启新终端" }));
  await screen.findByText("准备中", { selector: "[role=status]" });
  const posts = fetcher.mock.calls.filter(([url, init]) => url === path && init?.method === "POST");
  expect(posts).toHaveLength(2);
  expect(checks).toBe(2);
  expect(posts[1][1]?.headers).toHaveProperty("Idempotency-Key", expect.any(String));
  expect(posts[1][1]?.headers).not.toHaveProperty("Idempotency-Key", original.key);
  expect(pendingWrites()).toEqual([original]);
});

it("取消响应丢失时停写，保留待核条目，恢复后仅能显式接管", async () => {
  const { streams, filter } = livePanel(async () => Response.json(control(2, true)), undefined,
    async () => { throw new TypeError("未收到取消响应"); });
  await act(() => vi.dynamicImportSettled());
  const input = await screen.findByLabelText("终端输入");
  act(() => streams[0].frame(running, 0, "abc", { control: control(1) }));
  fireEvent.click(await screen.findByRole("button", { name: "接管终端" }));
  act(() => streams[0].frame(running, 3, "", { control: control(2, true) }));
  fireEvent.click(await screen.findByRole("button", { name: "取消运行" }));
  await waitFor(() => expect(input).toHaveAttribute("readonly"));
  fireEvent.input(input, { target: { value: "pending" } });
  act(() => streams[1].frame(running, 3, "d", { control: control(3, false, "next") }));
  await screen.findByText("abcd");
  expect(filter("/input")).toHaveLength(0);
  expect(filter("/cancel")).toHaveLength(1);
  expect(filter("/control")).toHaveLength(1);
  expect(screen.getByRole("button", { name: "接管终端" })).toBeVisible();
  expect(pendingWrites()).toEqual([{
    path: base(channel) + "/" + running.id + "/cancel", method: "POST", key: expect.any(String), body: {},
  }]);
});

async function interruptedCommand(action: "cancel" | "reconcile") {
  const cancel = action === "cancel";
  const label = cancel ? "取消运行" : "核对退出状态";
  const check = cancel ? "核对取消回执" : "核对退出回执";
  const path = base(channel) + "/" + running.id + "/" + action;
  const run: TerminalRun = cancel ? running : { ...running, state: "unknown" };
  const result: TerminalRun = { ...run, state: cancel ? "cancel_requested" : "failed", updated_at: "2026-05-01T10:00:03Z" };
  const streams = [feed(), feed()];
  let index = 0;
  const reads = vi.fn(async () => Response.json([run]));
  const receipt = vi.fn(async () => new Response(null, { status: 404 }));
  const send = vi.fn(async () => Response.json(result)).mockRejectedValueOnce(new TypeError("操作结果未知"));
  const fetcher = vi.fn(async (url: string, init?: RequestInit) => {
    if (url.endsWith("/options")) return Response.json(catalog);
    if (url === base(channel)) return reads();
    if (url.includes("/events?after=")) return streams[index++].response();
    if (url.endsWith("/control")) {
      const proof = JSON.parse(String(init?.body));
      return Response.json(control(proof.generation + 1, true, proof.stream_id));
    }
    if (url.endsWith("/size")) return new Response(null, { status: 204 });
    if (url === path + "/receipt") return receipt();
    if (url === path) return send();
    throw new Error("非预期请求");
  });
  vi.stubGlobal("fetch", fetcher);
  render(panel());
  await act(() => vi.dynamicImportSettled());
  const take = async (source: ReturnType<typeof feed>, generation: number, stream: string) => {
    act(() => source.frame(run, 0, "", { control: control(generation, false, stream) }));
    fireEvent.click(await screen.findByRole("button", { name: "接管终端" }));
    act(() => source.frame(run, 0, "", { control: control(generation + 1, true, stream) }));
    await screen.findByRole("button", { name: "放弃控制" });
  };
  await take(streams[0], 1, "first");
  fireEvent.click(screen.getByRole("button", { name: label }));
  await waitFor(() => expect(streams[0].cancel).toHaveBeenCalledTimes(1));
  const [original] = pendingWrites();
  expect(original).toMatchObject({ path, method: "POST", body: {} });
  await take(streams[1], 3, "second");
  const checkButton = () => screen.getByRole("button", { name: check });
  const next = "再次" + label;
  const posts = () => fetcher.mock.calls.filter(([url]) => url === path);
  return { checkButton, posts, receipt, reads, run, result, next, original, stream: streams[1], fetcher };
}

it.each(["cancel", "reconcile"] as const)("未送达的 %s 查无回执后先刷新原运行，只有再点新操作才发新键", async action => {
  const { checkButton, posts, receipt, reads, next, original, run, fetcher } = await interruptedCommand(action);
  const refresh = deferred<Response>();
  reads.mockReturnValueOnce(refresh.promise);
  fireEvent.click(checkButton());
  await waitFor(() => expect(reads).toHaveBeenCalledTimes(2));
  expect(receipt).toHaveBeenCalledTimes(1);
  const check = fetcher.mock.calls.find(([url]) => url.endsWith("/receipt"))!;
  expect(check[1]?.headers).toEqual({ Accept: "application/json", "Content-Type": "application/json", "Idempotency-Key": original.key });
  expect(check[1]?.body).toBe("{}");
  expect(screen.queryByRole("button", { name: next })).toBeNull();
  await act(async () => refresh.resolve(Response.json([run])));
  const another = await screen.findByRole("button", { name: next });
  expect(posts()).toHaveLength(1);
  expect(pendingWrites()).toEqual([original]);
  fireEvent.click(another);
  await waitFor(() => expect(posts()).toHaveLength(2));
  const [, second] = posts();
  expect(second[1]?.headers).toMatchObject({
    "Idempotency-Key": expect.any(String), "X-CT0X-Terminal-Stream": "second", "X-CT0X-Terminal-Generation": "4",
  });
  expect(second[1]?.headers).not.toHaveProperty("Idempotency-Key", original.key);
  await waitFor(() => expect(pendingWrites()).toEqual([original]));
});

it("取消回执冲突、服务错误及运行查询失败都不能另发，匹配的回执只清除原待核记录", async () => {
  const { checkButton, posts, receipt, reads, next, original, result } = await interruptedCommand("cancel");
  receipt.mockResolvedValueOnce(new Response(null, { status: 409 })).mockResolvedValueOnce(new Response(null, { status: 503 }));
  reads.mockResolvedValueOnce(new Response(null, { status: 500 }));
  for (const attempt of [1, 2, 3]) {
    fireEvent.click(checkButton());
    await waitFor(() => expect(checkButton()).toBeEnabled());
    expect(receipt).toHaveBeenCalledTimes(attempt);
    expect(reads).toHaveBeenCalledTimes(attempt === 3 ? 2 : 1);
    expect(screen.queryByRole("button", { name: next })).toBeNull();
    expect(pendingWrites()).toEqual([original]);
  }
  receipt.mockResolvedValueOnce(Response.json(result));
  fireEvent.click(checkButton());
  await waitFor(() => expect(pendingWrites()).toEqual([]));
  expect(posts()).toHaveLength(1);
  expect(screen.queryByRole("button", { name: next })).toBeNull();
});

it("再操作资格随接管代次变化而失效，运行已退出时不允许再对账", async () => {
  const { checkButton, posts, reads, run, result, stream, next, original } = await interruptedCommand("reconcile");
  fireEvent.click(checkButton());
  await screen.findByRole("button", { name: next });
  act(() => stream.frame(run, 0, "", { control: control(5, false, "second") }));
  fireEvent.click(await screen.findByRole("button", { name: "接管终端" }));
  act(() => stream.frame(run, 0, "", { control: control(6, true, "second") }));
  await screen.findByRole("button", { name: "放弃控制" });
  expect(screen.queryByRole("button", { name: next })).toBeNull();
  reads.mockResolvedValueOnce(Response.json([result]));
  fireEvent.click(checkButton());
  await screen.findByText("启动或运行失败", { selector: "[role=status]" });
  expect(screen.queryByRole("button", { name: next })).toBeNull();
  expect(posts()).toHaveLength(1);
  expect(pendingWrites()).toEqual([original]);
});
