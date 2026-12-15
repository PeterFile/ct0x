import { fireEvent, render, screen, within } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import { stubDialogMethods } from "../../test/dialog";
import { Chat } from "./Chat";

stubDialogMethods();

const path = "/api/v1/projects/p1/channels/c1";
const file = { kind: "file", copy_id: "p1", copy_name: "项目原目录", path: "docs/说明.md" };
const tasks = [
  { id: "old", title: "旧版导出", status: "completed", revision: 2, assignee_member_id: "a" },
  { id: "active", title: "新版导出", status: "running", revision: 1, assignee_member_id: "b" },
  { id: "other", title: "其他工作", status: "waiting_answer", revision: 1, assignee_member_id: "a" },
];
const message = { id: "m1", content: "请同步我的原话", source_kind: "local_user_chat", sequence: 1, sender_id: "user", created_at: "2026-12-02T10:00:00Z" };
const button = (name: string) => screen.getByRole("button", { name });

function setup() {
  const posted: { url: string; body: unknown; key: string }[] = [];
  vi.stubGlobal("fetch", vi.fn(async (url: string, options: RequestInit) => {
    if (options.method === "POST") {
      const body = JSON.parse(String(options.body));
      posted.push({ url, body, key: new Headers(options.headers).get("Idempotency-Key")! });
      return Response.json({ message: { ...message, ...body, id: "m2", sequence: 2 } });
    }
    if (url.includes("/references")) return Response.json({ items: [file] });
    if (url.includes("/tasks")) return Response.json({ items: tasks });
    return Response.json({ items: [message] });
  }));
  render(<Chat path={path} messageRevision={0} visible members={[]} uploads={[]} onUpload={vi.fn()} onRemoveUpload={vi.fn()}
    onRetryUpload={vi.fn()} onDecision={vi.fn()} onOpenTask={vi.fn()} onSent={vi.fn()} />);
  return posted;
}

afterEach(() => {
  localStorage.clear();
  vi.unstubAllGlobals();
});

it("引用文件和历史任务时保留原话，不隐式指定执行任务", async () => {
  const posted = setup();
  await screen.findByText(message.content);
  const input = screen.getByRole("textbox", { name: "消息" });
  fireEvent.change(input, { target: { value: "只讨论背景" } });
  fireEvent.click(button("引用文件或任务"));
  fireEvent.click(await screen.findByRole("button", { name: "项目原目录 · docs/说明.md" }));
  fireEvent.click(button("移除引用 项目原目录 · docs/说明.md"));
  fireEvent.click(button("引用文件或任务"));
  fireEvent.click(await screen.findByRole("button", { name: "项目原目录 · docs/说明.md" }));
  fireEvent.click(button("引用文件或任务"));
  fireEvent.click(button("历史任务"));
  fireEvent.change(screen.getByRole("searchbox", { name: "搜索历史任务" }), { target: { value: "旧版" } });
  fireEvent.click(await screen.findByRole("button", { name: /旧版导出/ }));
  fireEvent.click(button("发送"));
  const timeline = within(screen.getByRole("region", { name: "消息时间线" }));
  const row = within((await timeline.findByText("只讨论背景")).closest("article")!);
  expect(row.getByText("项目原目录 · docs/说明.md")).toBeVisible();
  expect(posted).toHaveLength(1);
  expect(posted[0].body).toEqual({ content: "只讨论背景", references: [file, { kind: "task", task_id: "old", title: "旧版导出", revision: 2 }] });
  expect(input).toHaveValue("");
});
