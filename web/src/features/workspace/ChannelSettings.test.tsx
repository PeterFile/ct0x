import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import { setLocale } from "../../i18n";
import { ChannelSettings, type ChannelDraft } from "./ScopeSettings";

const channel = { project_id: "p1", id: "c1", name: "发布", description: "原简介", created_at: "2026-01-01T00:00:00Z" };
const path = "/api/v1/projects/p1/channels/c1";

function setup(waitForSave?: Promise<void>) {
  const writes: unknown[] = [];
  const members: { id: string; name: string }[] = [];
  const props = { channel, path, parentArchived: false, onOpenMembers: vi.fn(), onMutation: vi.fn() };
  vi.stubGlobal("fetch", async (url: string, init: RequestInit) => {
    if (url.includes("/members")) return Response.json({ items: members.map(member => ({
      ...member, project_id: "p1", channel_id: "c1", status: "active",
    })) });
    if (url.endsWith("/policy")) return Response.json({ allowed_worker_ids: ["m1"] });
    const body = JSON.parse(String(init.body));
    writes.push([url, init.method, body]);
    if (waitForSave) await waitForSave;
    return Response.json({ ...channel, ...body });
  });
  return { props, members, writes };
}

afterEach(() => {
  vi.unstubAllGlobals();
  localStorage.clear();
});

it("英文界面沿用频道草稿和用户输入，保存时只提交原始字段", async () => {
  const { props, writes } = setup();
  const { rerender } = render(<ChannelSettings {...props} />);
  fireEvent.change(screen.getByRole("textbox", { name: "名称" }), { target: { value: "保存" } });
  await screen.findByRole("button", { name: "添加成员" });
  try {
    await setLocale("en-US");
    rerender(<ChannelSettings {...props} />);
    expect(screen.getByRole("textbox", { name: "Name" })).toHaveValue("保存");
    expect(screen.getByLabelText("Description")).toHaveValue("原简介");
    expect(writes).toEqual([]);
    fireEvent.click(screen.getByRole("button", { name: "Save" }));
    await screen.findByText("Saved");
    expect(writes).toEqual([[path, "PATCH", { name: "保存" }]]);
  } finally {
    await setLocale("zh-CN");
  }
});

it("侧栏原地编辑频道，名单更新保留草稿，只提交修改过的字段", async () => {
  const { props, members, writes } = setup();
  const { rerender } = render(<ChannelSettings {...props} />);
  const name = screen.getByRole("textbox", { name: "名称" });
  expect(screen.queryByRole("button", { name: "保存" })).toBeNull();
  fireEvent.change(name, { target: { value: "  " } });
  const save = screen.getByRole("button", { name: "保存" });
  fireEvent.click(save);
  expect(name).toHaveAccessibleDescription("请输入名称。");
  expect(name).toHaveFocus();
  fireEvent.change(name, { target: { value: "  上线  " } });
  fireEvent.click(await screen.findByRole("button", { name: "添加成员" }));
  expect(props.onOpenMembers).toHaveBeenCalledOnce();
  expect(writes).toEqual([]);
  members.push({ id: "m1", name: "林青" }, { id: "m2", name: "夏天" });
  const latest = { ...channel, description: "更新的简介" };
  rerender(<ChannelSettings {...props} channel={latest} memberRevision={1} />);
  expect(name).toHaveValue("  上线  ");
  expect(screen.getByLabelText("简介")).toHaveValue("更新的简介");
  expect(await screen.findByRole("option", { name: "林青" })).toBeEnabled();
  expect(screen.queryByRole("option", { name: "夏天" })).toBeNull();
  expect(screen.getByRole("button", { name: "接话人说明" })).toHaveAttribute("data-tip", "默认接话人同时管理频道。改选不改变任务负责人。");
  fireEvent.change(screen.getByLabelText("默认接话人"), { target: { value: "m1" } });
  fireEvent.click(save);
  await waitFor(() => expect(props.onMutation).toHaveBeenCalledOnce());
  expect(writes).toEqual([[path, "PATCH", { name: "上线", default_chat_member_id: "m1" }]]);
  expect(name).toHaveValue("上线");
  expect(screen.getByRole("status")).toHaveTextContent("已保存");
  expect(screen.queryByText(/改选前/)).toBeNull();
  expect(screen.queryByRole("button", { name: "保存" })).toBeNull();
  expect(writes).toHaveLength(1);
});

