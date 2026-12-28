import { useEffect, useLayoutEffect, useMemo, useRef, useState, type RefObject } from "react";
import { createPortal } from "react-dom";
import { providerName } from "../../api/accounts";
import type { AccountQuota, QuotaAlert, QuotaReport, QuotaWindow } from "../../api/quotas";
import type { DriverSpec } from "../../api/types";
import { Icon } from "../../Icon";
import { AlertBanner } from "../../ui/Alert";
import { Badge } from "../../ui/Badge";
import { Button } from "../../ui/Button";
import { EmptyState } from "../../ui/EmptyState";
import { formatProgressPercent as formatRemainingPercent, Progress, ProgressPercent, ProgressTrack, type ProgressTone } from "../../ui/Progress";
import { ProviderIcon } from "../operations/ProviderIcon";

export type QuotaRoute = "usage" | "providers" | "accounts";

export interface QuotaEntry {
  providerId: string;
  name: string;
  item: AccountQuota;
  windows: QuotaWindow[];
  tightest?: QuotaWindow;
  lowestRemaining?: number;
  externalWindow?: QuotaWindow;
  externalRemaining?: number;
  hasReadableQuota: boolean;
  isHealthy: boolean;
  canRefresh: boolean;
  extraCount: number;
  alerts: QuotaAlert[];
  tone: "normal" | "warning" | "danger";
  externalTone: "normal" | "warning" | "danger";
}

export interface ResetCountdown {
  text: string;
  expired: boolean;
}

const windowLabels: Record<string, string> = {
  five_hour: "5h 剩余",
  seven_day: "周剩余",
  primary: "主额度剩余",
  secondary: "次额度剩余",
  seven_day_opus: "Opus 周剩余",
  seven_day_sonnet: "Sonnet 周剩余",
  review: "代码审查剩余",
};

const shortWindowNames: Record<string, string> = {
  five_hour: "5h 额度",
  seven_day: "周额度",
  primary: "主额度",
  secondary: "次额度",
  seven_day_opus: "Opus 周额度",
  seven_day_sonnet: "Sonnet 周额度",
  review: "代码审查额度",
};

export function quotaTargetKey(item: Pick<AccountQuota, "provider_id" | "account_id">) {
  return `${item.provider_id}:${item.account_id}`;
}

export function quotaWindowKey(item: Pick<AccountQuota, "provider_id" | "account_id" | "auth_revision">, key: string) {
  return `${item.provider_id}:${item.account_id}:${item.auth_revision}:${key}`;
}

export function reportedWindows(item: AccountQuota) {
  return (item.windows ?? []).filter(({ used_percent }) => Number.isFinite(used_percent) && used_percent >= 0 && used_percent <= 100);
}

export function isFiveHourWindow(window: QuotaWindow) {
  return window.key === "five_hour" || window.key.endsWith("/five_hour") || window.minutes === 300;
}

export function isSevenDayWindow(window: QuotaWindow) {
  return window.key === "seven_day" || window.key.endsWith("/seven_day") || window.minutes === 10080;
}

function windowSortRank(window: QuotaWindow) {
  if (isFiveHourWindow(window)) return 0;
  if (isSevenDayWindow(window)) return 1;
  return 2;
}

export function quotaWindowLabel(key: string) {
  if (Object.hasOwn(windowLabels, key)) return windowLabels[key];
  const parts = key.split("/");
  const last = parts[parts.length - 1];
  if (Object.hasOwn(windowLabels, last)) {
    return parts.length > 1 ? `${parts.slice(0, -1).join(" ")} ${windowLabels[last]}` : windowLabels[last];
  }
  return `${key} 剩余`;
}

