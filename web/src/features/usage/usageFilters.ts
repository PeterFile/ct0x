import type { UsageSummaryQuery } from "../../api/usage";
import { t } from "../../i18n/accounts";
import { localDay, validDay, type DateRange } from "../../ui/DateRangePicker";
import { pushView, readView, viewLink, viewParams } from "../../viewLink";

export type Group = UsageSummaryQuery["summary"];
export type UsageFilters = {
  period: DateRange;
  account?: string;
  member?: string;
  group: Group;
  selected?: string;
  provider?: string;
  preset?: string;
  budgets: boolean;
  invalid?: string[];
};

export function presets() {
  const to = localDay();
  return [
    { value: "week", label: t("近 7 天"), period: { from: localDay(-6), to } },
    { value: "month", label: t("近 30 天"), period: { from: localDay(-29), to } },
    { value: "calendar", label: t("本月"), period: { from: to.slice(0, 8) + "01", to } },
  ];
}

export function readUsageFilters(): UsageFilters {
  const params = readView().page === "usage" ? viewParams() : new URLSearchParams();
  const invalid = [];
  for (const key of ["account", "member", "agent", "provider"]) {
    const alias = key + "_id";
    for (const value of params.getAll(alias)) params.append(key, value);
    params.delete(alias);
  }
  for (const key of ["account", "member", "agent", "model", "provider", "from", "to"]) {
    if (params.getAll(key).length > 1) {
      invalid.push(t("重复的筛选条件"));
      params.delete(key);
    }
    if (key !== "model" && params.has(key) && !params.get(key)?.trim()) {
      invalid.push(t("空白筛选条件"));
      params.delete(key);
    }
  }
  const from = params.get("from");
  const to = params.get("to");
  let period = presets()[0].period;
  if (validDay(from) && validDay(to) && from <= to) period = { from, to };
  else if (from !== null || to !== null) invalid.push(t("日期范围"));
  else if (params.get("range") === "all") period = { from: "", to: "" };
  else if (params.has("range")) invalid.push(t("日期范围"));

  const rank = params.get("rank");
  const group = params.has("agent") || (!params.has("model") && (rank === "agent" || rank === "member")) ? "agent" : "model";
  if (params.has("agent") && params.has("model")) invalid.push(t("模型"));
  for (const key of ["project", "channel", "task", "session", "run"]) {
    if (params.has(key) || params.has(key + "_id")) invalid.push(t("项目、频道、任务或会话"));
  }
  if (rank && !["member", "agent", "model"].includes(rank)) invalid.push(t("分组"));
  if (params.has("provider") && !params.has("model")) invalid.push(t("模型"));
  return {
    preset: params.get("preset") ?? undefined,
    provider: group === "model" && params.has("model") ? params.get("provider") ?? undefined : undefined,
    period, group, account: params.get("account")?.trim() || undefined, member: params.get("member")?.trim() || undefined,
    selected: params.get(group) ?? undefined, budgets: params.get("tab") === "budgets" || params.get("dialog") === "budget",
    invalid: invalid.length ? [...new Set(invalid)] : undefined,
  };
}

export function linkUsage(filters: UsageFilters, replace = false) {
  if (readView().page !== "usage") return;
  const { period, account, member, group, selected, budgets } = filters;
  const params = filters.invalid ? viewParams() : new URLSearchParams({ page: "usage" });
  if (!filters.invalid) {
    if (period.from) {
      params.set("from", period.from);
      params.set("to", period.to);
    } else params.set("range", "all");
    if (filters.preset === "calendar") params.set("preset", "calendar");
    if (filters.provider) params.set("provider", filters.provider);
    if (account) params.set("account", account);
    if (member) params.set("member", member);
    if (group === "agent") params.set("rank", group);
    if (selected !== undefined) params.set(group, selected);
  }
  params.delete("tab");
  if (budgets) params.set("dialog", "budget");
  else params.delete("dialog");
  if (replace) history.replaceState(history.state, "", viewLink(params));
  else pushView(params);
}

export function summaryPath({ period, account, member, group, selected, provider }: UsageFilters) {
  const timezone = Intl.DateTimeFormat().resolvedOptions().timeZone;
  const query: UsageSummaryQuery = {
    timezone, ...(period.from && period), ...(account && { account_id: account }), ...(member && { member_id: member }),
    ...(group === "model" ? { summary: group, model: selected, provider_id: provider } : { summary: group, agent_id: selected }),
  };
  const params = new URLSearchParams();
  for (const [key, value] of Object.entries(query)) if (value !== undefined) params.set(key, value);
  return "/api/v1/me/usage?" + params;
}