it("接话人退出后不能提交失效的选择，项目归档时侧栏不再允许编辑", async () => {
  const { props, members, writes } = setup();
  members.push({ id: "m1", name: "林青" });
  const { rerender } = render(<ChannelSettings {...props} />);
  await screen.findByRole("option", { name: "林青" });
  fireEvent.change(screen.getByLabelText("默认接话人"), { target: { value: "m1" } });
  members.pop();
  rerender(<ChannelSettings {...props} memberRevision={1} />);
  expect(await screen.findByText("原选择不可用，请重新选择")).toBeDisabled();
  fireEvent.click(screen.getByRole("button", { name: "保存" }));
  expect(screen.getByRole("alert")).toHaveTextContent("请重新核对默认接话人。");
  rerender(<ChannelSettings {...props} parentArchived />);
  expect(screen.getByText(/所属项目已归档/)).toBeVisible();
  expect(screen.queryByRole("textbox")).toBeNull();
  expect(screen.queryByRole("button", { name: "保存" })).toBeNull();
  fireEvent.submit(screen.getByRole("form", { name: "频道设置" }));
  expect(writes).toEqual([]);
});

it("切换频道或离开设置后可恢复各自草稿，放弃和保存分别清空", async () => {
  const { props, writes } = setup();
  const drafts = new Map<string, ChannelDraft>();
  const second = { ...props, path: path + "2", channel: { ...channel, id: "c12", name: "评审" } };
  const name = () => screen.getByRole("textbox", { name: "名称" });
  const { rerender } = render(<ChannelSettings {...props} drafts={drafts} />);
  fireEvent.change(name(), { target: { value: "新发布" } });
  fireEvent.click(await screen.findByRole("button", { name: "添加成员" }));
  rerender(<></>);
  rerender(<ChannelSettings {...second} drafts={drafts} />);
  expect(name()).toHaveValue("评审");
  fireEvent.change(name(), { target: { value: "新评审" } });
  rerender(<ChannelSettings {...props} drafts={drafts} />);
  expect(name()).toHaveValue("新发布");
  fireEvent.click(screen.getByRole("button", { name: "放弃修改" }));
  expect(name()).toHaveValue("发布");
  rerender(<ChannelSettings {...second} drafts={drafts} />);
  expect(name()).toHaveValue("新评审");
  fireEvent.click(screen.getByRole("button", { name: "保存" }));
  await waitFor(() => expect(props.onMutation).toHaveBeenCalledOnce());
  expect(writes).toEqual([[second.path, "PATCH", { name: "新评审" }]]);
  expect(drafts.size).toBe(0);
});

it("重新打开设置后继续修改，旧保存回执不会清空新草稿", async () => {
  let finish!: () => void;
  const { props, writes } = setup(new Promise<void>(resolve => { finish = resolve; }));
  const drafts = new Map<string, ChannelDraft>();
  const name = () => screen.getByRole("textbox", { name: "名称" });
  const { rerender } = render(<ChannelSettings {...props} drafts={drafts} />);
  fireEvent.change(name(), { target: { value: "首次发布" } });
  fireEvent.click(screen.getByRole("button", { name: "保存" }));
  await waitFor(() => expect(writes).toEqual([[path, "PATCH", { name: "首次发布" }]]));
  rerender(<></>);
  rerender(<ChannelSettings {...props} drafts={drafts} />);
  fireEvent.change(name(), { target: { value: "再次发布" } });
  finish();
  await waitFor(() => expect(props.onMutation).toHaveBeenCalledOnce());
  rerender(<></>);
  rerender(<ChannelSettings {...props} channel={{ ...channel, name: "首次发布" }} drafts={drafts} />);
  expect(name()).toHaveValue("再次发布");
  expect(screen.getByRole("button", { name: "保存" })).toBeEnabled();
});

