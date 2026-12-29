import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import { stubDialogMethods } from "../../test/dialog";
import type { Message } from "../../api/types";
import { setLocale } from "../../i18n";
import { ExperienceSelection } from "./CollectExperience";

const items = ["用户原话", "保留列顺序", "无关讨论"].map((content, index): Message => ({
  project_id: "project", channel_id: "channel", sender_id: "user", source_kind: "local_user_chat",
  id: String(index), content, sequence: index + 1, created_at: "2026-12-15T01:02:03Z",
}));

afterEach(() => {
  localStorage.clear();
  vi.unstubAllGlobals();
});

const receipt = (original_message_id: string, source = items) => Response.json({
  id: "saved-" + original_message_id, project_id: "project", channel_id: "channel", original_message_id,
  problem: "频道原话 · " + new Date(source[Number(original_message_id)].created_at).toLocaleString("zh-CN"),
  decision: source[Number(original_message_id)].content, component: "项目", applicable_version: "未指定",
});

it("切换英文后仍用原始请求核对未确认收录", async () => {
  stubDialogMethods();
  const save = vi.fn().mockRejectedValueOnce(new Error("offline")).mockResolvedValueOnce(receipt("1"));
  vi.stubGlobal("fetch", save);
  const open = () => render(<ExperienceSelection message={items[1]} items={items} close={vi.fn()} />);
  const view = open();
  fireEvent.click(screen.getByRole("button", { name: "确认收录 1 条" }));
  await screen.findByRole("alert");
  view.unmount();
  await setLocale("en-US");
  try {
    open();
    fireEvent.click(screen.getByRole("button", { name: "Save selected (1)" }));
    await screen.findByRole("button", { name: "Done" });
    const [first, second] = save.mock.calls.map(([, init]) => init);
    expect(second.body).toBe(first.body);
    expect(new Headers(second.headers).get("Idempotency-Key")).toBe(new Headers(first.headers).get("Idempotency-Key"));
    expect(new Headers(second.headers).get("Idempotency-Key")).toBeTruthy();
  } finally {
    await act(async () => { await setLocale("zh-CN"); });
  }
});

it("只收录勾选的原话，取消不保存也不产生待答", async () => {
  stubDialogMethods();
  const save = vi.fn(async (_path: string, options: RequestInit) => receipt(JSON.parse(String(options.body)).original_message_id));
  vi.stubGlobal("fetch", save);
  const close = vi.fn();
  const first = render(<ExperienceSelection message={items[1]} items={items} close={close} />);
  fireEvent.click(screen.getByRole("button", { name: "取消" }));
  await waitFor(() => expect(close).toHaveBeenCalledOnce());
  expect(save).not.toHaveBeenCalled();
  first.unmount();
  render(<ExperienceSelection message={items[1]} items={items} close={close} />);
  expect(screen.getByRole("checkbox", { name: /保留列顺序/ })).toBeChecked();
  fireEvent.click(screen.getByRole("checkbox", { name: /用户原话/ }));
  fireEvent.click(screen.getByRole("button", { name: /确认收录/ }));
  await waitFor(() => expect(save).toHaveBeenCalledTimes(2));
  expect(await screen.findByRole("button", { name: "完成" })).toBeEnabled();
  expect(save.mock.calls.map(([path, options]) => {
    const body = JSON.parse(String(options.body));
    return [path, body.original_message_id, body.decision];
  })).toEqual([
    ["/api/v1/projects/project/project-experiences", "0", "用户原话"],
    ["/api/v1/projects/project/project-experiences", "1", "保留列顺序"],
  ]);
});

