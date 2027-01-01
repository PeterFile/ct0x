import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import { MemberIdentities } from "../../Avatar";
import type { AgentProfile, Member, ProviderStatus } from "../../api/types";
import { providerStatus } from "../../test/provider";
import { accountDriver } from "../../test/accountDriver";
import { MemberWork } from "./MemberWork";
import { Members, Profiles } from "./People";
import { holdDialogExit, stubDialogMethods } from "../../test/dialog";

stubDialogMethods();

const channel = "/api/v1/projects/p/channels/c";
async function memberReceipt(path: string, init: RequestInit) {
  const id = init.method === "POST" ? "new-member" : path.split("/").at(-1);
  return Response.json({ ...JSON.parse(String(init.body)), project_id: "p", channel_id: "c", id, status: "active" });
}

const created_at = "2026-12-03T12:00:00Z";

afterEach(() => {
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
  localStorage.clear();
});

it("在成员头像上用键盘打开菜单、返回原头像并按身份选择接收者", () => {
  const member: Member = {
    project_id: "p", channel_id: "c", id: "a", name: "林青", role: "开发", status: "active", join_kind: "manual", created_at,
  };
  const taskMember: Member = {
    ...member, id: "t", role: "专项", lifecycle: "temporary", task_id: "task-1",
  };
  const mention = vi.fn();
  const { rerender } = render(<Members path={channel} providers={[]} profiles={[]} onMutation={vi.fn()} onMention={mention}
    members={[{ ...member, id: "b", role: "复核", status: "left" }, member, taskMember]} />);
  const leftAvatar = screen.getByRole("button", { name: "成员头像 林青 复核" });
  expect(leftAvatar).toBeDisabled();
  expect(within(leftAvatar.closest("article")!).queryByRole("button", { name: /设置/ })).toBeNull();
  fireEvent.contextMenu(leftAvatar);
  expect(screen.queryByRole("menu")).toBeNull();
  fireEvent.contextMenu(screen.getByRole("button", { name: "成员头像 林青 专项" }));
  expect(screen.queryByRole("menuitem", { name: /^提及/ })).toBeNull();
  fireEvent.keyDown(screen.getByRole("menu"), { key: "Escape" });
  expect(screen.queryByRole("menu")).toBeNull();
  const trigger = screen.getByRole("button", { name: "成员头像 林青 开发" });
  trigger.focus();
  fireEvent.keyDown(trigger, { key: "F10", shiftKey: true });
  const quickMenu = screen.getByRole("menu", { name: "林青 快捷操作" });
  const quickItems = within(quickMenu).getAllByRole("menuitem");
  expect(quickItems.map(item => item.textContent)).toEqual(["提及加入主聊天窗草稿", "编辑林青", "更换头像仅此浏览器", "将林青移出频道"]);
  expect(screen.queryByRole("menuitem", { name: "设为消息接收者" })).toBeNull();
  expect(quickItems[0]).toHaveFocus();
  fireEvent.keyDown(quickItems[0], { key: "Escape" });
  expect(trigger).toHaveFocus();
  expect(screen.queryByRole("menu")).toBeNull();
  fireEvent.keyDown(trigger, { key: "ArrowDown" });
  const action = screen.getByRole("menuitem", { name: "设为消息接收者" });
  fireEvent.scroll(window);
  expect(action).toHaveFocus();
  fireEvent.click(action);
  expect(mention).toHaveBeenCalledWith("a");
  expect(screen.queryByRole("menu")).toBeNull();
  expect(screen.queryByRole("button", { name: "查看成员 林青 复核" })).toBeNull();
  const nameTrigger = screen.getByRole("button", { name: "查看成员 林青 开发" });
  fireEvent.click(nameTrigger);
  expect(screen.getByRole("menu", { name: "林青 开发" })).toBeVisible();
  fireEvent.click(screen.getByRole("menuitem", { name: "设为消息接收者" }));
  expect(mention).toHaveBeenCalledTimes(2);
  expect(screen.queryByRole("menu")).toBeNull();
  fireEvent.contextMenu(trigger, { clientX: 40, clientY: 60 });
  const avatarMenu = screen.getByRole("menu", { name: "林青 快捷操作" });
  expect(within(avatarMenu).getAllByRole("menuitem").map(item => item.textContent)).toEqual(["提及加入主聊天窗草稿", "编辑林青", "更换头像仅此浏览器", "将林青移出频道"]);
  expect(screen.queryByRole("menuitem", { name: "设为消息接收者" })).toBeNull();
  fireEvent.click(within(avatarMenu).getByRole("menuitem", { name: /^提及/ }));
  expect(mention).toHaveBeenNthCalledWith(3, "a");
  expect(screen.queryByRole("menu")).toBeNull();
  fireEvent.contextMenu(nameTrigger, { clientX: 80, clientY: 90 });
  const nameMenu = screen.getByRole("menu", { name: "林青 快捷操作" });
  expect(within(nameMenu).getAllByRole("menuitem").map(item => item.textContent)).toEqual(["提及加入主聊天窗草稿", "编辑林青", "更换头像仅此浏览器", "将林青移出频道"]);
  expect(screen.queryByRole("menuitem", { name: "设为消息接收者" })).toBeNull();
  fireEvent.click(within(nameMenu).getByRole("menuitem", { name: /^提及/ }));
  expect(mention).toHaveBeenNthCalledWith(4, "a");
  expect(screen.queryByRole("menu")).toBeNull();
  rerender(<MemberWork value={{
    revision: 0, readOnly: true, onMention: mention, onQuestion: vi.fn(), onTask: vi.fn(),
    onRun: vi.fn(), onHistory: vi.fn(), onUsage: vi.fn(),
  }}><Members path={channel} providers={[]} profiles={[]} onMutation={vi.fn()} onMention={mention}
    members={[member]} /></MemberWork>);
  expect(screen.queryByRole("button", { name: /设置 林青 的 Agent/ })).toBeNull();
  fireEvent.contextMenu(screen.getByRole("button", { name: "成员头像 林青 开发" }));
  fireEvent.contextMenu(screen.getByRole("button", { name: "查看成员 林青 开发" }));
  fireEvent.keyDown(screen.getByRole("button", { name: "成员头像 林青 开发" }), { key: "F10", shiftKey: true });
  expect(screen.queryByRole("menu")).toBeNull();
});

it.each(["成员", "模板"])("编辑%s时不再选择或回传旧工具", async kind => {
  const original = { id: "item", name: "林青", role: "开发", provider_id: "p", created_at, tools: ["publish_artifact", "read_artifact"] as unknown as Member["tools"] };
  const save = vi.fn(async (path: string, init: RequestInit) => kind === "成员" ? memberReceipt(path, init) : Response.json({ ...original, workspace_id: "w" }));
  vi.stubGlobal("fetch", save);
  if (kind === "成员") {
    const member: Member = { ...original, project_id: "p", channel_id: "c", status: "active", join_kind: "manual" };
    render(<Members path={channel} providers={[]} members={[member]} profiles={[]} onMention={vi.fn()} onMutation={vi.fn()} />);
    fireEvent.contextMenu(screen.getByRole("button", { name: /成员头像 林青/ }));
    fireEvent.click(screen.getByRole("menuitem", { name: /编辑林青/ }));
  } else {
    const profile: AgentProfile = { ...original, workspace_id: "w", updated_at: created_at };
    render(<Profiles profiles={[profile]} providers={[]} onMutation={vi.fn()} />);
    fireEvent.click(screen.getByRole("button", { name: "编辑模板" }));
  }
  const button = screen.getByRole("button", { name: kind === "成员" ? "保存成员" : "保存更改" });
  expect(screen.queryByText("工具权限")).toBeNull();
  expect(screen.queryByRole("checkbox")).toBeNull();
  fireEvent.click(button);
  await waitFor(() => expect(save).toHaveBeenCalledOnce());
  expect(JSON.parse(String(save.mock.calls[0][1].body))).not.toHaveProperty("tools");
});

it("编辑成员时不回传旧资料中的工作目录", async () => {
  const member = {
    project_id: "p", channel_id: "c", id: "a", name: "林青", role: "开发", provider_id: "test", created_at,
    status: "active", join_kind: "manual", workspace: "/retired-member-directory",
  } as const;
  const save = vi.fn(memberReceipt);
  vi.stubGlobal("fetch", save);
  render(<Members path={channel} providers={[]} members={[member]} profiles={[]} onMention={vi.fn()} onMutation={vi.fn()} />);
  fireEvent.contextMenu(screen.getByRole("button", { name: /成员头像 林青/ }));
  fireEvent.click(screen.getByRole("menuitem", { name: /编辑林青/ }));
  fireEvent.change(screen.getByRole("textbox", { name: "角色" }), { target: { value: "测试" } });
  fireEvent.click(screen.getByRole("button", { name: "保存成员" }));
  await waitFor(() => expect(save).toHaveBeenCalledOnce());
  const [path, init] = save.mock.calls[0];
  expect(path).toBe(channel + "/members/a");
  expect(init.method).toBe("PATCH");
  const body = JSON.parse(String(init.body));
  expect(body.role).toBe("测试");
  expect(body).not.toHaveProperty("workspace");
});