export function quotaWindowAccessibleName(key: string) {
  if (Object.hasOwn(shortWindowNames, key)) return shortWindowNames[key];
  const parts = key.split("/");
  const last = parts[parts.length - 1];
  if (Object.hasOwn(shortWindowNames, last)) {
    return parts.length > 1 ? `${parts.slice(0, -1).join(" ")} ${shortWindowNames[last]}` : shortWindowNames[last];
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

export { formatRemainingPercent };

function formatDelta(value: number) {
  const rounded = Number(value.toFixed(1));
  return rounded >= 10 ? String(Math.round(rounded)) : String(rounded);
}

function formatAmount(value: number, unit: string) {
  return `${value.toLocaleString("zh-CN", { maximumFractionDigits: 8 })} ${unit === "credits" ? "积分" : unit}`;
}

function formatPlan(plan?: string) {
  if (!plan) return "";
  return plan.charAt(0).toUpperCase() + plan.slice(1);
}

function providerFootnote(entry: QuotaEntry) {
  const { item, extraCount } = entry;
  const parts: string[] = [];
  if (item.balance) parts.push(`余额 ${formatAmount(item.balance.amount, item.balance.unit)}`);
  if (item.extra_usage) {
    const { used, limit, unit, used_percent } = item.extra_usage;
    if (used != null && limit != null) {
      parts.push(`额外消费 ${used.toLocaleString("zh-CN", { maximumFractionDigits: 8 })} / ${formatAmount(limit, unit)}`);
    } else if (used != null) {
      parts.push(`额外消费 ${formatAmount(used, unit)}`);
    } else if (limit != null) {
      parts.push(`消费上限 ${formatAmount(limit, unit)}`);
    } else if (used_percent != null) {
      parts.push(`额外用量 ${formatRemainingPercent(used_percent)}`);
    }
  }
  if (extraCount > 0) parts.push(`另有 ${extraCount} 个账号`);
  return parts.join(" ");
}

function windowTone(window: QuotaWindow, threshold: number, isShort: boolean): ProgressTone {
  const rem = Math.max(0, 100 - window.used_percent);
  if (window.used_percent >= 100 || rem <= 0) return "danger";
  if (window.used_percent >= threshold) return "warning";
  return isShort ? "success" : "default";
}

function pickTightestWindow(windows: QuotaWindow[]) {
  if (!windows.length) return undefined;
  return windows.reduce((tightest, current) => {
    if (current.used_percent > tightest.used_percent) return current;
    if (current.used_percent === tightest.used_percent && windowSortRank(current) === 1 && windowSortRank(tightest) !== 1) {
      return current;
    }
    return tightest;
  });
}

function pickExternalWindow(windows: QuotaWindow[]) {
  if (!windows.length) return undefined;
  const weekly = windows.find(isSevenDayWindow);
  if (weekly) return weekly;
  const longer = [...windows].filter(window => window.minutes > 300).sort((a, b) => b.minutes - a.minutes)[0];
  if (longer) return longer;
  return pickTightestWindow(windows);
}

export function selectQuotaEntries(report?: QuotaReport, providers?: DriverSpec[]): QuotaEntry[] {
  if (!report?.items?.length) return [];
  const driverList = Array.isArray(providers) ? providers : [];
  const providerMap = new Map(driverList.map(provider => [provider.id, provider]));
  const grouped = new Map<string, AccountQuota[]>();
  for (const item of report.items) {
    const list = grouped.get(item.provider_id);
    if (list) list.push(item);
    else grouped.set(item.provider_id, [item]);
  }

  const threshold = report.threshold ?? 80;
  const alerts = report.monitoring ? report.alerts ?? [] : [];
  const entries: QuotaEntry[] = [];

  for (const [providerId, items] of grouped) {
    const driver = providerMap.get(providerId);
    const hasQuotaCapability = driver ? Boolean(driver.capabilities.quota) : items.some(item => item.status !== "unsupported");
    if (!hasQuotaCapability && items.every(item => item.status === "unsupported")) continue;

    const primary = items.find(item => item.default && !item.paused)
      ?? items.find(item => item.default)
      ?? items.find(item => !item.paused)
      ?? items[0];
    if (!primary) continue;

    const sortedWindows = reportedWindows(primary).sort((a, b) => windowSortRank(a) - windowSortRank(b));
    const tightest = pickTightestWindow(sortedWindows);
    const lowestRemaining = tightest ? Math.max(0, Math.min(100, 100 - tightest.used_percent)) : undefined;
    const externalWindow = pickExternalWindow(sortedWindows);
    const externalRemaining = externalWindow ? Math.max(0, Math.min(100, 100 - externalWindow.used_percent)) : undefined;
    const hasReadableQuota = primary.status === "ok" && !primary.paused && primary.ordinary_usage_allowed !== false && externalRemaining !== undefined;
    const isHealthy = hasReadableQuota && !primary.stale;
    const providerAlerts = alerts.filter(alert => alert.provider_id === providerId);
    const extraCount = items.filter(item => item !== primary && !item.paused && item.status !== "unsupported").length;

    let tone: QuotaEntry["tone"] = "normal";
    if (primary.ordinary_usage_allowed === false || sortedWindows.some(w => w.used_percent >= 100)) {
      tone = "danger";
    } else if (sortedWindows.some(w => w.used_percent >= threshold) || providerAlerts.length > 0) {
      tone = "warning";
    }

    let externalTone: QuotaEntry["externalTone"] = "normal";
    if (primary.ordinary_usage_allowed === false || (externalWindow && externalWindow.used_percent >= 100)) {
      externalTone = "danger";
    } else if (externalWindow && externalWindow.used_percent >= threshold) {
      externalTone = "warning";
    }

    entries.push({
      providerId,
      name: providerName(driverList, providerId),
      item: primary,
      windows: sortedWindows,
      tightest,
      lowestRemaining,
      externalWindow,
      externalRemaining,
      hasReadableQuota,
      isHealthy,
      canRefresh: driver ? Boolean(driver.capabilities.quota) : primary.status !== "unsupported",
      extraCount,
      alerts: providerAlerts,
      tone,
      externalTone,
    });
  }

  return entries;
}

function unavailableLabel(item: AccountQuota) {
  if (item.paused) return "已暂停";
  if (item.status === "login") return "请重新登录";
  if (item.ordinary_usage_allowed === false) return "普通额度不可用";
  if (item.status === "unsupported") return "暂不支持额度";
  if (item.stale) return "数据已过期";
  return "点击刷新额度";
}

function initialExpandedSet(entries: QuotaEntry[]) {
  const withWindows = entries.filter(entry => entry.windows.length > 0);
  if (withWindows.length <= 2) return new Set(withWindows.map(entry => entry.providerId));
  const prioritized = [...withWindows].sort((a, b) => {
    const alertDiff = Number(b.alerts.length > 0) - Number(a.alerts.length > 0);
    if (alertDiff !== 0) return alertDiff;
    return (a.lowestRemaining ?? 100) - (b.lowestRemaining ?? 100);
  });
  return new Set(prioritized.slice(0, 2).map(entry => entry.providerId));
}

export function QuotaPopover({
  id,
  anchorRef,
  trayRef,
  report,
  entries,
  error,
  refreshError,
  refreshing,
  refreshingAll,
  recovered,
  onClearRefreshError,
  onRefreshAll,
  onRefreshEntry,
  onRetry,
  onNavigate,
  onClose,
}: {
  id: string;
  anchorRef: RefObject<HTMLButtonElement | null>;
  trayRef: RefObject<HTMLDivElement | null>;
  report?: QuotaReport;
  entries: QuotaEntry[];
  error?: string;
  refreshError?: string;
  refreshing: ReadonlySet<string>;
  refreshingAll: boolean;
  recovered: ReadonlyMap<string, number>;
  onClearRefreshError: () => void;
  onRefreshAll: () => void;
  onRefreshEntry: (entry: QuotaEntry) => void;
  onRetry: () => void;
  onNavigate: (route: QuotaRoute) => void;
  onClose: (restoreFocus?: boolean) => void;
}) {
  const popoverRef = useRef<HTMLDivElement>(null);
  const [overrides, setOverrides] = useState<Map<string, boolean>>(() => new Map());
  const defaultExpanded = useMemo(() => initialExpandedSet(entries), [entries]);
  const [now, setNow] = useState(Date.now);
  const hasReset = entries.some(entry => entry.windows.some(window => window.resets_at));

  useEffect(() => {
    if (!hasReset) return;
    setNow(Date.now());
    const timer = window.setInterval(() => setNow(Date.now()), 15000);
    return () => window.clearInterval(timer);
  }, [hasReset]);

  useLayoutEffect(() => {
    const popover = popoverRef.current;
    if (!popover) return;
    const margin = 8;

    const position = () => {
      const anchor = trayRef.current ?? anchorRef.current;
      if (!anchor) return;
      const rect = anchor.getBoundingClientRect();
      const { width, height } = popover.getBoundingClientRect();
      const left = Math.min(Math.max(margin, rect.left - 34), Math.max(margin, window.innerWidth - width - margin));
      let top = rect.top - height - margin;
      if (top < margin) {
        const below = rect.bottom + margin;
        top = below + height <= window.innerHeight - margin ? below : margin;
      }
      popover.style.left = `${Math.round(left)}px`;
      popover.style.top = `${Math.round(top)}px`;
    };

    position();
    popover.focus({ preventScroll: true });
    const observer = typeof ResizeObserver === "undefined" ? undefined : new ResizeObserver(position);
    observer?.observe(popover);

    const dismissOutside = (event: Event) => {
      const target = event.target;
      if (!(target instanceof Node)) return;
      if (popover.contains(target) || trayRef.current?.contains(target)) return;
      onClose(false);
    };

    const onKeyDown = (event: KeyboardEvent) => {
      if (event.isComposing || event.keyCode === 229) return;
      if (event.key !== "Escape") return;
      event.preventDefault();
      event.stopPropagation();
      onClose(true);
    };

    window.addEventListener("pointerdown", dismissOutside, true);
    window.addEventListener("focusin", dismissOutside, true);
    window.addEventListener("keydown", onKeyDown, true);
    window.addEventListener("resize", position);
    return () => {
      observer?.disconnect();
      window.removeEventListener("pointerdown", dismissOutside, true);
      window.removeEventListener("focusin", dismissOutside, true);
      window.removeEventListener("keydown", onKeyDown, true);
      window.removeEventListener("resize", position);
    };
  }, [anchorRef, trayRef, onClose]);

  const threshold = report?.threshold ?? 80;
  const refreshable = entries.some(entry => entry.canRefresh);

  function toggleProvider(providerId: string, currentlyExpanded: boolean) {
    setOverrides(current => {
      const next = new Map(current);
      next.set(providerId, !currentlyExpanded);
      return next;
    });
  }

  function handleNotice(action: () => void) {
    popoverRef.current?.focus({ preventScroll: true });
    action();
  }

  const retry = { label: "重试", onClick: () => handleNotice(onRetry) };

  function jump(route: QuotaRoute) {
    onClose(false);
    onNavigate(route);
  }

  return createPortal(
    <div
      id={id}
      ref={popoverRef}
      className="quota-popover"
      role="dialog"
      tabIndex={-1}
      aria-label="使用量"
    >
      <header className="quota-popover-header">
        <div className="quota-popover-title">
          <strong>使用量</strong>
          <span>{report && !report.monitoring ? "监控已暂停" : "所有智能体"}</span>
        </div>
        <div className="quota-popover-tools">
          {refreshable && (
            <Button
              type="button"
              variant="icon"
              className="quota-refresh-button"
              aria-label="刷新全部额度"
              data-tip="刷新"
              disabled={refreshingAll}
              data-spinning={refreshingAll || undefined}
              onClick={onRefreshAll}
            >
              <Icon name="refresh" size={14} />
            </Button>
          )}
          <Button
            type="button"
            variant="icon"
            aria-label="账号与额度设置"
            data-tip="设置"
            onClick={() => jump("accounts")}
          >
            <Icon name="sliders" size={14} />
          </Button>
        </div>
      </header>

      <div className="quota-popover-body">
        {refreshError && (
          <AlertBanner size="sm" variant="danger" className="quota-popover-error" title={
            <span className="quota-refresh-issue">
              <span>{refreshError}</span>
              <Button type="button" variant="icon" aria-label="关闭刷新错误" onClick={() => handleNotice(onClearRefreshError)}>
                <Icon name="close" size={12} />
              </Button>
            </span>
          } />
        )}

        {error && entries.length > 0 && (
          <AlertBanner size="sm" variant="danger" className="quota-popover-error"
            title={`额度信息更新失败，显示上次结果：${error}`} action={retry} />
        )}
        {error && !entries.length ? (
          <EmptyState compact variant="error" className="quota-popover-empty"
            title={`无法读取额度信息：${error}`} primaryAction={retry} />
        ) : !report ? (
          <p className="quota-popover-empty" role="status">正在读取额度…</p>
        ) : entries.length === 0 ? (
          <EmptyState compact announce={false} className="quota-popover-empty" title="暂无支持额度查询的服务商。" />
        ) : (
          <div className="quota-provider-list">
            {entries.map(entry => {
              const key = quotaTargetKey(entry.item);
              const isRefreshing = refreshing.has(key);
              const plan = formatPlan(entry.item.plan);
              const hasWindows = entry.windows.length > 0;
              const isExpanded = hasWindows && (overrides.has(entry.providerId)
                ? Boolean(overrides.get(entry.providerId))
                : defaultExpanded.has(entry.providerId));
              const footnote = providerFootnote(entry);

              if (!hasWindows) {
                const actionText = isRefreshing ? "正在刷新…" : unavailableLabel(entry.item);
                const canClickRefresh = entry.canRefresh && (entry.item.status === "unknown" || entry.item.stale);
                return (
                  <div key={entry.providerId} className="quota-provider-row quota-provider-compact">
                    <div className="quota-provider-compact-left">
                      <ProviderIcon identity={`agent:${entry.providerId}`} fallback="providers" />
                      <span className="quota-provider-name">{entry.name}</span>
                      {plan && <span className="quota-provider-meta">{plan}</span>}
                      {entry.canRefresh && (
                        <Button
                          type="button"
                          variant="icon"
                          className="quota-provider-refresh quota-refresh-button"
                          aria-label={`刷新 ${entry.name} 额度`}
                          data-tip="刷新"
                          disabled={isRefreshing}
                          data-spinning={isRefreshing || undefined}
                          onClick={() => onRefreshEntry(entry)}
                        >
                          <Icon name="refresh" size={13} />
                        </Button>
                      )}
                    </div>
                    <Button
                      type="button"
                      variant="link"
                      className="quota-provider-action"
                      data-tone={entry.item.status === "login" || entry.item.ordinary_usage_allowed === false ? "warning" : undefined}
                      disabled={canClickRefresh && isRefreshing}
                      onClick={() => {
                        if (canClickRefresh) onRefreshEntry(entry);
                        else jump("accounts");
                      }}
                    >
                      <span>{actionText}</span>
                      <Icon name="chevronRight" size={13} />
                    </Button>
                  </div>
                );
              }

              const summaryWindow = entry.externalWindow ?? entry.tightest;
              const summaryCountdown = summaryWindow?.resets_at ? formatResetCountdown(summaryWindow.resets_at, now) : undefined;
              const summaryRem = entry.externalRemaining ?? entry.lowestRemaining;

              return (
                <section key={entry.providerId} className="quota-provider-row" data-expanded={isExpanded || undefined} aria-label={`${entry.name}额度`}>
                  <div className="quota-provider-head">
                    <button
                      type="button"
                      className="quota-provider-toggle"
                      aria-expanded={isExpanded}
                      onClick={() => toggleProvider(entry.providerId, isExpanded)}
                    >
                      <ProviderIcon identity={`agent:${entry.providerId}`} fallback="providers" />
                      <span className="quota-provider-identity">
                        <span className="quota-provider-name">{entry.name}</span>
                        {plan && <span className="quota-provider-meta">{plan}</span>}
                        {isExpanded && entry.item.label && <span className="quota-provider-account">{entry.item.label}</span>}
                      </span>
                      {!isExpanded ? (
                        <span className="quota-provider-summary" data-tone={entry.externalTone}>
                          {summaryCountdown && <span className="quota-summary-time">{summaryCountdown.text}</span>}
                          {summaryRem !== undefined && <>
                            <span className="quota-mini-track">
                              <ProgressTrack percent={summaryRem} size="sm"
                                tone={entry.externalTone === "normal" ? "default" : entry.externalTone} />
                            </span>
                            <span className="quota-summary-pct">{formatRemainingPercent(summaryRem)}</span>
                          </>}
                          <Icon name="chevronRight" size={13} className="quota-chevron" />
                        </span>
                      ) : (
                        <span className="quota-provider-head-end">
                          {entry.item.stale && <Badge size="sm" tone="warning">上次数据</Badge>}
                          <Icon name="down" size={13} className="quota-chevron" />
                        </span>
                      )}
                    </button>
                    {entry.canRefresh && isExpanded && (
                      <Button
                        type="button"
                        variant="icon"
                        className="quota-provider-refresh quota-provider-refresh-inline quota-refresh-button"
                        aria-label={`刷新 ${entry.name} 额度`}
                        data-tip="刷新"
                        disabled={isRefreshing}
                        data-spinning={isRefreshing || undefined}
                        onClick={() => onRefreshEntry(entry)}
                      >
                        <Icon name="refresh" size={13} />
                      </Button>
                    )}
                  </div>

                  {isExpanded && (
                    <div className="quota-provider-windows">
                      {entry.item.ordinary_usage_allowed === false && (
                        <p className="quota-provider-warning">普通额度不可用</p>
                      )}
                      {entry.windows.map(window => {
                        const rem = Math.max(0, Math.min(100, 100 - window.used_percent));
                        const short = isFiveHourWindow(window);
                        const tone = windowTone(window, threshold, short);
                        const countdown = window.resets_at ? formatResetCountdown(window.resets_at, now) : undefined;
                        const awaitingRecovery = Boolean(countdown?.expired && window.used_percent > 0);
                        const delta = entry.isHealthy ? recovered.get(quotaWindowKey(entry.item, window.key)) : undefined;
                        const indeterminate = isRefreshing && awaitingRecovery;
                        const recovery = delta ? "restored" : awaitingRecovery ? "pending" : undefined;
                        const labelText = quotaWindowLabel(window.key);
                        const accessibleName = `${entry.name} ${quotaWindowAccessibleName(window.key)}`;

                        return (
                          <div
                            key={window.key}
                            className="quota-window-card"
                            data-tone={tone}
                            data-recovery={recovery}
                          >
                            <div className="quota-window-meta">
                              <span className="quota-window-left">
                                <ProgressPercent value={rem} className="quota-window-pct" />
                                <span className="quota-window-label">{labelText}</span>
                                {delta !== undefined && (
                                  <Badge size="sm" tone="success" className="quota-recovered-tag">+{formatDelta(delta)}% 已恢复</Badge>
                                )}
                              </span>
                              <span className="quota-window-reset">
                                {indeterminate ? (
                                  <span className="quota-reset-pending">正在确认恢复…</span>
                                ) : countdown?.expired ? (
                                  <span className="quota-reset-pending">待确认恢复</span>
                                ) : countdown ? (
                                  <time dateTime={window.resets_at}>距重置 {countdown.text}</time>
                                ) : null}
                              </span>
                            </div>
                            <Progress
                              value={rem}
                              max={100}
                              type={short ? "segments" : "bar"}
                              segments={5}
                              tone={tone}
                              size="md"
                              showValue={false}
                              indeterminate={indeterminate}
                              recovery={recovery}
                              aria-label={accessibleName}
                              valueText={`剩余 ${formatRemainingPercent(rem)}${countdown ? (countdown.expired ? "，待确认恢复" : `，距重置 ${countdown.text}`) : ""}`}
                            />
                          </div>
                        );
                      })}
                      {footnote && <p className="quota-provider-footnote">{footnote}</p>}
                    </div>
                  )}
                </section>
              );
            })}
          </div>
        )}
      </div>

      <footer className="quota-popover-footer">
        <Button type="button" variant="link" className="quota-popover-link" onClick={() => jump("usage")}>
          <span>使用详情</span>
          <Icon name="chevronRight" size={14} />
        </Button>
        <Button type="button" variant="link" className="quota-popover-link" onClick={() => jump("providers")}>
          <span>管理账户</span>
          <Icon name="chevronRight" size={14} />
        </Button>
      </footer>
    </div>,
    anchorRef.current?.closest("dialog[open]") ?? document.body,
  );
}
