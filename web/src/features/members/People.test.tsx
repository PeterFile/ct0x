import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import { MemberIdentities } from "../../Avatar";
import type { AgentProfile, Member, ProviderStatus } from "../../api/types";
import { Members, Profiles } from "./People";

const created_at = "2026-12-03T12:00:00Z";

afterEach(() => vi.unstubAllGlobals());

it("在成员头像上用键盘打开菜单、返回原头像并按身份选择接收者", () => {
  const member: Member = {
    project_id: "p", channel_id: "c", id: "a", name: "林青", role: "开发", status: "active", join_kind: "manual", created_at,
  };
  const mention = vi.fn();
  render(<Members path="/channel" providers={[]} profiles={[]} onMutation={vi.fn()} onMention={mention}
    members={[{ ...member, id: "b", role: "复核", status: "left" }, member]} />);
  expect(screen.getByRole("button", { name: "成员头像 林青 · 复核" })).toBeDisabled();
  const trigger = screen.getByRole("button", { name: "成员头像 林青 · 开发" });
  trigger.focus();
  fireEvent.keyDown(trigger, { key: "F10", shiftKey: true });
  const action = screen.getByRole("menuitem", { name: "设为消息接收者" });
  fireEvent.scroll(window);
  expect(action).toHaveFocus();
  fireEvent.keyDown(action, { key: "Escape" });
  expect(trigger).toHaveFocus();
  expect(screen.queryByRole("menu")).toBeNull();
  fireEvent.keyDown(trigger, { key: "ArrowDown" });
  fireEvent.click(screen.getByRole("menuitem", { name: "设为消息接收者" }));
  expect(mention).toHaveBeenCalledWith("a");
  expect(screen.queryByRole("menu")).toBeNull();
});

it.each(["成员", "模板"])("原%s仅有停用工具时不能在保存时自动恢复默认权限", async kind => {
  const original = { id: "item", name: "林青", role: "开发", provider_id: "p", created_at, tools: ["publish_artifact", "read_artifact"] as unknown as Member["tools"] };
  const save = vi.fn(async (_path: string, _init: RequestInit) => Response.json(original));
  vi.stubGlobal("fetch", save);
  if (kind === "成员") {
    const member: Member = { ...original, project_id: "p", channel_id: "c", status: "active", join_kind: "manual" };
    render(<Members path="/channel" providers={[]} members={[member]} profiles={[]} onMention={vi.fn()} onMutation={vi.fn()} />);
    fireEvent.click(screen.getByRole("button", { name: /成员操作 林青/ }));
    fireEvent.click(screen.getByRole("menuitem", { name: /编辑林青/ }));
  } else {
    const profile: AgentProfile = { ...original, workspace_id: "w", updated_at: created_at };
    render(<Profiles profiles={[profile]} providers={[]} onMutation={vi.fn()} />);
    fireEvent.click(screen.getByRole("button", { name: "编辑模板" }));
  }
  const button = screen.getByRole("button", { name: kind === "成员" ? "保存" : "保存模板" });
  fireEvent.click(button);
  expect(screen.getByRole("alert")).toHaveTextContent("请明确选择可用的工具");
  expect(save).not.toHaveBeenCalled();
  fireEvent.click(screen.getByText("工具权限"));
  expect(screen.queryByRole("checkbox", { name: /提交成果|发布成果|读取成果/ })).toBeNull();
  expect(screen.getByRole("checkbox", { name: "读取聊天附件" })).not.toBeChecked();
  fireEvent.click(screen.getByRole("checkbox", { name: "读取聊天附件" }));
  fireEvent.click(button);
  await waitFor(() => expect(save).toHaveBeenCalledOnce());
  expect(JSON.parse(String(save.mock.calls[0][1].body)).tools).toEqual(["read_attachment"]);
});