it("从受限模板添加成员时沿用服务端工具范围", async () => {
  const profile: AgentProfile = {
    id: "template", workspace_id: "w", name: "林青", role: "开发", provider_id: "p",
    tools: ["list_members"], created_at, updated_at: created_at,
  };
  const save = vi.fn(memberReceipt);
  vi.stubGlobal("fetch", save);
  render(<Members path={channel} providers={[]} members={[]} profiles={[profile]} onMention={vi.fn()} onMutation={vi.fn()} />);
  fireEvent.click(screen.getByRole("button", { name: "添加 Bot" }));
  fireEvent.click(screen.getByRole("menuitem", { name: "浏览模板" }));
  fireEvent.click(screen.getByText(profile.name!));
  expect(screen.getByLabelText("名称")).toHaveValue("林青");
  expect(screen.queryByText("工具权限")).toBeNull();
  expect(screen.queryByRole("checkbox")).toBeNull();
  fireEvent.click(screen.getByRole("button", { name: "保存成员" }));
  await waitFor(() => expect(save).toHaveBeenCalledOnce());
  const body = JSON.parse(String(save.mock.calls[0][1].body));
  expect(body.profile_id).toBe(profile.id);
  expect(body).not.toHaveProperty("tools");
});

it("成员操作按键盘顺序打开、取消移出并返回同一人，已退出成员不显示操作", () => {
  const member: Member = {
    project_id: "p", channel_id: "c", id: "a", name: "蓝鲸", role: "开发", status: "active", join_kind: "manual", created_at,
  };
  render(<Members path={channel} providers={[]} profiles={[]} onMutation={vi.fn()} onMention={vi.fn()}
    members={[{ ...member, id: "b", name: "林青", status: "left" }, member]} />);
  expect(screen.queryByRole("button", { name: /成员操作 林青/ })).toBeNull();
  const trigger = screen.getByRole("button", { name: /成员头像 蓝鲸/ });
  expect(screen.queryByRole("menu")).toBeNull();
  fireEvent.keyDown(trigger, { key: "ContextMenu" });
  fireEvent.keyDown(screen.getByRole("menuitem", { name: /^提及/ }), { key: "ArrowDown" });
  const edit = screen.getByRole("menuitem", { name: /编辑蓝鲸/ });
  expect(edit).toHaveFocus();
  fireEvent.keyDown(edit, { key: "ArrowDown" });
  const avatar = screen.getByRole("menuitem", { name: /^更换头像/ });
  expect(avatar).toHaveFocus();
  fireEvent.keyDown(avatar, { key: "ArrowDown" });
  const remove = screen.getByRole("menuitem", { name: /将蓝鲸移出频道/ });
  expect(remove).toHaveFocus();
  fireEvent.keyDown(remove, { key: "Escape" });
  expect(trigger).toHaveFocus();
  fireEvent.contextMenu(trigger);
  fireEvent.click(screen.getByRole("menuitem", { name: /将蓝鲸移出频道/ }));
  expect(screen.getByText("确认将蓝鲸移出频道？")).toBeVisible();
  const cancel = screen.getByRole("button", { name: "取消" });
  expect(cancel).toHaveFocus();
  fireEvent.click(cancel);
  expect(trigger).toHaveFocus();
  expect(screen.queryByRole("button", { name: "确认移出蓝鲸" })).toBeNull();
  fireEvent.contextMenu(trigger);
  fireEvent.click(screen.getByRole("menuitem", { name: /编辑蓝鲸/ }));
  const name = screen.getByRole("textbox", { name: "名称" });
  expect(name).toHaveFocus();
  expect(name).toHaveValue("蓝鲸");
  fireEvent.click(screen.getByRole("button", { name: "关闭" }));
  expect(screen.getByRole("button", { name: /成员头像 蓝鲸/ })).toHaveFocus();
});

const pi: ProviderStatus = {
  ...providerStatus, id: "pi", display_name: "Pi", install: "installed", account: "logged_in", transport: "rpc", checked_at: created_at,
  capabilities: { ...providerStatus.capabilities, connection_config: true },
  connection: { candidates: [{ provider: "gateway", model: "group/deepseek" }, { provider: "gateway", model: "group/second" }] },
};
const codex = { ...pi, id: "codex", display_name: "Codex", transport: "app-server", capabilities: providerStatus.capabilities, connection: undefined };

const pickerTrigger = () => screen.getByRole("button", { name: /^选择 Agent/ });
const pickerSearch = () => screen.getByRole("searchbox", { name: "搜索所有 Agent 和模型" });
const pick = (name: string | RegExp) => fireEvent.click(screen.getByRole("button", { name }));
const choose = (name: string) => fireEvent.click(screen.getByRole("radio", { name }));

it("成员编辑忽略遮罩和输入法取消，逐层收起头像和离开确认，退场时可重开同一成员", async () => {
  const member = { project_id: "p", channel_id: "c", id: "a", name: "林青", provider_id: "pi",
    status: "active", join_kind: "manual", created_at } as const;
  render(<Members path={channel} members={[member]} profiles={[]} providers={[pi]} onMutation={vi.fn()} onMention={vi.fn()} />);
  const trigger = screen.getByRole("button", { name: "设置 林青 的 Agent" });
  fireEvent.click(trigger);
  const dialog = screen.getByRole("dialog", { name: "编辑成员" });
  const cancel = () => fireEvent(dialog, new Event("cancel", { cancelable: true }));
  const name = screen.getByLabelText("名称");
  fireEvent.pointerDown(dialog);
  fireEvent.click(dialog, { detail: 1 });
  fireEvent.compositionStart(name);
  expect(cancel()).toBe(false);
  expect(name).toHaveFocus();
  fireEvent.compositionEnd(name);
  fireEvent.change(name, { target: { value: "草稿" } });
  pick("选择头像");
  cancel();
  expect(screen.getByRole("button", { name: "选择头像" })).toHaveFocus();
  expect(screen.queryByRole("button", { name: "继续编辑" })).toBeNull();
  cancel();
  expect(screen.getByRole("button", { name: "继续编辑" })).toHaveFocus();
  cancel();
  expect(screen.getByRole("button", { name: "关闭" })).toHaveFocus();
  expect(name).toHaveValue("草稿");
  const finish = holdDialogExit(dialog);
  cancel();
  pick("放弃修改");
  expect(dialog).toBeInTheDocument();
  expect(trigger).toHaveFocus();
  fireEvent.click(trigger);
  const fresh = screen.getByLabelText("名称");
  expect(fresh).toHaveValue("林青");
  fireEvent.change(fresh, { target: { value: "重新编辑" } });
  await act(async () => finish());
  expect(fresh).toHaveValue("重新编辑");
  expect(fresh).toHaveFocus();
});

it("成员表单只要求名称和 Agent，逐项提示并保留技能、角色和选择", async () => {
  const save = vi.fn(memberReceipt);
  const refresh = vi.fn();
  vi.stubGlobal("fetch", save);
  render(<Members path={channel} members={[]} profiles={[]} providers={[pi]} onMutation={refresh} onMention={vi.fn()} />);
  pick("添加 Bot");
  fireEvent.click(screen.getByRole("menuitem", { name: "从空白开始" }));
  const name = screen.getByLabelText("名称");
  pick("添加技能");
  expect(screen.queryByText("未保存")).toBeNull();
  fireEvent.change(screen.getByLabelText("技能"), { target: { value: " 设计，校对,\n写作 " } });
  expect(screen.getByLabelText("技能")).toHaveValue("写作 ");
  fireEvent.keyDown(screen.getByLabelText("技能"), { key: "Enter" });
  expect(save).not.toHaveBeenCalled();
  fireEvent.change(name, { target: { value: "   " } });
  pick("保存成员");
  expect(name).toHaveFocus();
  expect(name).toHaveAccessibleDescription("请输入成员名称。");
  expect(pickerTrigger()).toHaveAccessibleDescription("请选择 Agent。");
  fireEvent.change(name, { target: { value: "蓝鲸" } });
  expect(name).not.toHaveAttribute("aria-invalid");
  pick("保存成员");
  expect(pickerTrigger()).toHaveFocus();
  expect(save).not.toHaveBeenCalled();
  fireEvent.click(pickerTrigger());
  pick("Pi");
  pick("应用选择");
  expect(pickerTrigger()).not.toHaveAttribute("aria-invalid");
  expect(screen.getByText("未保存")).toBeVisible();
  pick("关闭");
  expect(screen.getByRole("button", { name: "继续编辑" })).toHaveFocus();
  pick("继续编辑");
  expect(screen.getByRole("button", { name: "移除 设计" })).toBeVisible();
  expect(screen.getByRole("button", { name: "移除 校对" })).toBeVisible();
  expect(screen.getByRole("button", { name: "移除 写作" })).toBeVisible();
  expect(screen.getByLabelText("技能")).toHaveValue("");
  expect(screen.getByLabelText("角色")).toHaveValue("");
  expect(screen.getByRole("button", { name: "保存成员" })).toHaveProperty("type", "submit");
  fireEvent.compositionStart(name);
  fireEvent.submit(name.closest("form")!);
  expect(save).not.toHaveBeenCalled();
  fireEvent.compositionEnd(name);
  pick("保存成员");
  await waitFor(() => expect(refresh).toHaveBeenCalledOnce());
  expect(save).toHaveBeenCalledOnce();
  expect(JSON.parse(String(save.mock.calls[0][1].body))).toEqual({
    name: "蓝鲸", provider_id: "pi", model: "", thinking_level: "", lifecycle: "permanent", skills: ["设计", "校对", "写作"],
  });
});

