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

function setup({ readOnly = false, subareaId, sourceKind = "local_user_chat" }: { readOnly?: boolean; subareaId?: string; sourceKind?: string } = {}) {
  const posted: { url: string; body: unknown; key: string }[] = [];
  vi.stubGlobal("fetch", vi.fn(async (url: string, options: RequestInit) => {
    if (options.method === "POST") {
      const body = JSON.parse(String(options.body));
      posted.push({ url, body, key: new Headers(options.headers).get("Idempotency-Key")! });
      if (url.endsWith("/sync")) {
        if (posted.length === 1) throw Error("断线");
        return Response.json({ state: "queued" });
      }
      return Response.json({ message: { ...message, ...body, id: "m2", sequence: 2 } });
    }
    if (url.includes("/references")) return Response.json({ items: [file] });
    if (url.includes("/tasks")) return Response.json({ items: tasks });
    return Response.json({ items: [{ ...message, source_kind: sourceKind, subarea_id: subareaId }] });
  }));
  render(<Chat path={path} subareaId={subareaId} readOnly={readOnly} messageRevision={0} visible members={[]} uploads={[]} onUpload={vi.fn()} onRemoveUpload={vi.fn()}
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
  const openReference = () => {
    fireEvent.click(button("添加附件或引用文件、任务"));
    fireEvent.click(screen.getByRole("menuitem", { name: "引用文件或任务" }));
  };
  fireEvent.change(input, { target: { value: "只讨论背景" } });
  openReference();
  fireEvent.click(await screen.findByRole("button", { name: "项目原目录 · docs/说明.md" }));
  fireEvent.click(button("移除引用 项目原目录 · docs/说明.md"));
  openReference();
  fireEvent.click(await screen.findByRole("button", { name: "项目原目录 · docs/说明.md" }));
  openReference();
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

it("同步到指定的活跃子区，断线后使用同一请求重试", async () => {
  const posted = setup();
  const row = within((await screen.findByText(message.content)).closest("article")!);
  fireEvent.click(row.getByRole("button", { name: "同步到子区" }));
  const choice = await screen.findByRole("button", { name: /新版导出/ });
  expect(screen.queryByRole("button", { name: /旧版导出/ })).toBeNull();
  const search = screen.getByRole("searchbox", { name: "搜索活跃子区" });
  fireEvent.change(search, { target: { value: "新版" } });
  expect(screen.queryByRole("button", { name: /其他工作/ })).toBeNull();
  fireEvent.click(choice);
  fireEvent.click(await screen.findByRole("button", { name: "重试同步" }));
  await screen.findByText(/已同步到新版导出/);
  expect(posted).toHaveLength(2);
  expect(posted[0]).toMatchObject({ url: path + "/messages/m1/sync", body: { task_id: "active" } });
  expect(posted[0].key).toBeTruthy();
  expect(posted[1]).toEqual(posted[0]);
});

it.each([{ readOnly: true }, { subareaId: "active" }, { sourceKind: "member" }])("仅主频道可写的本人原话显示同步操作 %o", async options => {
  setup(options);
  await screen.findByText(message.content);
  expect(screen.queryByRole("button", { name: "同步到子区" })).toBeNull();
});
