import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import type { Decision, Message, RunChanges } from "../../api/types";
import { holdDialogExit, stubDialogMethods } from "../../test/dialog";
import { Chat } from "../chat/Chat";
import { ChangeSummary } from "./ChangeSummary";
import { ChatChanges } from "./ChatChanges";
import { sameChange } from "./ChangeVisibility";

stubDialogMethods();

const scope = { project_id: "a", channel_id: "c" };
const reply: Message = { ...scope, id: "r", sequence: 1, source_kind: "member", sender_id: "author", content: "已修改", created_at: "2026-12-01T00:00:00Z" };
const run: RunChanges = {
  ...scope, member_id: "author", member_name: "小白", run_id: "turn", run_state: "succeeded", attempt_id: "attempt", task_id: "task",
  trigger_message_id: "original", reply_message_id: reply.id, created_at: reply.created_at, source: "worktree", application: "applied", branch: "fix",
  files: [
    { key: "a", path: "note.txt", type: "modify", additions: 2, deletions: 1, preexisting: true },
    { key: "b", path: "new.txt", old_path: "old.txt", type: "rename", additions: 0, deletions: 0, preexisting: false },
    { key: "c", path: "pic.png", type: "add", additions: 0, deletions: 0, binary: true }
  ]
};

function chat(scopeRevision = 0, question?: Decision) {
  return <Chat path="/api/v1/projects/a/channels/c" messageRevision={0} changes={{ ...scope, scopeRevision }} visible
    decisionsByMessage={question && new Map([[question.source_message_id, question]])}
    members={[]} uploads={[]} onUpload={vi.fn()} onRemoveUpload={vi.fn()} onRetryUpload={vi.fn()}
    onDecision={vi.fn()} onAnswer={vi.fn()} onOpenTask={vi.fn()} onSent={vi.fn()} />;
}

afterEach(() => {
  vi.unstubAllGlobals();
  localStorage.clear();
});

it("项目历史只与同一范围、版本、去向和完整文件信息的回复共享增删数", () => {
  const current = { ...run, revision: "version-1" };
  expect(sameChange(current, structuredClone(current))).toBe(true);
  expect(sameChange(run, run)).toBe(false);
  const native = { ...run, source: "native" as const, task_id: "", attempt_id: "" };
  expect(sameChange(native, structuredClone(native))).toBe(true);
  for (const field of ["member_id", "project_id", "channel_id", "reply_message_id", "run_id"]) {
    const incomplete = { ...current, [field]: "" };
    expect(sameChange(incomplete, incomplete)).toBe(false);
    expect(sameChange(current, { ...current, [field]: "other" })).toBe(false);
  }
  const differences: Partial<RunChanges>[] = [
    { task_id: "t" }, { attempt_id: "a" }, { trigger_message_id: "original-2" },
    { run_state: "failed" }, { branch: "new" }, { source: "native" }, { partial: true },
    { revision: "version-2" }, { attribution: "observed" }, { application: "confirmed" },
    { continuation: { attempt_id: "next", application: "applied", branch: "fix" } },
    { files: run.files.slice(1) }, { files: run.files.map(file => ({ ...file, additions: 7 })) },
    { files: run.files.map(file => ({ ...file, attribution: "conflict" })) },
  ];
  for (const difference of differences) expect(sameChange(current, { ...current, ...difference })).toBe(false);
});