it.each([{ id: "另一位" }, { status: "left" }, { channel_id: "其他频道" }, { name: "旧名" }])(
  "错误的成员回执 %j 不更新头像，重试沿用同一份请求和键", async patch => {
    const member: Member = { id: "one", project_id: "p", channel_id: "c", name: "林青", provider_id: "pi",
      role: "校对", skills: ["阅读", "勘误"], status: "active", join_kind: "manual", created_at };
    const save = vi.fn(memberReceipt).mockResolvedValueOnce(Response.json({ ...member, ...patch }));
    vi.stubGlobal("fetch", save);
    const refresh = vi.fn();
    render(<Members path={channel} members={[member]} profiles={[]} providers={[pi]} onMutation={refresh} onMention={vi.fn()} />);
    pick("设置 林青 的 Agent");
    expect(screen.getByRole("button", { name: "移除 阅读" })).toBeVisible();
    expect(screen.getByRole("button", { name: "移除 勘误" })).toBeVisible();
    pick("选择头像");
    choose("花瓣");
    pick("收起头像选项");
    pick("保存成员");
    expect(await screen.findByRole("alert")).toHaveTextContent("回执与原请求不符");
    expect(screen.getByLabelText("名称")).toBeDisabled();
    expect(screen.getByLabelText("角色")).toHaveValue("校对");
    expect(localStorage.getItem("aw:v1:avatar:one")).toBeNull();
    expect(localStorage.getItem("aw:v1:avatar:另一位")).toBeNull();
    expect(refresh).not.toHaveBeenCalled();
    pick("关闭");
    expect(screen.getByRole("button", { name: "留在此处" })).toHaveFocus();
    pick("留在此处");
    pick("原样重试");
    await waitFor(() => expect(refresh).toHaveBeenCalledOnce());
    const [[a, first], [b, second]] = save.mock.calls;
    expect([a, b]).toEqual([channel + "/members/one", channel + "/members/one"]);
    expect(second.body).toBe(first.body);
    const key = new Headers(first.headers).get("Idempotency-Key");
    expect(key).toBeTruthy();
    expect(new Headers(second.headers).get("Idempotency-Key")).toBe(key);
    expect(JSON.parse(localStorage.getItem("aw:v1:avatar:one")!)).toMatchObject({ shape: "flower" });
  },
);

it("从空白添加成员时先预览头像，成员保存成功后才按返回的身份在本地保存", async () => {
  const save = vi.fn()
    .mockResolvedValueOnce(Response.json({ error: { message: "名称已使用" } }, { status: 409 }))
    .mockImplementationOnce(memberReceipt);
  vi.stubGlobal("fetch", save);
  const onMutation = vi.fn();
  render(<Members path={channel} members={[]} profiles={[]} providers={[pi]} onMutation={onMutation} onMention={vi.fn()} />);
  pick("添加 Bot");
  fireEvent.click(screen.getByRole("menuitem", { name: "从空白开始" }));
  const name = screen.getByLabelText("名称");
  expect(name).toHaveFocus();
  fireEvent.change(name, { target: { value: "蓝鲸" } });
  fireEvent.change(screen.getByLabelText("角色"), { target: { value: "开发" } });
  expect(screen.queryByRole("textbox", { name: "技能" })).toBeNull();
  pick("添加技能");
  expect(screen.getByRole("textbox", { name: "技能" })).toHaveFocus();
  fireEvent.change(screen.getByLabelText(/技能/), { target: { value: "go，sqlite" } });
  fireEvent.click(pickerTrigger());
  pick("Pi");
  pick("gateway/group/second");
  pick("应用选择");
  const trigger = screen.getByRole("button", { name: "选择头像" });
  expect(trigger).toHaveAttribute("data-tip", "换头像");
  expect(trigger).toHaveAccessibleDescription("自动头像示例，保存成员后自动分配");
  expect(name).toBeRequired();
  expect(screen.getByText("名称")).toBeVisible();
  fireEvent.click(trigger);
  expect(screen.queryByRole("radio", { checked: true })).toBeNull();
  choose("蓝色");
  choose("南瓜");
  expect(trigger).toHaveAccessibleDescription("橙色南瓜 固定橙色，头像仅存此浏览器");
  expect(screen.queryByRole("group", { name: "颜色" })).toBeNull();
  fireEvent.keyDown(screen.getByRole("radio", { name: "南瓜" }), { key: "Escape", isComposing: true, keyCode: 229 });
  expect(trigger).toHaveAttribute("aria-expanded", "true");
  choose("花瓣");
  expect(screen.getByRole("radio", { name: "蓝色" })).toBeChecked();
  choose("黑色");
  expect(screen.getByRole("img", { name: "预览 黑色花瓣" }).querySelector("svg")).toHaveAttribute("fill", "#000");
  fireEvent.keyDown(screen.getByRole("radio", { name: "黑色" }), { key: "Escape" });
  expect(trigger).toHaveFocus();
  expect(trigger).toHaveAttribute("aria-expanded", "false");
  expect(save).not.toHaveBeenCalled();
  pick("保存成员");
  expect(await screen.findByRole("alert")).toHaveTextContent("名称已使用");
  expect(localStorage.getItem("aw:v1:avatar:new-member")).toBeNull();
  expect(onMutation).not.toHaveBeenCalled();
  fireEvent.change(name, { target: { value: "小蓝" } });
  pick("选择头像");
  expect(screen.getByRole("radio", { name: "花瓣" })).toBeChecked();
  expect(screen.getByRole("radio", { name: "黑色" })).toBeChecked();
  pick("保存成员");
  await waitFor(() => expect(onMutation).toHaveBeenCalledOnce());
  expect(save).toHaveBeenCalledTimes(2);
  const [path, init] = save.mock.calls[1];
  expect([path, init.method]).toEqual([channel + "/members", "POST"]);
  expect(JSON.parse(init.body)).toEqual({
    name: "小蓝", role: "开发", provider_id: "pi", model: "gateway/group/second", thinking_level: "",
    skills: ["go", "sqlite"], lifecycle: "permanent",
  });
  expect(JSON.parse(localStorage.getItem("aw:v1:avatar:new-member")!)).toEqual({ shape: "flower", tint: "black" });
  expect(localStorage.getItem("aw:v1:avatar:bot")).toBeNull();
});

const template: AgentProfile = {
  id: "template", workspace_id: "w", name: "林青", role: "开发", provider_id: "pi", created_at, updated_at: created_at,
};

it("搜索模板保留服务商分组名称和已存值，唯一匹配只在输入法结束后预填", () => {
  const item = { ...template, model: "gateway/team/retired", thinking_level: "原强度" };
  const save = vi.fn();
  vi.stubGlobal("fetch", save);
  render(<Members path={channel} members={[]} profiles={[item, { ...item, id: "old", archived_at: created_at },
    { ...template, id: "other", name: "小李", role: "整理", provider_id: "codex" }]}
    providers={[{ ...pi, display_name: "本机服务" }, codex]} onMutation={vi.fn()} onMention={vi.fn()} />);
  pick("添加 Bot");
  fireEvent.click(screen.getByRole("menuitem", { name: "浏览模板" }));
  const input = screen.getByRole("searchbox", { name: "搜索模板" });
  expect(input).toHaveFocus();
  expect(screen.getByText("pi gateway")).toBeVisible();
  expect(screen.getAllByRole("button", { name: /林青/ })).toHaveLength(1);
  fireEvent.keyDown(input, { key: "Enter" });
  expect(input).toBeVisible();
  for (const value of ["开发", "本机服务", "TEAM", " PI "]) {
    fireEvent.change(input, { target: { value } });
    const single = screen.getByRole("group", { name: "pi gateway" });
    expect(single).toHaveTextContent("本机服务 (pi) gateway/team/retired 原强度");
    expect(screen.queryByText("pi gateway")).toBeNull();
    expect(screen.queryByText("小李")).toBeNull();
  }
  fireEvent.keyDown(input, { key: "Enter", isComposing: true });
  fireEvent.keyDown(input, { key: "Enter", keyCode: 229 });
  expect(input).toHaveFocus();
  fireEvent.keyDown(input, { key: "Enter" });
  expect(screen.getByLabelText("名称")).toHaveValue(item.name);
  expect(screen.getByLabelText("名称")).toHaveFocus();
  expect(save).not.toHaveBeenCalled();
});

