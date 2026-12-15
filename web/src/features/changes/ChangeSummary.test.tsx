import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import type { Decision, Message, RunChanges } from "../../api/types";
import { stubDialogMethods } from "../../test/dialog";
import { Chat } from "../chat/Chat";
import { ChangeSummary } from "./ChangeSummary";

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

function chat(grantRevision = 0, question?: Decision) {
  return <Chat path="/api/v1/projects/a/channels/c" messageRevision={0} changes={{ ...scope, grantRevision }} visible
    decisionsByMessage={question && new Map([[question.source_message_id, question]])}
    members={[]} uploads={[]} onUpload={vi.fn()} onRemoveUpload={vi.fn()} onRetryUpload={vi.fn()}
    onDecision={vi.fn()} onAnswer={vi.fn()} onOpenTask={vi.fn()} onSent={vi.fn()} />;
}

afterEach(() => {
  vi.unstubAllGlobals();
  localStorage.clear();
});

it("只在同频道同成员的正式回复下显示本轮，按需读文件，撤权后关闭差异", async () => {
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
  const trigger = await screen.findByRole("button", { name: /3 个文件有变更/ });
  expect(trigger.closest("article")).toHaveTextContent(reply.content);
  expect(trigger).toHaveTextContent("+2");
  expect(trigger).toHaveTextContent("−1");
  expect(screen.getAllByRole("button", { name: /文件有变更/ })).toHaveLength(1);
  const queries = calls.filter(url => url.pathname.endsWith("/changes"));
  expect(queries).toHaveLength(1);
  expect(queries[0].searchParams.get("message_ids")).toBe("r,other");
  expect(queries[0].searchParams.get("channel_id")).toBe("c");
  expect(calls.some(url => url.pathname.endsWith("/file"))).toBe(false);
  fireEvent.click(trigger);
  const dialog = await screen.findByRole("dialog", { name: "本次变更" });
  expect(dialog).toHaveTextContent("小白");
  expect(dialog).toHaveTextContent("已合入 fix");
  expect(dialog).toHaveTextContent("原目录已有改动");
  expect(dialog).toHaveTextContent("old.txt");
  expect(await within(dialog).findByText("after")).toBeVisible();
  expect(calls.at(-1)?.search).toBe("?key=a");
  fireEvent.click(within(dialog).getByText("pic.png"));
  expect(await within(dialog).findByText(/二进制文件/)).toBeVisible();
  expect(calls.filter(url => url.pathname.endsWith("/file"))).toHaveLength(1);
  revoked = true;
  view.rerender(chat(1));
  await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
  expect(screen.queryByRole("button", { name: /文件有变更/ })).toBeNull();
});

it("区分本轮差异和续办工作树的合入去向，待核对时不报成功", async () => {
  const pending = { ...run, application: undefined, branch: undefined,
    continuation: { attempt_id: "continued", application: "confirmed" as const, branch: "work/result" } };
  const view = render(<ChangeSummary run={pending} />);
  const summary = screen.getByRole("button", { name: /3 个文件有变更/ });
  expect(summary).toHaveTextContent("续办工作树合入待核对");
  expect(summary).not.toHaveTextContent("已合入");
  const applied = { ...pending, continuation: { ...pending.continuation, application: "applied" as const } };
  view.rerender(<ChangeSummary run={applied} />);
  expect(summary).toHaveTextContent("本轮未直接合入");
  expect(summary).toHaveTextContent("续办工作树已合入 work/result");
  vi.stubGlobal("fetch", async () => Response.json({ patch: "首轮差异" }));
  fireEvent.click(summary);
  const dialog = await screen.findByRole("dialog", { name: "本次变更" });
  expect(dialog).toHaveTextContent("续办时可能已修改或删除本轮内容");
  expect(dialog).toHaveTextContent("续办尝试continued");
  expect(dialog).toHaveTextContent("执行尝试attempt");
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
  expect(screen.queryByText(/文件有变更/)).toBeNull();
});

it("原目录观察不声称全部归属成员，超限部分不冒充零行，保留来源", async () => {
  const onLocate = vi.fn();
  vi.stubGlobal("fetch", async () => Response.json({ partial: true, patch: "未完整保存的内容" }));
  render(<ChangeSummary run={{ ...run, source: "native", attribution: "observed", run_state: "failed", partial: true,
    files: [{ ...run.files[0], additions: 0, deletions: 0, partial: true }] }} onLocate={onLocate} />);
  const toggle = screen.getByRole("button", { name: /文件有变更/ });
  expect(toggle).not.toHaveTextContent("+0");
  fireEvent.click(toggle);
  const dialog = await screen.findByRole("dialog");
  expect(dialog).toHaveTextContent("运行期间观察到 · 运行失败");
  expect(dialog).toHaveTextContent("可能包含同时进行的其他改动");
  expect(dialog).not.toHaveTextContent("合入");
  expect(dialog).toHaveTextContent("记录不完整");
  expect(await screen.findByText("未完整保存的内容")).toBeVisible();
  fireEvent.click(within(dialog).getByRole("button", { name: "定位来源消息" }));
  expect(onLocate).toHaveBeenCalledWith("original");
});

