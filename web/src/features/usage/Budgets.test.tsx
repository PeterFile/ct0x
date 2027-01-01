import { act, fireEvent, render, screen, within } from "@testing-library/react";
import { expect, it, vi } from "vitest";
import { budgetsPath, type BudgetReport } from "../../api/budgets";
import type { ApiRequest } from "../operations/shared";
import { stubDialogMethods } from "../../test/dialog";
import { BoundBudgetDialog, Budgets } from "./Budgets";

stubDialogMethods();

const limit = { scope: "workspace", target_id: "", limit_usd: 50 } as const;
const rate = { provider_id: "pi", model: "small", input_tokens: 10000, output_tokens: 1000,
  input_usd_per_million: 2, output_usd_per_million: 7 };
const report: BudgetReport = {
  revision: 3, rates: [rate],
  limits: [{ ...limit, actual_usd: 9, estimated_usd: 1, reserved_usd: 5, remaining_usd: 35 }],
  pending: [{ turn_id: "turn-x", created_at: "2026-12-21T07:55:30Z", provider_id: "pi", model: "small", reserved_usd: 5 }],
};

async function open(send: (path: string, options?: Parameters<ApiRequest>[1]) => Promise<unknown>, readOnly?: boolean) {
  render(<Budgets context={{ request: send as ApiRequest, members: [], revision: 1, readOnly }} />);
  await screen.findByRole("region", { name: "当前预算" });
}

const press = (name: string | RegExp) => fireEvent.click(screen.getByRole("button", { name }));
const enter = (label: string | RegExp, value: string) => fireEvent.change(screen.getByLabelText(label), { target: { value } });

it("同一时刻相同预留的两轮使用可见序号区分，确认发送原执行编号，取消还焦，支持零金额结算", async () => {
  const pending = ["shared-1", "shared-2"].map(turn_id => ({ ...report.pending[0], turn_id }));
  const request = vi.fn().mockResolvedValue({ ...report, pending });
  await open(request);
  const buttons = screen.getAllByRole("button", { name: "核对费用" });
  expect(buttons[1]).toHaveAccessibleDescription("第 2 项");
  fireEvent.click(buttons[1]);
  const input = screen.getByLabelText("实际费用（美元）");
  expect(input).toHaveFocus();
  expect(screen.getByText(/第 2 项/)).toBeVisible();
  expect(screen.queryByText(/shared-2/)).toBeNull();
  expect(screen.queryByText(/shared-1/)).toBeNull();
  expect(screen.getByText(/无法撤销/)).toBeVisible();
  press("取消");
  const reopened = screen.getAllByRole("button", { name: "核对费用" });
  expect(reopened[1]).toHaveFocus();
  expect(request).toHaveBeenCalledOnce();
  fireEvent.click(reopened[1]);
  enter("实际费用（美元）", "0");
  press("确认结算");
  await screen.findByText("已按实际费用结算预留。");
  expect(request).toHaveBeenCalledWith(budgetsPath + "/settle", { method: "POST", body: { turn_id: "shared-2", actual_usd: 0 } });
});

it("同名同频道时按稳定顺序消歧且不暴露内部编号，改动搜索不会误用上一个目标", async () => {
  const members = ["shared-prefix-1", "shared-prefix-2"].map(id => ({ id, name: "小月", channel_name: "发布" }));
  const request = vi.fn(async (path: string, _options?: Parameters<ApiRequest>[1]) => path.includes("/targets") ? { items: members } : report);
  await open(request);
  press("添加预算");
  enter("预算范围", "member");
  const field = screen.getByRole("combobox", { name: "成员" });
  fireEvent.focus(field);
  expect(await screen.findByRole("option", { name: "小月 发布 第 1 项" })).toBeVisible();
  fireEvent.click(screen.getByRole("option", { name: "小月 发布 第 2 项" }));
  expect(field).toHaveValue("小月 发布");
  expect(field).toHaveAccessibleDescription("第 2 项");
  expect(screen.getByText("第 2 项")).toBeVisible();
  expect(screen.queryByText(/shared-prefix/)).toBeNull();
  expect(screen.queryByRole("listbox")).toBeNull();
  enter("成员", "小月");
  await screen.findByRole("option", { name: /第 1 项/ });
  fireEvent.keyDown(field, { key: "Escape" });
  expect(field).toHaveAttribute("aria-expanded", "false");
  expect(field).toHaveValue("小月");
  enter("预算上限（美元）", "5");
  press("保存预算");
  expect(field).toBeInvalid();
  expect(screen.queryByText("shared-prefix-2", { selector: "code" })).toBeNull();
  expect(request.mock.calls.some(([, options]) => options?.method === "PUT")).toBe(false);
});