it("只在同频道同成员的正式回复下显示本轮，按需读文件，归档后关闭差异", async () => {
  const calls: URL[] = [];
  let revoked = false;
  vi.stubGlobal("fetch", async (source: string) => {
    const url = new URL(source, "http://localhost");
    calls.push(url);
    if (url.pathname.endsWith("/messages")) return Response.json({ items: [
      reply, { ...reply, id: "other", sequence: 2, content: "无修改" },
      { ...reply, id: "user", sequence: 3, source_kind: "local_user_chat" }
    ] });
    if (url.pathname.endsWith("/changes")) return Response.json({ items: revoked ? [] : [
      run, { ...run, run_id: "x", member_id: "another", reply_message_id: "other" },
      { ...run, run_id: "y", channel_id: "d", reply_message_id: "other" },
      { ...run, run_id: "z", files: [], reply_message_id: "other" }
    ] });
    if (url.pathname.endsWith("/file")) return Response.json({ patch: "diff --git a/note.txt b/note.txt\n--- a/note.txt\n+++ b/note.txt\n@@ -1 +1,2 @@\n-before\n+after\n+second\n" });
    return Response.json({ items: [] });
  });
  const view = render(chat());
  await waitFor(() => expect(calls.some(url => url.pathname.endsWith("/changes"))).toBe(true));
  const trigger = await screen.findByRole("button", { name: /变更文件.*3/ });
  expect(trigger.closest("article")).toHaveTextContent(reply.content);
  expect(trigger).toHaveTextContent("+2");
  expect(trigger).toHaveTextContent("−1");
  expect(screen.getAllByRole("button", { name: /变更文件/ })).toHaveLength(1);
  const queries = calls.filter(url => url.pathname.endsWith("/changes"));
  expect(queries).toHaveLength(1);
  expect(queries[0].searchParams.get("message_ids")).toBe("r,other");
  expect(queries[0].searchParams.get("channel_id")).toBe("c");
  expect(calls.some(url => url.pathname.endsWith("/file"))).toBe(false);
  fireEvent.click(trigger);
  fireEvent.click(screen.getByRole("button", { name: /note\.txt/ }));
  const dialog = await screen.findByRole("dialog", { name: "本次变更" });
  expect(dialog).toHaveTextContent("小白");
  expect(dialog).toHaveTextContent("已合入 fix");
  expect(dialog).toHaveTextContent("原目录已有改动");
  expect(dialog).toHaveTextContent("你或其他程序");
  expect(within(dialog).getByRole("button", { name: /note.txt.*工作树.*归属不确定/ })).toBeVisible();
  expect(dialog).toHaveTextContent("old.txt");
  expect(await within(dialog).findByText("after")).toBeVisible();
  expect(calls.at(-1)?.search).toBe("?key=a");
  fireEvent.click(within(dialog).getByText("pic.png"));
  expect(await within(dialog).findByText(/二进制文件/)).toBeVisible();
  expect(calls.filter(url => url.pathname.endsWith("/file"))).toHaveLength(1);
  revoked = true;
  view.rerender(chat(1));
  await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
  expect(screen.queryByRole("button", { name: /变更文件/ })).toBeNull();
});

it("区分本轮差异和续办工作树的合入去向，待核对时不报成功", async () => {
  const pending = { ...run, application: undefined, branch: undefined,
    continuation: { attempt_id: "continued", application: "confirmed" as const, branch: "work/result" } };
  const view = render(<ChangeSummary run={pending} />);
  const summary = screen.getByRole("button", { name: /3 个文件有变更/ });
  expect(summary).toHaveTextContent("续办工作树合入待核对");
  expect(summary).toHaveTextContent("目标 work/result");
  expect(summary).not.toHaveTextContent("已合入");
  const applied = { ...pending, continuation: { ...pending.continuation, application: "applied" as const } };
  view.rerender(<ChangeSummary run={applied} />);
  expect(summary).toHaveTextContent("本轮未直接合入");
  expect(summary).toHaveTextContent("续办工作树已合入 work/result");
  vi.stubGlobal("fetch", async () => Response.json({ patch: "首轮差异" }));
  fireEvent.click(summary);
  const dialog = await screen.findByRole("dialog", { name: "本次变更" });
  expect(dialog).toHaveTextContent("续办时可能已修改或删除本轮内容");
  expect(dialog).toHaveTextContent("续办工作树已合入 work/result");
  expect(dialog).not.toHaveTextContent(/执行尝试|续办尝试|continued|attempt/);
});