it("群聊可以把人工指定的接话人改回自动选择", async () => {
  const { props, members, writes } = setup();
  members.push({ id: "m1", name: "小禾" });
  render(<ChannelSettings {...props} channel={{ ...channel, bot_group: true, default_chat_member_id: "m1" }} />);
  expect(await screen.findByRole("option", { name: "自动选择" })).toBeEnabled();
  const select = screen.getByRole("combobox", { name: "默认接话人" });
  expect(select).toHaveValue("m1");
  fireEvent.change(select, { target: { value: "" } });
  fireEvent.click(screen.getByRole("button", { name: "保存" }));
  await waitFor(() => expect(writes).toEqual([[path, "PATCH", { default_chat_member_id: "" }]]));
});

it("频道名称和简介响应回车，接受输入法候选时不提交，取消只放弃本频道草稿", async () => {
  const { props, writes } = setup();
  render(<ChannelSettings {...props} />);
  const name = screen.getByRole("textbox", { name: "名称" });
  const description = screen.getByRole("textbox", { name: "简介" });
  fireEvent.change(name, { target: { value: "  预算总结  " } });
  fireEvent.compositionStart(name);
  fireEvent.keyDown(name, { key: "Enter" });
  fireEvent.compositionEnd(name);
  fireEvent.keyDown(name, { key: "Enter", isComposing: true });
  fireEvent.keyDown(name, { key: "Enter", keyCode: 229 });
  expect(writes).toEqual([]);
  fireEvent.keyDown(name, { key: "Enter" });
  await waitFor(() => expect(props.onMutation).toHaveBeenCalledOnce());
  expect(name).toHaveValue("预算总结");
  fireEvent.change(description, { target: { value: "核对时间" } });
  fireEvent.keyDown(description, { key: "Escape" });
  expect(description).toHaveValue("原简介");
  fireEvent.change(description, { target: { value: "核对审批范围" } });
  fireEvent.keyDown(description, { key: "Enter" });
  await waitFor(() => expect(props.onMutation).toHaveBeenCalledTimes(2));
  expect(writes).toEqual([[path, "PATCH", { name: "预算总结" }], [path, "PATCH", { description: "核对审批范围" }]]);
});

it("回车提交失败保留文本和错误，重试成功才采用新名称", async () => {
  const { props } = setup();
  const writes: unknown[] = [];
  vi.stubGlobal("fetch", async (url: string, init: RequestInit) => {
    if (url.includes("/members")) return Response.json({ items: [] });
    if (url.endsWith("/policy")) return Response.json({});
    const body = JSON.parse(String(init.body));
    writes.push(body);
    if (writes.length === 1) return Response.json({ error: { message: "名称已占用" } }, { status: 409 });
    return Response.json({ ...channel, ...body });
  });
  render(<ChannelSettings {...props} />);
  const name = screen.getByRole("textbox", { name: "名称" });
  fireEvent.change(name, { target: { value: "计划" } });
  fireEvent.keyDown(name, { key: "Enter" });
  expect(await screen.findByRole("alert")).toHaveTextContent("名称已占用");
  expect(name).toHaveValue("计划");
  expect(props.onMutation).not.toHaveBeenCalled();
  fireEvent.change(name, { target: { value: "月度计划" } });
  fireEvent.keyDown(name, { key: "Enter" });
  await waitFor(() => expect(props.onMutation).toHaveBeenCalledOnce());
  expect(writes).toEqual([{ name: "计划" }, { name: "月度计划" }]);
});
