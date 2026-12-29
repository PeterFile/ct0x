import type { AccountQuota, QuotaWindow } from "../../api/quotas";
import { formatProgressPercent as formatRemainingPercent } from "../../ui/Progress";

export interface ResetCountdown {
  text: string;
  expired: boolean;
}

const windowSpecs: Record<string, { short: string; label: string; accessible: string }> = {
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
  return key.split("/").map(part => Object.hasOwn(windowSpecs, part) ? windowSpecs[part].short : part).join(" ");
}

export function quotaWindowLabel(key: string) {
  if (Object.hasOwn(windowSpecs, key)) return windowSpecs[key].label;
  const parts = key.split("/");
  const last = parts[parts.length - 1];
  if (Object.hasOwn(windowSpecs, last)) {
    return parts.length > 1 ? `${parts.slice(0, -1).join(" ")} ${windowSpecs[last].label}` : windowSpecs[last].label;
  }
  return `${key} 剩余`;
}

export function quotaWindowAccessibleName(key: string) {
  if (Object.hasOwn(windowSpecs, key)) return windowSpecs[key].accessible;
  const parts = key.split("/");
  const last = parts[parts.length - 1];
  if (Object.hasOwn(windowSpecs, last)) {
    return parts.length > 1 ? `${parts.slice(0, -1).join(" ")} ${windowSpecs[last].accessible}` : windowSpecs[last].accessible;
  }
  return key;
}

export function formatResetCountdown(resetsAt: string, now: number): ResetCountdown | undefined {
  const targetMs = Date.parse(resetsAt);
  if (!Number.isFinite(targetMs)) return undefined;
  const minutes = Math.ceil((targetMs - now) / 60000);
  if (minutes <= 0) return { text: "待确认恢复", expired: true };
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
  return `${value.toLocaleString("zh-CN", { maximumFractionDigits: 8 })} ${unit === "credits" ? "积分" : unit}`;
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
    parts.push(`余额 ${formatQuotaAmount(item.balance.amount, item.balance.unit)}`);
  }
  if (item.extra_usage) {
    const { used, limit, unit, used_percent } = item.extra_usage;
    if (used != null && limit != null) {
      parts.push(`额外消费 ${used.toLocaleString("zh-CN", { maximumFractionDigits: 8 })} / ${formatQuotaAmount(limit, unit)}`);
    } else if (used != null) {
      parts.push(`额外消费 ${formatQuotaAmount(used, unit)}`);
    } else if (limit != null) {
      parts.push(`消费上限 ${formatQuotaAmount(limit, unit)}`);
    } else if (used_percent != null) {
      parts.push(`额外用量 ${formatRemainingPercent(used_percent)}`);
    }
  }
  if (options?.extraCount && options.extraCount > 0) {
    parts.push(`另有 ${options.extraCount} 个账号`);
  }
  return parts.join(" ");
}
