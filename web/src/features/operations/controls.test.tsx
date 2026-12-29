import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import type { AgentProfile, Member } from "../../api/types";
import { Members } from "../members/People";
import { Search } from "../../ui/FormControls";
import { RecordView } from "../../ui/RecordDisplay";
import OperationsPanel from ".";
import { PeoplePicker } from "./PeoplePicker";
import { memberOptions, type ApiRequest } from "./shared";
import { stubDialogMethods } from "../../test/dialog";

stubDialogMethods();

it("列表搜索保留范围和输入焦点，中文选词不提交，显式清除只重置本栏", () => {
  const submit = vi.fn();
  render(<Search label="技能关键词" action="搜索技能" keyword="" scope="项目技能" onSearch={submit} />);
  const form = screen.getByRole("search", { name: "项目技能" });
  const input = within(form).getByRole("searchbox");
  fireEvent.compositionStart(input);
  fireEvent.change(input, { target: { value: "  访谈  " } });
  fireEvent.submit(form);
  fireEvent.keyDown(input, { key: "Escape", isComposing: true });
  expect(submit).not.toHaveBeenCalled();
  fireEvent.compositionEnd(input);
  fireEvent.click(within(form).getByRole("button", { name: "搜索技能" }));
  expect(input).toHaveValue("访谈");
  expect(input).toHaveFocus();
  expect(within(form).getByText("项目技能")).toBeVisible();
  fireEvent.click(within(form).getByRole("button", { name: "清除项目技能搜索" }));
  expect(submit.mock.calls).toEqual([["访谈"], [""]]);
  expect(input).toHaveFocus();
  expect(input).toHaveValue("");
});

it("原选中行已消失时返回原检索，不误选下一行或清词", () => {
  const select = vi.fn();
  const view = (selected?: string, removed = false) => <RecordView listLabel="经验列表" detailLabel="经验详情"
    selected={selected} onSelect={select} toolbar={<input type="search" defaultValue="整理" aria-label="经验关键词" />}
    list={<>{!removed && <button>整理访谈</button>}<button>整理调查</button></>}>
    <p>原稿</p>
  </RecordView>;
  const { rerender } = render(view());
  fireEvent.click(screen.getByText("整理访谈"));
  rerender(view("one"));
  expect(screen.getByRole("region", { name: "经验详情" })).toHaveFocus();
  rerender(view("one", true));
  fireEvent.click(screen.getByRole("button", { name: "返回经验列表" }));
  expect(select).toHaveBeenCalledWith(undefined);
  rerender(view(undefined, true));
  expect(screen.getByRole("searchbox")).toHaveFocus();
  expect(screen.getByRole("searchbox")).toHaveValue("整理");
  expect(screen.getByText("整理调查")).not.toHaveFocus();
});

const scope = { project_id: "p", channel_id: "c" };
const created_at = "2026-12-10T00:00:00Z";
const editor: Member = { ...scope, id: "writer", name: "王莉", role: "编辑", join_kind: "manual", status: "active", created_at };
const reviewer: Member = { ...editor, id: "checker", role: "复核旧订单" };
const profiles: AgentProfile[] = [
  { id: "north", workspace_id: "w", name: "小满", role: "整理", provider_id: "pi", model: "east/model-a", created_at, updated_at: created_at },
  { id: "south", workspace_id: "w", name: "立秋", role: "复核", provider_id: "pi", model: "west/group/model-b", created_at, updated_at: created_at },
];

afterEach(() => vi.unstubAllGlobals());

it("成员下拉框自动聚焦并保留分组、必填校验和表单中的唯一成员 ID", () => {
  const change = vi.fn();
  render(<form>
    <PeoplePicker label="接收成员" name="recipient" autoFocus required groupModels placeholder="选择成员"
      people={profiles} options={[["north", "小满"], ["south", "立秋"], ["former", "原成员不可用"]]} onChange={change} />
  </form>);
  const field = screen.getByLabelText<HTMLSelectElement>("接收成员");
  expect(field).toHaveFocus();
  expect(field).toHaveDisplayValue("选择成员");
  expect(field.validity.valueMissing).toBe(true);
  expect(within(field).getByRole("option", { name: "原成员不可用" })).toBeDisabled();
  const west = within(field).getByRole("group", { name: "pi west" });
  expect(within(west).getByRole("option", { name: "立秋 west/group/model-b" })).toBeVisible();
  fireEvent.change(field, { target: { value: "south" } });
  expect(change).toHaveBeenCalledExactlyOnceWith("south");
  expect(field.form!.checkValidity()).toBe(true);
  expect(new FormData(field.form!).getAll("recipient")).toEqual(["south"]);
});

