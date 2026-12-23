import { fireEvent, render, screen } from "@testing-library/react";
import { expect, it } from "vitest";
import type { FileChange, Message, RunChanges } from "../../api/types";
import { writeReceipt } from "./WriteReceipt";

const scope = { project_id: "p", channel_id: "c", created_at: "2026-12-20T03:05:00Z" };
const start = "以下改动有冲突或需要核对，未写入项目。\n";
const end = "\n工作台数据目录下的 parallel/r1 保留了本轮文件，work 是我的版本，recovery 是基线和写入记录。";
const source: Message = { ...scope, id: "answer", sequence: 2, sender_id: "m", source_kind: "member", content: "" };
const original: FileChange = { key: "a", type: "modify", path: "笔记/访谈.md", additions: 2, deletions: 1, attribution: "conflict" };
const added: FileChange = { ...original, key: "b", path: '影像/一、二"三".txt', attribution: "isolated" };
const run: RunChanges = { ...scope, run_id: "r1", member_id: "m", member_name: "成员", trigger_message_id: "first",
  reply_message_id: "answer", run_state: "succeeded", source: "native", attempt_id: "", task_id: "", files: [original] };
const problem = '"笔记/访谈.md" 当前版本与本轮修改冲突，无法安全合并';
const done = "已写入 " + JSON.stringify(added.path);

it("更正时已写入和冲突各列一次，恢复位置和原始回执可以独立核对", () => {
  const content = "更正上一条消息中的写入结果。" + start + problem + "\n" + done + end;
  render(writeReceipt({ ...source, reply_to_message_id: "earlier", quoted_source_kind: "member", content },
    [{ ...run, files: [original, added] }]));
  expect(screen.getByText("更正上一条消息的写入结果")).toBeVisible();
  expect(screen.getByText("未写入，需核对")).toBeVisible();
  expect(screen.getByText("部分文件已写入")).toBeVisible();
  expect(screen.getByText('"笔记/访谈.md"')).toBeVisible();
  expect(screen.getByText(JSON.stringify(added.path))).toBeVisible();
  expect(screen.getByText("parallel/r1")).not.toBeVisible();
  const action = screen.getByText(/恢复位置/);
  fireEvent.click(action);
  expect(screen.getByText("parallel/r1")).toBeVisible();
  expect(screen.getByText("work").parentElement).toHaveTextContent("成员版本");
  expect(screen.getByText("recovery").parentElement).toHaveTextContent("基线和写入记录");
  fireEvent.click(action);
  fireEvent.click(screen.getByText("原始回执"));
  expect(screen.getByText("原始回执").nextElementSibling?.textContent).toBe(content);
  expect(screen.getByText("parallel/r1")).not.toBeVisible();
});

it.each([
  ["原有未提交、暂存或未跟踪的文件受到保护", "原有未提交、暂存或未跟踪的文件受到保护"],
  ["删除或移动的去向未核实", "删除或移动的去向未核实"],
  ["无法核实基线、成员版本或移动目标", "无法核实基线、成员版本或移动目标"],
  ["同一要求已有这份文件的写入记录，缺少完成回执，已保留当前版本", "已有写入记录，缺完成回执，已保留当前版本。"],
  ["陈晨已在本轮先写入这个文件，保留两个版本供核对", "陈晨先写入，已保留两个版本。"],
  ["我和林青的修改重叠，已保留两个版本", "我和林青的修改重叠，已保留两个版本"],
  ["项目中已有同名文件，保留两个版本", "项目中已有同名文件，保留两个版本"],
  ["我和小周新建了同名文件，已保留两个版本", "我和小周新建了同名文件，已保留两个版本"],
])("只解释本文件的原始证据 %s", (reason, expected) => {
  render(writeReceipt({ ...source, content: start + '"笔记/访谈.md" ' + reason + end }, [run]));
  expect(screen.getByRole("listitem")).toHaveTextContent(expected);
  expect(screen.queryByText("部分文件已写入")).toBeNull();
});

it("只有关联的扫描说明可单独显示，不能从空变更推断一致", () => {
  const content = start + "副本中存在无法核实的路径，已保留原文件" + end;
  expect(writeReceipt({ ...source, content })).toBeUndefined();
  render(writeReceipt({ ...source, content, reply_steps: { turn_id: "r1", state: "succeeded", count: 1 } }));
  expect(screen.getByText("部分路径无法核实，已保留原文件。")).toBeVisible();
  expect(screen.queryByRole("list")).toBeNull();
  expect(writeReceipt({ ...source, content: "项目中已有相同结果，本轮没有重复写入。" }, [run])).toBeUndefined();
});