it("上次搜索的回执迟到也不会替换最新候选，切换预算范围时清除选择", async () => {
  let finish!: (result: unknown) => void;
  const stale = new Promise(resolve => { finish = resolve; });
  const request = vi.fn(async (path: string) => {
    if (!path.includes("/targets")) return report;
    const params = new URL(path, "http://localhost").searchParams;
    if (params.get("q") === "旧") return stale;
    return { items: params.get("q") === "新" ? [{ id: "p2", name: "新项目" }] : [] };
  });
  await open(request);
  press("添加预算");
  enter("预算范围", "project");
  enter("项目", "旧");
  enter("项目", "新");
  const choice = await screen.findByRole("option", { name: "新项目" });
  await act(async () => {
    finish({ items: [{ id: "p1", name: "旧项目" }] });
    await stale;
  });
  expect(choice).toBeVisible();
  expect(screen.queryByRole("option", { name: "旧项目" })).toBeNull();
  fireEvent.click(choice);
  expect(screen.getByRole("combobox", { name: "项目" })).toHaveValue("新项目");
  enter("预算范围", "task");
  const task = screen.getByRole("combobox", { name: "任务" });
  expect(task).toHaveValue("");
  fireEvent.focus(task);
  expect(await screen.findByText("没有匹配的任务")).toBeVisible();
});

it("移除只针对完整编号，取消移除回到原按钮，超出额度不使用负可用金额", async () => {
  const limits = ["same-member-a", "same-member-b"].map(id => ({
    ...report.limits[0], scope: "member", target_id: id, target_name: "小周",
  }));
  const request = vi.fn().mockResolvedValue({ ...report, limits: [{ ...report.limits[0], remaining_usd: -1 }, ...limits] });
  await open(request);
  expect(screen.getByText("超出 $1.00 / $50.00")).toBeVisible();
  const remove = /移除成员日预算 小周 第 2 项/;
  press(remove);
  expect(screen.getByText(/移除「成员日预算 小周 第 2 项」/)).toBeVisible();
  expect(screen.getByRole("button", { name: "取消" })).toHaveFocus();
  press("取消");
  expect(screen.getByRole("button", { name: remove })).toHaveFocus();
  expect(request).toHaveBeenCalledOnce();
});

it("分开展示实付、估算和预留，按执行标识将待核对费用结算为零", async () => {
  const request = vi.fn().mockResolvedValueOnce(report).mockResolvedValue({ ...report, pending: [] });
  await open(request);
  const view = within(screen.getByRole("region", { name: "当前预算" }));
  for (const text of ["实付 $9.00", "估算 $1.00", "预留 $5.00"]) expect(view.getByText(text)).toBeVisible();
  expect(view.queryByText("预算占用（含估算和预留）")).toBeNull();
  expect(view.queryByRole("button", { name: "刷新预算" })).toBeNull();
  press("核对费用");
  enter("实际费用（美元）", "0");
  press("确认结算");
  expect(request).toHaveBeenCalledWith(budgetsPath + "/settle", { method: "POST", body: { turn_id: "turn-x", actual_usd: 0 } });
  expect(await screen.findByText("已按实际费用结算预留。")).toBeVisible();
  expect(screen.queryByRole("button", { name: "核对费用" })).toBeNull();
});