it("接收成员为空时保留频道提示，搜索和回车不会提交表单", () => {
  const submit = vi.fn();
  render(<form onSubmit={submit}>
    <PeoplePicker label="接收成员" name="recipient" people={[]} options={[]} emptyLabel="请回到来源频道选择成员。" />
  </form>);
  const trigger = screen.getByRole("button", { name: "搜索接收成员" });
  fireEvent.click(trigger);
  expect(trigger).toHaveAttribute("aria-expanded", "true");
  const input = screen.getByRole("combobox", { name: "搜索接收成员" });
  expect(screen.getByRole("status")).toHaveTextContent("请回到来源频道选择成员。");
  expect(fireEvent.keyDown(input, { key: "Enter" })).toBe(false);
  expect(input).toHaveFocus();
  fireEvent.keyDown(input, { key: "Escape" });
  expect(trigger).toHaveAttribute("aria-expanded", "false");
  expect(trigger).toHaveFocus();
  expect(submit).not.toHaveBeenCalled();
});

it("成员搜索排除已退出成员，输入法确认不选人，按上下键按身份选择并归还焦点", () => {
  const people = [editor, reviewer, { ...editor, id: "former", name: "周逸", status: "left" as const }];
  const onChange = vi.fn();
  render(<PeoplePicker name="member" label="成员" people={people} options={memberOptions(people)} placeholder="选择成员" onChange={onChange} />);
  const button = screen.getByRole("button", { name: "搜索成员" });
  fireEvent.click(button);
  const search = screen.getByRole("combobox", { name: "搜索成员" });
  expect(search).toHaveFocus();
  const options = within(screen.getByRole("listbox", { name: "成员" }));
  expect(options.getAllByRole("option")).toHaveLength(2);
  expect(options.queryByText("周逸")).toBeNull();
  expect(options.getByRole("option", { name: /王莉.*编辑.*writer/ })).toBeVisible();
  expect(options.getByRole("option", { name: /王莉.*复核旧订单.*checker/ })).toBeVisible();
  fireEvent.compositionStart(search);
  fireEvent.change(search, { target: { value: "王" } });
  fireEvent.keyDown(search, { key: "Enter" });
  fireEvent.keyDown(search, { key: "Escape" });
  expect(search).toHaveFocus();
  expect(onChange).not.toHaveBeenCalled();
  fireEvent.compositionEnd(search);
  fireEvent.keyDown(search, { key: "ArrowDown" });
  fireEvent.keyDown(search, { key: "ArrowUp" });
  fireEvent.keyDown(search, { key: "ArrowDown" });
  fireEvent.keyDown(search, { key: "Enter" });
  expect(onChange).toHaveBeenCalledExactlyOnceWith(reviewer.id);
  const field = screen.getByRole("combobox", { name: "成员" });
  expect(field).toHaveValue(reviewer.id);
  expect(field).toHaveFocus();
  fireEvent.click(button);
  const again = screen.getByRole("combobox", { name: "搜索成员" });
  fireEvent.change(again, { target: { value: "已退出" } });
  fireEvent.keyDown(again, { key: "Enter" });
  expect(screen.getByRole("status")).toHaveTextContent("没有符合条件");
  fireEvent.keyDown(again, { key: "Escape" });
  expect(button).toHaveFocus();
  expect(field).toHaveValue(reviewer.id);
  expect(onChange).toHaveBeenCalledTimes(1);
});

