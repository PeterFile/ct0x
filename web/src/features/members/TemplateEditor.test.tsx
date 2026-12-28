import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import type { AgentProfile, ProviderStatus } from "../../api/types";
import { providerStatus } from "../../test/provider";
import { AppShell } from "../../shell/AppShell";
import { stubDialogMethods } from "../../test/dialog";
import { Profiles } from "./People";

stubDialogMethods();

const created_at = "2026-12-02T10:45:00Z";
const profile: AgentProfile = { id: "original", workspace_id: "work", name: "资料校对", role: "核对数据。",
  provider_id: "test", created_at, updated_at: created_at, skills: ["csv", "review"] };
const providers: ProviderStatus[] = [{
  ...providerStatus, id: "test", display_name: "测试", install: "installed", account: "logged_in", checked_at: created_at,
}];
const button = (name: string | RegExp) => screen.getByRole("button", { name });
const click = (name: string | RegExp) => fireEvent.click(button(name));
const field = (name: string) => screen.getByRole("textbox", { name });
const type = (name: string, value: string) => fireEvent.change(field(name), { target: { value } });
const model = /^选择 Agent/;

function open(create = false) {
  const onMutation = vi.fn();
  const onNavigate = vi.fn();
  const onList = vi.fn();
  const onChat = vi.fn();
  render(<AppShell projectsVisible layout="full" pane="chat" pageId="profiles" chat={null} context={null} projects={null} status="live"
    page={<Profiles profiles={[profile]} providers={providers} onMutation={onMutation} />}
    navigation={[{ id: "profiles", label: "预设模板" }, { id: "usage", label: "工作区用量" }]}
    onNavigate={onNavigate} onList={onList} onChat={onChat} />);
  click(create ? "新建模板" : "编辑模板");
  return { onMutation, onNavigate, onList, onChat };
}

afterEach(() => {
  vi.unstubAllGlobals();
  localStorage.clear();
});

it("模板按字段关联缺失项，一次列全，保留已填内容，选择只回填，提交一次", async () => {
  const send = vi.fn(async (_url: string, init: RequestInit) => Response.json({ ...profile, ...JSON.parse(String(init.body)) }));
  vi.stubGlobal("fetch", send);
  const { onMutation } = open(true);
  expect(field("名称")).toHaveFocus();
  expect(field("角色")).toBeRequired();
  expect(field("技能")).toHaveValue("");
  type("名称", "  ");
  type("技能", " sql，,\n review，csv ");
  click("保存模板");
  expect(screen.getAllByRole("alert")).toHaveLength(3);
  expect(field("名称")).toHaveAccessibleDescription("请输入模板名称。");
  expect(field("角色")).toHaveAccessibleDescription("请输入模板角色。");
  expect(button(model)).toHaveAccessibleDescription("请选择 Agent。");
  expect(field("名称")).toHaveFocus();
  type("名称", " 核实 ");
  click("保存模板");
  expect(field("角色")).toHaveFocus();
  expect(screen.getAllByRole("alert")).toHaveLength(2);
  type("角色", " 资料与页码\n核对时间。 ");
  click("保存模板");
  expect(button(model)).toHaveFocus();
  expect(screen.getAllByRole("alert")).toHaveLength(1);
  fireEvent.keyDown(button(model), { key: "ArrowDown" });
  click("测试");
  click("应用选择");
  expect(screen.queryByRole("alert")).toBeNull();
  expect(send).not.toHaveBeenCalled();
  click("保存模板");
  await waitFor(() => expect(onMutation).toHaveBeenCalledOnce());
  expect(button("新建模板")).toHaveFocus();
  expect(send).toHaveBeenCalledOnce();
  const [url, init] = send.mock.calls[0];
  expect([url, init.method]).toEqual(["/api/v1/agent-profiles", "POST"]);
  expect(JSON.parse(String(init.body))).toEqual({ name: "核实", role: "资料与页码\n核对时间。", provider_id: "test",
    model: "", thinking_level: "", skills: ["sql", "review", "csv"] });
});

it("现有模板取消修改会恢复来源，导航和设置关闭先保留原稿再由用户决定", () => {
  const send = vi.fn();
  vi.stubGlobal("fetch", send);
  const { onNavigate, onChat, onList } = open();
  expect(button("移除 csv")).toBeVisible();
  expect(button("移除 review")).toBeVisible();
  expect(field("技能")).toHaveValue("");
  type("角色", "改过");
  expect(screen.getByText("未保存")).toBeVisible();
  type("角色", profile.role);
  expect(screen.queryByText("未保存")).toBeNull();
  type("角色", "第二版");
  for (const target of ["项目", "关闭设置，返回聊天", "工作区用量", "返回模板列表"]) {
    click(target);
    expect(button("继续编辑")).toHaveFocus();
    expect(field("名称")).toBeDisabled();
    expect(screen.getByRole("alert")).toHaveTextContent("放弃本次模板修改");
    click("继续编辑");
    expect(field("角色")).toHaveValue("第二版");
  }
  expect(onChat).not.toHaveBeenCalled();
  expect(onList).not.toHaveBeenCalled();
  expect(onNavigate).not.toHaveBeenCalled();
  fireEvent.keyDown(field("名称"), { key: "Escape", isComposing: true });
  expect(screen.queryByText("放弃修改")).toBeNull();
  fireEvent.keyDown(field("名称"), { key: "Escape" });
  click("放弃修改");
  expect(button("编辑模板")).toHaveFocus();
  click("编辑模板");
  expect(field("角色")).toHaveValue(profile.role);
  type("名称", "不保存");
  click("工作区用量");
  click("放弃修改");
  expect(onNavigate).toHaveBeenCalledWith("usage");
  expect(send).not.toHaveBeenCalled();
});

