import { t } from "../../i18n/accounts";
import { useEffect, useMemo, useRef, useState } from "react";
import { providerName } from "../../api/accounts";
import type { AccountQuota, QuotaAlert, QuotaReport, QuotaWindow } from "../../api/quotas";
import type { DriverSpec } from "../../api/types";
import { Icon } from "../../Icon";
import { AlertBanner } from "../../ui/Alert";
import { Badge } from "../../ui/Badge";
import { Button } from "../../ui/Button";
import { EmptyState } from "../../ui/EmptyState";
import { Progress, ProgressPercent, ProgressTrack, type ProgressTone } from "../../ui/Progress";
import { ProviderIcon } from "../operations/ProviderIcon";
import {
  formatQuotaDetails,
  formatQuotaPlan,
  formatRemainingPercent,
  formatResetCountdown,
  isFiveHourWindow,
  isSevenDayWindow,
  quotaRemainingPercent,
  quotaWindowAccessibleName,
  quotaWindowLabel,
  reportedWindows,
} from "./quotaFormat";

export type QuotaRoute = "usage" | "accounts";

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

export function quotaTargetKey(item: Pick<AccountQuota, "provider_id" | "account_id">) {
  return `${item.provider_id}:${item.account_id}`;
}

export function quotaWindowKey(item: Pick<AccountQuota, "provider_id" | "account_id" | "auth_revision">, key: string) {
  return `${item.provider_id}:${item.account_id}:${item.auth_revision}:${key}`;
}

function windowSortRank(window: QuotaWindow) {
  if (isFiveHourWindow(window)) return 0;
  if (isSevenDayWindow(window)) return 1;
  return 2;
}

function formatDelta(value: number) {
  const rounded = Number(value.toFixed(1));
  return rounded >= 10 ? String(Math.round(rounded)) : String(rounded);
}

function windowTone(window: QuotaWindow, threshold: number, isShort: boolean): ProgressTone {
  const rem = quotaRemainingPercent(window);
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
    const lowestRemaining = tightest ? quotaRemainingPercent(tightest) : undefined;
    const externalWindow = pickExternalWindow(sortedWindows);
    const externalRemaining = externalWindow ? quotaRemainingPercent(externalWindow) : undefined;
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
      canRefresh: hasQuotaCapability && primary.status !== "unsupported",
      extraCount,
      alerts: providerAlerts,
      tone,
      externalTone,
    });
  }

  return entries;
}