it("两仓同名文件按仓名和记录键打开，保留合入和释放状态并隐藏内部标识", async () => {
  const file = { ...run.files[0], path: "shared.txt", attribution: "isolated" as const };
  const pair: RunChanges = { ...run, attribution: "isolated", application: undefined, branch: undefined, files: [
    { ...file, tree_id: "attempt", repository_id: "a", repository_name: "接口仓", key: "first", base_commit: "api-base",
      worktree_state: "active", continuation: { attempt_id: "later", application: "confirmed", branch: "api-next" } },
    { ...file, tree_id: "web-tree", repository_id: "b", repository_name: "网页仓", key: "second", base_commit: "web-base",
      worktree_state: "released", application: "applied", branch: "web-main" },
  ] };
  const fetcher = vi.fn(async (url: string) => Response.json({ patch: url.endsWith("key=first") ? "接口差异" : "网页差异", partial: true }));
  vi.stubGlobal("fetch", fetcher);
  const current = vi.fn();
  render(<ChatChanges run={pair} onSelectFile={current} />);
  fireEvent.click(screen.getByRole("button", { name: /变更文件/ }));
  expect(screen.getByRole("button", { name: /接口仓.*shared.txt/ })).toBeVisible();
  fireEvent.click(screen.getByRole("button", { name: /网页仓.*shared.txt/ }));
  const dialog = within(await screen.findByRole("dialog", { name: "本次变更" }));
  expect(current).not.toHaveBeenCalled();
  await dialog.findByText("网页差异");
  expect(fetcher.mock.calls[0][0]).toBe("/api/v1/projects/a/changes/turn/file?key=second");
  expect(dialog.getByRole("heading", { name: /网页仓.*shared.txt/ })).toBeVisible();
  expect(dialog.getByRole("region", { name: "文件差异" })).toHaveTextContent(/工作树已合入 web-main.*已释放/);
  expect(dialog.queryByText(/查看来源标识|web-base|web-tree/)).toBeNull();
  fireEvent.click(dialog.getByRole("button", { name: /接口仓.*shared.txt/ }));
  await dialog.findByText("接口差异");
  expect(fetcher.mock.calls[1][0]).toBe("/api/v1/projects/a/changes/turn/file?key=first");
  expect(dialog.queryByText(/api-base|attempt|later/)).toBeNull();
  expect(dialog.getByRole("region", { name: "文件差异" })).toHaveTextContent(/续办工作树合入待核对.*api-next/);
  expect(dialog.getByRole("region", { name: "文件差异" })).not.toHaveTextContent(/已合入|已释放/);
  expect(current).not.toHaveBeenCalled();
  fireEvent.click(dialog.getByRole("button", { name: "打开项目变更" }));
  await waitFor(() => expect(screen.queryByRole("dialog", { name: "本次变更" })).toBeNull());
  expect(current).toHaveBeenCalledTimes(1);
  expect(current).toHaveBeenCalledWith(pair, pair.files[0]);
});

it("保留已知增删和真实零行，区分行数未知、补丁截断、冲突副本与二进制", () => {
  const missing = { ...run.files[1], partial: true };
  const conflict = { ...run.files[0], key: "other", additions: 345, attribution: "conflict" as const };
  const view = render(<ChangeSummary run={{ ...run, partial: true, files: [
    missing, { ...run.files[0], partial: true }, conflict, run.files[2],
  ] }} />);
  const summary = screen.getByRole("button", { name: /1 个文件有冲突.*3 个文件有变更/ });
  expect(summary).toHaveTextContent(/已知\s*\+2\s*−1/);
  expect(summary).toHaveTextContent("部分行数未知");
  expect(summary).toHaveTextContent("记录不完整");
  expect(summary).toHaveTextContent("冲突文件未写入原目录");
  expect(summary.textContent!.indexOf("未写入原目录")).toBeLessThan(summary.textContent!.indexOf("工作树已合入"));
  expect(summary).not.toHaveTextContent("345");
  view.rerender(<ChangeSummary run={{ ...run, files: [missing, run.files[2]] }} />);
  expect(summary).toHaveTextContent("行数未知");
  expect(summary).not.toHaveTextContent(/\+0|−0/);
  view.rerender(<ChangeSummary run={{ ...run, files: [run.files[1], run.files[2]] }} />);
  expect(summary).toHaveTextContent(/\+0\s*−0/);
  expect(summary).not.toHaveTextContent("未知");
  view.rerender(<ChangeSummary run={{ ...run, files: [run.files[2]] }} />);
  expect(summary).not.toHaveTextContent(/未知|\+0|−0/);
});