it("编辑成员时不回传旧资料中的工作目录", async () => {
  const member = {
    project_id: "p", channel_id: "c", id: "a", name: "林青", role: "开发", provider_id: "test", created_at,
    status: "active", join_kind: "manual", workspace: "/retired-member-directory",
  } as const;
  const save = vi.fn(async (_path: string, _init: RequestInit) => Response.json(member));
  vi.stubGlobal("fetch", save);
  render(<Members path="/channel" providers={[]} members={[member]} profiles={[]} onMention={vi.fn()} onMutation={vi.fn()} />);
  fireEvent.click(screen.getByRole("button", { name: /成员操作 林青/ }));
  fireEvent.click(screen.getByRole("menuitem", { name: /编辑林青/ }));
  fireEvent.change(screen.getByRole("textbox", { name: "角色" }), { target: { value: "测试" } });
  fireEvent.click(screen.getByRole("button", { name: "保存" }));
  await waitFor(() => expect(save).toHaveBeenCalledOnce());
  const [path, init] = save.mock.calls[0];
  expect(path).toBe("/channel/members/a");
  expect(init.method).toBe("PATCH");
  const body = JSON.parse(String(init.body));
  expect(body.role).toBe("测试");
  expect(body).not.toHaveProperty("workspace");
});

it("编辑模板仅保留协作工具选择", async () => {
  const profile: AgentProfile = {
    id: "template", workspace_id: "w", name: "林青", role: "开发", provider_id: "p",
    tools: ["list_members"], created_at, updated_at: created_at,
  };
  const save = vi.fn(async (_path: string, _init: RequestInit) => Response.json(profile));
  vi.stubGlobal("fetch", save);
  const onMutation = vi.fn();
  render(<Profiles profiles={[profile]} providers={[]} onMutation={onMutation} />);
  fireEvent.click(screen.getByRole("button", { name: "编辑模板" }));
  fireEvent.click(screen.getByText("工具权限"));
  expect(screen.getByRole("checkbox", { name: "查看成员" })).toBeChecked();
  expect(screen.getByText(/负责人可确认自己已处理的追加/)).toBeVisible();
  const attachment = screen.getByRole("checkbox", { name: "读取聊天附件" });
  expect(attachment).not.toBeChecked();
  fireEvent.click(attachment);
  fireEvent.click(screen.getByRole("checkbox", { name: "维护频道待办" }));
  fireEvent.click(screen.getByRole("checkbox", { name: "协调子区工作" }));
  expect(screen.queryByRole("checkbox", { name: "读取工作区文件" })).toBeNull();
  expect(screen.queryByRole("checkbox", { name: "写入工作区文件" })).toBeNull();
  expect(screen.queryByRole("checkbox", { name: /只读|读写/ })).toBeNull();
  fireEvent.click(screen.getByRole("button", { name: "保存模板" }));
  await waitFor(() => expect(onMutation).toHaveBeenCalledOnce());
  const [path, init] = save.mock.calls[0];
  expect(path).toBe("/api/v1/agent-profiles/template");
  expect(init.method).toBe("PUT");
  expect(JSON.parse(String(init.body))).not.toHaveProperty("permission_requirements");
  expect(JSON.parse(String(init.body))).toMatchObject({ tools: ["list_members", "read_attachment", "channel_todos", "coordinate_task"] });
});

