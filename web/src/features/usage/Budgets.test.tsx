import { fireEvent, render, screen, within } from "@testing-library/react";
import { expect, it, vi } from "vitest";
import { budgetsPath, type BudgetReport } from "../../api/budgets";
import type { ApiRequest } from "../operations/shared";
import { Budgets } from "./Budgets";

const limit = { scope: "workspace", target_id: "", limit_usd: 50 } as const;
const rate = { provider_id: "pi", model: "small", input_tokens: 10000, output_tokens: 1000,
  input_usd_per_million: 2, output_usd_per_million: 7 };
const report: BudgetReport = {
  revision: 3, rates: [rate],
  limits: [{ ...limit, actual_usd: 9, estimated_usd: 1, reserved_usd: 5, remaining_usd: 35 }],
  pending: [{ turn_id: "turn-x", created_at: "2026-12-21T07:55:30Z", provider_id: "pi", model: "small", reserved_usd: 5 }],
};

async function open(send: (path: string, options?: Parameters<ApiRequest>[1]) => Promise<unknown>) {
  render(<Budgets context={{ request: send as ApiRequest, members: [], revision: 1 }} />);
  fireEvent.click(await screen.findByRole("button", { name: /本月可用 \$35.00/ }));
}

const press = (name: string | RegExp) => fireEvent.click(screen.getByRole("button", { name }));
const enter = (label: string | RegExp, value: string) => fireEvent.change(screen.getByLabelText(label), { target: { value } });

it("分开展示实付、估算和预留，按执行标识将待核对费用结算为零", async () => {
  const request = vi.fn().mockResolvedValueOnce(report).mockResolvedValue({ ...report, pending: [] });
  await open(request);
  const view = within(screen.getByRole("region", { name: "当前预算" }));
  for (const text of ["实付 $9.00", "估算 $1.00", "预留 $5.00"]) expect(view.getByText(text)).toBeVisible();
  press("核对费用");
  enter("实际费用（美元）", "0");
  press("确认结算");
  expect(request).toHaveBeenCalledWith(budgetsPath + "/settle", { method: "POST", body: { turn_id: "turn-x", actual_usd: 0 } });
  expect(await screen.findByText("已按实际费用结算预留。")).toBeVisible();
  expect(screen.queryByRole("button", { name: "核对费用" })).toBeNull();
});

it("同名成员按频道区分，新增日预算保留其他预算与价格，排除报告中的金额", async () => {
  const request = vi.fn(async (path: string) => path.includes("/targets") ? { items: [
    { id: "m1", name: "小月", channel_name: "发版" }, { id: "m2", name: "小月", channel_name: "开发" },
  ] } : report);
  await open(request);
  press("添加预算");
  enter("预算范围", "member");
  enter("搜索成员", "小月");
  expect(await screen.findByRole("option", { name: /小月 · 开发/ })).toBeInTheDocument();
  enter("选择成员", "m2");
  enter("预算上限（美元）", "8.2");
  press("保存");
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
  press("保存");
  expect(screen.getByRole("alert")).toHaveTextContent("输入和输出单价不能同时为零");
  expect(request).toHaveBeenCalledTimes(1);
  enter(/输出单价/, "0.000002");
  press("保存");
  expect(await screen.findByText("预算配置已变化")).toBeVisible();
  expect(screen.getByLabelText(/输出单价/)).toHaveValue(0.000002);
  expect(request).toHaveBeenCalledWith(budgetsPath, { method: "PUT", body: {
    revision: 3, limits: [limit], rates: [{ ...rate, input_usd_per_million: 0, output_usd_per_million: 0.000002 }],
  } });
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

it("按成员设置选模顺序，提交时保留其他成员的策略和预算", async () => {
  const another = { member_id: "m2", provider_id: "pi", strategy: "cost", options: [{ model: "small" }] };
  const config = { ...report, rates: [{ ...rate, provider_id: "orbit" }], selections: [another] };
  const request = vi.fn(async (path: string) => {
    if (path.endsWith("routing")) return { items: [{ member_id: "m1", name: "小雨", provider_id: "orbit", providers: [] }] };
    if (path.endsWith("providers")) return [{ id: "orbit", install: "installed", capabilities: { quota: true, subscription_models: true },
      models: [{ id: "small" }, { id: "pro" }] }];
    return config;
  });
  await open(request);
  press("设置选模策略");
  await screen.findByText(/小雨/);
  enter("选择成员", "m1");
  await screen.findByLabelText("选模策略");
  enter("选模策略", "quality");
  enter("添加候选模型", "small");
  enter("添加候选模型", "pro");
  expect(screen.getByRole("button", { name: "保存选模策略" })).toBeDisabled();
  fireEvent.click(screen.getAllByRole("button", { name: "标记为订阅内" })[1]);
  press("上移 pro");
  press("保存选模策略");
  await screen.findByText("选模策略已保存，下一轮生效。");
  expect(request).toHaveBeenCalledWith(budgetsPath, { method: "PUT", body: {
    revision: 3, limits: [limit], rates: config.rates, selections: [another, {
      member_id: "m1", provider_id: "orbit", strategy: "quality", options: [{ model: "pro", subscription: true }, { model: "small" }],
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

it("模型价格和预算候选都保留新驱动的完整厂商与模型 ID", async () => {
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
  expect(screen.getByLabelText<HTMLInputElement>("模型 ID").list?.options[0].value).toBe(model);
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