it("核对中的本轮与续办保留各自分支，逐文件观察优先于整轮归属", () => {
  render(<ChangeSummary run={{ ...run, attribution: "isolated", application: "confirmed", branch: "review/current",
    continuation: { attempt_id: "later", application: "applied", branch: "review/next" },
    files: [{ ...run.files[0], attribution: "observed" }] }} />);
  const button = screen.getByRole("button", { name: /1 个文件有变更/ });
  expect(button).toHaveTextContent("本轮工作树合入待核对 目标 review/current");
  expect(button).toHaveTextContent("续办工作树已合入 review/next");
  expect(button).not.toHaveTextContent("已合入 review/current");
  expect(button).toHaveTextContent("归属不确定");
  expect(button).not.toHaveTextContent("小白的改动");
});

it("按接口上限分批读取，不给普通聊天放空摘要", async () => {
  const batches: string[][] = [];
  vi.stubGlobal("fetch", async (source: string) => {
    const url = new URL(source, "http://localhost");
    if (url.pathname.endsWith("/messages")) return Response.json({ items: Array.from({ length: 53 }, (_, i) => ({
      ...reply, id: "m" + i, sequence: i + 1, content: "消息" + i
    })) });
    batches.push(url.searchParams.get("message_ids")!.split(","));
    return Response.json({ items: [] });
  });
  render(chat());
  await screen.findByText("消息52");
  await waitFor(() => expect(batches).toHaveLength(2));
  expect(batches.every(group => group.length <= 50)).toBe(true);
  expect(new Set(batches.flat()).size).toBe(53);
  expect(screen.queryByText(/变更文件/)).toBeNull();
});

it("原目录观察不声称全部归属成员，超限部分不冒充零行，保留来源", async () => {
  const onLocate = vi.fn();
  vi.stubGlobal("fetch", async () => Response.json({ partial: true, patch: "未完整保存的内容" }));
  render(<ChangeSummary run={{ ...run, source: "native", attribution: "observed", task_id: "", attempt_id: "", run_state: "failed", partial: true,
    files: [{ ...run.files[0], additions: 0, deletions: 0, partial: true }] }} onLocate={onLocate} />);
  const toggle = screen.getByRole("button", { name: /文件有变更/ });
  expect(toggle).not.toHaveTextContent("+0");
  fireEvent.click(toggle);
  const dialog = await screen.findByRole("dialog");
  expect(dialog).toHaveTextContent("运行期间观察到，归属不确定 运行失败");
  expect(dialog).toHaveTextContent("可能包含同时进行的其他改动");
  expect(dialog).toHaveTextContent("你或其他程序");
  expect(dialog).not.toHaveTextContent("合入");
  expect(dialog).toHaveTextContent("记录不完整");
  expect(await screen.findByText("未完整保存的内容")).toBeVisible();
  fireEvent.click(within(dialog).getByRole("button", { name: "定位触发消息" }));
  expect(onLocate).toHaveBeenCalledWith("original");
});

it("变更退场时可重开，旧窗口不会再关闭新窗口或抢回定位焦点", async () => {
  const locate = vi.fn();
  render(<><ChangeSummary run={{ ...run, files: [run.files[2]] }} onLocate={locate} /><button>原消息</button></>);
  const trigger = screen.getByRole("button", { name: /文件有变更/ });
  fireEvent.click(trigger);
  await act(() => vi.dynamicImportSettled());
  const first = screen.getByRole("dialog", { name: "本次变更" });
  const finish = holdDialogExit(first);
  fireEvent.click(within(first).getByRole("button", { name: "关闭变更" }));
  expect(first).toBeInTheDocument();
  expect(trigger).toHaveFocus();
  fireEvent.click(trigger);
  await act(async () => finish());
  const second = screen.getByRole("dialog", { name: "本次变更" });
  const located = holdDialogExit(second);
  fireEvent.click(within(second).getByRole("button", { name: "定位触发消息" }));
  expect(locate).toHaveBeenCalledExactlyOnceWith("original");
  expect(screen.queryByRole("dialog")).toBeNull();
  const target = screen.getByRole("button", { name: "原消息" });
  target.focus();
  await act(async () => located());
  expect(target).toHaveFocus();
  expect(second).not.toBeInTheDocument();
});