it("按服务端字节上限保留已写入清单的截断位置，展开不推算未返回的字符", () => {
  const file = { ...added, path: "目".repeat(1600) + ".txt" };
  const list = '"' + "目".repeat(1365) + "…";
  render(writeReceipt({ ...source, content: "已写入 " + list }, [{ ...run, files: [file] }]));
  expect(screen.getByText(list)).not.toBeVisible();
  fireEvent.click(screen.getByText("展开已写入文件 · 清单已截断"));
  expect(screen.getByText(list)).toBeVisible();
  expect(screen.queryByText(/\.txt/)).toBeNull();
});

it("问题和已写入文件并存时在清单之前提示保留结果和写入清单截断", () => {
  const file = { ...added, path: "稿".repeat(1600) + ".md" };
  const list = '"' + "稿".repeat(1365) + "…";
  render(writeReceipt({ ...source, content: start + problem + "\n已写入 " + list + end }, [{ ...run, files: [original, file] }]));
  expect(screen.getByText("部分文件已写入 · 写入清单已截断")).toBeVisible();
  expect(screen.queryByText("问题清单已截断")).toBeNull();
  expect(screen.getByText(/恢复位置/).compareDocumentPosition(screen.getByRole("list")) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
  expect(screen.getByText(list)).not.toBeVisible();
  expect(screen.getByText("原始回执")).toBeVisible();
});

it("消息、执行、归属、路径或原文不符时保留普通消息，不自动生成写入结论", () => {
  const message = { ...source, content: start + problem + end };
  for (const other of [{ ...run, reply_message_id: "other" }, { ...run, member_id: "other" }, { ...run, run_id: "other" },
    { ...run, channel_id: "other" }, { ...run, task_id: "other" }, { ...run, project_id: "other" }, { ...run, files: [added] },
    { ...run, files: [{ ...original, attribution: "observed" as const }] }, { ...run, source: "worktree" as const }]) {
    expect(writeReceipt(message, [other])).toBeUndefined();
  }
  expect(writeReceipt(message, [run, run])).toBeUndefined();
  expect(writeReceipt({ ...message, source_kind: "local_user_chat" }, [run])).toBeUndefined();
  expect(writeReceipt({ ...message, content: start + problem }, [run])).toBeUndefined();
  expect(writeReceipt({ ...message, content: "更正上一条消息中的写入结果。" + message.content }, [run])).toBeUndefined();
  expect(writeReceipt({ ...message, content: done }, [run])).toBeUndefined();
  expect(writeReceipt({ ...message, content: done + "\n请核实" }, [{ ...run, files: [added] }])).toBeUndefined();
  expect(writeReceipt({ ...message, content: done }, [{ ...run, files: [added] }])).toBeDefined();
  expect(writeReceipt({ ...message, content: done }, [{ ...run, attribution: "observed", files: [added] }])).toBeUndefined();
  expect(writeReceipt(message, [{ ...run, attribution: "isolated" }])).toBeUndefined();
  expect(writeReceipt(message, [{ ...run, attribution: "conflict" }])).toBeDefined();
  expect(writeReceipt({ ...source, content: start + '"笔记/访谈.md" 仅讨论这一问题' + end }, [run])).toBeUndefined();
  expect(writeReceipt({ ...source, content: start + problem + end.replace("r1", "../r1") },
    [{ ...run, run_id: "../r1" }])).toBeUndefined();
});

it("截断的冲突清单必须符合服务端字节上限和当前文件的路径前缀", () => {
  const file = { ...original, path: "稿".repeat(5800) + ".md" };
  const excerpt = '"' + "稿".repeat(5461) + "…";
  const item = { ...run, files: [file] };
  render(writeReceipt({ ...source, content: start + excerpt + end }, [item]));
  expect(screen.getByText("问题清单已截断")).toBeVisible();
  expect(screen.getByText(excerpt)).toBeVisible();
  expect(writeReceipt({ ...source, content: start + excerpt + end }, [run])).toBeUndefined();
  expect(writeReceipt({ ...source, content: start + excerpt.replace("…", "稿…") + end }, [item])).toBeUndefined();
  expect(writeReceipt({ ...source, content: start + excerpt.replace("稿", "错") + end }, [item])).toBeUndefined();
});
