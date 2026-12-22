import { createContext, useContext, useEffect, useState, type ReactNode } from "react";
import { providerName } from "../../api/accounts";
import { quotasPath, type QuotaReport, type QuotaWindow } from "../../api/quotas";
import { useQuery } from "../../api/queries";
import type { DriverSpec } from "../../api/types";
import { Icon } from "../../Icon";
import "./quota.css";

export const Quotas = createContext<{ data?: QuotaReport; providers?: DriverSpec[]; error?: string; reload: () => void } | null>(null);

export function QuotaMonitor({ revision, children }: { revision: number; children: ReactNode }) {
  const [tick, setTick] = useState(0);
  const { data, error } = useQuery<QuotaReport>(quotasPath, revision + tick);
  const showNames = data?.monitoring && data.items?.some(item => item.default && !item.paused && item.status === "ok" && !item.stale);
  const providers = useQuery<DriverSpec[]>(showNames ? "/api/v1/providers" : "", revision);
  const reload = () => setTick(n => n + 1);
  useEffect(() => {
    const refresh = () => { if (!document.hidden) reload(); };
    const timer = window.setInterval(refresh, 30000);
    document.addEventListener("visibilitychange", refresh);
    return () => {
      window.clearInterval(timer);
      document.removeEventListener("visibilitychange", refresh);
    };
  }, []);
  return <Quotas.Provider value={{ data, providers: providers.data, error, reload }}>{children}</Quotas.Provider>;
}

export function percent(value: number) {
  if (value > 0 && value < 0.1) return "<0.1%";
  if (value > 99.9 && value < 100) return ">99.9%";
  return Number(value.toFixed(1)) + "%";
}

export function remaining(entry: QuotaWindow) {
  return percent(Math.max(0, 100 - entry.used_percent));
}

export function QuotaShortcut({ open }: { open: () => void }) {
  const state = useContext(Quotas);
  if (!state) return null;
  const report = state.data;
  const alerts = report?.monitoring ? report.alerts ?? [] : [];
  const rows = report?.items?.filter(item => item.default && !item.paused && item.status === "ok" && !item.stale)
    .flatMap(item => {
      const short = item.windows?.find(w => w.key === "five_hour");
      const week = item.windows?.find(w => w.key === "seven_day");
      if (!short && !week) return [];
      const label = providerName(state.providers, item.provider_id);
      return [<span key={item.provider_id}>{label}{short && " 5h " + remaining(short)}{week && " 周 " + remaining(week)}</span>];
    });
  return <button type="button" className="quota-shortcut" data-warning={alerts.length > 0}
    aria-label={"查看账号与额度" + (alerts.length ? "，" + alerts.length + " 条提醒" : "")}
    onClick={open}>
    <Icon name="usage" size={14} />
    <span>{!state.error && report?.monitoring && rows?.length ? rows : "账号与额度"}</span>
    <span role="status">{alerts.length > 0 && <span className="notification-count" aria-label={alerts.length + " 条额度提醒"}>{alerts.length}</span>}</span>
  </button>;
}