it("预算逐项计入实付、估算和预留，唯一成员不暴露编号前缀，归档只读时不提供写入", async () => {
  const request = vi.fn().mockResolvedValue({ ...report, limits: [
    ...report.limits,
    { scope: "member", target_id: "m1234567890", target_name: "小月", limit_usd: 0.000002,
      actual_usd: 0.000001, estimated_usd: 0.000002, reserved_usd: 0, remaining_usd: -0.000001 },
  ] });
  await open(request, true);
  const workspace = within(screen.getByRole("region", { name: "工作区月预算" }));
  expect(workspace.getByRole("meter")).toHaveAttribute("aria-valuetext", "$15.00 / $50.00");
  expect(workspace.getByText("可用 $35.00 / $50.00")).toBeVisible();
  const member = within(screen.getByRole("region", { name: "成员日预算 小月" }));
  expect(screen.queryByText(/m1234567/)).toBeNull();
  expect(member.getByRole("meter")).toHaveAttribute("aria-valuetext", "$0.000003 / $0.000002");
  expect(member.getByRole("meter")).toHaveAttribute("aria-valuenow", "0.000002");
  expect(member.getByText("超出 $0.000001 / $0.000002")).toBeVisible();
  expect(member.getByText("预留 $0.00")).toBeVisible();
  expect(screen.queryByRole("tablist")).toBeNull();
  expect(screen.queryByText("已完成")).toBeNull();
  expect(screen.queryByRole("button", { name: /移除|编辑|添加|核对费用|设置选模/ })).toBeNull();
  expect(request).toHaveBeenCalledOnce();
});

it("同名成员按频道区分且不拼接原始编号，新增日预算保留其他预算与价格", async () => {
  const request = vi.fn(async (path: string) => path.includes("/targets") ? { items: [
    { id: "m1", name: "小月", channel_name: "发版" }, { id: "m2", name: "小月", channel_name: "开发" },
  ] } : report);
  await open(request);
  press("添加预算");
  enter("预算范围", "member");
  const field = screen.getByRole("combobox", { name: "成员" });
  enter("成员", "小月");
  const second = await screen.findByRole("option", { name: "小月 开发" });
  expect(request).toHaveBeenCalledWith(budgetsPath + "/targets?scope=member&q=" + encodeURIComponent("小月"), expect.anything());
  fireEvent.keyDown(field, { key: "ArrowUp" });
  expect(field).toHaveAttribute("aria-activedescendant", second.id);
  fireEvent.keyDown(field, { key: "Enter", isComposing: true });
  expect(second).toBeVisible();
  fireEvent.keyDown(field, { key: "Enter" });
  expect(field).toHaveValue("小月 开发");
  enter("预算上限（美元）", "8.2");
  press("保存预算");
  expect(request).toHaveBeenCalledWith(budgetsPath, { method: "PUT", body: { revision: 3,
    limits: [limit, { scope: "member", target_id: "m2", limit_usd: 8.2 }], rates: [rate] } });
  await screen.findByText("设置已保存。");
});

it("价格不允许全部为零，保存失败保留原始版本与草稿", async () => {
  const request = vi.fn().mockResolvedValueOnce(report).mockRejectedValueOnce({ status: 409, problem: { message: "预算配置已变化" } });
  await open(request);
  press(/编辑价格/);
  enter(/输入单价/, "0");
  enter(/输出单价/, "0");
  press("保存价格");
  expect(screen.getByRole("alert")).toHaveTextContent("输入和输出单价不能同时为零");
  expect(request).toHaveBeenCalledTimes(1);
  enter(/输出单价/, "0.000002");
  press("保存价格");
  expect(await screen.findByText("预算配置已变化")).toBeVisible();
  expect(screen.getByLabelText(/输出单价/)).toHaveValue(0.000002);
  expect(request).toHaveBeenCalledWith(budgetsPath, { method: "PUT", body: {
    revision: 3, limits: [limit], rates: [{ ...rate, input_usd_per_million: 0, output_usd_per_million: 0.000002 }],
  } });
});