it("原目录下同名文件按目录切换，任一授权撤销后立即清除整轮", async () => {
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
  fireEvent.click(await screen.findByRole("button", { name: /2 个文件有变更.*运行期间观察到/ }));
  const dialog = await screen.findByRole("dialog", { name: "本次变更" });
  expect(await within(dialog).findByText("保留内容 0")).toBeVisible();
  fireEvent.click(within(dialog).getByRole("button", { name: /目录 2\/note.txt/ }));
  expect(await within(dialog).findByText("保留内容 1")).toBeVisible();
  expect(dialog).not.toHaveTextContent("保留内容 0");
  revoked = true;
  view.rerender(chat(1));
  expect(screen.queryByRole("dialog")).toBeNull();
  expect(screen.queryByRole("button", { name: /文件有变更/ })).toBeNull();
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
  const summary = await screen.findByRole("button", { name: /文件有变更/ });
  fireEvent.click(screen.getByRole("button", { name: "回复" }));
  const input = screen.getByRole("textbox", { name: "消息" });
  fireEvent.change(input, { target: { value: "保留原格式" } });
  fireEvent.click(summary);
  fireEvent.click(await screen.findByRole("button", { name: "关闭变更" }));
  expect(input).toHaveValue("保留原格式");
  fireEvent.click(screen.getByRole("button", { name: "发送答复" }));
  await waitFor(() => expect(input).toHaveValue(""));
  expect(writes).toEqual([{ path: "/api/v1/me/decisions/ask/answer", body: {
    version: 2, text: "保留原格式", chat_source: { ...scope, message_id: reply.id }
  } }]);
});

it("混合来源分别统计，选中文件后仅提示对应的归属和上下文", async () => {
  const mixed: RunChanges = {
    ...run, source: "native", attribution: "observed", run_state: "failed",
    files: [
      { ...run.files[0], attribution: "confirmed", interleaved: true, deletions: 0 },
      { key: "b", path: "other.txt", type: "modify", additions: 3, deletions: 1 },
    ],
  };
  const header = "diff --git a/note.txt b/note.txt\n--- a/note.txt\n+++ b/note.txt\n";
  vi.stubGlobal("fetch", async (source: string) => Response.json({
    patch: source.endsWith("key=a") ?
      header + "@@ -1 +1,2 @@\n 用户草稿\n+第一段内容\n" +
      header + "@@ -3 +3,2 @@\n 用户续改\n+第二段内容\n" : "",
  }));
  render(<ChangeSummary run={mixed} />);
  const button = screen.getByRole("button", { name: /2 个文件有变更/ });
  expect(button).toHaveAccessibleName(/成员写入 1 个.*\+2.*−0.*仅观察到 1 个.*\+3.*−1.*运行失败/);
  expect(button).not.toHaveTextContent("+5");
  fireEvent.click(button);
  const dialog = await screen.findByRole("dialog");
  const diff = within(dialog).getByRole("region", { name: "文件差异" });
  expect(await within(diff).findByText("第二段内容")).toBeVisible();
  expect(within(diff).getByText("第一段内容")).toBeVisible();
  expect(within(diff).getAllByRole("heading", { level: 4 }).map(h => h.textContent)).toEqual(["第 1 段写入", "第 2 段写入"]);
  expect(diff).toHaveTextContent("仅统计成员");
  expect(diff).toHaveTextContent("运行前原目录已有改动");
  expect(diff).toHaveTextContent("两次写入之间另有改动");
  expect(diff).not.toHaveTextContent("可能包含");
  fireEvent.click(within(dialog).getByRole("button", { name: /other.txt.*仅观察到/ }));
  const other = within(dialog).getByRole("region", { name: "文件差异" });
  expect(await within(other).findByText(/没有可显示的文本差异/)).toBeVisible();
  expect(other).toHaveTextContent("可能包含同时进行的其他改动");
  expect(other).toHaveTextContent("无法确认");
  expect(other).not.toHaveTextContent("仅统计成员");
  expect(other).not.toHaveTextContent("两次写入");
});

