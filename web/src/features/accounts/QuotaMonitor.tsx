import { t } from "../../i18n/accounts";
import { createContext, useCallback, useContext, useEffect, useMemo, useRef, useState, type ReactNode } from "react";
import { errorText, request } from "../../api/client";
import { quotasPath, type QuotaReport, type QuotaWindow } from "../../api/quotas";
import { useQuery } from "../../api/queries";
import type { DriverSpec } from "../../api/types";
import { Icon } from "../../Icon";
import { Button } from "../../ui/Button";
import { Popover } from "../../ui/Popover";
import { ProviderIcon } from "../operations/ProviderIcon";
import {
  QuotaPopover,
  quotaTargetKey,
  quotaWindowKey,
  selectQuotaEntries,
  type QuotaEntry,
  type QuotaRoute,
} from "./QuotaPopover";
import { formatRemainingPercent, quotaRemainingPercent, reportedWindows } from "./quotaFormat";
import "./quota.css";

export const Quotas = createContext<{ data?: QuotaReport; providers?: DriverSpec[]; error?: string; reload: () => void } | null>(null);

export function QuotaMonitor({ revision, children }: { revision: number; children: ReactNode }) {
  const [tick, setTick] = useState(0);
  const { data, error } = useQuery<QuotaReport>(quotasPath, revision + tick);
  const needProviders = Boolean(data?.items?.length);
  const providers = useQuery<DriverSpec[]>(needProviders ? "/api/v1/providers" : "", revision);
  const reload = useCallback(() => setTick(n => n + 1), []);
  const polling = data?.monitoring !== false;
  useEffect(() => {
    if (!polling) return;
    const refresh = () => { if (!document.hidden) reload(); };
    const timer = window.setInterval(refresh, 30000);
    document.addEventListener("visibilitychange", refresh);
    return () => {
      window.clearInterval(timer);
      document.removeEventListener("visibilitychange", refresh);
    };
  }, [polling, reload]);
  return <Quotas.Provider value={{ data, providers: providers.data, error, reload }}>{children}</Quotas.Provider>;
}

export function percent(value: number) {
  return formatRemainingPercent(value);
}

export function remaining(entry: QuotaWindow) {
  return percent(quotaRemainingPercent(entry));
}

