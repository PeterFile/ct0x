import { readFileSync } from "node:fs";
import { resolve } from "node:path";
import { act, fireEvent, render, renderHook, screen, within } from "@testing-library/react";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { MotionConfig } from "motion/react";
import type { DirectChat } from "../../api/types";
import { BotLinks } from "./BotLink";
import { DirectActivity } from "./DirectActivity";
import { eventKey, useEvents } from "../../api/events";
import { holdDialogExit, stubDialogMethods } from "../../test/dialog";
import { MemberWork } from "../members/MemberWork";
import { MessageContent } from "./MessageContent";
import { LiveActivity as Timeline, RunControls, useRunStops } from "./LiveActivity";
import type { ComponentProps } from "react";
import { applyLiveActivity } from "../../api/liveActivity";
import { setLocale } from "../../i18n";

stubDialogMethods();

function LiveActivity<T extends { at: number }>(props: Omit<ComponentProps<typeof Timeline<T>> & ComponentProps<typeof RunControls>, "stops" | "stop">) {
  const control = useRunStops(props.path, props.activity);
  return <><Timeline {...props} stops={control.stops} /><RunControls {...props} {...control} /></>;
}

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

it("renders markdown and only offers preview for the selected channel's attachments", () => {
  const path = "/api/v1/projects/p1/channels/c1";
  const attachment = path + "/attachments/a1/content";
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

it("准备时不提前显示思考，收到活动后切换状态", () => {
  const send = liveRun();
  const { rerender } = render(<LiveActivity {...props} activity={send(1, { state: "starting", phase: "thinking" })} />);
  expect(screen.getByRole("status")).toHaveTextContent("正在准备");
  expect(screen.getByRole("button", { name: "停止运行" })).toBeEnabled();
  rerender(<LiveActivity {...props} activity={send(2, { phase: "thinking" })} />);
  expect(screen.getByRole("status")).toHaveTextContent("正在思考");
});

it("keeps a readable fragment without claiming it is still being generated while checking a receipt", () => {
  const send = liveRun();
  const view = render(<LiveActivity {...props} activity={send(1, { text: "材料", phase: "working" })} />);
  expect(screen.getByText("生成中")).toBeVisible();
  const article = screen.getByRole("article");
  const activeAvatar = screen.getAllByRole("img", { name: /导出开发/ })[0].closest(".active-avatar");
  expect(activeAvatar).not.toHaveAttribute("data-tip");
  expect(activeAvatar).toHaveAttribute("aria-label", expect.stringContaining("导出开发"));
  expect(activeAvatar).toHaveAttribute("data-action", expect.stringContaining("导出开发"));
  expect(article.querySelector(".message-rail")).toBeNull();
  const avatarArt = article.querySelector("header .active-avatar .avatar-art");
  expect(avatarArt).toHaveAttribute("width", "32");
  expect(avatarArt).toHaveAttribute("height", "32");
  for (const [index, phase] of ["awaiting_receipt", "checking_receipt"].entries()) {
    view.rerender(<LiveActivity {...props} activity={send(index + 2, { phase })} />);
    expect(screen.getByText("材料")).toBeVisible();
    expect(screen.queryByText("生成中")).toBeNull();
  }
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
  expect(screen.getByRole("status")).toHaveTextContent(/^执行失败$/);
  expect(screen.getByText("提供方报告执行失败")).toBeVisible();
  expect(screen.queryByRole("button", { name: "停止运行" })).toBeNull();
});

const scope = { project_id: "p1", channel_id: "c1" };
const props = {
  fresh: true, path: "/api/v1/projects/p1/channels/c1", onPreview: vi.fn(),
  names: new Map([["m1", { id: "m1", ...scope, name: "导出开发", status: "active" as const, join_kind: "preset" as const, created_at: "" }]]),
};
const frame = { ...scope, turn_id: "t1", member_id: "m1", state: "running" };
const read = { index: 1, kind: "read", name: "读取样例", summary: "导出样例.csv", state: "pending" };

function liveRun() {
  let runs: ReturnType<typeof applyLiveActivity> = new Map();
  return (sequence: number, updates: object) => {
    const cursor = sequence === 1 ? { replace: true } : { base_sequence: sequence - 1 };
    runs = applyLiveActivity(runs, JSON.stringify({ ...frame, ...cursor, sequence, ...updates }), "p1", "c1");
    return runs;
  };
}

it("频道未启动回执按当前语言说明公开资料变化", async () => {
  const activity = liveRun()(1, { state: "not_started", closed: true, reason: "Bot 的公开资料已变化，本轮未启动" });
  try {
    await setLocale("en-US", false);
    render(<LiveActivity {...props} activity={activity} />);
    expect(screen.getByRole("status")).toHaveTextContent("Couldn’t start");
    expect(screen.getByText("A Bot’s public profile changed.")).toBeVisible();
  } finally {
    await setLocale("zh-CN", false);
  }
});

it.each([
  ["not_started", "提供方未能启动，请查看运行日志。", "未能启动"],
  ["failed", "提供方报告执行失败，请查看运行日志。", "执行失败"],
  ["truncated", "提供方未完成本轮回复，请查看运行日志。", "回复中断"],
  ["failed", "内部/路径", "执行失败"],
  ["truncated", "第一行\n第二行", "回复中断"],
  ["not_started", "内部\\路径", "未能启动"],
])("实时回执只说明一次 %s，提供下一步且不展示私有原因 %#", (state, reason, label) => {
  const send = liveRun();
  send(1, { text: "不是已发送的回复" });
  render(<LiveActivity {...props} activity={send(2, { closed: true, state, reason })} />);
  expect(screen.getByRole("status").textContent).toBe(label);
  expect(screen.getByText("请先检查已有结果和文件，再决定是否重试。")).toBeVisible();
  expect(screen.getByRole("article").textContent).not.toContain(reason);
  expect(screen.queryByText("不是已发送的回复")).toBeNull();
});

it.each([
  "已请求停止，执行结果未确认。请核对原运行。在确认前，执行锁会保留。",
  "已请求停止。暂时无法确认是否完成，不会自动重做。",
  "已请求停止。暂时无法确认是否完成，不会自动重做。请先核对原消息或任务中的结果。",
])("未核实取消时保留不确定性和原消息，隐藏执行锁 %#", reason => {
  const activity = liveRun()(1, { state: "unknown", closed: true, reason });
  render(<LiveActivity {...props} activity={activity} />);
  expect(screen.getByRole("status")).toHaveTextContent("暂时无法确认是否完成，不会自动重做。");
  expect(screen.getByRole("status")).toHaveTextContent("请先核对原消息或任务中的结果。");
  expect(screen.getByText("已请求停止本轮。")).toBeVisible();
  expect(screen.queryByText(/执行锁|已停止/)).toBeNull();
});

it("说明保留执行锁时仅可写的原成员提供一个核对入口", () => {
  const onRun = vi.fn();
  const work = { revision: 0, onRun, onMention: vi.fn(), onQuestion: vi.fn(), onTask: vi.fn(), onHistory: vi.fn(), onUsage: vi.fn() };
  const activity = liveRun()(1, { state: "unknown", closed: true, reason: "请核对原运行。在确认前，执行锁会保留。" });
  const view = (readOnly: boolean, known: boolean) => <MemberWork value={{ ...work, readOnly }}>
    <LiveActivity {...props} names={known ? props.names : new Map()} activity={activity} />
  </MemberWork>;
  const { rerender } = render(view(false, true));
  expect(screen.getByRole("status").textContent).toBe("暂时无法确认是否完成，不会自动重做。请先核对原消息或任务中的结果。");
  fireEvent.click(screen.getByRole("button", { name: "核对原运行" }));
  expect(onRun).toHaveBeenCalledExactlyOnceWith(props.names.get("m1"), "t1", "reconcile");
  for (const next of [view(true, true), view(false, false)]) {
    rerender(next);
    expect(screen.queryByRole("button", { name: "核对原运行" })).toBeNull();
    expect(screen.getByRole("status")).toHaveTextContent("不会自动重做");
  }
});

function openSteps(member = "导出开发") {
  fireEvent.click(screen.getByRole("button", { name: new RegExp(member + "的实时步骤") }));
  return within(screen.getByRole("dialog", { name: member + "的实时步骤" }));
}

it("后台运行成功结束后不把上次的执行中步骤留作待核对消息", () => {
  const send = liveRun();
  const tools = [read, { ...read, index: 2, state: "running" }];
  const { rerender } = render(<LiveActivity {...props} activity={send(1, { phase: "working", tools })} />);
  expect(screen.getByRole("status")).toHaveTextContent("进行中");
  rerender(<LiveActivity {...props} activity={send(3, { closed: true, state: "succeeded" })} />);
  expect(screen.queryByRole("article")).toBeNull();
  expect(screen.queryByRole("region", { name: "回复进度" })).toBeNull();
});

it("成功回执明确列出的失败和未完成步骤仍可核对", () => {
  const send = liveRun();
  const tools = [read, { ...read, index: 2, state: "running" }, { ...read, index: 3, state: "failed" }];
  send(1, { phase: "working", tools });
  render(<LiveActivity {...props} activity={send(2, { closed: true, state: "succeeded", tools })} />);
  expect(screen.getAllByText("结果待核对")).toHaveLength(2);
  expect(screen.getByText("失败")).toBeVisible();
});

it("回复按首次到达的顺序显示，工具活动按轮次留在输入框上方", () => {
  const send = liveRun();
  const { rerender } = render(<LiveActivity {...props} activity={send(1, { phase: "thinking" })} />);
  expect(screen.getByRole("status")).toHaveTextContent("正在思考");
  rerender(<LiveActivity {...props} activity={send(2, { phase: "responding", text: "我" })} />);
  expect(screen.getByText("我")).toBeVisible();
  expect(screen.getByText("生成中")).toBeVisible();
  send(3, { text: "先核对。" });
  send(4, { phase: "working", tools: [{ ...read, key: "私有工具标识" }] });
  send(1, { turn_id: "t2", member_id: "m2", text: "同步检查", tools: [{ ...read, name: "对照样例" }] });
  send(5, { phase: "responding", text: "通过。", tools: [{ ...read, state: "succeeded" }] });
  send(2, { turn_id: "t2", member_id: "m2", text: "完成" });
  rerender(<LiveActivity {...props} activity={send(6, { text: "继续。", diagnostic: "私有诊断" })} />);
  const rows = screen.getAllByRole("article");
  expect(rows).toHaveLength(2);
  expect(rows[0]).toHaveTextContent(/导出开发.*我先核对。.*通过。继续。/);
  expect(rows[1]).toHaveTextContent(/成员.*同步检查.*完成/);
  expect(rows[0]).not.toHaveTextContent(/同步检查|对照样例/);
  expect(rows[1]).not.toHaveTextContent(/通过。|读取样例/);
  expect(screen.getByRole("region", { name: "当前运行" })).not.toHaveTextContent(/私有|正在思考|t1|m2|读取样例|对照样例/);
  expect(screen.getByRole("group", { name: "成员" })).toHaveTextContent(/对照样例.*导出样例.csv.*等待执行/);
  const steps = openSteps();
  expect(steps.getByRole("group", { name: "工具进度" })).toHaveTextContent(/读取样例.*导出样例.csv.*已完成/);
  expect(steps.queryByText(/私有|对照样例/)).toBeNull();
  expect(screen.getAllByRole("button", { name: "停止运行" })).toHaveLength(2);
});

it("restores only replayed turns in first-arrival order even when snapshots return in reverse order", () => {
  vi.stubGlobal("EventSource", BrowserStream);
  vi.useFakeTimers();
  const { result } = renderHook(() => useEvents(scope));
  const first = BrowserStream.connections[0];
  const initial = { ...frame, sequence: 1, replace: true, text: "开头" };
  const same = { ...initial, turn_id: "t2", attempt_id: "work", text: "另一项" };
  act(() => {
    first.onopen?.();
    first.send("activity", "", initial);
    first.send("activity", "", { ...frame, sequence: 2, base_sequence: 1, tools: [read] });
    first.send("activity", "", same);
    first.send("activity", "", { ...frame, sequence: 3, base_sequence: 2, text: "结果", tools: [read] });
    first.send("activity", "", { ...initial, turn_id: "t3", text: "已过期" });
    first.onerror?.();
  });
  const { rerender } = render(<LiveActivity {...props} activity={result.current.activity} fresh={result.current.activityFresh} />);
  expect(screen.getByText("已过期")).toBeVisible();
  expect(screen.getAllByRole("button", { name: "停止运行" })[0]).toBeDisabled();
  act(() => vi.advanceTimersByTime(500));
  const second = BrowserStream.connections.at(-1)!;
  act(() => second.onopen?.());
  expect(result.current.activity.size).toBe(0);
  act(() => {
    second.send("activity", "", same);
    second.send("activity", "", { ...initial, sequence: 6, text: "开头结果续写", tools: [{ ...read, state: "failed" }] });
    second.send("activity", "", same);
    second.send("activity", "", { ...frame, sequence: 7, base_sequence: 3, text: "断档" });
    first.send("activity", "", { ...initial, sequence: 8, text: "旧连接" });
  });
  rerender(<LiveActivity {...props} activity={result.current.activity} fresh={result.current.activityFresh} />);
  const region = screen.getByRole("region", { name: "当前运行" });
  expect(region).toHaveTextContent(/开头.*结果.*续写.*另一项/);
  expect(openSteps("导出开发 聊天").getByRole("group", { name: "工具进度" })).toHaveTextContent(/读取样例.*失败/);
  expect(region).not.toHaveTextContent(/已过期|断档|旧连接|开头.*开头|读取样例.*读取样例|结果.*结果/);
  expect(screen.getAllByRole("button", { name: "停止运行" })).toHaveLength(2);
});

it("keeps the overlapping text in place as a cropped snapshot advances or expands", () => {
  const send = liveRun();
  send(1, { text: "旧前缀甲" });
  send(2, { tools: [read] });
  send(3, { text: "乙", tools: [read] });
  const { rerender } = render(<LiveActivity {...props}
    activity={send(4, { replace: true, cropped: true, text: "甲乙丙", tools: [read] })} />);
  const region = screen.getByRole("region", { name: "当前运行" });
  expect(region).toHaveTextContent(/显示最新片段.*甲.*乙丙/);
  expect(region).not.toHaveTextContent("旧前缀");
  rerender(<LiveActivity {...props} activity={send(5, { replace: true, text: "开头甲乙丙丁", tools: [read] })} />);
  expect(region).toHaveTextContent(/开头甲.*乙丙丁/);
  expect(region).not.toHaveTextContent(/显示最新片段|甲.*甲|乙.*乙/);
  rerender(<LiveActivity {...props} activity={send(6, { replace: true, text: "开头甲乙修订", tools: [read] })} />);
  expect(region).toHaveTextContent(/开头甲.*乙修订/);
  expect(region).not.toHaveTextContent("丙丁");
});

it("preserves a completed message before a tool when the provider starts another text item", () => {
  const send = liveRun();
  send(1, { text: "先查文件。" });
  send(2, { tools: [read] });
  send(3, { replace: true, text: "已", tools: [{ ...read, state: "succeeded" }] });
  const activity = send(4, { replace: true, text: "已读取。", tools: [{ ...read, state: "succeeded" }] });
  render(<LiveActivity {...props} activity={activity} />);
  expect(screen.getByRole("article")).toHaveTextContent(/先查文件。.*已读取。/);
  expect(screen.getByRole("group", { name: "导出开发" })).toHaveTextContent(/读取样例.*已完成/);
});

it("只展示当前动作，弹窗里实时更新已完成、进行中和失败的步骤", () => {
  const send = liveRun();
  const states = ["succeeded", "succeeded", "failed", "succeeded", "running", "succeeded", "succeeded"];
  const tools = states.map((state, index) => ({ ...read, index: index + 1, name: "检查" + index, state }));
  let activity = send(1, { tools });
  const { rerender } = render(<LiveActivity {...props} activity={activity} />);
  const progress = screen.getByRole("region", { name: "回复进度" });
  expect(progress).toHaveTextContent(/检查4.*导出样例.csv.*进行中/);
  expect(progress).not.toHaveTextContent(/检查[012356]|正在执行/);
  expect(screen.queryByRole("article")).toBeNull();
  const steps = openSteps();
  const summary = steps.getByText("已完成 5 项");
  expect(steps.getByText("1 项失败")).toBeVisible();
  expect(steps.getByRole("status")).toHaveTextContent(/本轮.*7 个步骤.*1 项失败/);
  expect(summary.closest("summary")).not.toHaveTextContent("失败");
  fireEvent.click(steps.getByText("检查2"));
  expect(steps.getByText(/请先检查已有结果和文件，再决定是否重试/)).toBeVisible();
  expect(steps.queryByText(/此操作未成功/)).toBeNull();
  expect(steps.getByText("检查0")).not.toBeVisible();
  expect(steps.getByText("检查2")).toBeVisible();
  expect(steps.getByText("检查3")).not.toBeVisible();
  expect(steps.getByText("检查4")).toBeVisible();
  fireEvent.click(summary);
  expect(steps.getByText("检查0")).toBeVisible();
  expect(steps.getByText("检查5")).toBeVisible();
  for (let index = 8; index <= 88; index++) {
    tools.push({ ...read, index, name: "归档" + index, state: "succeeded" });
    activity = send(index - 6, { tools: [tools[4], ...tools.slice(-11).filter(t => t !== tools[4])] });
  }
  rerender(<LiveActivity {...props} activity={activity} />);
  expect(steps.getByText("检查2")).toBeVisible();
  expect(steps.getByText("失败")).toBeVisible();
  expect(steps.getByText("检查4")).toBeVisible();
  expect(steps.getByText("进行中")).toBeVisible();
  expect(steps.queryByText("检查0")).toBeNull();
  expect(steps.getByText("归档88")).toBeInTheDocument();
});

it("弹窗按轮次归拢正文前后的工具，并列展示同时执行的命令，终态收回弹窗", () => {
  const send = liveRun();
  const completed = { ...read, state: "succeeded" };
  const command = { kind: "command", state: "running", name: "bash", index: 3, summary: "go test" };
  send(1, { tools: [completed, { ...completed, index: 2 }] });
  send(2, { text: "列名一致。" });
  const tools = [command, { ...command, index: 4, summary: "go vet" },
    { ...completed, index: 5 }, { ...completed, index: 6 }];
  const { rerender } = render(<LiveActivity {...props} activity={send(3, { tools })} />);
  const steps = openSteps();
  fireEvent.click(steps.getByText("已完成 4 项"));
  expect(steps.getAllByText("读取样例")).toHaveLength(4);
  expect(screen.getByText("列名一致。")).toBeVisible();
  expect(steps.getByText("运行测试")).toBeVisible();
  expect(steps.getByText("静态检查")).toBeVisible();
  expect(steps.getByText("go test")).toBeVisible();
  expect(steps.getByText("go vet")).toBeVisible();
  expect(steps.getAllByText("进行中")).toHaveLength(2);
  rerender(<LiveActivity {...props} activity={send(4, { closed: true, state: "unknown", tools })} />);
  expect(screen.queryByRole("dialog")).toBeNull();
  expect(screen.getAllByText("结果待核对")).toHaveLength(2);
  expect(screen.queryByText("进行中")).toBeNull();
});

it("运行中只按公开命令摘要区分操作，缺少摘要时保留通用名称", () => {
  const tools = ["ls", "head", "sed", "grep", "sleep", "隐藏内容 && secret"].map((summary, i) =>
    ({ kind: "command", name: "bash", state: "running", index: i + 1, summary }));
  render(<LiveActivity {...props} activity={liveRun()(1, { tools })} />);
  const group = openSteps().getByRole("group", { name: "工具进度" });
  for (const [i, title] of ["查看目录", "读取开头", "处理文本", "搜索文本", "暂停执行", "运行命令"].entries()) {
    const row = within(group).getByLabelText(`工具操作 ${title} 第 ${i + 1} 项`);
    expect(row).toHaveTextContent(i === 5 ? "bash" : tools[i].summary);
  }
  expect(group).not.toHaveTextContent(/隐藏内容|secret/);
});

it("waits for a closed receipt after cancellation, even as another run interleaves", async () => {
  const send = liveRun();
  const onSteer = vi.fn();
  const fetch = vi.fn()
    .mockResolvedValueOnce(Response.json({ ...scope, id: "attempt-1", state: "cancel_requested" }, { status: 202 }))
    .mockResolvedValueOnce(Response.json({ ...scope, id: "t1", member_id: "m1", state: "aborted" }));
  vi.stubGlobal("fetch", fetch);
  const activity = send(1, { text: "尚未完成", steerable: true, attempt_id: "attempt-1" });
  const { rerender } = render(<LiveActivity {...props} onSteer={onSteer} steerEnabled activity={activity} />);
  fireEvent.click(screen.getByRole("button", { name: "补充到导出开发的当前回复" }));
  expect(onSteer).toHaveBeenCalledWith(activity.get("t1"));
  fireEvent.click(screen.getByRole("button", { name: "停止运行" }));
  await screen.findByText("等待停止回执");
  expect(screen.queryByText("生成中")).toBeNull();
  expect(fetch).toHaveBeenCalledWith("/api/v1/projects/p1/attempts/attempt-1/cancel", expect.objectContaining({ method: "POST" }));
  send(1, { turn_id: "t2", text: "另一个成员" });
  rerender(<LiveActivity {...props} onSteer={onSteer} activity={send(2, { text: "继续", steerable: true })} />);
  expect(screen.getByText("等待停止回执")).toBeVisible();
  expect(screen.queryByText(/已停止/)).toBeNull();
  expect(fetch).toHaveBeenCalledTimes(1);
  expect(screen.queryByRole("button", { name: /^补充到.*当前回复$/ })).toBeNull();
  expect(screen.getAllByRole("button", { name: "停止运行" })).toHaveLength(1);
  rerender(<LiveActivity {...props} fresh={false} activity={send(3, { state: "cancel_requested" })} />);
  expect(screen.getByText("等待停止回执")).toBeVisible();
  expect(screen.queryByText(/已停止/)).toBeNull();
  send(4, { closed: true, state: "aborted" });
  rerender(<LiveActivity {...props} activity={send(5, { state: "running", text: "迟到" })} />);
  expect(await screen.findByText("已停止，未完成的回复未发送")).toBeVisible();
  expect(fetch).toHaveBeenCalledWith("/api/v1/me/agent-runs/t1", expect.objectContaining({ method: "GET" }));
  expect(fetch).toHaveBeenCalledTimes(2);
  expect(screen.getByRole("region", { name: "当前运行" })).not.toHaveTextContent(/等待停止回执|尚未完成|迟到/);
});

it.each([
  { reply_message_id: "formal" },
  { reply: { id: "formal" } },
  { messages: [{ id: "sent-by-tool" }] },
  { activity_next_cursor: "next" },
  { id: "another-turn" },
  { channel_id: "another-channel" },
  { member_id: "someone-else" },
  { state: "running" },
])("不凭部分或不匹配的停止记录断定回复未发送 %j", async record => {
  const send = liveRun();
  send(1, { text: "草拟的结论", tools: [{ ...read, state: "failed" }] });
  const activity = send(2, { closed: true, state: "aborted" });
  const fetch = vi.fn().mockResolvedValue(Response.json({ ...scope, id: "t1", member_id: "m1", state: "aborted", ...record }));
  vi.stubGlobal("fetch", fetch);
  await act(async () => { render(<LiveActivity {...props} activity={activity} />); });
  expect(fetch).toHaveBeenCalledTimes(1);
  const published = "reply_message_id" in record || "reply" in record || "messages" in record;
  expect(screen.getByRole("status").textContent).toBe(published ? "已停止，本轮已有消息发出" : "已停止");
  expect(screen.getByRole("article")).not.toHaveTextContent(/未发送|草拟的结论/);
  expect(screen.getByText("失败")).toBeVisible();
});

it("停止后无法核对正式记录时只展示已确认的终态", async () => {
  const send = liveRun();
  send(1, { text: "待核对" });
  vi.stubGlobal("fetch", vi.fn().mockRejectedValue(new Error("offline")));
  await act(async () => {
    render(<LiveActivity {...props} activity={send(2, { closed: true, state: "aborted" })} />);
  });
  expect(screen.getByRole("status")).toHaveTextContent(/^已停止$/);
  expect(screen.queryByText("待核对")).toBeNull();
});

it("停止请求已受理但运行正常完成时按最终回执展示", async () => {
  const send = liveRun();
  const fetch = vi.fn().mockResolvedValue(Response.json({ ...scope, id: "t1", state: "cancel_requested" }, { status: 202 }));
  vi.stubGlobal("fetch", fetch);
  const { rerender } = render(<LiveActivity {...props} activity={send(1, { text: "还在回复" })} />);
  fireEvent.click(screen.getByRole("button", { name: "停止运行" }));
  await screen.findByText("等待停止回执");
  rerender(<LiveActivity {...props} activity={send(2, { closed: true, state: "succeeded" })} />);
  expect(screen.queryByRole("status")).toBeNull();
  expect(screen.queryByRole("article")).toBeNull();
  expect(screen.queryByText(/已停止|还在回复|未发送|本轮运行结束/)).toBeNull();
  expect(fetch).toHaveBeenCalledTimes(1);
});

it("对账确认停止后才说明未完成的回复，重复回执不触发重查", async () => {
  const send = liveRun();
  const fetch = vi.fn().mockResolvedValue(Response.json({ ...scope, id: "t1", member_id: "m1", state: "aborted_after_crash" }));
  vi.stubGlobal("fetch", fetch);
  send(1, { text: "第一段" });
  const { rerender } = render(<LiveActivity {...props} activity={send(2, { closed: true, state: "unknown" })} />);
  expect(screen.getByRole("status")).toHaveTextContent("运行结果待核对");
  expect(fetch).not.toHaveBeenCalled();
  const terminal = { closed: true, state: "aborted_after_crash" };
  rerender(<LiveActivity {...props} activity={send(3, terminal)} />);
  expect(await screen.findByText("已停止，未完成的回复未发送")).toBeVisible();
  rerender(<LiveActivity {...props} activity={send(3, terminal)} />);
  expect(screen.getAllByRole("status")).toHaveLength(1);
  expect(fetch).toHaveBeenCalledTimes(1);
});

it("没有展示临时文字的停止回执不读取历史运行详情", () => {
  const send = liveRun();
  const fetch = vi.fn();
  vi.stubGlobal("fetch", fetch);
  send(1, { phase: "thinking" });
  render(<LiveActivity {...props} activity={send(2, { closed: true, state: "aborted", text: "没有显示的文本" })} />);
  expect(screen.getByRole("status")).toHaveTextContent(/^已停止$/);
  expect(screen.queryByText("没有显示的文本")).toBeNull();
  expect(fetch).not.toHaveBeenCalled();
});

it("keeps a single reconciled receipt and drops terminal text, private fields and stale updates", () => {
  const send = liveRun();
  send(1, { text: "流式消息", tools: [{ ...read, state: "failed" }] });
  const { rerender } = render(<LiveActivity {...props} activity={send(2, { closed: true, state: "unknown", reason: "稍后对账" })} />);
  expect(screen.getByText("运行结果待核对")).toBeVisible();
  const final = send(3, { closed: true, state: "failed_reconciled", reason: "已核对", diagnostic: "私有诊断" });
  rerender(<LiveActivity {...props} activity={final} />);
  expect(screen.getByRole("status")).toHaveTextContent("运行失败");
  expect(screen.getByText("已核对")).toBeVisible();
  expect(screen.getByText("读取样例")).toBeVisible();
  expect(screen.getByRole("article")).not.toHaveTextContent(/流式消息|私有诊断|稍后对账/);
  rerender(<LiveActivity {...props} activity={send(4, { closed: true, state: "unknown", reason: "过期的回执" })} />);
  expect(screen.getByText("已核对")).toBeVisible();
  rerender(<LiveActivity {...props} activity={send(5, { closed: true, state: undefined })} />);
  expect(screen.queryByRole("region")).toBeNull();
  const other = liveRun();
  other(1, { text: "完成的消息" });
  rerender(<LiveActivity {...props} activity={other(2, { closed: true, state: "succeeded", text: "完", phase: "responding" })} />);
  expect(screen.queryByRole("status")).toBeNull();
  expect(screen.queryByRole("article")).toBeNull();
  expect(screen.queryByText("完成的消息")).toBeNull();
  expect(screen.queryByText("完")).toBeNull();
});

it("hides ordinary success immediately without hiding previous tool failures", () => {
  const send = liveRun();
  send(1, { tools: [{ ...read, state: "failed" }] });
  send(2, { closed: true, state: "succeeded" });
  send(1, { turn_id: "t2", tools: [{ ...read, summary: "go test", state: "succeeded" }] });
  const { rerender } = render(<LiveActivity {...props} activity={send(2, { turn_id: "t2", closed: true, state: "succeeded" })} />);
  expect(screen.queryByText("go test")).toBeNull();
  expect(screen.queryByText("本轮运行结束")).toBeNull();
  expect(screen.getAllByRole("article")).toHaveLength(1);
  expect(screen.getByText("失败")).toBeVisible();
  rerender(<LiveActivity {...props} activity={send(1, { turn_id: "t3", phase: "thinking" })} />);
  expect(screen.queryByText("本轮运行结束")).toBeNull();
  expect(screen.getByText("失败")).toBeVisible();
  expect(screen.getByText("正在思考")).toBeVisible();
});

it("drops obsolete tool activity and steering on a new snapshot and rejects malformed tools", () => {
  const send = liveRun();
  const activity = send(1, { steerable: true, tools: [read] });
  const { rerender } = render(<LiveActivity {...props} onSteer={vi.fn()} activity={activity} />);
  expect(screen.getByRole("button", { name: "补充到导出开发的当前回复" })).toBeVisible();
  const invalid = send(2, { tools: [{ ...read, index: 0 }] });
  rerender(<LiveActivity {...props} onSteer={vi.fn()} activity={invalid} />);
  expect(screen.getByText("读取样例")).toBeVisible();
  rerender(<LiveActivity {...props} onSteer={vi.fn()} activity={send(3, { replace: true, text: "重新核对" })} />);
  expect(screen.getByText("重新核对")).toBeVisible();
  expect(screen.queryByRole("button", { name: /^补充到.*当前回复$/ })).toBeNull();
  expect(screen.queryByText("读取样例")).toBeNull();
});

it("工具不占消息行，后发的排队消息仍排在下一段流式回复之前", () => {
  const history = [{ at: 1, text: "请开始" }, { at: 3, text: "稍后确认" }];
  const first = applyLiveActivity(new Map(), JSON.stringify({ ...frame, sequence: 1, replace: true, tools: [read] }), "p1", "c1", undefined, 2);
  const next = applyLiveActivity(first, JSON.stringify({ ...frame, sequence: 2, base_sequence: 1, text: "完成第一步",
    tools: [{ ...read, state: "succeeded" }] }), "p1", "c1", undefined, 4);
  const renderRow = (row: typeof history[number]) => <article key={row.at}>{row.text}</article>;
  const { rerender } = render(<LiveActivity {...props} history={history} activity={next}>{renderRow}</LiveActivity>);
  const rows = screen.getAllByRole("article");
  expect(rows).toHaveLength(3);
  expect(rows[0]).toHaveTextContent("请开始");
  expect(rows[1]).toHaveTextContent("稍后确认");
  expect(rows[2]).toHaveTextContent("完成第一步");
  expect(openSteps().getByRole("group", { name: "工具进度" })).toHaveTextContent(/读取样例.*已完成/);
  expect(screen.getAllByRole("button", { name: "停止运行" })).toHaveLength(1);
  const ended = applyLiveActivity(next, JSON.stringify({ ...frame, state: "succeeded", closed: true, sequence: 3 }), "p1", "c1", undefined, 5);
  rerender(<LiveActivity {...props} history={[...history, { at: 6, text: "正式答复" }]} activity={ended}>{renderRow}</LiveActivity>);
  expect(screen.queryByText("本轮运行结束")).toBeNull();
  expect(screen.queryByText("完成第一步")).toBeNull();
  expect(screen.getAllByText("正式答复")).toHaveLength(1);
  expect(screen.getAllByRole("article").at(-1)).toHaveTextContent("正式答复");
});

it("Bot 作者重入后的流式、当前回复和终态均保留成员 ID，不展示私有角色", () => {
  const bot = { id: "files", name: "导出开发", avatar: { shape: "star", tint: "blue" } };
  const current = { ...props.names.get("m1")!, bot_id: bot.id, role: "内部配置" };
  const former = { ...current, id: "m0", status: "left" as const };
  const members = [former, current];
  const names = new Map(members.map(item => [item.id, item]));
  const work = { revision: 0, readOnly: false, onRun: vi.fn(), onMention: vi.fn(), onQuestion: vi.fn(), onTask: vi.fn(), onHistory: vi.fn(), onUsage: vi.fn() };
  const send = liveRun();
  const open = vi.fn();
  const view = (activity: ReturnType<typeof send>) => <MemberWork value={work}>
    <BotLinks bots={[bot]} members={members} onOpen={open}><LiveActivity {...props} names={names} activity={activity} /></BotLinks>
  </MemberWork>;
  const active = send(1, { text: "正在整理结果", phase: "working" });
  const mounted = render(view(active));
  expect(mounted.container.innerHTML).not.toContain("内部配置");
  for (const region of [screen.getByRole("article"), screen.getByRole("group", { name: bot.name })]) {
    const name = within(region).getByRole("button", { name: "查看 Bot 导出开发" });
    expect(name).toHaveAccessibleDescription("成员 m1");
    expect(within(region).getByRole("button", { name: "成员头像 导出开发" })).toHaveAccessibleDescription(/成员 m1/);
    fireEvent.click(name);
  }
  const closed = send(2, { closed: true, state: "succeeded" });
  const pending = { ...closed.get("t1")!, parts: active.get("t1")!.parts };
  mounted.rerender(view(new Map([["t1", pending]])));
  const name = screen.getByRole("button", { name: "查看 Bot 导出开发" });
  expect(name).toHaveAccessibleDescription("成员 m1");
  expect(name.querySelector(".avatar-art")).toHaveAttribute("width", "32");
  expect(name.querySelector(".avatar-art")).toHaveAttribute("height", "32");
  expect(screen.queryByRole("button", { name: "停止运行" })).toBeNull();
  expect(mounted.container.innerHTML).not.toContain("内部配置");
  fireEvent.click(name);
  expect(open.mock.calls).toEqual([[bot.id], [bot.id], [bot.id]]);
  mounted.rerender(view(closed));
  expect(screen.queryByRole("article")).toBeNull();
  expect(screen.queryByRole("region", { name: "回复进度" })).toBeNull();
});

it("同名成员并行时按角色区分正在执行的工具", () => {
  const send = liveRun();
  const owner = props.names.get("m1")!;
  const names = new Map([
    ["m1", { ...owner, role: "前端" }], ["m2", { ...owner, id: "m2", role: "后端" }],
  ]);
  send(1, { tools: [read] });
  const activity = send(1, { turn_id: "t2", member_id: "m2", tools: [{ ...read, name: "运行测试" }] });
  render(<LiveActivity {...props} names={names} activity={activity} />);
  expect(screen.getByRole("group", { name: "导出开发 前端" })).toHaveTextContent("读取样例");
  expect(screen.getByRole("group", { name: "导出开发 后端" })).toHaveTextContent("运行测试");
  const steps = openSteps("导出开发 后端");
  expect(steps.getByText("运行测试")).toBeVisible();
  expect(steps.queryByText("读取样例")).toBeNull();
});

it("同名并行时根据选择的成员和轮次停止或补充，失联后不能操作旧目标", async () => {
  const send = liveRun();
  const owner = props.names.get("m1")!;
  const names = new Map([
    ["m1", { ...owner, role: "开发" }], ["m2", { ...owner, id: "m2", role: "复核" }],
  ]);
  send(1, { phase: "thinking", steerable: true });
  const activity = send(1, { turn_id: "t2", member_id: "m2", phase: "working", attempt_id: "work-2" });
  const fetch = vi.fn().mockResolvedValue(Response.json({ ...scope, id: "work-2", state: "cancel_requested" }, { status: 202 }));
  const onSteer = vi.fn();
  vi.stubGlobal("fetch", fetch);
  const setup = { ...props, names, activity, onSteer, steerEnabled: true };
  const view = render(<LiveActivity {...setup} />);
  expect(screen.queryByRole("article")).toBeNull();
  const dev = within(screen.getByRole("group", { name: "导出开发 开发" }));
  const review = within(screen.getByRole("group", { name: "导出开发 复核" }));
  fireEvent.click(dev.getByRole("button", { name: "补充到导出开发 开发的当前回复" }));
  expect(onSteer).toHaveBeenCalledExactlyOnceWith(activity.get("t1"));
  expect(review.queryByRole("button", { name: /^补充到.*当前回复$/ })).toBeNull();
  fireEvent.click(review.getByRole("button", { name: "停止运行" }));
  await review.findByText("等待停止回执");
  expect(fetch).toHaveBeenCalledExactlyOnceWith("/api/v1/projects/p1/attempts/work-2/cancel", expect.objectContaining({ method: "POST" }));
  expect(dev.getByRole("button", { name: "停止运行" })).toBeEnabled();
  view.rerender(<LiveActivity {...setup} fresh={false} />);
  expect(dev.getByRole("button", { name: "停止运行" })).toBeDisabled();
  expect(dev.queryByRole("button", { name: /^补充到.*当前回复$/ })).toBeNull();
});

it("重连后的核对结果原位更新，旧运行失败不会排在新答复之后", () => {
  const history = [{ at: 1, text: "第一次提问" }, { at: 3, text: "后续输入" }, { at: 4, text: "后续答复" }];
  const pending = applyLiveActivity(new Map(), JSON.stringify({ ...frame, sequence: 1, replace: true,
    closed: true, state: "unknown" }), "p1", "c1", undefined, 2);
  const settled = applyLiveActivity(new Map(), JSON.stringify({ ...frame, sequence: 2, replace: true,
    closed: true, state: "failed_reconciled" }), "p1", "c1", pending, 5);
  render(<LiveActivity {...props} history={history} activity={settled}>{row => <article key={row.at}>{row.text}</article>}</LiveActivity>);
  const rows = screen.getAllByRole("article");
  expect(rows[1]).toHaveTextContent("运行失败");
  expect(rows.at(-1)).toHaveTextContent("后续答复");
  expect(screen.queryByText("运行结果待核对")).toBeNull();
});

it("委派失败保留终态但不插入聊天，结果未知时仍需核对", () => {
  const frame = { ...scope, subarea_id: "task", turn_id: "child", member_id: "member", sequence: 1, delegated: true, closed: true };
  const end = (state: string) => applyLiveActivity(new Map(), JSON.stringify({ ...frame, state }), "p1", "c1").get("child");
  expect(end("failed")).toMatchObject({ state: "failed", closed: true, parts: [] });
  expect(end("unknown")?.parts).toMatchObject([{ kind: "receipt" }]);
});

it("增员和子区入口插在同一流式回复之前，续写和发布不改变顺序", () => {
  const send = liveRun();
  const history = [{ at: 1, text: "创建两位成员" }];
  const renderRow = (row: typeof history[number]) => <article key={row.at}>{row.text}</article>;
  const first = send(1, { text: "先安排分工。" });
  const view = render(<LiveActivity {...props} history={history} activity={first}>{renderRow}</LiveActivity>);
  const reply = screen.getByText("先安排分工。").closest("article");
  const at = Date.now() + 1;
  const updates = [...history, ...["已添加开发", "已添加体验", "子区"].map((text, i) => ({
    at: at + i, text, message: { ...scope, id: String(i), sequence: i + 2, sender_id: i === 2 ? "platform" : "member" + i,
      source_kind: "platform" as const, subarea_entry: i === 2, content: text, created_at: new Date(at + i).toISOString() },
  }))];
  view.rerender(<LiveActivity {...props} history={updates} activity={send(2, { tools: [read] })}>{renderRow}</LiveActivity>);
  expect(screen.getAllByRole("article").at(-1)).toBe(reply);
  view.rerender(<LiveActivity {...props} history={updates} activity={send(3, { text: "任务已排队。" })}>{renderRow}</LiveActivity>);
  expect(screen.getAllByRole("article").at(-1)).toBe(reply);
  expect(reply).toHaveTextContent("先安排分工。任务已排队。");
  view.rerender(<LiveActivity {...props} history={[...updates, { at: at + 3, text: "继续补充" }]}
    activity={send(4, { text: "正在执行。" })}>{renderRow}</LiveActivity>);
  expect(screen.getAllByRole("article").at(-1)).toHaveTextContent("继续补充");
  const posted = [...updates, { at: at + 3, text: "先安排分工。任务已排队。" }];
  view.rerender(<LiveActivity {...props} history={posted} activity={send(5, { closed: true, state: "succeeded" })}>{renderRow}</LiveActivity>);
  expect(screen.getAllByRole("article").map(row => row.textContent)).toEqual(posted.map(row => row.text));
});

it("子区的待核对回执直接定位到原成员与原轮次，不自动确认", () => {
  const onRun = vi.fn();
  const work = { revision: 0, readOnly: false, onRun, onMention: vi.fn(), onQuestion: vi.fn(), onTask: vi.fn(), onHistory: vi.fn(), onUsage: vi.fn() };
  const send = liveRun();
  const activity = send(1, { closed: true, state: "unknown", attempt_id: "attempt", reason: "等待核对" });
  const view = (readOnly: boolean) => <MemberWork value={{ ...work, readOnly }}>
    <LiveActivity {...props} activity={activity} />
  </MemberWork>;
  const { rerender } = render(view(false));
  expect(onRun).not.toHaveBeenCalled();
  fireEvent.click(screen.getByRole("button", { name: "核对原运行" }));
  expect(onRun).toHaveBeenCalledWith(props.names.get("m1"), "t1", "reconcile");
  rerender(view(true));
  expect(screen.queryByRole("button", { name: "核对原运行" })).toBeNull();
});

it("实时回复不渲染垂直引导线，头像与名称及图形管理员标识同处标题行，标题与正文间距放大且时间右对齐", () => {
  const work = { revision: 0, readOnly: false, onRun: vi.fn(), onMention: vi.fn(), onQuestion: vi.fn(), onTask: vi.fn(), onHistory: vi.fn(), onUsage: vi.fn() };
  const send = liveRun();
  const active = send(1, { text: "正在整理结果", phase: "working" });
  const view = render(<MemberWork value={work}>
    <LiveActivity {...props} activity={active} administratorId="m1" />
  </MemberWork>);
  const article = screen.getByRole("article");
  expect(article.querySelector(".message-rail")).toBeNull();
  const header = article.querySelector("header")!;
  expect(header.lastElementChild?.tagName).toBe("TIME");
  const avatarButton = within(header as HTMLElement).getByRole("button", { name: /成员头像 导出开发/ });
  expect(avatarButton).toHaveClass("active-avatar");
  expect(avatarButton).not.toHaveAttribute("data-tip");
  const avatarArt = avatarButton.querySelector(".avatar-art")!;
  expect(avatarArt).toHaveAttribute("width", "32");
  expect(avatarArt).toHaveAttribute("height", "32");
  expect(header.querySelector("strong")).toHaveAttribute("data-member-tint", "gray");
  expect(within(header as HTMLElement).queryByText("管理员")).toBeNull();
  expect(within(header as HTMLElement).getByRole("img", { name: "管理员" })).toBeVisible();
  fireEvent.click(avatarButton);
  const menu = screen.getByRole("menu", { name: "导出开发" });
  expect(menu).toBeVisible();
  fireEvent.keyDown(menu, { key: "Escape" });
  expect(screen.queryByRole("menu")).toBeNull();

  const startedAt = header.querySelector("time")!.dateTime;
  const closedRun = { ...active.get("t1")!, closed: true };
  view.rerender(<MemberWork value={work}>
    <LiveActivity {...props} activity={new Map([["t1", closedRun]])} administratorId="m1" />
  </MemberWork>);
  const closedArticle = screen.getByRole("article");
  expect(closedArticle.querySelector(".message-rail")).toBeNull();
  const closedHeader = closedArticle.querySelector("header")!;
  expect(closedHeader.lastElementChild?.tagName).toBe("TIME");
  expect(closedHeader.querySelector("time")).toHaveAttribute("datetime", startedAt);
  const closedHeading = within(closedHeader.querySelector<HTMLElement>(".message-heading")!);
  const sender = closedHeading.getByRole("button");
  expect(sender).toHaveAccessibleName("查看成员 导出开发");
  expect(sender).toHaveTextContent(/^导出开发$/);
  expect(sender.querySelector("strong")).toHaveAttribute("data-member-tint", "gray");
  expect(closedHeading.getByRole("img", { name: "管理员" })).toBeVisible();
  const closedArt = sender.querySelector(".live-sender > .avatar-art")!;
  expect(closedArt).toHaveAttribute("width", "32");
  expect(closedArt).toHaveAttribute("height", "32");
  fireEvent.click(sender);
  const profile = screen.getByRole("menu", { name: "导出开发" });
  fireEvent.keyDown(profile, { key: "Escape" });
  expect(sender).toHaveFocus();
  expect(screen.queryByRole("button", { name: "停止运行" })).toBeNull();

  const css = readFileSync(resolve(import.meta.dirname, "live.css"), "utf8");
  expect(css).toContain("grid-template-columns: minmax(0, 1fr);");
  expect(css).toContain("margin-bottom: var(--speaker-gap);");
  expect(css).toContain("margin-inline-start: auto;");
  expect(css).toContain(".live-run .message-heading .avatar-art[data-shape]");
  expect(css).toContain("transform: scale(1.5);");
});

it("查看工作结果立即关闭实时步骤并跳转，退场中重开不会被旧回调打断", async () => {
  const onRun = vi.fn();
  const work = { revision: 0, readOnly: false, onRun, onMention: vi.fn(), onQuestion: vi.fn(), onTask: vi.fn(), onHistory: vi.fn(), onUsage: vi.fn() };
  const activity = liveRun()(1, { tools: [{ ...read, state: "failed" }] });
  render(<MemberWork value={work}><LiveActivity {...props} activity={activity} /></MemberWork>);
  const steps = openSteps();
  const finish = holdDialogExit(screen.getByRole("dialog"));
  fireEvent.click(steps.getByText("读取样例"));
  fireEvent.click(steps.getByRole("button", { name: "查看工作结果" }));
  expect(screen.queryByRole("dialog")).toBeNull();
  expect(onRun).toHaveBeenCalledExactlyOnceWith(props.names.get("m1"), "t1", "timeline");
  openSteps();
  await act(async () => finish());
  expect(screen.getByRole("dialog", { name: "导出开发的实时步骤" })).toBeVisible();
  expect(onRun).toHaveBeenCalledOnce();
});

it("流式生成阶段不启用消息正文 HoverCard", () => {
  vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout", "Date"] });
  const send = liveRun();
  const { container } = render(
    <LiveActivity
      {...props}
      activity={send(1, { text: "正在查阅 https://example.com/live 与 @导出开发 #待办", phase: "responding" })}
    />,
  );
  expect(container.querySelector(".ui-hover-card-root")).toBeNull();
  const link = screen.getByRole("link", { name: "https://example.com/live" });
  fireEvent.pointerEnter(link, { pointerType: "mouse", buttons: 0 });
  act(() => vi.advanceTimersByTime(400));
  expect(screen.queryByRole("dialog")).toBeNull();
});

it("保持 Markdown 链接和代码完整，不把超链接的开头先变成可点击地址", () => {
  vi.useFakeTimers();
  const send = liveRun();
  const view = render(<LiveActivity {...props} activity={send(1, { text: "我" })} />);
  view.rerender(<LiveActivity {...props} activity={send(2, { text: "先看" })} />);
  const attachment = props.path + "/attachments/a1/content";
  view.rerender(<LiveActivity {...props} activity={send(3, { text: " [资料](" + attachment + ") 和 `go test`" })} />);
  expect(screen.getByRole("button", { name: "资料" })).toBeVisible();
  expect(screen.getByText("go test").tagName).toBe("CODE");
  act(() => vi.advanceTimersByTime(500));
  expect(screen.getByRole("paragraph")).toHaveTextContent("我先看 资料 和 go test");
});

it("运行中启用减少动态效果时立即补齐余下的文字", () => {
  vi.useFakeTimers();
  const send = liveRun();
  function frame(sequence: number, reduce: boolean) {
    return <MotionConfig reducedMotion={reduce ? "always" : "never"}>
      <LiveActivity {...props} activity={send(sequence, { text: sequence === 1 ? "我" : "还在检查" })} />
    </MotionConfig>;
  }
  const view = render(frame(1, false));
  view.rerender(frame(2, false));
  expect(screen.getByRole("paragraph")).toHaveTextContent(/^我$/);
  view.rerender(frame(2, true));
  expect(screen.getByRole("paragraph")).toHaveTextContent(/^我还在检查$/);
  view.rerender(frame(2, false));
  act(() => vi.advanceTimersByTime(500));
  expect(screen.getByRole("paragraph")).toHaveTextContent(/^我还在检查$/);
});

it("私聊轮次变化后直接显示新快照，旧增量不能跨轮补上", async () => {
  vi.useFakeTimers();
  const chat: DirectChat = {
    id: "a", title: "工作记录", bot_id: "bot", bot_name: "小林", bot_avatar: { shape: "cloud", tint: "blue" },
    created_at: "2026-12-26", updated_at: "2026-12-26", unread: 0,
  };
  const receive = vi.fn()
    .mockResolvedValueOnce(Response.json({ turn_id: "one", state: "running", text: "我" }))
    .mockResolvedValueOnce(Response.json({ turn_id: "one", state: "running", text: "我正在检查" }))
    .mockResolvedValueOnce(Response.json({ turn_id: "two", state: "running", text: "我正在检查新任务" }));
  vi.stubGlobal("fetch", receive);
  const page = (revision: number) => <DirectActivity chat={chat} messages={[]} revision={revision}
    visible refresh={vi.fn()} onPreview={vi.fn()} />;
  const view = render(page(1));
  await act(async () => {});
  expect(screen.getByRole("paragraph")).toHaveTextContent(/^我$/);
  await act(async () => view.rerender(page(2)));
  expect(screen.getByRole("paragraph")).toHaveTextContent(/^我$/);
  await act(async () => view.rerender(page(3)));
  expect(screen.getByRole("paragraph")).toHaveTextContent(/^我正在检查新任务$/);
  act(() => vi.advanceTimersByTime(300));
  expect(screen.getByRole("paragraph")).toHaveTextContent(/^我正在检查新任务$/);
});

it("流式短回复保留完整句意，未收到句尾时也会按时显示", () => {
  vi.useFakeTimers();
  const send = liveRun();
  const view = render(<LiveActivity {...props} activity={send(1, { text: "我" })} />);
  view.rerender(<LiveActivity {...props} activity={send(2, { text: "还没" })} />);
  const body = screen.getByRole("paragraph");
  expect(body).toHaveTextContent(/^我$/);
  view.rerender(<LiveActivity {...props} activity={send(3, { text: "确认。" })} />);
  expect(body).toHaveTextContent(/^我还没确认。$/);
  view.rerender(<LiveActivity {...props} activity={send(4, { text: "等待回复" })} />);
  act(() => vi.advanceTimersByTime(260));
  expect(body).toHaveTextContent(/^我还没确认。等待回复$/);
});

it("频道增量按词出现，慢速不拆字素，快批次及时追上", () => {
  vi.useFakeTimers();
  const send = liveRun();
  const start = "我们正在检查完整的回复内容和目前的运行状态，";
  const view = render(<LiveActivity {...props} activity={send(1, { text: start })} />);
  const body = screen.getByRole("paragraph");
  act(() => vi.advanceTimersByTime(180));
  view.rerender(<LiveActivity {...props} activity={send(2, { text: "hello world" })} />);
  expect(body.textContent?.trim()).toBe(start + "hello");
  act(() => vi.advanceTimersByTime(800));
  view.rerender(<LiveActivity {...props} activity={send(3, { text: "👩‍💻ab" })} />);
  expect(body.textContent).toBe(start + "hello world👩‍💻");
  act(() => vi.advanceTimersByTime(260));
  const batch = "一起核对所有结果".repeat(8);
  view.rerender(<LiveActivity {...props} activity={send(4, { text: batch })} />);
  expect(body).toHaveTextContent("一起核对");
  act(() => vi.advanceTimersByTime(260));
  expect(body.textContent).toBe(start + "hello world👩‍💻ab" + batch);
});

it("总结按句出现，文本重写和状态切换立即取消旧尾段", () => {
  vi.useFakeTimers();
  const send = liveRun();
  const view = render(<LiveActivity {...props} activity={send(1, { text: "总结：" })} />);
  view.rerender(<LiveActivity {...props} activity={send(2, { text: "操作已完成。仍在核对" })} />);
  expect(screen.getByRole("paragraph")).toHaveTextContent(/^总结：操作已完成。$/);
  view.rerender(<LiveActivity {...props} activity={send(3, { replace: true, text: "总结：需修改" })} />);
  expect(screen.getByRole("paragraph")).toHaveTextContent(/^总结：需修改$/);
  view.rerender(<LiveActivity {...props} activity={send(4, { text: "内容" })} />);
  expect(screen.getByRole("paragraph")).not.toHaveTextContent("内容");
  view.rerender(<LiveActivity {...props} activity={send(5, { phase: "checking_receipt" })} />);
  act(() => vi.advanceTimersByTime(500));
  expect(screen.getByRole("paragraph")).toHaveTextContent(/^总结：需修改内容$/);
});

it("长文的两次增量连成一句，等待期间不拆开未完成的后半句", () => {
  vi.useFakeTimers();
  const send = liveRun();
  const initial = "这段结果已经通过测试。".repeat(14);
  const view = render(<LiveActivity {...props} activity={send(1, { text: initial })} />);
  view.rerender(<LiveActivity {...props} activity={send(2, { text: "接下来" })} />);
  act(() => vi.advanceTimersByTime(80));
  expect(screen.getByRole("paragraph").textContent).toBe(initial);
  view.rerender(<LiveActivity {...props} activity={send(3, { text: "继续测试。最后" })} />);
  expect(screen.getByRole("paragraph").textContent).toBe(initial + "接下来继续测试。");
  act(() => vi.advanceTimersByTime(180));
  expect(screen.getByRole("paragraph").textContent).toBe(initial + "接下来继续测试。最后");
});