it("模板读取与空状态分开，失败可以重读，始终保留空白创建", () => {
  const retry = vi.fn();
  const view = (loading: boolean, error?: string, profiles: AgentProfile[] = []) =>
    <Members path={channel} members={[]} profiles={profiles} providers={[pi]}
      catalog={{ loading, error, retry }} onMutation={vi.fn()} onMention={vi.fn()} />;
  const { rerender } = render(view(true));
  pick("添加 Bot");
  fireEvent.click(screen.getByRole("menuitem", { name: "浏览模板" }));
  const input = screen.getByRole("searchbox");
  expect(screen.getByText("正在读取模板…")).toBeVisible();
  expect(screen.queryByText("暂无可用模板")).toBeNull();
  rerender(view(false, "权限不足", [template]));
  expect(screen.getByRole("alert")).toHaveTextContent("权限不足");
  expect(screen.queryByRole("button", { name: /林青/ })).toBeNull();
  pick("重新读取模板");
  expect(retry).toHaveBeenCalledOnce();
  rerender(view(false));
  fireEvent.change(input, { target: { value: "   " } });
  expect(screen.getByText("暂无可用模板")).toBeVisible();
  rerender(view(false, undefined, [template]));
  fireEvent.change(input, { target: { value: "其他人" } });
  expect(screen.getByText("没有匹配的模板")).toBeVisible();
  pick("从空白开始");
  expect(screen.getByLabelText("名称")).toHaveValue("");
  expect(screen.queryByText("更换模板")).toBeNull();
});

it("成员表单核对模板失败只重读目录，保留改过的姓名并禁止提交", () => {
  const retry = vi.fn();
  const send = vi.fn();
  vi.stubGlobal("fetch", send);
  const view = (error?: string) => <Members path={channel} members={[]} profiles={[template]} providers={[pi]}
    catalog={{ loading: false, error, retry }} onMutation={vi.fn()} onMention={vi.fn()} />;
  const { rerender } = render(view());
  pick("添加 Bot");
  fireEvent.click(screen.getByRole("menuitem", { name: "浏览模板" }));
  pick(/林青/);
  const input = screen.getByLabelText("名称");
  fireEvent.change(input, { target: { value: "当前草稿" } });
  rerender(view("目录暂不可用"));
  expect(screen.getByRole("alert")).toHaveTextContent("模板核对失败，目录暂不可用");
  expect(screen.getByRole("button", { name: "保存成员" })).toBeDisabled();
  pick("重新读取模板");
  expect(retry).toHaveBeenCalledOnce();
  rerender(view());
  expect(input).toHaveValue("当前草稿");
  expect(screen.getByRole("button", { name: "保存成员" })).toBeEnabled();
  expect(send).not.toHaveBeenCalled();
});

it("更换模板前保留原稿，旧模板更新或归档后禁止提交，确认选择才重新预填", () => {
  const send = vi.fn();
  vi.stubGlobal("fetch", send);
  const view = (profile: AgentProfile) =>
    <Members path={channel} members={[]} profiles={[profile]} providers={[pi]} onMutation={vi.fn()} onMention={vi.fn()} />;
  const { rerender } = render(view({ ...template, skills: ["csv"] }));
  pick("添加 Bot");
  fireEvent.click(screen.getByRole("menuitem", { name: "浏览模板" }));
  pick(/林青/);
  const input = screen.getByLabelText("名称");
  fireEvent.change(input, { target: { value: "当前草稿" } });
  fireEvent.change(screen.getByLabelText("技能"), { target: { value: "review，草稿" } });
  pick("更换模板");
  expect(screen.getByText(/会重填资料，并重置头像草稿/)).toBeVisible();
  expect(screen.queryByRole("textbox", { name: "名称" })).toBeNull();
  pick("返回成员表单");
  expect(screen.getByRole("button", { name: "更换模板" })).toHaveFocus();
  expect(input).toHaveValue("当前草稿");
  expect(screen.getByRole("button", { name: "移除 csv" })).toBeVisible();
  expect(screen.getByRole("button", { name: "移除 review" })).toBeVisible();
  expect(screen.getByLabelText("技能")).toHaveValue("草稿");
  rerender(view({ ...template, name: "第二版", skills: ["go"], updated_at: "2026-12-04T10:00:00Z" }));
  expect(screen.getByRole("alert")).toHaveTextContent("预设模板已更新");
  fireEvent.submit(input.closest("form")!);
  expect(send).not.toHaveBeenCalled();
  expect(input).toHaveValue("当前草稿");
  pick("更换模板");
  pick(/第二版/);
  expect(screen.getByLabelText("名称")).toHaveValue("第二版");
  expect(screen.getByRole("button", { name: "移除 go" })).toBeVisible();
  expect(screen.queryByRole("button", { name: /移除 (csv|review)/ })).toBeNull();
  expect(screen.getByLabelText("技能")).toHaveValue("");
  rerender(view({ ...template, archived_at: created_at }));
  expect(screen.getByRole("alert")).toHaveTextContent("预设模板已不可用");
  expect(screen.getByRole("button", { name: /^保存/ })).toBeDisabled();
  pick("更换模板");
  pick("从空白开始");
  expect(screen.getByLabelText("名称")).toHaveValue("");
  expect(send).not.toHaveBeenCalled();
});

it("切换模板或恢复默认时清除新成员的头像草稿，保存后自动分配", async () => {
  const save = vi.fn(memberReceipt);
  vi.stubGlobal("fetch", save);
  const onMutation = vi.fn();
  render(<Members path={channel} members={[]} profiles={[template, { ...template, id: "second", name: "蓝鲸" }]}
    providers={[pi]} onMutation={onMutation} onMention={vi.fn()} />);
  pick("添加 Bot");
  fireEvent.click(screen.getByRole("menuitem", { name: "浏览模板" }));
  pick(/林青/);
  pick("选择头像");
  choose("南瓜");
  expect(screen.getByRole("img", { name: "预览 橙色南瓜" })).toBeVisible();
  expect(screen.queryByRole("group", { name: "颜色" })).toBeNull();
  pick("更换模板");
  pick(/蓝鲸/);
  expect(screen.getByLabelText("名称")).toHaveFocus();
  expect(screen.getByRole("button", { name: "选择头像" })).toHaveAccessibleDescription("自动头像示例，保存成员后自动分配");
  pick("选择头像");
  choose("爱心");
  pick("恢复默认头像");
  expect(screen.queryByRole("radio", { checked: true })).toBeNull();
  pick("收起头像选项");
  expect(screen.getByRole("button", { name: "选择头像" })).toHaveFocus();
  pick("保存成员");
  await waitFor(() => expect(onMutation).toHaveBeenCalledOnce());
  expect(save).toHaveBeenCalledOnce();
  expect(JSON.parse(String(save.mock.calls[0][1].body))).toMatchObject({ name: "蓝鲸", profile_id: "second" });
  expect(localStorage.getItem("aw:v1:avatar:new-member")).toBeNull();
  expect(localStorage.getItem("aw:v1:avatar:second")).toBeNull();
});

it("编辑成员沿用现有头像，关闭丢弃改动，保存才更换或恢复默认", async () => {
  const member: Member = { project_id: "p", channel_id: "c", id: "avatar-test", name: "蓝鲸", provider_id: "pi",
    status: "active", lifecycle: "temporary", join_kind: "manual", created_at };
  const key = "aw:v1:avatar:avatar-test";
  const original = JSON.stringify({ shape: "pumpkin", tint: "green" });
  localStorage.setItem(key, original);
  const save = vi.fn(memberReceipt);
  vi.stubGlobal("fetch", save);
  const onMutation = vi.fn();
  render(<Members path={channel} members={[member]} profiles={[]} providers={[pi]} onMutation={onMutation} onMention={vi.fn()} />);
  pick("设置 蓝鲸 的 Agent");
  expect(screen.getByRole("img", { name: "预览 橙色南瓜" })).toBeVisible();
  pick("选择头像");
  choose("花瓣");
  expect(screen.getByRole("img", { name: "预览 绿色花瓣" })).toBeVisible();
  pick("关闭");
  expect(screen.getByRole("button", { name: "继续编辑" })).toHaveFocus();
  pick("放弃修改");
  expect(save).not.toHaveBeenCalled();
  expect(localStorage.getItem(key)).toBe(original);
  pick("设置 蓝鲸 的 Agent");
  pick("选择头像");
  choose("叶子");
  pick("保存成员");
  await waitFor(() => expect(onMutation).toHaveBeenCalledOnce());
  const [path, init] = save.mock.calls[0];
  expect([path, init.method]).toEqual([channel + "/members/avatar-test", "PATCH"]);
  expect(JSON.parse(String(init.body))).toMatchObject({ name: "蓝鲸", provider_id: "pi", lifecycle: "temporary" });
  expect(JSON.parse(localStorage.getItem(key)!)).toEqual({ shape: "leaf", tint: "green" });
  pick("设置 蓝鲸 的 Agent");
  pick("选择头像");
  pick("恢复默认头像");
  expect(screen.getByRole("img", { name: "预览 蓝色云朵" })).toBeVisible();
  pick("保存成员");
  await waitFor(() => expect(onMutation).toHaveBeenCalledTimes(2));
  expect(localStorage.getItem(key)).toBeNull();
});

