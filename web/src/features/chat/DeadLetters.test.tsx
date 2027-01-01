import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import { pendingWrites } from "../../api/client";
import type { DeadLetter, DeadLetterInput, Member } from "../../api/types";
import { stubDialogMethods } from "../../test/dialog";
import { MemberWork } from "../members/MemberWork";
import { Journal } from "../workspace/Journal";
import { DeadLetters } from "./DeadLetters";

stubDialogMethods();
const path = "/api/v1/projects/p/channels/c";
const scope = { project_id: "p", channel_id: "c", created_at: "2026-12-26T09:00:00Z" };
const owner: Member = { ...scope, id: "a", name: "林青", role: "前端", lifecycle: "permanent", status: "active", join_kind: "manual" };
const members: Member[] = [owner, { ...owner, id: "b", role: "后端" }, { ...owner, id: "c", name: "已离开", status: "left" }];
const first: DeadLetter = {
  id: "failure-1", state: "open", stage: "route", recipient_member_ids: ["c"], reason: "收件人已离开",
  message: { ...scope, id: "m1", sequence: 5, sender_id: "user", source_kind: "local_user_chat", content: "核对退款流水" },
  failed_at: scope.created_at, can_replay: true, can_reassign: true,
  history: [{ at: scope.created_at, detail: "上次改派未能安排", recipient_member_ids: ["b"] }],
};
const second: DeadLetter = { ...first, id: "failure-2", stage: "delivery", recipient_member_ids: ["a"],
  message: { ...first.message, id: "m2", sequence: 6, content: "核对到账日期", subarea_id: "task" } };

function mount(get: (params: URLSearchParams) => Response | Promise<Response>,
  post?: (body: DeadLetterInput) => Response | Promise<Response>, messageId?: string) {
  const writes: { body: DeadLetterInput; key: string | null }[] = [];
  const change = vi.fn();
  const locate = vi.fn();
  const onRun = vi.fn();
  const trigger = document.createElement("button");
  vi.stubGlobal("fetch", async (url: string, init: RequestInit) => {
    const { pathname, searchParams } = new URL(url, "http://localhost");
    if (init.method === "GET" && pathname === path + "/dead-letters") return get(searchParams);
    if (init.method === "POST" && pathname === path + "/dead-letters/actions" && post) {
      const body = JSON.parse(String(init.body));
      writes.push({ body, key: new Headers(init.headers).get("Idempotency-Key") });
      return post(body);
    }
    throw Error(pathname);
  });
  const view = (revision = 0, readOnly = false) => <MemberWork value={{ revision, readOnly, onRun,
    onQuestion: vi.fn(), onUsage: vi.fn(), onMention: vi.fn(), onTask: vi.fn(), onHistory: vi.fn() }}>
    <DeadLetters messageId={messageId} path={path} members={members} revision={revision}
      trigger={trigger} onClose={vi.fn()} onLocate={locate} onChange={change} readOnly={readOnly} />
  </MemberWork>;
  return { ...render(view()), view, writes, locate, change, onRun };
}

const page = (items: DeadLetter[], next_cursor?: string) => Response.json({ items, next_cursor });
const button = (name: string) => screen.getByRole("button", { name });
const checkbox = (name: RegExp) => screen.getByRole("checkbox", { name });

function chooseFilter(name: string, option: string) {
  if (name === "收件人") fireEvent.click(button("添加筛选"));
  fireEvent.click(button(name));
  fireEvent.click(screen.getByRole("radio", { name: option }));
  fireEvent.click(button("应用"));
}

afterEach(() => { vi.unstubAllGlobals(); localStorage.clear(); });

