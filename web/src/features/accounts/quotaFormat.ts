import { getLocale } from "../../i18n";
import { t } from "../../i18n/accounts";
import type { AccountQuota, QuotaWindow } from "../../api/quotas";
import { formatProgressPercent as formatRemainingPercent } from "../../ui/Progress";

export interface ResetCountdown {
  text: string;
  expired: boolean;
}

const windowSpecs: Record<string, Record<"short" | "label" | "accessible", Parameters<typeof t>[0]>> = {
  five_hour: { short: "5 小时", label: "5h 剩余", accessible: "5h 额度" },
  seven_day: { short: "周", label: "周剩余", accessible: "周额度" },
  primary: { short: "主额度", label: "主额度剩余", accessible: "主额度" },
  secondary: { short: "次额度", label: "次额度剩余", accessible: "次额度" },
  seven_day_opus: { short: "Opus 周", label: "Opus 周剩余", accessible: "Opus 周额度" },
  seven_day_sonnet: { short: "Sonnet 周", label: "Sonnet 周剩余", accessible: "Sonnet 周额度" },
  review: { short: "代码审查", label: "代码审查剩余", accessible: "代码审查额度" },
};

export { formatRemainingPercent };

export function reportedWindows(item: AccountQuota) {
  return (item.windows ?? []).filter(({ used_percent }) => Number.isFinite(used_percent) && used_percent >= 0 && used_percent <= 100);
}

export function isFiveHourWindow(window: QuotaWindow) {
  return window.key === "five_hour" || window.key.endsWith("/five_hour") || window.minutes === 300;
}

export function isSevenDayWindow(window: QuotaWindow) {
  return window.key === "seven_day" || window.key.endsWith("/seven_day") || window.minutes === 10080;
}

export function quotaRemainingPercent(window: QuotaWindow) {
  return Math.max(0, Math.min(100, 100 - window.used_percent));
}

export function quotaWindowName(key: string) {
  return key.split("/").map(part => Object.hasOwn(windowSpecs, part) ? t(windowSpecs[part].short) : part).join(" ");
}

export function quotaWindowLabel(key: string) {
  if (Object.hasOwn(windowSpecs, key)) return t(windowSpecs[key].label);
  const parts = key.split("/");
  const last = parts[parts.length - 1];
  if (Object.hasOwn(windowSpecs, last)) {
    return parts.length > 1 ? `${parts.slice(0, -1).join(" ")} ${t(windowSpecs[last].label)}` : t(windowSpecs[last].label);
  }
  return t("{0} 剩余", key);
}

export function quotaWindowAccessibleName(key: string) {
  if (Object.hasOwn(windowSpecs, key)) return t(windowSpecs[key].accessible);
  const parts = key.split("/");
  const last = parts[parts.length - 1];
  if (Object.hasOwn(windowSpecs, last)) {
    return parts.length > 1 ? `${parts.slice(0, -1).join(" ")} ${t(windowSpecs[last].accessible)}` : t(windowSpecs[last].accessible);
  }
  return key;
}

export function formatResetCountdown(resetsAt: string, now: number): ResetCountdown | undefined {
  const targetMs = Date.parse(resetsAt);
  if (!Number.isFinite(targetMs)) return undefined;
  const minutes = Math.ceil((targetMs - now) / 60000);
  if (minutes <= 0) return { text: t("待确认恢复"), expired: true };
  const days = Math.floor(minutes / 1440);
  const hours = Math.floor((minutes % 1440) / 60);
  const mins = minutes % 60;
  const parts = [
    days > 0 && `${days}d`,
    hours > 0 && `${hours}h`,
    mins > 0 && `${mins}m`,
  ].filter(Boolean);
  return { text: parts.slice(0, 2).join(" "), expired: false };
}

export function formatQuotaAmount(value: number, unit: string) {
  return `${value.toLocaleString(getLocale(), { maximumFractionDigits: 8 })} ${unit === "credits" ? t("积分") : unit}`;
}

export function formatQuotaPlan(plan?: string) {
  if (!plan) return "";
  return plan.charAt(0).toUpperCase() + plan.slice(1);
}

export function formatQuotaDetails(item: AccountQuota, options?: { includePlan?: boolean; extraCount?: number }) {
  const parts: string[] = [];
  if (options?.includePlan) {
    const plan = formatQuotaPlan(item.plan);
    if (plan) parts.push(plan);
  }
  if (item.balance && item.balance.amount > 0) {
    parts.push(t("余额 {0}", formatQuotaAmount(item.balance.amount, item.balance.unit)));
  }
  if (item.extra_usage) {
    const { used, limit, unit, used_percent } = item.extra_usage;
    if (used != null && limit != null) {
      parts.push(t("额外消费 {0} / {1}", used.toLocaleString(getLocale(), { maximumFractionDigits: 8 }), formatQuotaAmount(limit, unit)));
    } else if (used != null) {
      parts.push(t("额外消费 {0}", formatQuotaAmount(used, unit)));
    } else if (limit != null) {
      parts.push(t("消费上限 {0}", formatQuotaAmount(limit, unit)));
    } else if (used_percent != null) {
      parts.push(t("额外用量 {0}", formatRemainingPercent(used_percent)));
    }
  }
  if (options?.extraCount && options.extraCount > 0) {
    parts.push(t("另有 {0} 个账号", options.extraCount));
  }
  return parts.join(" ");
}