it("整轮冲突只提示未写入，仍能查看副本的差异", async () => {
  vi.stubGlobal("fetch", async () => Response.json({ patch: "diff --git a/note.txt b/note.txt\n--- a/note.txt\n+++ b/note.txt\n@@ -1 +1,2 @@\n-旧版本\n+保留的版本\n+下一行\n" }));
  render(<ChangeSummary run={{ ...run, source: "native", attribution: "conflict",
    files: [{ ...run.files[0], attribution: "conflict" }] }} />);
  const summary = screen.getByRole("button", { name: /1 个文件有冲突/ });
  expect(summary).toHaveTextContent("未写入原目录");
  expect(summary).not.toHaveTextContent(/有变更|\+2|−1/);
  fireEvent.click(summary);
  const dialog = within(await screen.findByRole("dialog", { name: "本次变更" }));
  expect(dialog.getByRole("heading", { level: 2 })).not.toHaveTextContent(/\+2|−1/);
  expect(dialog.getByRole("button", { name: /note.txt.*副本.*有冲突/ })).toBeVisible();
  expect(dialog.getByRole("button", { name: /note.txt.*副本.*有冲突/ })).toHaveTextContent(/\+2\s*−1/);
  expect(await dialog.findByText("保留的版本")).toBeVisible();
});

it("读取差异失败只重试选中文件，成功空结果不重复播报", async () => {
  const fetch = vi.fn().mockResolvedValueOnce(Response.json({ error: { code: "unavailable", message: "暂时无法读取差异" } }, { status: 503 }))
    .mockResolvedValueOnce(Response.json({ patch: "" }));
  vi.stubGlobal("fetch", fetch);
  render(<ChangeSummary run={run} />);
  fireEvent.click(screen.getByRole("button", { name: /文件有变更/ }));
  await act(() => vi.dynamicImportSettled());
  const diff = within(screen.getByRole("region", { name: "文件差异" }));
  const alert = await diff.findByRole("alert");
  expect(alert).toHaveTextContent("暂时无法读取差异");
  fireEvent.click(within(alert).getByRole("button", { name: "重试读取差异" }));
  await diff.findByText("此文件没有可显示的文本差异。");
  expect(diff.queryByRole("alert")).toBeNull();
  expect(diff.queryByRole("status")).toBeNull();
  expect(fetch.mock.calls.map(([url, options]) => [url, options.method])).toEqual([
    ["/api/v1/projects/a/changes/turn/file?key=a", "GET"],
    ["/api/v1/projects/a/changes/turn/file?key=a", "GET"],
  ]);
});