it("成员已创建但浏览器无法保存头像时只提示重新设置头像，不再提供保存成员入口", async () => {
  const setItem = Storage.prototype.setItem;
  vi.spyOn(Storage.prototype, "setItem").mockImplementation(function (this: Storage, key, value) {
    if (key.startsWith("aw:v1:avatar:")) throw new Error("存储空间不足");
    setItem.call(this, key, value);
  });
  const save = vi.fn(memberReceipt);
  vi.stubGlobal("fetch", save);
  const onMutation = vi.fn();
  render(<Members path={channel} members={[]} profiles={[template]} providers={[pi]} onMutation={onMutation} onMention={vi.fn()} />);
  pick("添加 Bot");
  fireEvent.click(screen.getByRole("menuitem", { name: "浏览模板" }));
  pick(/林青/);
  pick("选择头像");
  choose("叶子");
  pick("保存成员");
  expect(await screen.findByRole("alert")).toHaveTextContent("成员已保存，头像未存入此浏览器");
  expect(screen.queryByRole("button", { name: "保存成员" })).toBeNull();
  expect(screen.getByRole("button", { name: "关闭" })).toHaveFocus();
  pick("关闭");
  expect(screen.queryByRole("dialog")).toBeNull();
  expect(save).toHaveBeenCalledOnce();
  expect(onMutation).toHaveBeenCalledOnce();
});

it("名单的设置按钮可以更换 Agent 并保存到当前成员", async () => {
  const save = vi.fn(memberReceipt);
  vi.stubGlobal("fetch", save);
  const member: Member = { project_id: "p", channel_id: "c", id: "a", name: "蓝鲸",
    provider_id: "pi", status: "active", join_kind: "manual", created_at };
  render(<Members path={channel} providers={[pi, codex]} profiles={[]} onMutation={vi.fn()} onMention={vi.fn()} members={[member]} />);
  pick("设置 蓝鲸 的 Agent");
  fireEvent.click(pickerTrigger());
  pick("Codex");
  pick("应用选择");
  pick("保存成员");
  await waitFor(() => expect(save).toHaveBeenCalledTimes(1));
  const [path, req] = save.mock.calls[0];
  expect([path, req.method]).toEqual([channel + "/members/a", "PATCH"]);
  expect(JSON.parse(String(req.body))).toMatchObject({ name: "蓝鲸", provider_id: "codex" });
});

it("用键盘搜索和选择 Agent，取消搜索保留原值，人工终端不参与选择", async () => {
  const save = vi.fn(memberReceipt);
  vi.stubGlobal("fetch", save);
  render(<Members path={channel} providers={[pi, codex, { ...pi, id: "sh", display_name: "终端", transport: "pty" }]}
    profiles={[]} members={[]} onMention={vi.fn()} onMutation={vi.fn()} />);
  fireEvent.click(screen.getByRole("button", { name: "添加 Bot" }));
  fireEvent.click(screen.getByRole("menuitem", { name: "从空白开始" }));
  fireEvent.change(screen.getByLabelText("名称"), { target: { value: "蓝鲸" } });
  const trigger = pickerTrigger();
  fireEvent.keyDown(trigger, { key: "ArrowDown" });
  const search = pickerSearch();
  expect(document.querySelectorAll("dialog[open]")).toHaveLength(1);
  await waitFor(() => expect(search).toHaveFocus());
  expect(screen.queryByRole("button", { name: /终端/ })).toBeNull();
  fireEvent.keyDown(search, { key: "ArrowDown" });
  const first = screen.getByRole("button", { name: "Pi" });
  expect(first).toHaveFocus();
  fireEvent.keyDown(first, { key: "ArrowDown" });
  expect(screen.getByRole("button", { name: "Codex" })).toHaveFocus();
  pick("Codex");
  pick("应用选择");
  expect(trigger).toHaveTextContent("Codex");
  expect(trigger).toHaveFocus();
  expect(screen.getByLabelText("名称")).toHaveValue("蓝鲸");
  fireEvent.click(trigger);
  fireEvent.change(pickerSearch(), { target: { value: "PI" } });
  expect(screen.getByRole("button", { name: "Pi" })).toBeVisible();
  expect(screen.queryByRole("button", { name: "Codex" })).toBeNull();
  fireEvent.keyDown(pickerSearch(), { key: "Enter", isComposing: true });
  expect(pickerSearch()).toHaveValue("PI");
  fireEvent.keyDown(pickerSearch(), { key: "Escape" });
  await waitFor(() => expect(screen.queryByRole("dialog", { name: "选择 Agent 和模型" })).toBeNull());
  expect(trigger).toHaveFocus();
  expect(trigger).toHaveTextContent("Codex");
  expect(save).not.toHaveBeenCalled();
  fireEvent.click(screen.getByRole("button", { name: "保存成员" }));
  await waitFor(() => expect(save).toHaveBeenCalledOnce());
  expect(JSON.parse(String(save.mock.calls[0][1].body))).toMatchObject({ provider_id: "codex" });
});

it("Pi 模板可覆盖模型或沿用 Agent 设置，切换 Agent 不带入旧模型", async () => {
  const profile: AgentProfile = {
    id: "template", workspace_id: "w", name: "林青", role: "开发", provider_id: "pi", model: "gateway/group/second",
    tools: [], created_at, updated_at: created_at,
  };
  const save = vi.fn(async (_path: string, init: RequestInit) => Response.json({ ...profile, ...JSON.parse(String(init.body)) }));
  vi.stubGlobal("fetch", save);
  const onMutation = vi.fn();
  render(<Profiles profiles={[profile]} providers={[pi, codex]} onMutation={onMutation} />);
  for (const model of ["gateway/group/deepseek", ""]) {
    fireEvent.click(screen.getByRole("button", { name: "编辑模板" }));
    expect(pickerTrigger()).toHaveTextContent("gateway/group/second");
    fireEvent.click(pickerTrigger());
    pick("Codex");
    expect(screen.getByRole("button", { name: /沿用 Agent 默认模型/ })).toHaveAttribute("aria-pressed", "true");
    pick("Pi");
    pick(model || "沿用 Agent 默认模型");
    pick("应用选择");
    fireEvent.click(screen.getByRole("button", { name: "保存更改" }));
    await screen.findByRole("button", { name: "编辑模板" });
    expect(JSON.parse(String(save.mock.calls.at(-1)?.[1].body))).toMatchObject({ model, provider_id: "pi" });
  }
  expect(onMutation).toHaveBeenCalledTimes(2);
});

it("存储被拒后独立编辑器保留选择并可原地重试，不发出成员请求", () => {
  const person: Member = {
    project_id: "p", channel_id: "c", id: "portrait", name: "田田", status: "active", join_kind: "manual", created_at,
  };
  const mutate = vi.fn();
  const send = vi.fn();
  vi.stubGlobal("fetch", send);
  render(<Members path={channel} members={[person]} providers={[]} profiles={[]} onMutation={mutate} onMention={vi.fn()} />);
  const trigger = screen.getByRole("button", { name: "成员头像 田田" });
  fireEvent.contextMenu(trigger);
  fireEvent.click(screen.getByRole("menuitem", { name: /^更换头像/ }));
  choose("绿色");
  choose("南瓜");
  expect(screen.getByText("固定橙色，头像仅存此浏览器")).toBeVisible();
  const write = vi.spyOn(Storage.prototype, "setItem").mockImplementationOnce(() => { throw new Error("存储受限"); });
  pick("保存头像");
  expect(screen.getByRole("alert")).toHaveTextContent("本地存储权限");
  expect(screen.getByRole("radio", { name: "南瓜" })).toBeChecked();
  expect(localStorage.getItem("aw:v1:avatar:portrait")).toBeNull();
  pick("保存头像");
  expect(write).toHaveBeenCalledTimes(2);
  expect(JSON.parse(localStorage.getItem("aw:v1:avatar:portrait")!)).toEqual({ shape: "pumpkin", tint: "green" });
  expect(trigger).toHaveFocus();
  expect(send).not.toHaveBeenCalled();
  expect(mutate).not.toHaveBeenCalled();
});