it("成员操作按键盘顺序打开、取消移出并返回同一人，已退出成员不显示操作", () => {
  const member: Member = {
    project_id: "p", channel_id: "c", id: "a", name: "蓝鲸", role: "开发", status: "active", join_kind: "manual", created_at,
  };
  render(<Members path="/channel" providers={[]} profiles={[]} onMutation={vi.fn()} onMention={vi.fn()}
    members={[{ ...member, id: "b", name: "林青", status: "left" }, member]} />);
  expect(screen.queryByRole("button", { name: /成员操作 林青/ })).toBeNull();
  const trigger = screen.getByRole("button", { name: /成员操作 蓝鲸/ });
  expect(screen.queryByRole("menu")).toBeNull();
  fireEvent.keyDown(trigger, { key: "ArrowDown" });
  const edit = screen.getByRole("menuitem", { name: /编辑蓝鲸/ });
  expect(edit).toHaveFocus();
  fireEvent.keyDown(edit, { key: "ArrowDown" });
  const avatar = screen.getByRole("menuitem", { name: "更换头像" });
  expect(avatar).toHaveFocus();
  fireEvent.keyDown(avatar, { key: "ArrowDown" });
  const remove = screen.getByRole("menuitem", { name: /将蓝鲸移出频道/ });
  expect(remove).toHaveFocus();
  fireEvent.keyDown(remove, { key: "Escape" });
  expect(trigger).toHaveFocus();
  fireEvent.click(trigger);
  fireEvent.click(screen.getByRole("menuitem", { name: /将蓝鲸移出频道/ }));
  expect(screen.getByText("确认将蓝鲸移出频道？")).toBeVisible();
  const cancel = screen.getByRole("button", { name: "取消" });
  expect(cancel).toHaveFocus();
  fireEvent.click(cancel);
  expect(trigger).toHaveFocus();
  expect(screen.queryByRole("button", { name: "确认移出蓝鲸" })).toBeNull();
  fireEvent.click(trigger);
  fireEvent.click(screen.getByRole("menuitem", { name: /编辑蓝鲸/ }));
  const name = screen.getByRole("textbox", { name: "名称" });
  expect(name).toHaveFocus();
  expect(name).toHaveValue("蓝鲸");
  fireEvent.click(screen.getByRole("button", { name: "关闭" }));
  expect(screen.getByRole("button", { name: /成员操作 蓝鲸/ })).toHaveFocus();
});

const pi: ProviderStatus = {
  id: "pi", name: "Pi", install: "installed", account: "logged_in", connectivity: "unchecked", transport: "rpc",
  trust: "trusted_local", mcp_tool_route: false, checked_at: created_at,
  capabilities: { resume: false, append_input: false, mcp: false, compact: false, usage: false, sandbox: false },
  pi_models: [{ provider: "magpie", model: "group/deepseek" }, { provider: "magpie", model: "group/second" }],
};
const codex = { ...pi, id: "codex", name: "Codex", transport: "app-server", pi_models: undefined };

it("用键盘搜索和选择 Agent，取消搜索保留原值，人工终端不参与选择", async () => {
  const save = vi.fn(async (_path: string, _init: RequestInit) => Response.json({}));
  vi.stubGlobal("fetch", save);
  render(<Members path="/channel" providers={[pi, codex, { ...pi, id: "sh", name: "终端", transport: "pty" }]}
    profiles={[]} members={[]} onMention={vi.fn()} onMutation={vi.fn()} />);
  fireEvent.click(screen.getByRole("button", { name: "添加成员" }));
  fireEvent.change(screen.getByLabelText("名称"), { target: { value: "蓝鲸" } });
  const agent = screen.getByRole("combobox", { name: "Agent" });
  agent.focus();
  fireEvent.keyDown(agent, { key: "ArrowDown" });
  expect(screen.getByRole("listbox")).toBeVisible();
  expect(screen.queryByRole("option", { name: /终端/ })).toBeNull();
  fireEvent.keyDown(agent, { key: "ArrowDown" });
  fireEvent.keyDown(agent, { key: "Enter" });
  expect(agent).toHaveValue("Codex");
  fireEvent.change(agent, { target: { value: "PI" } });
  expect(screen.getByRole("option", { name: /Pi/ })).toBeVisible();
  expect(screen.queryByRole("option", { name: /Codex/ })).toBeNull();
  fireEvent.keyDown(agent, { key: "Enter", isComposing: true });
  expect(screen.getByRole("listbox")).toBeVisible();
  fireEvent.keyDown(agent, { key: "Escape" });
  expect(screen.queryByRole("listbox")).toBeNull();
  expect(agent).toHaveFocus();
  expect(agent).toHaveValue("Codex");
  expect(save).not.toHaveBeenCalled();
  fireEvent.click(screen.getByRole("button", { name: "保存" }));
  await waitFor(() => expect(save).toHaveBeenCalledOnce());
  expect(JSON.parse(String(save.mock.calls[0][1].body))).toMatchObject({ provider_id: "codex" });
});

