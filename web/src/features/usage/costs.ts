import type { UsageTotals } from "../../api/usage";

const dollars = new Intl.NumberFormat("en-US", { style: "currency", currency: "USD", maximumFractionDigits: 8 });

export function money(value: number) {
  return value > 0 && value < 1e-8 ? "< $0.00000001" : dollars.format(value);
}

export function turnCostNotes(costs: UsageTotals["turn_costs"]) {
  const notes: string[] = [];
  if (!costs) return notes;
  if (costs.applied) {
    const amounts = [];
    if (costs.actual_usd) amounts.push("实际 " + money(costs.actual_usd));
    if (costs.estimated_usd) amounts.push("估算 " + money(costs.estimated_usd));
    if (costs.subscription_usd) amounts.push("订阅等价 " + money(costs.subscription_usd));
    notes.push(`已计入 ${costs.applied} 轮差额（${amounts.join("、") || money(0)}），未拆分到单次调用。`);
  }
  if (costs.partial) notes.push(`${costs.partial} 轮仅部分覆盖，未补入差额。`);
  if (costs.conflicts) notes.push(`${costs.conflicts} 轮费用冲突，未补入差额。`);
  return notes;
}