it("中途被拒绝时锁住成功项，保留待选范围，重试从未保存的原话开始", async () => {
  stubDialogMethods();
  const save = vi.fn().mockResolvedValueOnce(receipt("0"))
    .mockResolvedValueOnce(Response.json({ error: { message: "没有权限" } }, { status: 403 }))
    .mockResolvedValueOnce(receipt("1")).mockResolvedValueOnce(receipt("2"));
  vi.stubGlobal("fetch", save);
  render(<ExperienceSelection message={items[1]} items={items} close={vi.fn()} />);
  const checks = screen.getAllByRole("checkbox");
  expect(checks[1]).toHaveFocus();
  fireEvent.click(checks[0]);
  fireEvent.click(checks[2]);
  fireEvent.click(screen.getByRole("button", { name: "确认收录 3 条" }));
  expect(await screen.findByRole("alert")).toHaveTextContent("第 2 条收录失败：没有权限");
  expect(checks[0]).toBeDisabled();
  expect(checks[1]).toHaveFocus();
  expect(screen.getByRole("button", { name: "关闭，保留已收录项" })).toBeEnabled();
  expect(screen.getByRole("status")).toHaveTextContent("已收录 1 条");
  expect(save).toHaveBeenCalledTimes(2);
  fireEvent.click(screen.getByRole("button", { name: "确认收录 2 条" }));
  expect(await screen.findByRole("button", { name: "完成" })).toHaveFocus();
  expect(save.mock.calls.map(([, init]) => JSON.parse(init.body).original_message_id)).toEqual(["0", "1", "1", "2"]);
  expect(screen.queryByRole("alert")).toBeNull();
});

it("快速失败和延迟确认都在恢复操作时聚焦当前可执行入口", async () => {
  stubDialogMethods();
  let confirm!: (value: Response) => void;
  const pending = new Promise<Response>(resolve => { confirm = resolve; });
  const save = vi.fn().mockResolvedValueOnce(Response.json({ error: { message: "重新检查来源" } }, { status: 409 }))
    .mockReturnValueOnce(pending);
  vi.stubGlobal("fetch", save);
  render(<ExperienceSelection message={items[0]} items={items} close={vi.fn()} />);
  const submit = screen.getByRole("button", { name: "确认收录 1 条" });
  submit.focus();
  fireEvent.click(submit);
  expect(await screen.findByRole("alert")).toHaveTextContent("重新检查来源");
  expect(screen.getByRole("checkbox", { name: "用户原话" })).toHaveFocus();
  fireEvent.click(submit);
  expect(screen.getByRole("button", { name: "正在收录…" })).toBeDisabled();
  await act(async () => confirm(receipt("0")));
  expect(screen.getByRole("button", { name: "完成" })).toHaveFocus();
  expect(save).toHaveBeenCalledTimes(2);
});

it("相同原话按来源区分，未知和错配回执都不增加成功数，保留原请求键", async () => {
  stubDialogMethods();
  const same = items.map(item => ({ ...item, content: "  同一段原话\n保留空白  " }));
  const save = vi.fn().mockRejectedValueOnce(new Error("offline")).mockResolvedValueOnce(receipt("0", same))
    .mockResolvedValueOnce(receipt("1", same));
  vi.stubGlobal("fetch", save);
  render(<ExperienceSelection message={same[1]} items={same} label={item => "成员" + item.id} close={vi.fn()} />);
  const item = screen.getByRole("checkbox", { name: /成员1.*#2/ });
  expect(item).toBeChecked();
  const confirm = screen.getByRole("button", { name: "确认收录 1 条" });
  fireEvent.click(confirm);
  expect(await screen.findByRole("alert")).toHaveTextContent("第 2 条收录结果未确认");
  expect(screen.queryByRole("status")).toBeNull();
  fireEvent.click(item);
  expect(confirm).toBeDisabled();
  expect(screen.getByRole("alert")).toHaveTextContent("结果未确认");
  fireEvent.click(item);
  fireEvent.click(confirm);
  await screen.findByText(/回执与原消息不符/);
  expect(JSON.parse(localStorage.getItem("aw:v1:writes")!)).toEqual([
    expect.objectContaining({ body: expect.objectContaining({ original_message_id: "1", decision: same[1].content }) }),
  ]);
  expect(screen.queryByRole("status")).toBeNull();
  fireEvent.click(confirm);
  await screen.findByRole("button", { name: "完成" });
  const keys = save.mock.calls.map(([, init]) => new Headers(init.headers).get("Idempotency-Key"));
  expect(keys[0]).toBeTruthy();
  expect(keys).toEqual([keys[0], keys[0], keys[0]]);
  expect(save.mock.calls.map(([, init]) => JSON.parse(init.body).decision)).toEqual(same.map(item => item.content));
  expect(JSON.parse(localStorage.getItem("aw:v1:writes")!)).toEqual([]);
});
