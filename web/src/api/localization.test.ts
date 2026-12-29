import { afterEach, expect, it } from "vitest";
import { setLocale } from "../i18n";
import { ApiError, errorText } from "./client";
import { publicTool } from "./liveActivity";
import { isPublicationAction, publicationActions } from "./publication";
import { scheduleActions, scheduleResults } from "./schedules";

afterEach(async () => {
  await setLocale("zh-CN");
});

it("切换语言仅改变已知错误的展示，保留原始错误及未知诊断", async () => {
  const message = "写入结果未知。可使用原请求重试。";
  const error = new ApiError(0, { code: "unavailable", message });
  const detail = "外部诊断 {0} · $1";
  expect(errorText(error)).toBe(message);
  await setLocale("en-US");
  expect(errorText(error)).toBe("Write unconfirmed. You can retry the original request.");
  expect(error.message).toBe(message);
  expect(error.problem.message).toBe(message);
  expect(errorText(new ApiError(500, { code: "internal", message: detail }))).toBe(detail);
  expect(errorText(new ApiError(403, { code: "forbidden", message: "当前授权不允许此操作" }))).toBe("You do not have permission to perform this action.");
  expect(errorText(new Error())).toBe("Could not complete the request. Try again.");
  await setLocale("zh-CN");
  expect(errorText(error)).toBe(message);
});

it("发布与定时操作的展示跟随界面语言，协议动作名称保持不变", async () => {
  await setLocale("en-US");
  expect(publicationActions.push).toBe("Push branch");
  expect(isPublicationAction("push")).toBe(true);
  expect(isPublicationAction("Push branch")).toBe(false);
  expect(scheduleActions.pause).toBe("Pause");
  expect(scheduleResults.skipped).toBe("Skipped");
  await setLocale("zh-CN");
  expect(publicationActions.push).toBe("推送分支");
  expect(scheduleActions.pause).toBe("暂停");
  expect(scheduleResults.skipped).toBe("已跳过");
});

it("已接收的工具事件切换语言后保留诊断，记忆提议仍隐藏原始内容", async () => {
  const tool = publicTool({ index: 1, source: "platform", operation: "send_message", kind: "connector", state: "failed", error: "原始诊断" });
  const memory = publicTool({ index: 2, source: "platform", operation: "propose_memory", kind: "connector", state: "failed", error: "私有草稿" });
  expect(tool.name).toBe("发送消息");
  await setLocale("en-US");
  expect(tool).toMatchObject({ name: "Send message", summary: "Delivery unconfirmed", error: "原始诊断" });
  expect(memory.name).toBe("Suggest a memory");
  expect(JSON.stringify(memory)).not.toContain("私有草稿");
});