it.each([false, true])("未设置预算与价格时隐藏选模区块、提供空态行动按钮并折叠说明，readOnly=%s", async readOnly => {
  const request = vi.fn().mockResolvedValue({ ...report, limits: [], rates: [], pending: [] });
  await open(request, readOnly);
  const budgets = within(screen.getByRole("region", { name: "当前预算" }));
  const prices = within(screen.getByRole("region", { name: "模型价格" }));
  expect(budgets.getByText("尚未限制成员执行费用。")).toBeInTheDocument();
  expect(prices.getByText("尚未设置模型价格。")).toBeInTheDocument();
  expect(screen.queryByRole("region", { name: "成员选模" })).toBeNull();
  expect(screen.queryByRole("button", { name: "刷新预算" })).toBeNull();
  expect(screen.queryByRole("status")).toBeNull();
  expect(screen.queryByRole("alert")).toBeNull();
  expect(!!budgets.queryByRole("button", { name: "添加预算" })).toBe(!readOnly);
  expect(!!prices.queryByRole("button", { name: "添加价格" })).toBe(!readOnly);
  const help = screen.getByText("计费与预算说明");
  expect(help.closest("details")).not.toHaveAttribute("open");
  fireEvent.click(help);
  expect(help.closest("details")).toHaveAttribute("open");
  expect(request).toHaveBeenCalledOnce();
});

it("删除预算先确认，取消不发送请求，确认后保留价格", async () => {
  const request = vi.fn().mockResolvedValueOnce(report).mockResolvedValue({ ...report, limits: [] });
  await open(request);
  press("移除工作区月预算");
  press("取消");
  expect(request).toHaveBeenCalledTimes(1);
  press("移除工作区月预算");
  press("确认移除");
  expect(request).toHaveBeenCalledWith(budgetsPath, { method: "PUT", body: { revision: 3, limits: [], rates: [rate] } });
  await screen.findByText("尚未限制成员执行费用。");
});

it("同名模型按服务商移除价格，取消后焦点回到原入口", async () => {
  const other = { ...rate, provider_id: "orbit" };
  const request = vi.fn().mockResolvedValue({ ...report, rates: [rate, other] });
  await open(request);
  press("移除价格 orbit small");
  expect(screen.getByText(/移除「orbit small」的价格后/)).toBeVisible();
  expect(screen.getByRole("button", { name: "取消" })).toHaveFocus();
  press("取消");
  expect(screen.getByRole("button", { name: "移除价格 orbit small" })).toHaveFocus();
  expect(request).toHaveBeenCalledOnce();
  press("移除价格 orbit small");
  press("确认移除");
  expect(request).toHaveBeenCalledWith(budgetsPath, { method: "PUT", body: { revision: 3, limits: [limit], rates: [rate] } });
});

it("按成员设置选模顺序，唯一成员不暴露编号前缀，提交时保留其他成员的策略和预算", async () => {
  const another = { member_id: "m2", provider_id: "pi", strategy: "cost", options: [{ model: "small" }] };
  const config = { ...report, rates: [{ ...rate, provider_id: "orbit" }], selections: [another] };
  const request = vi.fn(async (path: string) => {
    if (path.endsWith("routing")) return { items: [{ member_id: "m1abcdef1234", name: "小雨", provider_id: "orbit", providers: [] }] };
    if (path.endsWith("providers")) return [{ id: "orbit", install: "installed", capabilities: { quota: true, subscription_models: true },
      models: [{ id: "small" }, { id: "pro" }] }];
    return config;
  });
  await open(request);
  press("设置选模策略");
  const option = await screen.findByRole("option", { name: "小雨" });
  expect(option).toHaveTextContent(/^小雨$/);
  enter("选择成员", "m1abcdef1234");
  await screen.findByLabelText("选模策略");
  enter("选模策略", "quality");
  enter("添加候选模型", "small");
  enter("添加候选模型", "pro");
  expect(screen.getByRole("button", { name: "保存选模策略" })).toBeDisabled();
  const [small, pro] = screen.getAllByRole("button", { name: "标记为订阅内", pressed: false });
  fireEvent.click(pro);
  expect(small).toHaveAttribute("aria-pressed", "false");
  expect(screen.getByRole("button", { name: "改用计价", pressed: true })).toBeVisible();
  expect(screen.getByRole("button", { name: "保存选模策略" })).toBeEnabled();
  press("改用计价");
  expect(screen.getByRole("button", { name: "保存选模策略" })).toBeDisabled();
  fireEvent.click(pro);
  expect(request).not.toHaveBeenCalledWith(budgetsPath, expect.objectContaining({ method: "PUT" }));
  press("上移 pro");
  press("保存选模策略");
  await screen.findByText("选模策略已保存，下一轮生效。");
  expect(request).toHaveBeenCalledWith(budgetsPath, { method: "PUT", body: {
    revision: 3, limits: [limit], rates: config.rates, selections: [another, {
      member_id: "m1abcdef1234", provider_id: "orbit", strategy: "quality", options: [{ model: "pro", subscription: true }, { model: "small" }],
    }],
  } });
});