it("技能保留标识符和重复项，粘贴与删除均记录修改，直接提交也会保存草稿", async () => {
  const send = vi.fn(async (_url: string, init: RequestInit) => Response.json({ ...profile, ...JSON.parse(String(init.body)) }));
  vi.stubGlobal("fetch", send);
  const { onMutation } = open();
  const skills = field("技能");
  fireEvent.compositionStart(skills);
  fireEvent.submit(skills.closest("form")!);
  expect(send).not.toHaveBeenCalled();
  fireEvent.compositionEnd(skills);
  fireEvent.paste(skills, { clipboardData: { getData: () => "，草稿" } });
  fireEvent.blur(skills, { relatedTarget: button("保存模板") });
  expect(skills).toHaveValue("草稿");
  expect(screen.getByText("未保存")).toBeVisible();
  type("技能", "");
  expect(screen.queryByText("未保存")).toBeNull();
  click("移除 review");
  expect(skills).toHaveFocus();
  expect(screen.getByText("未保存")).toBeVisible();
  type("技能", "review");
  fireEvent.keyDown(skills, { key: "Enter" });
  expect(screen.queryByText("未保存")).toBeNull();
  expect(send).not.toHaveBeenCalled();
  fireEvent.paste(skills, { clipboardData: { getData: () => "Go，go,  \nGo\r\n 写作;校对 " } });
  expect(screen.getAllByRole("button", { name: "移除 Go" })).toHaveLength(2);
  expect(button("移除 go")).toBeVisible();
  expect(skills).toHaveValue(" 写作;校对 ");
  expect(skills).not.toHaveAttribute("aria-invalid");
  expect(screen.getByText("未保存")).toBeVisible();
  fireEvent.submit(skills.closest("form")!);
  await waitFor(() => expect(onMutation).toHaveBeenCalledOnce());
  expect(JSON.parse(String(send.mock.calls[0][1].body)).skills).toEqual(["csv", "review", "Go", "go", "Go", "写作;校对"]);
});

it("提交期间不切走，拒绝保留内容，错对象只允许原键原样重试", async () => {
  let finish!: (response: Response) => void;
  const pending = new Promise<Response>(resolve => { finish = resolve; });
  const send = vi.fn().mockReturnValueOnce(pending)
    .mockResolvedValueOnce(Response.json({ ...profile, id: "wrong", name: "新名" }))
    .mockResolvedValueOnce(Response.json({ ...profile, name: "新名" }));
  vi.stubGlobal("fetch", send);
  const { onChat, onNavigate, onMutation } = open();
  type("名称", "新名");
  click("保存模板");
  expect(button("返回模板列表")).toBeDisabled();
  expect(field("角色")).toBeDisabled();
  click("工作区用量");
  click("关闭设置，返回聊天");
  expect(onNavigate).not.toHaveBeenCalled();
  expect(onChat).not.toHaveBeenCalled();
  await act(async () => finish(Response.json({ error: { message: "名称冲突", code: "conflict" } }, { status: 409 })));
  expect(await screen.findByRole("alert")).toHaveTextContent("名称冲突");
  expect(field("名称")).toHaveValue("新名");
  expect(button("保存模板")).toBeEnabled();
  click("保存模板");
  const retry = await screen.findByRole("button", { name: "原样重试" });
  expect(retry).toHaveFocus();
  expect(field("名称")).toBeDisabled();
  expect(onMutation).not.toHaveBeenCalled();
  expect(within(screen.getByRole("dialog")).getByRole("alert")).toHaveTextContent("回执与原请求不符");
  fireEvent.click(retry);
  await waitFor(() => expect(onMutation).toHaveBeenCalledOnce());
  expect(send).toHaveBeenCalledTimes(3);
  expect(send.mock.calls.every(([url, init]) => url === "/api/v1/agent-profiles/original" && init.method === "PUT")).toBe(true);
  const [first, other, final] = send.mock.calls.map(([, init]) => init.headers["Idempotency-Key"]);
  expect(first).not.toBe(other);
  expect(other).toBe(final);
  expect(send.mock.calls[1][1].body).toBe(send.mock.calls[2][1].body);
  expect(button("编辑模板")).toHaveFocus();
});