it("按成员身份预览、保存和恢复头像，不会修改同名队友或提交成员资料", () => {
  const member: Member = {
    project_id: "p", channel_id: "c", id: "avatar-test", name: "蓝鲸", role: "开发", status: "active", join_kind: "manual", created_at,
  };
  const teammate = { ...member, id: "avatar-other", role: "校对" };
  const save = vi.fn();
  const open = () => {
    fireEvent.contextMenu(screen.getByRole("button", { name: /成员头像 蓝鲸 开发/ }));
    fireEvent.click(screen.getByRole("menuitem", { name: /^更换头像/ }));
  };
  const look = (role: string) => {
    const avatar = screen.getByRole("button", { name: "成员头像 蓝鲸 " + role }).querySelector("svg.avatar-art")!;
    return [avatar.getAttribute("data-shape"), avatar.getAttribute("fill")];
  };
  const list = (members: Member[]) => <MemberIdentities members={members}>
    <Members path={channel} providers={[]} profiles={[]} onMutation={save} onMention={vi.fn()} members={members} />
  </MemberIdentities>;
  const mounted = render(list([member, teammate]));
  const original = look("开发"), other = look("校对");
  open();
  expect(within(screen.getByRole("group", { name: "造型" })).getAllByRole("radio")).toHaveLength(26);
  expect(within(screen.getByRole("group", { name: "颜色" })).getAllByRole("radio")).toHaveLength(11);
  choose("花瓣");
  choose("绿色");
  expect(screen.getByRole("img", { name: "预览 绿色花瓣" })).toBeVisible();
  expect(look("开发")).toEqual(original);
  fireEvent.keyDown(screen.getByRole("radio", { name: "绿色" }), { key: "Escape" });
  expect(screen.getByRole("button", { name: /成员头像 蓝鲸 开发/ })).toHaveFocus();
  open();
  expect(screen.getByRole("img", { name: "预览 蓝色云朵" })).toBeVisible();
  choose("花瓣");
  choose("绿色");
  fireEvent.click(screen.getByRole("button", { name: "保存头像" }));
  expect(look("开发")).toEqual(["flower", "#00C972"]);
  expect(look("校对")).toEqual(other);
  mounted.unmount();
  render(list([teammate, member]));
  expect(look("开发")).toEqual(["flower", "#00C972"]);
  open();
  expect(screen.getByRole("radio", { name: "绿色" })).toBeChecked();
  expect(screen.getByRole("radio", { name: "花瓣" })).toBeChecked();
  choose("南瓜");
  expect(screen.getByRole("img", { name: "预览 橙色南瓜" })).toBeVisible();
  expect(screen.queryByRole("group", { name: "颜色" })).toBeNull();
  fireEvent.click(screen.getByRole("button", { name: "保存头像" }));
  expect(look("开发")).toEqual(["pumpkin", "#FF6700"]);
  open();
  choose("云朵");
  expect(screen.getByRole("img", { name: "预览 绿色云朵" })).toBeVisible();
  fireEvent.click(screen.getByRole("button", { name: "恢复默认" }));
  fireEvent.click(screen.getByRole("button", { name: "保存头像" }));
  expect(look("开发")).toEqual(original);
  expect(localStorage.getItem("aw:v1:avatar:avatar-test")).toBeNull();
  expect(save).not.toHaveBeenCalled();
});

const models = [
  { id: "atlas-mini", name: "Atlas Mini" },
  { id: "atlas", name: "Atlas", is_default: true, thinking_levels: ["low", "high"], default_thinking_level: "low" },
  { id: "swift", name: "Swift", thinking_levels: ["medium", "xhigh"] },
  { id: "legacy", name: "Legacy", is_hidden: true },
];

it("搜索和展开旧版模型，切换模型清空原强度，选择后按 ID 保存", async () => {
  const save = vi.fn(memberReceipt);
  vi.stubGlobal("fetch", save);
  render(<Members path={channel} providers={[{ ...codex, models }, pi]}
    profiles={[]} members={[]} onMention={vi.fn()} onMutation={vi.fn()} />);
  fireEvent.click(screen.getByRole("button", { name: "添加 Bot" }));
  fireEvent.click(screen.getByRole("menuitem", { name: "从空白开始" }));
  fireEvent.change(screen.getByLabelText("名称"), { target: { value: "蓝鲸" } });
  fireEvent.click(pickerTrigger());
  pick("Codex");
  expect(screen.getByRole("button", { name: "Codex" }).querySelector("img")).toHaveAttribute("src", "/brands/codex-color.svg");
  pick("高");
  expect(screen.getByRole("button", { name: /^Atlas .*默认/ })).toBeVisible();
  expect(screen.queryByRole("button", { name: /^Legacy/ })).toBeNull();
  pick(/旧版模型/);
  expect(screen.getByRole("button", { name: /^Legacy/ })).toBeVisible();
  pick(/旧版模型/);
  fireEvent.change(pickerSearch(), { target: { value: "lega" } });
  expect(screen.getByRole("button", { name: /^Legacy/ })).toBeVisible();
  fireEvent.change(pickerSearch(), { target: { value: "atlas" } });
  fireEvent.keyDown(pickerSearch(), { key: "Enter" });
  expect(screen.getByRole("button", { name: /^Atlas .*默认/ })).toHaveAttribute("aria-pressed", "true");
  expect(screen.getByRole("button", { name: "沿用默认" })).toHaveAttribute("aria-pressed", "true");
  pick("高");
  fireEvent.change(pickerSearch(), { target: { value: "sw" } });
  fireEvent.keyDown(pickerSearch(), { key: "Enter" });
  expect(screen.getByRole("button", { name: "沿用默认" })).toHaveAttribute("aria-pressed", "true");
  expect(screen.queryByRole("button", { name: "高" })).toBeNull();
  pick("极高");
  pick("应用选择");
  expect(pickerTrigger()).toHaveTextContent("Codex Swift 极高");
  fireEvent.click(screen.getByRole("button", { name: "保存成员" }));
  await waitFor(() => expect(save).toHaveBeenCalledOnce());
  expect(JSON.parse(String(save.mock.calls[0][1].body))).toMatchObject({ provider_id: "codex", model: "swift", thinking_level: "xhigh" });
});

it("模板的旧模型和强度可保留，也能改回 Agent 默认且不回填", async () => {
  const profile: AgentProfile = {
    id: "template", workspace_id: "w", name: "蓝鲸", role: "开发", provider_id: "codex",
    model: "archived", thinking_level: "original", created_at, updated_at: created_at,
  };
  const save = vi.fn(memberReceipt);
  vi.stubGlobal("fetch", save);
  render(<Members path={channel} providers={[{ ...codex, models }, pi]}
    profiles={[profile]} members={[]} onMention={vi.fn()} onMutation={vi.fn()} />);
  fireEvent.click(screen.getByRole("button", { name: "添加 Bot" }));
  fireEvent.click(screen.getByRole("menuitem", { name: "浏览模板" }));
  fireEvent.click(screen.getByText(profile.name!));
  expect(pickerTrigger()).toHaveTextContent("archived original");
  fireEvent.click(pickerTrigger());
  expect(screen.getByRole("button", { name: /original 已保存/ })).toBeVisible();
  pick(/沿用 Agent/);
  pick("应用选择");
  fireEvent.click(screen.getByRole("button", { name: "保存成员" }));
  await waitFor(() => expect(save).toHaveBeenCalledOnce());
  expect(JSON.parse(String(save.mock.calls[0][1].body))).toMatchObject({
    profile_id: "template", model: "", thinking_level: "", use_runner_model: true, use_runner_thinking_level: true,
  });
});

it("更换 Agent 清空模型和强度，Pi 的本地和自定义模型都不显示 HTTP 提醒", () => {
  const profile: AgentProfile = {
    id: "template", workspace_id: "w", name: "蓝鲸", role: "开发", provider_id: "codex",
    model: "atlas", thinking_level: "high", created_at, updated_at: created_at,
  };
  const local = { ...pi, connection: { candidates: [{ provider: "local", model: "demo", local_http: true }] } };
  render(<Profiles profiles={[profile]} providers={[{ ...codex, models }, local]} onMutation={vi.fn()} />);
  fireEvent.click(screen.getByRole("button", { name: "编辑模板" }));
  expect(pickerTrigger()).toHaveTextContent("Atlas 高");
  fireEvent.click(pickerTrigger());
  pick("Pi");
  expect(screen.queryByRole("group", { name: "推理级别" })).toBeNull();
  pick("local/demo");
  expect(screen.queryByText(/HTTP 会明文传输/)).toBeNull();
  pick(/自定义模型/);
  const custom = screen.getByLabelText("模型 ID");
  expect(custom).toHaveValue("local/demo");
  fireEvent.change(custom, { target: { value: "local/new" } });
  expect(screen.queryByText(/HTTP 会明文传输/)).toBeNull();
  pick("应用选择");
  expect(pickerTrigger()).toHaveTextContent("Pi local/new 默认推理");
  expect(screen.queryByText(/HTTP 会明文传输/)).toBeNull();
});