it("备用服务商使用独立候选集，隐藏及其他服务商的模型不参与", async () => {
  await open(async path => {
    if (path.endsWith("routing")) return { items: [{ member_id: "m", name: "小林", provider_id: "codex", auto_provider: true,
      providers: [{ provider_id: "claude", model: "standard" }] }] };
    if (path.endsWith("providers")) return [
      { id: "codex", install: "installed", models: [{ id: "main" }] },
      { id: "claude", install: "installed", capabilities: { quota: true, subscription_models: false },
        models: [{ id: "private", is_hidden: true }, { id: "standard" }] },
    ];
    return report;
  });
  press("设置选模策略");
  await screen.findByText(/小林/);
  enter("选择成员", "m");
  enter("执行服务商", "claude");
  await screen.findByLabelText("选模策略");
  enter("选模策略", "cost");
  const pool = within(screen.getByLabelText("添加候选模型"));
  expect(pool.getByRole("option", { name: "standard" })).toBeVisible();
  expect(pool.queryByRole("option", { name: "main" })).toBeNull();
  expect(pool.queryByRole("option", { name: "private" })).toBeNull();
  enter("添加候选模型", "standard");
  expect(screen.queryByRole("button", { name: "标记为订阅内" })).toBeNull();
  expect(screen.getByRole("button", { name: "保存选模策略" })).toBeDisabled();
});

it("修改价格的服务商后清空原模型并按新候选提交", async () => {
  await open(async path => path.endsWith("providers") ? [
    { id: "first", models: [{ id: "m1" }] }, { id: "second", models: [{ id: "m2" }] },
  ] : report);
  press("添加价格");
  await screen.findByRole("option", { name: "first" });
  enter("服务商", "first");
  enter("模型名称", "m1");
  enter("服务商", "second");
  const model = screen.getByLabelText<HTMLInputElement>("模型名称");
  expect(model).toHaveValue("");
  expect(Array.from(model.list!.options, item => item.value)).toEqual(["m2"]);
  enter("模型名称", "m2");
  expect(new FormData(model.form!).getAll("model")).toEqual(["m2"]);
});

it("模型价格和预算候选都保留新驱动的完整厂商与模型名称", async () => {
  const model = "vendor/family/large";
  const config = { ...report, rates: [{ ...rate, provider_id: "orbit", model }] };
  const request = vi.fn(async (path: string) => {
    if (path.endsWith("routing")) return { items: [{ member_id: "m", name: "小宇", provider_id: "orbit", providers: [] }] };
    if (path.endsWith("providers")) return [{
      id: "orbit", display_name: "Orbit", install: "installed", capabilities: { connection_config: true },
      connection: { candidates: [{ provider: "vendor", model: "family/large" }] },
    }];
    return config;
  });
  await open(request);
  press("添加价格");
  await screen.findByRole("option", { name: "Orbit" });
  enter("服务商", "orbit");
  expect(screen.getByLabelText<HTMLInputElement>("模型名称").list?.options[0].value).toBe(model);
  press("取消");
  press("设置选模策略");
  await screen.findByText(/小宇/);
  enter("选择成员", "m");
  await screen.findByLabelText("选模策略");
  enter("选模策略", "cost");
  expect(screen.getByRole("option", { name: model })).toBeVisible();
  enter("添加候选模型", model);
  press("保存选模策略");
  await screen.findByText("选模策略已保存，下一轮生效。");
  expect(request).toHaveBeenCalledWith(budgetsPath, { method: "PUT", body: {
    revision: 3, limits: [limit], rates: config.rates,
    selections: [{ member_id: "m", provider_id: "orbit", strategy: "cost", options: [{ model }] }],
  } });
});