it("邀请时按 Agent 和厂商切换已保存模型，保留完整的多段名称并允许编辑", async () => {
  localStorage.clear();
  const save = vi.fn(async (_path: string, init: RequestInit) => Response.json({ ...editor, ...JSON.parse(String(init.body)) }));
  vi.stubGlobal("fetch", save);
  render(<Members path="/api/v1/projects/p/channels/c" profiles={profiles} providers={[]} members={[]} onMutation={vi.fn()} onMention={vi.fn()} />);
  fireEvent.click(screen.getByRole("button", { name: "添加 Bot" }));
  fireEvent.click(screen.getByRole("menuitem", { name: "浏览模板" }));
  const template = screen.getByRole("dialog", { name: "浏览模板" });
  expect(within(template).getByRole("group", { name: "pi east" })).toBeVisible();
  expect(within(template).getByRole("group", { name: "pi west" })).toBeVisible();
  fireEvent.click(screen.getByText(profiles[0].name!));
  expect(screen.getByRole("button", { name: /^选择 Agent/ })).toHaveTextContent("east/model-a");
  fireEvent.click(screen.getByRole("button", { name: "更换模板" }));
  const search = screen.getByRole("searchbox", { name: "搜索模板" });
  fireEvent.change(search, { target: { value: "复核" } });
  fireEvent.keyDown(search, { key: "Enter" });
  expect(screen.getByRole("button", { name: /^选择 Agent/ })).toHaveTextContent("west/group/model-b");
  expect(save).not.toHaveBeenCalled();
  fireEvent.click(screen.getByRole("button", { name: /^选择 Agent/ }));
  fireEvent.click(screen.getByRole("button", { name: "自定义模型" }));
  fireEvent.change(screen.getByLabelText("模型 ID"), { target: { value: "west/group/model-c" } });
  fireEvent.click(screen.getByRole("button", { name: "应用选择" }));
  fireEvent.click(screen.getByRole("button", { name: "保存成员" }));
  await waitFor(() => expect(screen.queryByRole("dialog", { name: "添加成员" })).toBeNull());
  await screen.findByText("暂无频道成员");
  expect(save).toHaveBeenCalledTimes(1);
  expect(save.mock.calls[0][0]).toBe("/api/v1/projects/p/channels/c/members");
  expect(save.mock.calls[0][1].method).toBe("POST");
  expect(JSON.parse(String(save.mock.calls[0][1].body))).toMatchObject({
    profile_id: "south", role: "复核", provider_id: "pi", model: "west/group/model-c",
  });
});

it("任务只从同频道用户原话预填，编辑后再提交，失败时目标和约束都保留", async () => {
  const source = { ...scope, id: "source", sequence: 13, content: "检查导出样例", sender_id: "user", source_kind: "local_user_chat" };
  const request = vi.fn(async (path: string, options?: Parameters<ApiRequest>[1]) => {
    if (options?.method === "POST") throw { status: 409, problem: { message: "任务未保存" } };
    if (path.includes("/history?")) return { items: [
      source,
      { ...source, id: "away", channel_id: "other", content: "另一频道" },
      { ...source, id: "advice", sender_id: "writer", source_kind: "member", content: "成员建议" },
    ] };
    return { items: [] };
  });
  const jump = vi.fn();
  render(<OperationsPanel onMessageJump={jump} section="tasks" scope={scope} request={request as ApiRequest} revision={0} members={[editor]} />);
  fireEvent.click(screen.getByRole("button", { name: "新建任务" }));
  expect(screen.getByLabelText("说明与约束")).not.toBeVisible();
  expect(request.mock.calls.some(([path]) => path.includes("/history"))).toBe(false);
  fireEvent.click(screen.getByText("从频道原话填写"));
  const select = await screen.findByLabelText("本频道中你发过的消息");
  expect(within(select).queryByText(/另一频道|成员建议/)).toBeNull();
  fireEvent.change(select, { target: { value: "source" } });
  fireEvent.click(screen.getByRole("button", { name: "填入任务目标" }));
  const title = screen.getByLabelText("任务目标");
  expect(title).toHaveValue(source.content);
  expect(title).toHaveFocus();
  fireEvent.click(screen.getByRole("button", { name: "回看原话 #13" }));
  expect(jump).toHaveBeenCalledExactlyOnceWith({ ...scope, message_id: "source" });
  expect(screen.queryByRole("button", { name: "填入验收条件" })).toBeNull();
  expect(screen.queryByLabelText("验收条件")).toBeNull();
  fireEvent.change(title, { target: { value: "核对四月导出" } });
  fireEvent.click(screen.getByText("说明、类型和负责人"));
  fireEvent.change(screen.getByLabelText("说明与约束"), { target: { value: "保留旧版列顺序" } });
  fireEvent.change(screen.getByLabelText("任务类型"), { target: { value: "coding" } });
  expect(request.mock.calls.filter(([, options]) => options?.method === "POST")).toHaveLength(0);
  fireEvent.click(screen.getByRole("button", { name: "创建并开始" }));
  expect(await screen.findByRole("alert")).toHaveTextContent("任务未保存");
  const writes = request.mock.calls.filter(([, options]) => options?.method === "POST");
  expect(writes).toHaveLength(1);
  expect(writes[0][0]).toMatch(/\/subareas$/);
  expect(writes[0][1]?.body).toMatchObject({ title: "核对四月导出", description: "保留旧版列顺序", kind: "coding" });
  expect(title).toHaveValue("核对四月导出");
  expect(screen.getByLabelText("说明与约束")).toHaveValue("保留旧版列顺序");
});