it("旧投递失败指引回到原消息，不能重放的消息不出现重放按钮", async () => {
  const { locate, writes } = mount(() => page([{ ...first, can_replay: false, can_reassign: false,
    advice: "原消息缺少可核对的投递记录，请查看运行日志。" }]));
  const row = within(await screen.findByRole("article", { name: /#5.*已离开/ }));
  expect(row.getByText(/请定位原消息查看回复/)).toBeVisible();
  expect(row.queryByText(/运行日志/)).toBeNull();
  expect(row.queryByRole("button", { name: "重放" })).toBeNull();
  fireEvent.click(row.getByRole("button", { name: "定位原消息" }));
  expect(locate).toHaveBeenCalledExactlyOnceWith(first.message);
  expect(writes).toEqual([]);
});

it("分页与筛选只作用于当前页，原文、失败目标、历史和子区定位保持对应", async () => {
  const { locate, writes } = mount(params => {
    if (params.has("q")) return page(params.get("q") === "流水" && params.get("stage") === "route" &&
      params.get("state") === "archived" && params.get("recipient_member_id") === "c" ? [{ ...first, state: "archived" }] : []);
    return params.get("before") === "next" ? page([second]) : page([first], "next");
  });
  const record = within(await screen.findByRole("article", { name: /#5.*已离开/ }));
  expect(record.getByText(first.message.content)).toBeVisible();
  fireEvent.click(record.getByText("重试历史"));
  expect(record.getByText(/上次改派未能安排/)).toHaveTextContent("林青 后端");
  fireEvent.click(checkbox(/选择消息 #5/));
  fireEvent.click(button("下一页"));
  await screen.findByText(second.message.content);
  expect(button("批量重放")).toBeDisabled();
  fireEvent.click(button("定位原消息"));
  expect(locate).toHaveBeenCalledWith(second.message);
  chooseFilter("状态", "已归档");
  chooseFilter("阶段", "未能安排");
  chooseFilter("收件人", "已离开");
  fireEvent.change(screen.getByLabelText("搜索死信"), { target: { value: "流水" } });
  await screen.findByText(first.message.content);
  expect(screen.queryByRole("button", { name: "重放" })).toBeNull();
  expect(screen.queryByRole("button", { name: "归档" })).toBeNull();
  expect(writes).toHaveLength(0);
});

it("死信翻页时允许返回，写入中禁用两个方向，完成后按原过滤条件返回", async () => {
  let finishPage!: (response: Response) => void;
  let finishWrite!: (response: Response) => void;
  const queries: URLSearchParams[] = [];
  mount(params => {
    queries.push(params);
    return params.has("before") ? new Promise<Response>(resolve => { finishPage = resolve; }) : page([first], "next");
  }, () => new Promise<Response>(resolve => { finishWrite = resolve; }));
  await screen.findByText(first.message.content);
  const controls = within(screen.getByRole("navigation", { name: "死信分页" }));
  expect(controls.getByRole("button", { name: "上一页" })).toBeDisabled();
  fireEvent.click(button("下一页"));
  expect(button("上一页")).toBeEnabled();
  expect(button("下一页")).toBeDisabled();
  await act(async () => finishPage(page([second], "last")));
  expect(button("下一页")).toBeEnabled();
  fireEvent.click(button("归档"));
  expect(button("上一页")).toBeDisabled();
  expect(button("下一页")).toBeDisabled();
  await act(async () => finishWrite(Response.json({ items: [{ id: second.id, status: "archived", detail: "已归档" }] })));
  fireEvent.click(button("上一页"));
  expect(await screen.findByText(first.message.content)).toBeVisible();
  expect(queries.map(params => params.get("before"))).toEqual([null, "next", null]);
  expect(queries[2].toString()).toBe(queries[0].toString());
});

it("同一失败改派只提交一次，多人路由沿用失败标识，不把请求当作已送达", async () => {
  let finish!: (value: Response) => void;
  const { writes, change } = mount(() => page([first]), () => new Promise<Response>(resolve => { finish = resolve; }));
  fireEvent.click(await screen.findByRole("button", { name: "改派" }));
  expect(checkbox(/^林青 前端$/)).toHaveFocus();
  expect(button("重放")).toBeDisabled();
  expect(screen.queryByRole("checkbox", { name: "已离开" })).toBeNull();
  fireEvent.click(checkbox(/^林青 前端$/));
  fireEvent.click(checkbox(/^林青 后端$/));
  const send = button("改派并重放");
  fireEvent.click(send);
  expect(screen.getByLabelText("搜索死信")).toBeDisabled();
  for (const name of ["状态", "阶段", "添加筛选", "移除状态筛选", "全部重置"]) expect(button(name)).toBeDisabled();
  fireEvent.click(send);
  expect(writes).toEqual([{ key: expect.any(String), body: { action: "replay", items: [{ id: first.id, recipient_member_ids: ["a", "b"] }] } }]);
  await act(async () => finish(Response.json({ items: [{ id: first.id, status: "replayed", detail: "已请求重放，等待接收" }] })));
  expect(change).toHaveBeenCalledOnce();
  expect(screen.getByRole("status")).toHaveTextContent("已请求重放，等待接收");
  expect(screen.queryByText(/已送达/)).toBeNull();
  expect(pendingWrites()).toEqual([]);
});

it("核对结果只打开该成员的原运行，长消息原文可按需展开", async () => {
  const content = first.message.content.repeat(50);
  const unknown: DeadLetter = { ...second, stage: "recovery", turn_id: "original", message: { ...second.message, content } };
  const { writes, onRun } = mount(() => page([unknown]));
  fireEvent.click(await screen.findByRole("button", { name: "展开原文" }));
  expect(screen.getByRole("article")).toHaveTextContent(content);
  expect(screen.queryByRole("button", { name: "改派" })).toBeNull();
  fireEvent.click(button("核对原运行"));
  expect(onRun).toHaveBeenCalledExactlyOnceWith(owner, "original", "reconcile");
  expect(writes).toHaveLength(0);
});

it("批量处理逐条展示结果，结果待核对的记录不能重放或改派", async () => {
  const unknown: DeadLetter = { ...first, stage: "recovery", id: "verify", message: { ...first.message, sequence: 7, id: "m3" } };
  const { writes } = mount(() => page([first, second, unknown]), body => Response.json({
    items: body.items.map(item => ({ ...item, status: body.action === "archive" ? "archived" : item.id === first.id ? "skipped" : "replayed",
      detail: body.action === "archive" ? "已归档" : item.id === first.id ? "原成员已离开" : "已请求重放" })),
  }));
  const verify = within(await screen.findByRole("article", { name: /#7/ }));
  expect(verify.queryByRole("button", { name: /重放|改派/ })).toBeNull();
  fireEvent.click(checkbox(/全选本页/));
  expect(button("批量重放")).toBeDisabled();
  fireEvent.click(checkbox(/选择消息 #7/));
  fireEvent.click(button("批量重放"));
  await waitFor(() => {
    const status = screen.getByRole("status");
    expect(status).toHaveTextContent(/#5.*原成员已离开/);
    expect(status).toHaveTextContent(/#6.*已请求重放/);
  });
  expect(checkbox(/选择消息 #5/)).toBeChecked();
  expect(checkbox(/选择消息 #6/)).not.toBeChecked();
  fireEvent.click(checkbox(/选择消息 #7/));
  fireEvent.click(button("批量归档"));
  await waitFor(() => expect(screen.getByRole("status")).toHaveTextContent(/已归档/));
  expect(writes.map(write => write.body)).toEqual([
    { action: "replay", items: [{ id: first.id }, { id: second.id }] },
    { action: "archive", items: [{ id: first.id }, { id: unknown.id }] },
  ]);
});

it("迟到的待处理页不能覆盖已归档筛选，改派用 Escape 取消并回焦", async () => {
  let finish!: (value: Response) => void;
  const { writes } = mount(params => {
    if (params.has("q")) return new Promise<Response>(resolve => { finish = resolve; });
    return page([params.get("state") === "archived" ? { ...second, state: "archived" } : first]);
  });
  const edit = await screen.findByRole("button", { name: "改派" });
  fireEvent.click(edit);
  fireEvent.click(checkbox(/^林青 前端$/));
  const search = screen.getByLabelText("搜索死信");
  fireEvent.compositionStart(search);
  fireEvent(screen.getByRole("dialog"), new Event("cancel", { cancelable: true }));
  expect(checkbox(/^林青 前端$/)).toBeChecked();
  fireEvent.compositionEnd(search);
  fireEvent(screen.getByRole("dialog"), new Event("cancel", { cancelable: true }));
  expect(edit).toHaveFocus();
  expect(button("重放")).toBeEnabled();
  fireEvent.change(screen.getByLabelText("搜索死信"), { target: { value: "流水" } });
  fireEvent.change(screen.getByLabelText("搜索死信"), { target: { value: "" } });
  chooseFilter("状态", "已归档");
  await screen.findByText(second.message.content);
  await act(async () => finish(page([first])));
  expect(screen.queryByText(first.message.content)).toBeNull();
  expect(screen.queryByRole("button", { name: "重放" })).toBeNull();
  expect(writes).toHaveLength(0);
});

it("刷新失败保留勾选并禁止写入，读取其他频道或归档范围不能操作", async () => {
  const responses = [
    page([first]), Response.json({ error: { message: "服务重启中" } }, { status: 503 }),
    page([first]), page([{ ...second, message: { ...second.message, channel_id: "other" } }]), page([second]),
  ];
  const { view, rerender } = mount(() => responses.shift()!);
  await screen.findByText(first.message.content);
  fireEvent.click(checkbox(/选择消息 #5/));
  rerender(view(1));
  expect(await screen.findByRole("alert")).toHaveTextContent("服务重启中");
  expect(checkbox(/选择消息 #5/)).toBeChecked();
  expect(button("重放")).toBeDisabled();
  fireEvent.click(button("重新读取"));
  await waitFor(() => expect(button("批量重放")).toBeEnabled());
  rerender(view(2));
  expect(await screen.findByRole("alert")).toHaveTextContent("其他位置");
  expect(screen.queryByText(second.message.content)).toBeNull();
  rerender(view(3, true));
  await screen.findByText(second.message.content);
  expect(screen.queryByRole("button", { name: /重放|改派|归档/ })).toBeNull();
});

it("错误回执保留待确认请求并禁止冲突归档，写入待确认按同一键和原文重试", async () => {
  let pendingWrong = true;
  const { writes, unmount } = mount(() => page([first]), () => Response.json({ items: [{
    id: pendingWrong ? second.id : first.id, detail: "已请求重放", status: "replayed",
  }] }));
  fireEvent.click(await screen.findByRole("button", { name: "重放" }));
  expect(await screen.findByRole("alert")).toHaveTextContent("死信处理回执与原请求不符");
  expect(pendingWrites()).toHaveLength(1);
  fireEvent.click(button("归档"));
  expect(screen.getByRole("alert")).toHaveTextContent("处理结果尚未确认");
  expect(writes).toHaveLength(1);
  unmount();
  pendingWrong = false;
  render(<Journal onRetry={vi.fn()} />);
  expect(screen.getByRole("article")).toHaveAccessibleName(/死信.*重放/);
  fireEvent.click(button("重试原请求"));
  await screen.findByText("已收到死信请求的回执。");
  expect(writes).toEqual([writes[0], writes[0]]);
  expect(pendingWrites()).toEqual([]);
});

it("筛选暂存不改变分页和勾选，应用回到第一页，清空状态显式查询全部状态", async () => {
  const queries: URLSearchParams[] = [];
  mount(params => {
    queries.push(params);
    return params.has("before") || params.get("stage") === "delivery" ? page([second]) : page([first], "next");
  });
  fireEvent.click(await screen.findByRole("button", { name: "下一页" }));
  await screen.findByText(second.message.content);
  fireEvent.click(checkbox(/选择消息 #6/));
  fireEvent.click(button("阶段"));
  const modal = screen.getByRole("dialog", { name: "死信中心" });
  const choices = within(modal).getByRole("dialog", { name: "阶段" });
  fireEvent.click(within(choices).getByRole("radio", { name: "未能安排" }));
  fireEvent.click(within(choices).getByRole("radio", { name: "未能投递" }));
  expect(within(choices).getByRole("radio", { name: "未能安排" })).not.toBeChecked();
  expect(checkbox(/选择消息 #6/)).toBeChecked();
  expect(queries).toHaveLength(2);
  expect(queries[1].get("before")).toBe("next");
  fireEvent.click(button("应用"));
  await screen.findByText(second.message.content);
  expect(checkbox(/选择消息 #6/)).not.toBeChecked();
  expect(queries[2].getAll("stage")).toEqual(["delivery"]);
  expect(queries[2].has("before")).toBe(false);
  expect(button("批量重放")).toBeDisabled();
  fireEvent.click(button("移除状态筛选"));
  await waitFor(() => expect(queries.at(-1)?.get("state")).toBe("all"));
  expect(queries.at(-1)?.get("stage")).toBe("delivery");
  fireEvent.click(button("全部重置"));
  await waitFor(() => expect(queries.at(-1)?.has("stage")).toBe(false));
  expect(queries.at(-1)?.get("state")).toBe("all");
});

it("收件人搜索和全部重置保留原消息范围，仅查看全频道退出该范围", async () => {
  const queries: URLSearchParams[] = [];
  mount(params => { queries.push(params); return page([first]); }, undefined, "m1");
  await screen.findByText(first.message.content);
  expect(screen.getByLabelText("搜索死信")).toHaveFocus();
  fireEvent.click(button("添加筛选"));
  expect(button("收件人")).toHaveFocus();
  fireEvent.click(button("收件人"));
  const search = screen.getByRole("searchbox", { name: "搜索收件人" });
  expect(search).toHaveFocus();
  fireEvent.change(search, { target: { value: "林青" } });
  expect(screen.queryByRole("radio", { name: "已离开" })).toBeNull();
  fireEvent.click(screen.getByRole("radio", { name: "林青 前端" }));
  fireEvent.click(screen.getByRole("radio", { name: "林青 后端" }));
  expect(queries).toHaveLength(1);
  fireEvent.click(button("应用"));
  await waitFor(() => expect(queries.at(-1)?.getAll("recipient_member_id")).toEqual(["b"]));
  expect(button("收件人")).toHaveTextContent("林青 后端");
  fireEvent.change(screen.getByLabelText("搜索死信"), { target: { value: "核对" } });
  fireEvent.click(button("全部重置"));
  await waitFor(() => expect(queries.at(-1)?.has("recipient_member_id")).toBe(false));
  expect(queries.at(-1)?.has("q")).toBe(false);
  expect(queries.every(params => params.get("message_id") === "m1" && params.get("state") === "all")).toBe(true);
  fireEvent.click(button("查看全频道"));
  await waitFor(() => expect(queries.at(-1)?.has("message_id")).toBe(false));
  expect(queries.at(-1)?.get("state")).toBe("open");
});
