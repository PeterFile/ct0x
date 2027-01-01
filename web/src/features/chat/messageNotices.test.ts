import { expect, it } from "vitest";
import type { Message, Task } from "../../api/types";
import { setLocale } from "../../i18n";
import { messageNotice } from "./messageNotices";

const scope = { project_id: "p", channel_id: "c", created_at: "2026-12-01T12:00:00Z" };
const platform: Message = { ...scope, id: "notice", source_kind: "platform", sender_id: "platform", sequence: 1, content: "" };
const task: Task = { ...scope, id: "t", title: "核实样本", assignee_member_id: "a", revision: 1, status: "completed" };
const report: Message = { ...platform, task_id: "t", sender_id: "a", source_kind: "member" };

it("私聊的公开资料变更通知随语言切换，原话和继承记录不改写", async () => {
  const item = { ...platform, channel_id: "", direct_chat_id: "chat", reply_to_message_id: "origin",
    content: "私聊未启动，Bot 的公开资料已变化" };
  expect(messageNotice(item)?.text).toBe(item.content);
  try {
    await setLocale("en-US", false);
    expect(messageNotice(item)?.text).toBe("This turn didn’t start because a Bot’s public profile changed.");
    expect(messageNotice({ ...item, source_kind: "local_user_chat" })).toBeUndefined();
    expect(messageNotice({ ...item, inherited_author: "原会话" })).toBeUndefined();
    expect(messageNotice({ ...item, reply_to_message_id: undefined })).toBeUndefined();
    expect(messageNotice({ ...item, content: item.content + "，原文补充" })).toBeUndefined();
  } finally {
    await setLocale("zh-CN", false);
  }
});

it.each([
  ["本次请求的运行轮数已达上限", "查看次数"], ["本次请求的累计运行时长已达上限", "查看次数"],
  ["定向唤醒次数已达上限", "限制详情"], ["这两位成员的互派次数已达上限", "限制详情"],
  ["讨论接力已达上限", "限制详情"], ["委派深度已达上限", "限制详情"],
])("运行限制只展示触发原因与已知次数 %s", (reason, label) => {
  const content = reason + "，已停止安排新的活动。已有 11 次运行结束，已安排 0 次定向唤醒。可查看已有结果，再决定是否继续。";
  const item = { ...platform, content, reply_to_message_id: "origin" };
  expect(messageNotice(item)).toEqual({ text: reason.replace("运行时长", "运行时间") + "，已停止安排新活动。", limit: label, counts: "已结束 11 次运行 已安排 0 次定向唤醒" });
  expect(messageNotice({ ...item, content: content + "另有说明" })).toBeUndefined();
  expect(messageNotice({ ...item, reply_to_message_id: undefined })).toBeUndefined();
  expect(messageNotice({ ...item, source_kind: "local_user_chat" })).toBeUndefined();
});

it("恢复、分工、等待交接只在对应平台事件中改写，普通消息、任务约束原指令和补充保留", () => {
  const item = { ...platform, task_id: "t", subarea_id: "t", content: "已恢复，请按子区中的补充说明继续工作" };
  expect(messageNotice(item)?.text).toBe("任务已恢复");
  expect(messageNotice({ ...item, content: "成员已退出，任务等待交接" })?.text).toBe("负责人已退出，任务等待交接。");
  expect(messageNotice({ ...item, content: "分工未能启动，请负责人接手或重新安排：保留\n原文" })?.text).toBe("分工未启动，负责人可接手或重新安排。\n保留\n原文");
  expect(messageNotice({ ...item, subarea_id: "other" })).toBeUndefined();
  expect(messageNotice({ ...item, source_kind: "member" })).toBeUndefined();
  expect(messageNotice({ ...item, source_kind: "local_user_chat" })).toBeUndefined();
  expect(messageNotice({ ...item, content: "任务约束已更新，请按最新要求继续工作" })).toBeUndefined();
  expect(messageNotice({ ...item, source_kind: "local_user_policy", content: "开始执行任务：核实样本" }, task)?.text).toBe("请求开始执行「核实样本」");
});

it("任务入口缺资料保留当时的题名，未确认交付只对确定的子区提供跳转", () => {
  expect(messageNotice({ ...platform, task_id: "t", subarea_entry: true, content: "已安排任务：旧标题" })?.text).toBe("已安排任务「旧标题」");
  const gap = { ...platform, task_id: "t", content: "整体交付仍未确认，任务保持开放。请在子区查看缺口并继续处理。" };
  expect(messageNotice(gap)?.area).toBeUndefined();
  expect(messageNotice(gap, { ...task, channel_id: "other" })?.area).toBeUndefined();
  expect(messageNotice(gap, task)).toEqual({ text: "整体交付未确认，任务仍开放。", area: "查看子区" });
});

it("有依据的简报保留结果和截短标记，阶段性结果不成为整体验收结论", () => {
  const item = { ...report, content: "负责人已完成本轮执行（核实样本）：…周末 18 份（完整报告见子区）" };
  expect(messageNotice(item, task)).toEqual({ text: "核实样本 本轮已完成。…周末 18 份", area: "查看子区全文" });
  expect(messageNotice({ ...report, content: "负责人已完成本轮执行（核实样本）。[附件](doc)" }, task)?.text).toBe("核实样本 本轮已完成。[附件](doc)");
  expect(messageNotice({ ...report, content: "负责人已完成本轮执行，未提供结果摘要。" }, task)?.text).toBe("本轮已完成，未提供结果摘要。");
  expect(messageNotice({ ...report, content: "部分完成，请在子区查看交付情况。" }, { ...task, status: "partial" })?.text).toBe("部分完成");
  expect(messageNotice({ ...report, content: "受阻，请在子区查看交付情况。" }, { ...task, status: "blocked" })?.text).toBe("受阻");
  for (const edited of [{ subarea_id: "t" }, { sender_id: "other" }, { task_id: "x" }, { reply_to_message_id: "r" }, { project_id: "elsewhere" }]) {
    expect(messageNotice({ ...item, ...edited }, task)).toBeUndefined();
  }
  expect(messageNotice(item, { ...task, title: "不同的名称" })).toBeUndefined();
  expect(messageNotice(item, { ...task, status: "running" })).toBeUndefined();
});

it("只认服务端按字节截出的完整标题，句号、括号和截断标记各归原处", () => {
  const title = " 核实  \t 记录）。" + "语".repeat(7) + "词语";
  const excerpt = "核实 记录）。" + "语".repeat(7) + "…";
  const end = "（完整报告见子区）";
  const notice = (name: string, text: string) =>
    messageNotice({ ...report, content: `负责人已完成本轮执行（${name}）${text}` }, { ...task, title });
  expect(notice(excerpt, "。正文")).toEqual({ text: excerpt + " 本轮已完成。正文" });
  expect(notice(excerpt, "。末句。" + end)).toEqual({ text: excerpt + " 本轮已完成。末句。", area: "查看子区全文" });
  expect(notice(excerpt, "。" + end)).toEqual({ text: excerpt + " 本轮已完成。", area: "查看子区全文" });
  expect(notice("核…", "。正文")).toBeUndefined();
  expect(notice(excerpt, "：…正文")).toBeUndefined();
  expect(notice(excerpt, "。正文\n其他原话")).toBeUndefined();
});