it("邀请过程中预设已经归档，阻止保存旧身份并允许改为自定义", () => {
  const save = vi.fn();
  vi.stubGlobal("fetch", save);
  const panel = (items: AgentProfile[]) => <Members path="/channel" providers={[]} profiles={items} members={[]}
    onMutation={vi.fn()} onMention={vi.fn()} />;
  const { rerender } = render(panel(profiles));
  fireEvent.click(screen.getByRole("button", { name: "添加 Bot" }));
  fireEvent.click(screen.getByRole("menuitem", { name: "浏览模板" }));
  fireEvent.click(screen.getByText(profiles[1].name!));
  rerender(panel([profiles[0], { ...profiles[1], archived_at: created_at }]));
  expect(screen.getByRole("alert")).toHaveTextContent("预设模板已不可用");
  const submit = screen.getByRole("button", { name: "保存成员" });
  expect(submit).toBeDisabled();
  fireEvent.submit(submit.closest("form")!);
  expect(save).not.toHaveBeenCalled();
  fireEvent.click(screen.getByRole("button", { name: "更换模板" }));
  fireEvent.click(screen.getByRole("button", { name: "从空白开始" }));
  expect(screen.getByRole("button", { name: "保存成员" })).toBeEnabled();
  expect(screen.queryByRole("alert")).toBeNull();
});

it("正在高亮的候选退出后，回车不会误选另一位同名成员", () => {
  const onChange = vi.fn();
  const field = (people: Member[]) => <PeoplePicker name="owner" label="负责人" people={people} options={memberOptions(people)}
    placeholder="未指定" onChange={onChange} />;
  const { rerender } = render(field([editor, reviewer]));
  fireEvent.click(screen.getByRole("button", { name: "搜索负责人" }));
  const input = screen.getByRole("combobox", { name: "搜索负责人" });
  fireEvent.keyDown(input, { key: "ArrowDown" });
  rerender(field([editor]));
  expect(screen.getByRole("status")).toHaveTextContent("原候选已不可用");
  fireEvent.keyDown(input, { key: "Enter" });
  expect(onChange).not.toHaveBeenCalled();
  expect(input).toHaveFocus();
  fireEvent.keyDown(input, { key: "ArrowDown" });
  fireEvent.keyDown(input, { key: "Enter" });
  expect(onChange).toHaveBeenCalledExactlyOnceWith(editor.id);
});