it("统一搜索跨 Agent 查找多段模型 ID，取消恢复原配置，确认才回填", () => {
  render(<Profiles profiles={[]} providers={[{ ...codex, models }, pi]} onMutation={vi.fn()} />);
  pick(/新建模板/);
  fireEvent.click(pickerTrigger());
  pick("Codex");
  pick("高");
  pick("应用选择");
  for (const action of ["取消", "应用选择"]) {
    fireEvent.click(pickerTrigger());
    fireEvent.change(pickerSearch(), { target: { value: "不存在" } });
    expect(screen.getByRole("status")).toHaveTextContent("没有匹配");
    fireEvent.change(pickerSearch(), { target: { value: "GROUP/DEEP" } });
    pick("gateway/group/deepseek");
    expect(screen.getByRole("button", { name: "Pi" })).toHaveAttribute("aria-pressed", "true");
    expect(screen.queryByRole("button", { name: "高" })).toBeNull();
    pick(action);
    expect(pickerTrigger()).toHaveTextContent(action === "取消" ? "Codex 默认模型 高" : "Pi gateway/group/deepseek 默认推理");
  }
});

it.each(["成员", "模板"])("只为%s选择同一 Agent 的可用账号，保存认证版本", async kind => {
  const providers = [accountDriver("orbit", "轨道")];
  const original = { id: "item", name: "李青", role: "开发", provider_id: "orbit", created_at };
  const fetcher = vi.fn(async (url: string, _init: RequestInit) => Response.json(url.endsWith("/me/accounts") ? [
    { id: "first", label: "甲", provider_id: "orbit", auth_present: true, assignments: [{ owner_id: "item", fixed: true }] },
    { id: "second", label: "乙", provider_id: "orbit", auth_present: true, auth_revision: 3 },
    { id: "third", label: "丙", provider_id: "orbit", paused: true },
    { id: "fourth", label: "丁", provider_id: "claude", auth_present: true },
  ] : { ...original, workspace_id: "w", project_id: "p", channel_id: "c", status: "active" }));
  vi.stubGlobal("fetch", fetcher);
  if (kind === "成员") {
    const member: Member = { ...original, project_id: "p", channel_id: "c", status: "active", join_kind: "manual" };
    render(<Members path={channel} providers={providers} members={[member]} profiles={[]} onMention={vi.fn()} onMutation={vi.fn()} />);
    fireEvent.contextMenu(screen.getByRole("button", { name: /成员头像 李青/ }));
    fireEvent.click(screen.getByRole("menuitem", { name: /编辑李青/ }));
  } else {
    const profile: AgentProfile = { ...original, workspace_id: "w", updated_at: created_at };
    render(<Profiles profiles={[profile]} providers={providers} onMutation={vi.fn()} />);
    fireEvent.click(screen.getByRole("button", { name: "编辑模板" }));
  }
  fireEvent.click(screen.getByRole("button", { name: "查看或切换账号" }));
  const picker = await screen.findByRole("combobox", { name: "执行账号" });
  expect(picker).toHaveValue("first");
  expect(within(picker).getByRole("option", { name: /丙/ })).toBeDisabled();
  expect(within(picker).queryByRole("option", { name: /丁/ })).toBeNull();
  fireEvent.change(picker, { target: { value: "second" } });
  fireEvent.click(screen.getByRole("button", { name: kind === "成员" ? "保存成员" : "保存更改" }));
  await waitFor(() => expect(fetcher).toHaveBeenCalledTimes(2));
  expect(JSON.parse(String(fetcher.mock.calls[1][1].body)).account_policy).toEqual({ account_id: "second", auth_revision: 3 });
});

it.each(["permanent", "temporary"] as const)("名单移出 %s 成员先核对频道和后果，错误回执不刷新名单", async lifecycle => {
  const member: Member = { project_id: "p", channel_id: "c", id: "b", name: "小周", role: "核对", status: "active", join_kind: "manual", lifecycle, created_at };
  const refresh = vi.fn();
  const send = vi.fn().mockResolvedValueOnce(Response.json({ ...member, id: "different", status: "left" }))
    .mockResolvedValueOnce(Response.json({ ...member, status: "left" }));
  vi.stubGlobal("fetch", send);
  render(<Members path="/api/v1/projects/p/channels/c" channel={{ id: "c", project_id: "p", name: "讨论", created_at }} providers={[]} profiles={[]} onMutation={refresh} onMention={vi.fn()}
    members={[member]} />);
  const trigger = screen.getByRole("button", { name: "成员操作 小周" });
  fireEvent.click(trigger);
  const menu = screen.getByRole("menu");
  expect(menu).toHaveTextContent("加入主聊天窗草稿");
  expect(menu).toHaveTextContent("仅此浏览器");
  fireEvent.click(within(menu).getByRole("menuitem", { name: "将小周移出频道" }));
  expect(screen.getByText("确认将小周移出「讨论」频道？")).toBeVisible();
  const warning = screen.getByText(/负责的未完任务可能进入待交接/);
  expect(warning).toHaveTextContent("待执行的委派可能停止");
  expect(warning.textContent?.includes("临时成员")).toBe(lifecycle === "temporary");
  expect(warning).not.toHaveTextContent("已暂停");
  const cancel = screen.getByRole("button", { name: "取消" });
  expect(cancel).toHaveFocus();
  fireEvent.keyDown(cancel, { key: "Escape" });
  expect(trigger).toHaveFocus();
  expect(send).not.toHaveBeenCalled();
  fireEvent.click(trigger);
  fireEvent.click(screen.getByText("将小周移出频道"));
  const confirm = screen.getByRole("button", { name: "确认移出小周" });
  fireEvent.click(confirm);
  fireEvent.click(confirm);
  expect(screen.getByRole("button", { name: "取消" })).toBeDisabled();
  expect(await screen.findByRole("alert")).toHaveTextContent("移出结果未知");
  expect(refresh).not.toHaveBeenCalled();
  expect(send).toHaveBeenCalledOnce();
  fireEvent.click(confirm);
  await waitFor(() => expect(refresh).toHaveBeenCalledOnce());
  expect(send.mock.calls.map(([path, opts]) => [path, opts.method])).toEqual(Array(2).fill(["/api/v1/projects/p/channels/c/members/b", "DELETE"]));
  expect(send.mock.calls[0][1].headers["Idempotency-Key"]).toBe(send.mock.calls[1][1].headers["Idempotency-Key"]);
});

it("首读、失败、空名单和只有退出记录互不混淆，同名同职责仍有不同入口", () => {
  const member: Member = { project_id: "p", channel_id: "c", id: "left-suffix", name: "小周", role: "复核", status: "active", join_kind: "manual", created_at };
  const properties = { path: "/channel", providers: [], profiles: [], onMutation: vi.fn(), onMention: vi.fn() };
  const { rerender } = render(<Members {...properties} loading members={[]} />);
  expect(screen.getByRole("status")).toHaveTextContent("正在读取频道成员");
  expect(screen.queryByText("暂无频道成员")).toBeNull();
  rerender(<Members {...properties} error="未获许可" members={[]} />);
  expect(screen.getByRole("alert")).toHaveTextContent("未获许可");
  expect(screen.queryByText("暂无频道成员")).toBeNull();
  rerender(<Members {...properties} members={[]} />);
  expect(screen.getByRole("button", { name: "添加 Bot" })).toHaveTextContent("添加 Bot");
  expect(screen.getByText("暂无频道成员")).toBeVisible();
  rerender(<Members {...properties} members={[{ ...member, status: "left" }]} />);
  expect(screen.getByRole("heading", { name: "已退出 1" })).toBeVisible();
  expect(screen.getByRole("article", { name: "小周 已退出" })).toBeVisible();
  expect(screen.queryByText("暂无频道成员")).toBeNull();
  rerender(<Members {...properties} members={[member, { ...member, id: "right-suffix" }]} error="超时" />);
  expect(screen.getByRole("alert")).toHaveTextContent("成员更新失败，显示上次结果");
  expect(screen.getByRole("button", { name: /成员头像 小周 left-suffix/ })).toBeVisible();
  expect(screen.getByRole("button", { name: /查看成员 小周 right-suffix/ })).toBeVisible();
  expect(screen.getByRole("button", { name: "将小周 right-suffix移出频道" })).toBeVisible();
});

it("简洁名单用职责区分同名成员，确认移出只作用于所选身份", async () => {
  const front: Member = { project_id: "p", channel_id: "c", id: "front", name: "林青", role: "前端", status: "active", join_kind: "manual", created_at };
  const back = { ...front, id: "back", role: "后端" };
  const refresh = vi.fn();
  const send = vi.fn().mockResolvedValue(Response.json({ ...back, status: "left" }));
  vi.stubGlobal("fetch", send);
  render(<Members path={channel} providers={[]} profiles={[]} onMutation={refresh} onMention={vi.fn()} members={[front, back]} />);
  expect(screen.getByRole("button", { name: "查看成员 林青 前端" })).toHaveTextContent("林青 前端");
  expect(screen.getByRole("button", { name: "查看成员 林青 后端" })).toHaveTextContent("林青 后端");
  fireEvent.click(screen.getByRole("button", { name: "将林青 后端移出频道" }));
  expect(screen.getByText("确认将林青 后端移出频道？")).toBeVisible();
  expect(send).not.toHaveBeenCalled();
  fireEvent.click(screen.getByRole("button", { name: "确认移出林青 后端" }));
  await waitFor(() => expect(refresh).toHaveBeenCalledOnce());
  expect(send.mock.calls.map(([path, options]) => [path, options.method])).toEqual([[`${channel}/members/back`, "DELETE"]]);
});