it("新增限额保持空白，阻止零与超过六位精度的金额，允许最小正金额", async () => {
  const request = vi.fn().mockResolvedValue({ ...report, limits: [] });
  await open(request);
  press("添加预算");
  const field = screen.getByLabelText("预算上限（美元）");
  expect(field).toHaveValue(null);
  for (const value of ["", "0", "0.0000001", "1.1234567", "1000001"]) {
    fireEvent.change(field, { target: { value } });
    fireEvent.blur(field);
    press("保存预算");
    expect(field).toBeInvalid();
    expect(request).toHaveBeenCalledOnce();
  }
  enter("预算上限（美元）", "0.000001");
  press("保存预算");
  await screen.findByText("设置已保存。");
  expect(request).toHaveBeenCalledWith(budgetsPath, { method: "PUT", body: {
    revision: 3, limits: [{ ...limit, limit_usd: 0.000001 }], rates: [rate],
  } });
});

it("价格中的 Token 数量必须为正整数，清空后不会把上次的值写回去", async () => {
  const request = vi.fn().mockResolvedValue(report);
  await open(request);
  expect(screen.getByText("每轮预计输入 10K、输出 1K Token")).toHaveAccessibleDescription("每轮预计输入 10,000、输出 1,000 Token");
  press(/编辑价格/);
  const field = screen.getByLabelText("每轮预计输入 Token");
  expect(field).toHaveValue(10000);
  for (const value of ["0", "3.2", "", "10000001"]) {
    fireEvent.change(field, { target: { value } });
    fireEvent.blur(field);
    press("保存价格");
    expect(field).toBeInvalid();
    expect(request).toHaveBeenCalledOnce();
  }
  enter("每轮预计输入 Token", "1");
  press("保存价格");
  await screen.findByText("设置已保存。");
  expect(request).toHaveBeenCalledWith(budgetsPath, { method: "PUT", body: {
    revision: 3, limits: [limit], rates: [{ ...rate, input_tokens: 1 }],
  } });
});

it.each(["project", "member", "task"] as const)("从 %s 配置只能为当前对象设限，不重新提交父表单", async scope => {
  const request = vi.fn().mockResolvedValue(report);
  const parent = vi.fn();
  const close = vi.fn();
  const target = { scope, target_id: "target-x", target_name: "本周汇总" };
  render(<form onSubmit={parent}>
    <BoundBudgetDialog target={target} trigger={null} request={request} onClose={close} />
  </form>);
  const dialog = within(await screen.findByRole("dialog"));
  await dialog.findByText(/本周汇总/);
  expect(dialog.queryByLabelText("预算范围")).toBeNull();
  expect(dialog.queryByText(/target-x/)).toBeNull();
  enter("预算上限（美元）", "9.5");
  press("保存预算");
  await act(async () => {});
  expect(parent).not.toHaveBeenCalled();
  expect(close).toHaveBeenCalledOnce();
  expect(request).toHaveBeenCalledWith(budgetsPath, { method: "PUT", body: {
    revision: 3, limits: [limit, { scope, target_id: "target-x", limit_usd: 9.5 }], rates: [rate],
  } });
});

it("从任务设置移除已有上限需确认，保留同名其他任务与价格", async () => {
  const target = { scope: "task" as const, target_id: "a", target_name: "报表" };
  const rows = ["a", "b"].map(target_id => ({ ...report.limits[0], ...target, target_id }));
  const request = vi.fn().mockResolvedValue({ ...report, limits: rows });
  render(<BoundBudgetDialog target={target} trigger={null} request={request} onClose={vi.fn()} />);
  expect(await screen.findByLabelText("预算上限（美元）")).toHaveValue(50);
  press("移除消费上限");
  expect(screen.getByText(/新一轮执行不再受此预算限制/)).toBeVisible();
  expect(request).toHaveBeenCalledOnce();
  press("确认移除");
  await act(async () => {});
  expect(request).toHaveBeenCalledWith(budgetsPath, { method: "PUT", body: {
    revision: 3, limits: [{ scope: "task", target_id: "b", limit_usd: 50 }], rates: [rate],
  } });
});