export function QuotaShortcut({
  onNavigate,
}: {
  onNavigate?: (route: QuotaRoute) => void;
}) {
  const state = useContext(Quotas);
  const [popoverOpen, setPopoverOpen] = useState(false);
  const [refreshing, setRefreshing] = useState<Set<string>>(() => new Set());
  const [refreshError, setRefreshError] = useState("");
  const [recovered, setRecovered] = useState<Map<string, number>>(() => new Map());
  const [recoveredProviders, setRecoveredProviders] = useState<Set<string>>(() => new Set());
  const prevRemainingRef = useRef<Map<string, number>>(new Map());
  const recoveryTimersRef = useRef<Map<string, number>>(new Map());
  const providerTimersRef = useRef<Map<string, number>>(new Map());

  const report = state?.data;
  const entries = useMemo(() => selectQuotaEntries(report, state?.providers), [report, state?.providers]);
  const refreshableEntries = useMemo(() => entries.filter(entry => entry.canRefresh), [entries]);

  useEffect(() => {
    const items = report?.items;
    if (!items) return;
    const prevMap = prevRemainingRef.current;
    const newlyRecovered: Array<{ windowKey: string; providerId: string; delta: number }> = [];

    for (const item of items) {
      if (item.status !== "ok" || item.stale || item.paused || item.ordinary_usage_allowed === false) continue;
      for (const window of reportedWindows(item)) {
        const key = quotaWindowKey(item, window.key);
        const rem = quotaRemainingPercent(window);
        const prev = prevMap.get(key);
        if (prev !== undefined && rem > prev + 0.05) {
          newlyRecovered.push({ windowKey: key, providerId: item.provider_id, delta: rem - prev });
        }
        prevMap.set(key, rem);
      }
    }

    if (!newlyRecovered.length) return;

    setRecovered(current => {
      const next = new Map(current);
      for (const hit of newlyRecovered) next.set(hit.windowKey, hit.delta);
      return next;
    });
    setRecoveredProviders(current => {
      const next = new Set(current);
      for (const hit of newlyRecovered) next.add(hit.providerId);
      return next;
    });

    for (const hit of newlyRecovered) {
      const oldWinTimer = recoveryTimersRef.current.get(hit.windowKey);
      if (oldWinTimer) window.clearTimeout(oldWinTimer);
      recoveryTimersRef.current.set(hit.windowKey, window.setTimeout(() => {
        recoveryTimersRef.current.delete(hit.windowKey);
        setRecovered(current => {
          if (!current.has(hit.windowKey)) return current;
          const next = new Map(current);
          next.delete(hit.windowKey);
          return next;
        });
      }, 2200));

      const oldProvTimer = providerTimersRef.current.get(hit.providerId);
      if (oldProvTimer) window.clearTimeout(oldProvTimer);
      providerTimersRef.current.set(hit.providerId, window.setTimeout(() => {
        providerTimersRef.current.delete(hit.providerId);
        setRecoveredProviders(current => {
          if (!current.has(hit.providerId)) return current;
          const next = new Set(current);
          next.delete(hit.providerId);
          return next;
        });
      }, 1800));
    }
  }, [report]);

  useEffect(() => () => {
    for (const timer of recoveryTimersRef.current.values()) window.clearTimeout(timer);
    for (const timer of providerTimersRef.current.values()) window.clearTimeout(timer);
  }, []);

  if (!state) return null;

  const alerts = report?.monitoring ? report.alerts ?? [] : [];
  const hasDanger = entries.some(entry => entry.externalTone === "danger");
  const hasWarning = alerts.length > 0 || entries.some(entry => entry.externalTone === "warning");
  const showChips = !state.error && entries.length > 0;
  const orderedEntries = showChips
    ? [...entries.filter(entry => entry.hasReadableQuota), ...entries.filter(entry => !entry.hasReadableQuota)]
    : [];
  const visibleEntries = orderedEntries.slice(0, 2);
  const hiddenCount = Math.max(0, orderedEntries.length - visibleEntries.length);
  const refreshingAll = refreshableEntries.length > 0 && refreshableEntries.every(entry => refreshing.has(quotaTargetKey(entry.item)));

  async function refreshEntries(targets: QuotaEntry[]) {
    const valid = targets.filter(entry => entry.canRefresh);
    if (!valid.length) return;
    const keys = valid.map(entry => quotaTargetKey(entry.item));
    setRefreshError("");
    setRefreshing(current => {
      const next = new Set(current);
      for (const key of keys) next.add(key);
      return next;
    });
    try {
      const results = await Promise.allSettled(
        valid.map(entry => request<QuotaReport>(`${quotasPath}/refresh`, {
          method: "POST",
          body: { provider_id: entry.item.provider_id, account_id: entry.item.account_id },
        })),
      );
      let succeeded = false;
      let firstError = "";
      for (const result of results) {
        if (result.status === "fulfilled") succeeded = true;
        else if (!firstError) firstError = errorText(result.reason);
      }
      if (succeeded) state?.reload();
      if (firstError) setRefreshError(firstError);
    } finally {
      setRefreshing(current => {
        const next = new Set(current);
        for (const key of keys) next.delete(key);
        return next;
      });
    }
  }

  const trigger = (
    <button
      type="button"
      className="quota-shortcut"
      data-warning={hasWarning || undefined}
      data-danger={hasDanger || undefined}
      aria-label={alerts.length ? t("查看模型与账号，{0} 条提醒", alerts.length) : t("查看模型与账号")}
    >
      <span className="quota-tray-prefix">{t("剩余")}</span>
      {showChips ? (
        <span className="quota-tray-chips">
          {visibleEntries.map(entry => {
            const isRecovered = entry.isHealthy && recoveredProviders.has(entry.providerId);
            return (
              <span
                key={entry.providerId}
                className="quota-chip"
                data-tone={entry.externalTone}
                data-stale={entry.item.stale || undefined}
                data-recovered={isRecovered || undefined}
              >
                <ProviderIcon identity={`agent:${entry.providerId}`} fallback="providers" />
                {entry.hasReadableQuota && entry.externalRemaining !== undefined ? (
                  <span className="quota-chip-value">{formatRemainingPercent(entry.externalRemaining)}</span>
                ) : (
                  <Icon name="alertTriangle" size={14} className="quota-chip-alert" />
                )}
              </span>
            );
          })}
          {hiddenCount > 0 && <span className="quota-tray-more">+{hiddenCount}</span>}
        </span>
      ) : state.error ? (
        <Icon name="alertTriangle" size={14} className="quota-chip-alert" />
      ) : (
        <span className="quota-tray-placeholder">{!report ? "…" : "--"}</span>
      )}
      <span role="status" className="quota-tray-status">
        {alerts.length > 0 && (
          <span className="notification-count quota-tray-badge" aria-label={t("{0} 条额度提醒", alerts.length)}>
            {alerts.length}
          </span>
        )}
      </span>
    </button>
  );

  return (
    <div className="quota-tray">
      <Popover
        trigger={trigger}
        placement="top"
        align="start"
        portal
        width={336}
        gap={8}
        arrow={false}
        aria-label={t("使用量")}
        initialFocus="panel"
        open={popoverOpen}
        onOpenChange={setPopoverOpen}
        className="quota-popover"
      >
        <QuotaPopover
          report={report}
          entries={entries}
          error={state.error}
          refreshError={refreshError}
          refreshing={refreshing}
          refreshingAll={refreshingAll}
          recovered={recovered}
          onClearRefreshError={() => setRefreshError("")}
          onRefreshAll={() => void refreshEntries(refreshableEntries)}
          onRefreshEntry={entry => void refreshEntries([entry])}
          onRetry={state.reload}
          onNavigate={route => onNavigate?.(route)}
          onClose={() => setPopoverOpen(false)}
        />
      </Popover>

      <span className="quota-bar-slot">
        {!state.error && refreshableEntries.length > 0 && (
          <Button
            type="button"
            variant="icon"
            className="quota-bar-refresh quota-refresh-button"
            aria-label={t("刷新额度")}
            data-tip={t("刷新")}
            disabled={refreshingAll}
            data-spinning={refreshingAll || undefined}
            onClick={() => void refreshEntries(refreshableEntries)}
          >
            <Icon name="refresh" size={15} />
          </Button>
        )}
      </span>
    </div>
  );
}