function unavailableLabel(item: AccountQuota) {
  if (item.paused) return t("已暂停");
  if (item.status === "login") return t("请重新登录");
  if (item.ordinary_usage_allowed === false) return t("普通额度不可用");
  if (item.status === "unsupported") return t("暂不支持额度");
  if (item.stale) return t("数据已过期");
  return t("点击刷新额度");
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
  onClose: () => void;
}) {
  const rootRef = useRef<HTMLDivElement>(null);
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

  const threshold = report?.threshold ?? 80;
  const refreshable = entries.some(entry => entry.canRefresh);

  function toggleProvider(providerId: string, currentlyExpanded: boolean) {
    setOverrides(current => {
      const next = new Map(current);
      next.set(providerId, !currentlyExpanded);
      return next;
    });
  }

  function focusPanel() {
    rootRef.current?.closest<HTMLElement>("[data-popover-panel]")?.focus({ preventScroll: true });
  }

  const retry = {
    label: t("重试"),
    onClick: () => {
      focusPanel();
      onRetry();
    },
  };

  function jump(route: QuotaRoute) {
    onClose();
    onNavigate(route);
  }

  return (
    <div ref={rootRef} className="quota-popover-inner">
      <header className="quota-popover-header">
        <div className="quota-popover-title">
          <strong>{t("使用量")}</strong>
          <span>{report && !report.monitoring ? t("监控已暂停") : t("所有服务商")}</span>
        </div>
        <div className="quota-popover-tools">
          {refreshable && (
            <Button
              type="button"
              variant="icon"
              className="quota-refresh-button"
              aria-label={t("刷新全部额度")}
              data-tip={t("刷新")}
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
            aria-label={t("账号与额度设置")}
            data-tip={t("设置")}
            onClick={() => jump("accounts")}
          >
            <Icon name="sliders" size={14} />
          </Button>
        </div>
      </header>

      <div className="quota-popover-body">
        {refreshError && (
          <AlertBanner
            size="sm"
            variant="danger"
            className="quota-popover-error"
            title={refreshError}
            dismissible
            dismissLabel={t("关闭刷新错误")}
            onOpenChange={open => {
              if (!open) {
                focusPanel();
                onClearRefreshError();
              }
            }}
          />
        )}

        {error && entries.length > 0 && (
          <AlertBanner size="sm" variant="danger" className="quota-popover-error"
            title={t("额度信息更新失败，显示上次结果：{0}", error)} action={retry} />
        )}
        {error && !entries.length ? (
          <EmptyState compact variant="error" className="quota-popover-empty"
            title={t("无法读取额度信息：{0}", error)} primaryAction={retry} />
        ) : !report ? (
          <p className="quota-popover-empty" role="status">{t("正在读取额度…")}</p>
        ) : entries.length === 0 ? (
          <EmptyState compact announce={false} className="quota-popover-empty" title={t("暂无支持额度查询的服务商。")} />
        ) : (
          <div className="quota-provider-list">
            {entries.map(entry => {
              const key = quotaTargetKey(entry.item);
              const isRefreshing = refreshing.has(key);
              const plan = formatQuotaPlan(entry.item.plan);
              const hasWindows = entry.windows.length > 0;
              const isExpanded = hasWindows && (overrides.has(entry.providerId)
                ? Boolean(overrides.get(entry.providerId))
                : defaultExpanded.has(entry.providerId));
              const footnote = formatQuotaDetails(entry.item, { extraCount: entry.extraCount });

              if (!hasWindows) {
                const actionText = isRefreshing ? t("正在刷新…") : unavailableLabel(entry.item);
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
                          aria-label={t("刷新 {0} 额度", entry.name)}
                          data-tip={t("刷新")}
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
                <section key={entry.providerId} className="quota-provider-row" data-expanded={isExpanded || undefined} aria-label={t("{0}额度", entry.name)}>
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
                          {entry.item.stale && <Badge size="sm" tone="warning">{t("上次数据")}</Badge>}
                          <Icon name="down" size={13} className="quota-chevron" />
                        </span>
                      )}
                    </button>
                    {entry.canRefresh && isExpanded && (
                      <Button
                        type="button"
                        variant="icon"
                        className="quota-provider-refresh quota-provider-refresh-inline quota-refresh-button"
                        aria-label={t("刷新 {0} 额度", entry.name)}
                        data-tip={t("刷新")}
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
                        <p className="quota-provider-warning">{t("普通额度不可用")}</p>
                      )}
                      {entry.windows.map(window => {
                        const rem = quotaRemainingPercent(window);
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
                                  <Badge size="sm" tone="success" className="quota-recovered-tag">{t("+{0}% 已恢复", formatDelta(delta))}</Badge>
                                )}
                              </span>
                              <span className="quota-window-reset">
                                {indeterminate ? (
                                  <span className="quota-reset-pending">{t("正在确认恢复…")}</span>
                                ) : countdown?.expired ? (
                                  <span className="quota-reset-pending">{t("待确认恢复")}</span>
                                ) : countdown ? (
                                  <time dateTime={window.resets_at}>{t("距重置 {0}", countdown.text)}</time>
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
                              valueText={t("剩余 {0}{1}", formatRemainingPercent(rem), countdown ? (countdown.expired ? t("，待确认恢复") : t("，距重置 {0}", countdown.text)) : "")}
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
          <span>{t("使用详情")}</span>
          <Icon name="chevronRight" size={14} />
        </Button>
        <Button type="button" variant="link" className="quota-popover-link" onClick={() => jump("accounts")}>
          <span>{t("管理账号与额度")}</span>
          <Icon name="chevronRight" size={14} />
        </Button>
      </footer>
    </div>
  );
}
