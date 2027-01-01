import { t } from "../../i18n/chat";
import type { Message, Task } from "../../api/types";
import { directRosterNotice } from "./liveStatus";

type Notice = { text: string; area?: string; result?: "partial" | "blocked"; limit?: string; counts?: string };

function announcementTitle(title: string) {
  const value = title.replace(/\p{White_Space}+/gu, " ").replace(/^ | $/gu, "");
  const encoder = new TextEncoder();
  let bytes = 0;
  let excerpt = "";
  for (const char of value) {
    bytes += encoder.encode(char).length;
    if (bytes > 42) return excerpt + "…";
    excerpt += char;
  }
  return value;
}

const limits = new Map([
  ["本次请求的运行轮数已达上限", () => t("本次请求的运行轮数已达上限")],
  ["本次请求的累计运行时长已达上限", () => t("本次请求的累计运行时间已达上限")],
  ["定向唤醒次数已达上限", () => t("定向唤醒次数已达上限")],
  ["这两位成员的互派次数已达上限", () => t("这两位成员的互派次数已达上限")],
  ["讨论接力已达上限", () => t("讨论接力已达上限")],
  ["委派深度已达上限", () => t("委派深度已达上限")],
]);

const stopped = /^(.+)，已停止安排新的活动。已有 (\d+) 次运行结束，已安排 (\d+) 次定向唤醒。可查看已有结果，再决定是否继续。$/u;

export function messageNotice(message: Message, task?: Task): Notice | undefined {
  const { content, task_id, subarea_id } = message;
  const linked = task && task.id === task_id && task.project_id === message.project_id && task.channel_id === message.channel_id;
  if (message.source_kind === "platform" && message.sender_id === "platform") {
    if (message.direct_chat_id && message.reply_to_message_id && !message.inherited_author) {
      const text = directRosterNotice(content);
      if (text) return { text };
    }
    const limit = message.reply_to_message_id && content.match(stopped);
    const reason = limit && limits.get(limit[1])?.();
    if (limit && reason) return {
      text: t("{0}，已停止安排新活动。", reason),
      limit: limit[1].startsWith("本次请求") ? t("查看次数") : t("限制详情"),
      counts: t("已结束 {0} 次运行 已安排 {1} 次定向唤醒", limit[2], limit[3]),
    };
    if (content === "没有可配置的 Agent，请在工作区设置中检查 Agent 后添加管理员。") {
      return { text: t("没有可配置的 Agent。请先在工作区设置中检查 Agent，再添加管理员。") };
    }
    if (!task_id) return;
    if (message.subarea_entry && content.startsWith("已安排任务：")) return { text: t("已安排任务「{0}」", content.slice(6)) };
    if (!subarea_id && content === "整体交付仍未确认，任务保持开放。请在子区查看缺口并继续处理。") {
      return linked ? { text: t("整体交付未确认，任务仍开放。"), area: t("查看子区") } : { text: t("整体交付未确认，任务仍开放。请在子区查看缺口。") };
    }
    if (subarea_id !== task_id) return;
    if (content === "已恢复，请按子区中的补充说明继续工作") return { text: t("任务已恢复") };
    if (content === "成员已退出，任务等待交接") return { text: t("负责人已退出，任务等待交接。") };
    const failed = "分工未能启动，请负责人接手或重新安排：";
    if (content.startsWith(failed)) return { text: t("分工未启动，负责人可接手或重新安排。\n") + content.slice(failed.length) };
    return;
  }
  if (!linked || message.reply_to_message_id) return;
  if (message.source_kind === "local_user_policy" && subarea_id === task_id && content === "开始执行任务：" + task.title) {
    return { text: t("请求开始执行「{0}」", task.title) };
  }
  if (message.source_kind !== "member" || subarea_id || message.sender_id !== task.assignee_member_id) return;
  if (task.status === "partial" && content === "部分完成，请在子区查看交付情况。") {
    return { text: t("部分完成"), area: t("查看子区"), result: "partial" };
  }
  if (task.status === "blocked" && content === "受阻，请在子区查看交付情况。") {
    return { text: t("受阻"), area: t("查看子区"), result: "blocked" };
  }
  if (task.status !== "completed") return;
  if (content === "负责人已完成本轮执行，未提供结果摘要。") return { text: t("本轮已完成，未提供结果摘要。") };
  if (!content.startsWith("负责人已完成本轮执行（")) return;
  const title = announcementTitle(task.title);
  const prefix = `负责人已完成本轮执行（${title}）`;
  if (!title || !content.startsWith(prefix)) return;
  const more = "（完整报告见子区）";
  const short = content.endsWith(more);
  const body = content.slice(prefix.length);
  if (!/^。.+$/u.test(body) && !(short && /^：….+$/u.test(body))) return;
  return {
    text: t("{0} 本轮已完成。{1}", title, body.slice(1, short ? -more.length : undefined)),
    area: short ? t("查看子区全文") : undefined,
  };
}