it("单文件按本轮口径读一次行数，显示旧路径、新路径和任务名称，隐藏来源标识", async () => {
  vi.stubGlobal("fetch", async () => Response.json({ patch: "" }));
  render(<ChangeSummary run={{ ...run, channel_name: "讨论", task_title: "保留原样",
    revision: "v1", base_commit: "initial", files: [run.files[1]] }} />);
  fireEvent.click(screen.getByRole("button", { name: /1 个文件有变更/ }));
  const dialog = within(await screen.findByRole("dialog", { name: "本次变更" }));
  expect(await dialog.findByText("此文件没有可显示的文本差异。")).toBeVisible();
  const row = dialog.getByRole("button", { name: /old.txt.*new.txt/ });
  expect(row).toHaveAttribute("aria-pressed", "true");
  expect(row).not.toHaveTextContent("+0");
  expect(row).toHaveAccessibleDescription(/\+0\s*−0/);
  expect(dialog.getByRole("heading", { level: 2 })).toHaveTextContent(/\+0\s*−0/);
  expect(dialog.getByRole("region", { name: "文件差异" })).toHaveTextContent("old.txt → new.txt");
  expect(dialog.getByText(/#讨论 保留原样/)).toBeVisible();
  expect(dialog.queryByRole("button", { name: "定位触发消息" })).toBeNull();
  expect(dialog.queryByText(/查看来源标识|执行尝试|差异版本|起始提交|触发消息|成员回复/)).toBeNull();
  expect(dialog.queryByText(/^(?:author|turn|attempt|v1|original|initial|task|r)$/)).toBeNull();
});

it("名称缺失时显示可辨识的文件名和操作，内部标识只用于定位原消息", async () => {
  vi.stubGlobal("fetch", async () => Response.json({ patch: "" }));
  const locate = vi.fn();
  const unnamed = { ...run, project_id: "private-project", channel_id: "private-channel",
    member_name: "", member_id: "private-member", task_id: "private-task", trigger_message_id: "private-trigger",
    files: [{ ...run.files[0], tree_id: "private-tree", repository_id: "private-repo", attribution: "isolated" as const }] };
  render(<ChangeSummary run={unnamed} onLocate={locate} />);
  fireEvent.click(screen.getByRole("button", { name: /1 个文件有变更/ }));
  const root = await screen.findByRole("dialog", { name: "本次变更" });
  const dialog = within(root);
  expect(await dialog.findByText("此文件没有可显示的文本差异。")).toBeVisible();
  expect(root).not.toHaveTextContent("private-");
  expect(dialog.getByRole("button", { name: /note.txt/ })).not.toHaveAccessibleName(/private-/);
  fireEvent.click(dialog.getByRole("button", { name: "定位触发消息" }));
  expect(locate).toHaveBeenCalledExactlyOnceWith("private-trigger");
});

it("部分冲突只汇总原目录已变更的文件和行数", async () => {
  vi.stubGlobal("fetch", async () => Response.json({ patch: "" }));
  render(<ChangeSummary run={{ ...run, source: "native", attribution: "conflict", files: [
    { ...run.files[0], attribution: "isolated" },
    { ...run.files[1], attribution: "conflict", additions: 5, deletions: 3 }
  ] }} />);
  const summary = screen.getByRole("button", { name: /1 个文件有冲突/ });
  expect(summary).toHaveTextContent("1 个文件有变更");
  expect(summary).toHaveTextContent("冲突文件未写入原目录");
  expect(summary).toHaveTextContent(/\+2\s*−1/);
  fireEvent.click(summary);
  const dialog = within(await screen.findByRole("dialog", { name: "本次变更" }));
  expect(dialog.getByRole("heading", { level: 2 })).toHaveTextContent(/\+2\s*−1/);
  expect(dialog.getByRole("button", { name: /new.txt.*副本.*有冲突/ })).toHaveTextContent(/\+5\s*−3/);
});

it("单独核实的文件显示成员，冲突和观察记录按文件区分", async () => {
  const isolated: RunChanges = { ...run, source: "native", attribution: "isolated",
    files: [{ ...run.files[0], attribution: "isolated" }] };
  const view = render(<ChangeSummary run={isolated} />);
  const summary = screen.getByRole("button", { name: /1 个文件有变更/ });
  expect(summary).toHaveTextContent("小白的改动");
  expect(summary).not.toHaveTextContent("归属不确定");
  vi.stubGlobal("fetch", async () => Response.json({ patch: "" }));
  view.rerender(<ChangeSummary run={{ ...isolated, attribution: "conflict",
    files: [...isolated.files, { ...run.files[1], attribution: "conflict" }, run.files[2]] }} />);
  expect(summary).toHaveTextContent("有冲突");
  expect(summary).toHaveTextContent("部分文件归属不确定");
  expect(summary).not.toHaveTextContent("小白的改动");
  fireEvent.click(summary);
  const dialog = within(await screen.findByRole("dialog", { name: "本次变更" }));
  const diff = () => dialog.getByRole("region", { name: "文件差异" });
  expect(dialog.getByRole("button", { name: /note.txt.*本轮改动/ })).toBeVisible();
  expect(diff()).toHaveTextContent("小白本轮的独立副本");
  expect(diff()).not.toHaveTextContent("你或其他程序");
  fireEvent.click(dialog.getByRole("button", { name: /new.txt.*有冲突/ }));
  expect(diff()).toHaveTextContent("未写入原目录");
  fireEvent.click(dialog.getByRole("button", { name: /pic.png.*归属不确定/ }));
  expect(diff()).toHaveTextContent("你或其他程序");
});

it("原目录下同名文件按目录切换，归档后立即清除整轮", async () => {
  const directories = ["目录 1", "目录 2"];
  const observed: RunChanges = {
    ...run, source: "native", attribution: "observed",
    files: directories.map((name, index) => ({
      key: String(index), type: "modify", path: name + "/note.txt", additions: 1, deletions: 0
    }))
  };
  let revoked = false;
  vi.stubGlobal("fetch", async (source: string) => {
    const url = new URL(source, "http://localhost");
    if (url.pathname.endsWith("/messages")) return Response.json({ items: [reply] });
    if (url.pathname.endsWith("/changes")) return Response.json({ items: revoked ? [] : [observed] });
    if (url.pathname.endsWith("/file")) {
      const key = url.searchParams.get("key");
      const path = observed.files[Number(key)].path;
      return Response.json({ patch: `diff --git a/${path} b/${path}\n--- a/${path}\n+++ b/${path}\n@@ -1 +1,2 @@\n 原内容\n+保留内容 ${key}\n` });
    }
    return Response.json({ items: [] });
  });
  const view = render(chat());
  fireEvent.click(await screen.findByRole("button", { name: /变更文件.*2/ }));
  fireEvent.click(screen.getByRole("button", { name: /目录 1\/note\.txt/ }));
  const dialog = await screen.findByRole("dialog", { name: "本次变更" });
  expect(await within(dialog).findByText("保留内容 0")).toBeVisible();
  fireEvent.click(within(dialog).getByRole("button", { name: /目录 2\/note.txt/ }));
  expect(await within(dialog).findByText("保留内容 1")).toBeVisible();
  expect(dialog).not.toHaveTextContent("保留内容 0");
  revoked = true;
  view.rerender(chat(1));
  expect(screen.queryByRole("dialog")).toBeNull();
  expect(screen.queryByRole("button", { name: /变更文件/ })).toBeNull();
});

it("查看同一条成员消息的变更后，保留对原问题的答复草稿", async () => {
  const question: Decision = {
    ...scope, id: "ask", version: 2, status: "open", relay: "origin_channel", kind: "decision",
    source_message_id: reply.id, author_member_id: run.member_id, owner_member_id: run.member_id,
    created_at: reply.created_at, question: { text: "还要导出吗？" }
  };
  const writes: { path: string; body: unknown }[] = [];
  vi.stubGlobal("fetch", async (source: string, init: RequestInit) => {
    const { pathname } = new URL(source, "http://localhost");
    if (init.method === "POST") {
      writes.push({ path: pathname, body: JSON.parse(String(init.body)) });
      return Response.json({ ...question, status: "answered" });
    }
    if (pathname.endsWith("/messages")) return Response.json({ items: [{ ...reply, content: question.question.text }] });
    if (pathname.endsWith("/changes")) return Response.json({ items: [run] });
    return Response.json({ patch: "" });
  });
  render(chat(0, question));
  const summary = await screen.findByRole("button", { name: /变更文件/ });
  fireEvent.click(screen.getByRole("button", { name: "回复" }));
  const input = screen.getByRole("textbox", { name: "消息" });
  fireEvent.change(input, { target: { value: "保留原格式" } });
  fireEvent.click(summary);
  fireEvent.click(screen.getByRole("button", { name: /note\.txt/ }));
  fireEvent.click(await screen.findByRole("button", { name: "关闭变更" }));
  expect(input).toHaveValue("保留原格式");
  fireEvent.click(screen.getByRole("button", { name: "发送答复" }));
  await waitFor(() => expect(input).toHaveValue(""));
  expect(writes).toEqual([{ path: "/api/v1/me/decisions/ask/answer", body: {
    version: 2, text: "保留原格式", chat_source: { ...scope, message_id: reply.id }
  } }]);
});

it("同条回复打开追踪与运行期间差异后，问题答案、中文草稿和两份附件均保留", async () => {
  const question: Decision = {
    ...scope, id: "native", version: 1, status: "open", relay: "origin_channel", kind: "decision",
    source_message_id: reply.id, author_member_id: run.member_id, owner_member_id: run.member_id,
    created_at: reply.created_at, question: { text: "是否保留原格式？", action: "native_reply", items: [
      { id: "format", kind: "yes_no", text: "是否保留原格式？", options: [{ id: "yes", label: "是" }, { id: "no", label: "否" }] },
    ] },
  };
  const observed: RunChanges = {
    ...run, source: "native", attribution: "observed",
    files: [run.files[0], run.files[1]],
  };
  const path = "/api/v1/projects/a/channels/c";
  const attachments = ["列名.csv", "表头.csv"].map((name, i) => ({
    id: "f" + i, markdown: `[${name}](${path}/attachments/f${i}/content)`,
  }));
  localStorage.setItem("aw:v1:draft:" + path, JSON.stringify({ content: "后续问题", recipients: [], attachments }));
  vi.stubGlobal("fetch", async (source: string) => {
    const { pathname } = new URL(source, "http://localhost");
    if (pathname.endsWith("/messages")) return Response.json({ items: [{
      ...reply, content: question.question.text, reply_steps: { turn_id: run.run_id, count: 1, state: "succeeded" },
    }] });
    if (pathname.endsWith("/agent-runs/turn")) return Response.json({
      ...scope, id: run.run_id, member_id: reply.sender_id, state: "succeeded", reply_message_id: reply.id,
      receipt: { tools: [{ index: 1, kind: "edit", name: "调整格式", summary: "表头.csv", state: "succeeded" }] },
    });
    if (pathname.endsWith("/changes")) return Response.json({ items: [observed] });
    return Response.json({ patch: "" });
  });
  await act(async () => { render(chat(0, question)); });
  const summary = await screen.findByRole("button", { name: /变更文件.*2/ });
  const row = within(screen.getByRole("article"));
  expect(row.getByRole("button", { name: /变更文件.*2/ })).toBe(summary);
  const card = row.getByRole("form", { name: question.question.text });
  fireEvent.click(within(card).getByRole("radio", { name: "是" }));
  fireEvent.change(within(card).getByRole("textbox"), { target: { value: "保留中文表头" } });
  const trace = await row.findByRole("button", { name: /查看追踪.*1 个步骤/ });
  await act(async () => { fireEvent.click(trace); });
  await act(() => vi.dynamicImportSettled());
  fireEvent.click(await screen.findByRole("button", { name: "关闭追踪" }));
  fireEvent.click(summary);
  fireEvent.click(row.getByRole("button", { name: /note\.txt/ }));
  await act(() => vi.dynamicImportSettled());
  const dialog = within(await screen.findByRole("dialog", { name: "本次变更" }));
  expect(dialog.getByText(/运行前原目录已有改动/)).toBeVisible();
  fireEvent.click(dialog.getByRole("button", { name: /new.txt.*归属不确定/ }));
  expect(dialog.getByText(/可能包含同时进行的其他改动/)).toBeVisible();
  fireEvent.click(dialog.getByRole("button", { name: "关闭变更" }));
  expect(row.queryByText("调整格式")).toBeNull();
  expect(screen.getByRole("textbox", { name: "消息" })).toHaveValue("后续问题");
  expect(screen.getByRole("button", { name: "移除附件 列名.csv" })).toBeEnabled();
  expect(screen.getByRole("button", { name: "移除附件 表头.csv" })).toBeEnabled();
  expect(screen.getByRole("radio", { name: "是" })).toBeChecked();
  expect(screen.getByRole("textbox", { name: "自定义或补充" })).toHaveValue("保留中文表头");
  expect(screen.getByRole("button", { name: "确认答复" })).toBeEnabled();
});