it("Pi 模板可覆盖模型或沿用 Agent 设置，切换 Agent 不带入旧模型", async () => {
  const profile: AgentProfile = {
    id: "template", workspace_id: "w", name: "林青", role: "开发", provider_id: "pi", model: "magpie/group/second",
    tools: [], created_at, updated_at: created_at,
  };
  const save = vi.fn(async (_path: string, _init: RequestInit) => Response.json(profile));
  vi.stubGlobal("fetch", save);
  const onMutation = vi.fn();
  render(<Profiles profiles={[profile]} providers={[pi, codex]} onMutation={onMutation} />);
  for (const model of ["magpie/group/deepseek", ""]) {
    fireEvent.click(screen.getByRole("button", { name: "编辑模板" }));
    const runner = screen.getByRole("combobox", { name: "Agent" });
    expect(screen.getByLabelText("模型")).toHaveValue("magpie/group/second");
    fireEvent.click(runner);
    fireEvent.click(screen.getByRole("option", { name: /Codex/ }));
    expect(screen.getByLabelText("模型")).toHaveValue("");
    fireEvent.click(runner);
    fireEvent.click(screen.getByRole("option", { name: /Pi/ }));
    fireEvent.change(screen.getByLabelText("模型"), { target: { value: model } });
    fireEvent.click(screen.getByRole("button", { name: "保存模板" }));
    await screen.findByRole("button", { name: "编辑模板" });
    expect(JSON.parse(String(save.mock.calls.at(-1)?.[1].body))).toMatchObject({ model, provider_id: "pi" });
  }
  expect(onMutation).toHaveBeenCalledTimes(2);
});

it("按成员身份预览、保存和恢复头像，不会修改同名队友或提交成员资料", () => {
  const member: Member = {
    project_id: "p", channel_id: "c", id: "avatar-test", name: "蓝鲸", role: "开发", status: "active", join_kind: "manual", created_at,
  };
  const teammate = { ...member, id: "avatar-other", role: "校对" };
  const save = vi.fn();
  const open = () => {
    fireEvent.click(screen.getByRole("button", { name: /成员操作 蓝鲸 · 开发/ }));
    fireEvent.click(screen.getByRole("menuitem", { name: "更换头像" }));
  };
  const choose = (name: string) => fireEvent.click(screen.getByRole("radio", { name }));
  const look = (role: string) => screen.getByRole("button", { name: "成员头像 蓝鲸 · " + role }).innerHTML;
  const list = (members: Member[]) => <MemberIdentities members={members}>
    <Members path="/channel" providers={[]} profiles={[]} onMutation={save} onMention={vi.fn()} members={members} />
  </MemberIdentities>;
  const mounted = render(list([member, teammate]));
  const original = look("开发"), other = look("校对");
  open();
  choose("尖耳");
  choose("薄荷绿");
  expect(screen.getByRole("img", { name: "预览 薄荷绿尖耳" })).toBeVisible();
  expect(look("开发")).toBe(original);
  fireEvent.keyDown(screen.getByRole("radio", { name: "薄荷绿" }), { key: "Escape" });
  expect(screen.getByRole("button", { name: /成员操作 蓝鲸 · 开发/ })).toHaveFocus();
  open();
  choose("尖耳");
  choose("薄荷绿");
  fireEvent.click(screen.getByRole("button", { name: "保存头像" }));
  const updated = look("开发");
  expect(updated).not.toBe(original);
  expect(look("校对")).toBe(other);
  mounted.unmount();
  render(list([teammate, member]));
  expect(look("开发")).toBe(updated);
  open();
  expect(screen.getByRole("radio", { name: "薄荷绿" })).toBeChecked();
  expect(screen.getByRole("radio", { name: "尖耳" })).toBeChecked();
  fireEvent.click(screen.getByRole("button", { name: "恢复默认" }));
  fireEvent.click(screen.getByRole("button", { name: "保存头像" }));
  expect(look("开发")).toBe(original);
  expect(save).not.toHaveBeenCalled();
});
