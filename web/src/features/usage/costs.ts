import { t } from "../../i18n/accounts";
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
    if (costs.actual_usd) amounts.push(t("实际 {0}", money(costs.actual_usd)));
    if (costs.estimated_usd) amounts.push(t("估算 {0}", money(costs.estimated_usd)));
    if (costs.subscription_usd) amounts.push(t("订阅等价 {0}", money(costs.subscription_usd)));
    notes.push(t("已计入 {0} 轮差额（{1}），未拆分到单次调用。", costs.applied, amounts.join(t("、")) || money(0)));
  }
  if (costs.partial) notes.push(t("{0} 轮仅部分覆盖，未补入差额。", costs.partial));
  if (costs.conflicts) notes.push(t("{0} 轮费用冲突，未补入差额。", costs.conflicts));
  return notes;
}