it("同轮原目录写入不套用工作树合入状态或草稿说明", async () => {
  vi.stubGlobal("fetch", async () => Response.json({ patch: "" }));
  render(<ChangeSummary run={{ ...run, files: [
    run.files[0], { ...run.files[0], path: "目录 2/note.txt", key: "b", attribution: "confirmed" },
  ] }} />);
  const summary = screen.getByRole("button", { name: /2 个文件有变更/ });
  expect(summary).toHaveAccessibleName(/工作树 1 个.*成员写入 1 个.*工作树已合入 fix/);
  fireEvent.click(summary);
  const dialog = await screen.findByRole("dialog");
  expect(dialog).toHaveTextContent("差异仅显示本次工作树变更");
  fireEvent.click(within(dialog).getByRole("button", { name: /目录 2.*成员写入/ }));
  expect(await within(dialog).findByText(/仅统计成员/)).toBeVisible();
  expect(dialog).not.toHaveTextContent("差异仅显示本次工作树变更");
});

it("本轮已确认写入时只标出成员实际变更，单份不完整补丁仍按原文显示", async () => {
  vi.stubGlobal("fetch", async () => Response.json({ partial: true, patch: "未完成的补丁" }));
  render(<ChangeSummary run={{ ...run, source: "workspace", attribution: "confirmed",
    files: [{ ...run.files[0], interleaved: true, partial: true }] }} />);
  fireEvent.click(screen.getByRole("button", { name: /原目录 · 成员写入/ }));
  const dialog = await screen.findByRole("dialog");
  expect(await within(dialog).findByText("未完成的补丁")).toBeVisible();
  expect(dialog).not.toHaveTextContent("工作树");
  expect(dialog).not.toHaveTextContent("仅观察到");
  expect(dialog).toHaveTextContent("差异记录不完整");
  expect(dialog).not.toHaveTextContent("第 1 段写入");
});

it("同条回复展开步骤与混合来源差异后，问题答案、中文草稿和两份附件均保留", async () => {
  const question: Decision = {
    ...scope, id: "native", version: 1, status: "open", relay: "origin_channel", kind: "decision",
    source_message_id: reply.id, author_member_id: run.member_id, owner_member_id: run.member_id,
    created_at: reply.created_at, question: { text: "是否保留原格式？", action: "native_reply", items: [
      { id: "format", kind: "yes_no", text: "是否保留原格式？", options: [{ id: "yes", label: "是" }, { id: "no", label: "否" }] },
    ] },
  };
  const mixed: RunChanges = {
    ...run, source: "native", attribution: "observed",
    files: [{ ...run.files[0], attribution: "confirmed" }, run.files[1]],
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
    if (pathname.endsWith("/changes")) return Response.json({ items: [mixed] });
    return Response.json({ patch: "" });
  });
  render(chat(0, question));
  const summary = await screen.findByRole("button", { name: /文件有变更/ });
  const row = within(screen.getByRole("article"));
  expect(row.getByRole("button", { name: /成员写入 1 个.*仅观察到 1 个/ })).toBe(summary);
  const card = row.getByRole("form", { name: question.question.text });
  fireEvent.click(within(card).getByRole("radio", { name: "是" }));
  fireEvent.change(within(card).getByRole("textbox"), { target: { value: "保留中文表头" } });
  fireEvent.click(row.getByText("已完成 1 个步骤"));
  fireEvent.click(await row.findByRole("button", { name: "查看追踪" }));
  fireEvent.click(await screen.findByRole("button", { name: "关闭追踪" }));
  fireEvent.click(summary);
  const dialog = within(await screen.findByRole("dialog", { name: "本次变更" }));
  expect(dialog.getByText(/仅统计成员/)).toBeVisible();
  fireEvent.click(dialog.getByRole("button", { name: /new.txt.*仅观察到/ }));
  expect(dialog.getByText(/可能包含同时进行的其他改动/)).toBeVisible();
  fireEvent.click(dialog.getByRole("button", { name: "关闭变更" }));
  expect(row.getByText("调整格式")).toBeVisible();
  expect(screen.getByRole("textbox", { name: "消息" })).toHaveValue("后续问题");
  expect(screen.getAllByRole("button", { name: "移除附件" })).toHaveLength(2);
  expect(screen.getByRole("radio", { name: "是" })).toBeChecked();
  expect(screen.getByRole("textbox", { name: "自定义或补充" })).toHaveValue("保留中文表头");
  expect(screen.getByRole("button", { name: "提交答复" })).toBeEnabled();
});