it("添加 Bot 菜单支持键盘打开回焦、再次点击关闭及切频道收起", () => {
  const member: Member = { project_id: "p", channel_id: "c", id: "m1", name: "林青", role: "开发", status: "active", join_kind: "manual", created_at };
  const baseProps = { path: channel, providers: [], profiles: [], members: [member], onMutation: vi.fn(), onMention: vi.fn() };
  const { rerender } = render(<Members {...baseProps} />);
  const trigger = screen.getByRole("button", { name: "添加 Bot" });
  expect(trigger).toHaveAttribute("aria-haspopup", "menu");
  expect(trigger).toHaveAttribute("aria-expanded", "false");

  trigger.focus();
  fireEvent.keyDown(trigger, { key: "ArrowDown" });
  const menu = screen.getByRole("menu", { name: "添加成员" });
  expect(menu).toHaveFocus();
  expect(trigger).toHaveAttribute("aria-expanded", "true");

  fireEvent.pointerDown(trigger);
  fireEvent.click(trigger);
  expect(screen.queryByRole("menu", { name: "添加成员" })).toBeNull();

  trigger.focus();
  fireEvent.keyDown(trigger, { key: "ArrowDown" });
  fireEvent.keyDown(screen.getByRole("menu", { name: "添加成员" }), { key: "Enter" });
  expect(screen.getByRole("dialog", { name: "添加成员" })).toBeVisible();
  fireEvent.click(screen.getByRole("button", { name: "关闭" }));
  expect(trigger).toHaveFocus();

  fireEvent.click(trigger);
  expect(screen.getByRole("menu", { name: "添加成员" })).toBeVisible();
  rerender(<Members {...baseProps} path="/api/v1/projects/p/channels/c2" />);
  expect(screen.queryByRole("menu", { name: "添加成员" })).toBeNull();
});

it("群聊两人时禁止移出，六人时禁止继续添加", async () => {
  const group = { project_id: "p", id: "c", name: "选题会", created_at, bot_group: true };
  const members: Member[] = Array.from({ length: 6 }, (_, i) => ({
    project_id: "p", channel_id: "c", id: String(i), name: "伙伴" + i, bot_id: "bot" + i, status: "active", join_kind: "manual", created_at,
  }));
  const props = { path: channel, channel: group, providers: [], profiles: [], onMutation: vi.fn(), onMention: vi.fn() };
  const { rerender } = render(<Members {...props} members={members.slice(0, 2)} />);
  const leave = () => {
    fireEvent.click(screen.getByRole("button", { name: "成员操作 伙伴0" }));
    return screen.getByRole("menuitem", { name: /^将伙伴0移出频道/ });
  };
  const quickRemove = screen.getByRole("button", { name: "将伙伴0移出频道" });
  expect(quickRemove).toBeDisabled();
  expect(quickRemove).toHaveAccessibleDescription("群聊至少保留 2 个 Bot");
  fireEvent.click(quickRemove);
  expect(screen.queryByRole("button", { name: "确认移出伙伴0" })).toBeNull();
  expect(leave()).toBeDisabled();
  expect(screen.getByText("群聊至少保留 2 个 Bot")).toBeVisible();
  fireEvent.keyDown(screen.getByRole("menu"), { key: "Escape" });
  rerender(<Members {...props} members={members} />);
  const add = screen.getByRole("button", { name: "添加 Bot" });
  expect(add).toBeDisabled();
  expect(add).toHaveAttribute("aria-description", "群聊最多容纳 6 个 Bot");
  expect(screen.getByText("群聊最多容纳 6 个 Bot")).toBeVisible();
  expect(quickRemove).toBeEnabled();
  fireEvent.click(quickRemove);
  expect(screen.getByRole("button", { name: "确认移出伙伴0" })).toBeEnabled();
  fireEvent.click(screen.getByRole("button", { name: "取消" }));
  const remove = leave();
  expect(remove).toBeEnabled();
  fireEvent.click(remove);
  const confirm = screen.getByRole("button", { name: "确认移出伙伴0" });
  expect(confirm).toBeEnabled();
  rerender(<Members {...props} members={members.slice(0, 2)} />);
  expect(confirm).toBeDisabled();
  expect(quickRemove).toBeDisabled();
  expect(screen.getByText("群聊至少保留 2 个 Bot")).toBeVisible();
  expect(add).toBeEnabled();
  rerender(<MemberWork value={{
    revision: 0, readOnly: true, onMention: props.onMention, onQuestion: vi.fn(), onTask: vi.fn(),
    onRun: vi.fn(), onHistory: vi.fn(), onUsage: vi.fn(),
  }}><Members {...props} members={members.slice(0, 3)} /></MemberWork>);
  const disabled = screen.getByRole("button", { name: "添加 Bot" });
  expect(disabled).toBeDisabled();
  expect(disabled).toHaveAccessibleDescription("频道已归档，不能添加成员");
  expect(screen.queryByRole("button", { name: /移出频道|成员操作|设置 伙伴/ })).toBeNull();
  fireEvent.contextMenu(screen.getByRole("button", { name: /^成员头像 伙伴0/ }));
  expect(screen.queryByRole("menu")).toBeNull();
  expect(props.onMutation).not.toHaveBeenCalled();
});

it("频道浏览模板时就地管理模板，归档后刷新列表并回到原搜索", async () => {
  const retry = vi.fn();
  const save = vi.fn(async () => Response.json({ ...template, archived_at: created_at }));
  vi.stubGlobal("fetch", save);
  const view = (profiles: AgentProfile[]) => <Members path={channel} members={[]} profiles={profiles} providers={[pi]}
    catalog={{ loading: false, retry }} onMutation={vi.fn()} onMention={vi.fn()} />;
  const { rerender } = render(view([template]));
  pick("添加 Bot");
  fireEvent.click(screen.getByRole("menuitem", { name: "浏览模板" }));
  const search = screen.getByRole("searchbox", { name: "搜索模板" });
  fireEvent.change(search, { target: { value: "林青" } });
  const manage = screen.getByRole("button", { name: "管理模板" });
  fireEvent.click(manage);
  expect(screen.queryByRole("dialog", { name: "浏览模板" })).toBeNull();
  const dialog = screen.getByRole("dialog", { name: "管理模板" });
  fireEvent.click(within(dialog).getByRole("button", { name: "归档" }));
  expect(within(dialog).getByRole("button", { name: "取消" })).toHaveFocus();
  expect(within(dialog).getByText(/已有成员/)).toBeVisible();
  fireEvent.click(within(dialog).getByRole("button", { name: "确认归档" }));
  await waitFor(() => expect(retry).toHaveBeenCalledOnce());
  rerender(view([]));
  fireEvent.click(within(dialog).getByRole("button", { name: "关闭" }));
  await waitFor(() => expect(manage).toHaveFocus());
  expect(search).toHaveValue("林青");
  expect(screen.getByRole("dialog", { name: "浏览模板" })).toBeVisible();
  expect(screen.queryByRole("button", { name: "林青" })).toBeNull();
  expect(save).toHaveBeenCalledExactlyOnceWith("/api/v1/agent-profiles/template", expect.objectContaining({ method: "DELETE" }));
});

it("成员的切换策略失效时保留表单，不显示其他成员的策略", async () => {
  const member: Member = { project_id: "p", channel_id: "c", id: "missing", name: "林青", role: "开发", provider_id: "pi",
    status: "active", join_kind: "manual", created_at };
  const read = vi.fn(async (url: string, _init: RequestInit) => Response.json(url.endsWith("/me/accounts") ? [] : {
    items: [{ member_id: "other", name: "其他人", project: "项目", channel: "群", provider_id: "pi",
      account_id: "other-account", accounts: [], providers: [], auto_account: false, auto_provider: false }],
  }));
  vi.stubGlobal("fetch", read);
  render(<Members path={channel} members={[member]} profiles={[]} providers={[pi]} onMutation={vi.fn()} onMention={vi.fn()} />);
  pick("设置 林青 的 Agent");
  const field = screen.getByRole("textbox", { name: "名称" });
  fireEvent.change(field, { target: { value: "新草稿" } });
  const routing = screen.getByRole("button", { name: "成员自动切换" });
  fireEvent.click(routing);
  const dialog = screen.getByRole("dialog", { name: "成员自动切换" });
  expect(await within(dialog).findByText("成员不可用或你无权修改此成员。")).toBeVisible();
  expect(dialog).not.toHaveTextContent("其他人");
  expect(within(dialog).queryByRole("button", { name: "保存切换设置" })).toBeNull();
  fireEvent(dialog, new Event("cancel", { cancelable: true }));
  await waitFor(() => expect(routing).toHaveFocus());
  expect(field).toHaveValue("新草稿");
  expect(read.mock.calls.every(([, init]) => init.method === "GET")).toBe(true);
});