it("原话列表跟随本频道新消息刷新，编辑中的字段保持原样", async () => {
  const items: object[] = [];
  const request = vi.fn(async (path: string) => ({ items: path.includes("/history?") ? [...items] : [] }));
  const panel = (messageRevision: number) => <OperationsPanel section="tasks" request={request as ApiRequest} scope={scope}
    members={[]} revision={0} messageRevision={messageRevision} />;
  const { rerender } = render(panel(0));
  fireEvent.click(screen.getByRole("button", { name: "新建任务" }));
  fireEvent.click(screen.getByText("从频道原话填写"));
  await screen.findByText("本页没有你发过的文字消息。");
  fireEvent.change(screen.getByLabelText("任务目标"), { target: { value: "核对库存" } });
  items.push({ ...scope, id: "message", sender_id: "user", source_kind: "local_user_chat", content: "检查库存减少原因", sequence: 1 });
  rerender(panel(1));
  expect(await screen.findByRole("option", { name: /检查库存减少原因/ })).toBeVisible();
  expect(screen.getByLabelText("任务目标")).toHaveValue("核对库存");
  expect(request.mock.calls.filter(([path]) => path.endsWith("/tasks"))).toHaveLength(1);
});

it("成员搜索区分同名同后缀，勾选独立于高亮，回到下拉框不提交", () => {
  const left = { ...editor, id: "left-12345678" };
  const right = { ...editor, id: "right-12345678" };
  const change = vi.fn();
  const { rerender } = render(<PeoplePicker label="接收成员" name="recipient" required people={[left, right]}
    options={memberOptions([left, right])} selected={right.id} onChange={change} />);
  const native = screen.getByRole("combobox", { name: "接收成员" });
  expect(screen.getByLabelText("接收成员")).toBe(native);
  expect(native).toBeRequired();
  expect(native).toHaveValue(right.id);
  const button = screen.getByRole("button", { name: "搜索接收成员" });
  expect(button).toHaveAccessibleDescription("按名称或角色搜索");
  fireEvent.click(button);
  const search = screen.getByRole("combobox", { name: "搜索接收成员" });
  const list = within(screen.getByRole("listbox"));
  const a = list.getByRole("option", { name: /left-12345678/ });
  const b = list.getByRole("option", { name: /right-12345678/ });
  expect(screen.getByText("接收成员 王莉 编辑 right-12345678")).toBeVisible();
  fireEvent.keyDown(search, { key: "ArrowUp" });
  expect(a).toHaveAttribute("data-highlight", "true");
  expect(a).toHaveAttribute("aria-selected", "false");
  expect(b).toHaveAttribute("aria-selected", "true");
  expect(search).toHaveAttribute("aria-activedescendant", a.id);
  fireEvent.focus(native);
  expect(screen.queryByRole("listbox")).toBeNull();
  expect(change).not.toHaveBeenCalled();
  rerender(<PeoplePicker label="接收成员" name="recipient" required people={[left]}
    options={memberOptions([left])} selected={right.id} onChange={change} />);
  expect(native).toHaveValue(right.id);
  expect(within(native).getByRole("option", { name: "原选择不可用" })).toBeDisabled();
  expect(change).not.toHaveBeenCalled();
});

it("已选人不可用时不误选同名替代项，无匹配与候选失效分别提示", () => {
  const change = vi.fn();
  render(<PeoplePicker label="负责成员" name="owner" people={[editor]} selected="other"
    placeholder="频道默认接话人" options={[["other", "原成员不可用"], ...memberOptions([editor])]} onChange={change} />);
  fireEvent.click(screen.getByRole("button", { name: "搜索负责成员" }));
  const input = screen.getByRole("combobox", { name: "搜索负责成员" });
  expect(input).not.toHaveAttribute("aria-activedescendant");
  expect(screen.getByRole("status")).toHaveTextContent("原候选已不可用");
  fireEvent.keyDown(input, { key: "Enter" });
  fireEvent.change(input, { target: { value: "原成员" } });
  expect(screen.getByRole("status")).toHaveTextContent("没有符合条件");
  fireEvent.keyDown(input, { key: "Enter" });
  expect(change).not.toHaveBeenCalled();
  fireEvent.change(input, { target: { value: "编辑" } });
  fireEvent.keyDown(input, { key: "Enter" });
  expect(change).toHaveBeenCalledExactlyOnceWith(editor.id);
});
