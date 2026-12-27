import { useContext, useEffect, useState } from "react";
import { providerName, type ProviderAccount } from "../../api/accounts";
import { quotasPath, type QuotaAlert, type QuotaReport, type AccountQuota } from "../../api/quotas";
import type { DriverSpec } from "../../api/types";
import { Button } from "../../ui/Button";
import { Form } from "../../ui/FormControls";
import { NumberInput } from "../../ui/NumberInput";
import { Progress } from "../../ui/Progress";
import { Data } from "../../ui/ReadState";
import { Switch } from "../../ui/Switch";
import type { Write } from "../operations/shared";
import { percent, Quotas, remaining } from "./QuotaMonitor";
import { reportedWindows } from "./QuotaPopover";

const names: Record<string, string> = {
  five_hour: "5 小时", seven_day: "周", primary: "主额度", secondary: "次额度",
  seven_day_opus: "Opus 周", seven_day_sonnet: "Sonnet 周", review: "代码审查",
};

function windowName(key: string) {
  return key.split("/").map(part => Object.hasOwn(names, part) ? names[part] : part).join(" ");
}

function resetLabel(time: string, now: number) {
  const minutes = Math.ceil((Date.parse(time) - now) / 60000);
  if (minutes <= 0) return "已到重置时间，待确认";
  const hours = Math.floor(minutes / 60);
  const parts = [
    hours >= 24 && Math.floor(hours / 24) + " 天",
    hours % 24 && hours % 24 + " 小时",
    minutes % 60 && minutes % 60 + " 分钟",
  ];
  return parts.filter(Boolean).slice(0, 2).join(" ") + "后重置";
}

function amount(value: number, unit: string) {
  return value.toLocaleString("zh-CN", { maximumFractionDigits: 8 }) + " " + (unit === "credits" ? "积分" : unit);
}

function details(item: AccountQuota) {
  const extra = item.extra_usage;
  const balance = item.balance;
  const parts = [
    item.plan && item.plan.charAt(0).toUpperCase() + item.plan.slice(1),
    balance ? "余额 " + amount(balance.amount, balance.unit) : item.status === "ok" && "未提供余额",
    extra?.used != null && "额外消费 " + amount(extra.used, extra.unit),
    extra?.limit != null && "消费上限 " + amount(extra.limit, extra.unit),
    extra?.used_percent != null && "额外用量已用 " + percent(extra.used_percent),
  ];
  return parts.filter(Boolean).join(" ");
}

function AlertRow({ alert, report, providers, write }: { alert: QuotaAlert; report: QuotaReport; providers: DriverSpec[]; write: Write }) {
  const state = useContext(Quotas);
  const item = report.items?.find(q => q.provider_id === alert.provider_id && q.account_id === alert.account_id);
  const label = providerName(providers, alert.provider_id) + " " + (item?.label || "本机配置") + " " + windowName(alert.key);
  return <div className="quota-alert" data-spent={alert.threshold === 100}>
    <span>{label}已用 {percent(alert.used_percent)}，{alert.threshold === 100 ? "额度已耗尽" : "达到 " + alert.threshold + "% 提醒线"}</span>
    <Button type="button" variant="link" aria-label={"关闭" + label + "提醒"} disabled={write.busy}
      onClick={async () => {
        if (await write.send(quotasPath + "/dismiss", "POST", { id: alert.id }, "已关闭本次提醒。")) state?.reload();
      }}>知道了</Button>
  </div>;
}

export function QuotaSettings({ providers, write }: { providers: DriverSpec[]; write: Write }) {
  const state = useContext(Quotas);
  if (!state) return null;
  const { data, error, reload } = state;
  return <Data data={data} error={error} label="额度" retry={reload}>
    {data && <section aria-label="额度监控" className="quota-settings">
      <Form key={String(data.monitoring) + data.threshold} onSubmit={async form => {
        const settings = { monitoring: form.has("monitoring"), threshold: Number(form.get("threshold")) };
        if (await write.send(quotasPath, "PUT", settings, "已保存额度设置。")) reload();
      }}>
        <Switch name="monitoring" defaultChecked={data.monitoring} disabled={write.busy} label="自动监控额度" />
        <div className="quota-threshold">
          <span>已用达到</span>
          <NumberInput name="threshold" aria-label="已用达到 % 时提醒" unit="%" size="sm" disabled={write.busy}
            required min={1} max={94} defaultValue={data.threshold} />
          <span>时提醒</span>
        </div>
        <Button type="submit" variant="primary" disabled={write.busy}>保存设置</Button>
      </Form>
      <small>{data.monitoring ? "同一周期达到提醒线、95% 和 100% 时各提醒一次。" : "监控已关闭，暂停自动刷新和提醒，仍可手动刷新。"}</small>
      {data.monitoring && data.alerts?.map(alert => <AlertRow key={alert.id} alert={alert} report={data} providers={providers} write={write} />)}
    </section>}
  </Data>;
}

const statuses = { ok: "", unknown: "暂未取得额度", login: "请重新登录", unsupported: "暂不支持查询额度" };

export function AccountUsage({ provider, account, write }: { provider: DriverSpec; account?: ProviderAccount; write: Write }) {
  const state = useContext(Quotas);
  const [now, setNow] = useState(Date.now);
  const item = state?.data?.items?.find(q => q.provider_id === provider.id && q.account_id === (account?.id ?? "")
    && (!account || q.auth_revision === account.auth_revision));
  const hasReset = item?.windows?.some(w => w.resets_at);
  useEffect(() => {
    if (!hasReset) return;
    setNow(Date.now());
    const timer = window.setInterval(() => setNow(Date.now()), 15000);
    return () => window.clearInterval(timer);
  }, [hasReset]);
  if (!state?.data || !item) return null;
  const label = (provider.display_name || provider.id) + " " + (account?.label || "本机配置");
  const stale = item.stale || state.error;
  const info = details(item);
  const threshold = state.data.threshold;
  const summary = [
    !account && "本机配置",
    statuses[item.status],
    stale && item.updated_at && "上次数据",
    item.updated_at && new Date(item.updated_at).toLocaleString("zh-CN"),
  ].filter(Boolean).join(" ");
  async function refresh() {
    const target = { provider_id: provider.id, account_id: account?.id ?? "" };
    const result = await write.send<QuotaReport>(quotasPath + "/refresh", "POST", target, "已检查" + label + "的额度。");
    if (result) state?.reload();
  }
  return <div className={"quota-details" + (account ? "" : " quota-host")} role="group" aria-label={label + "额度"}>
    <div className="quota-caption">
      <small>{summary}</small>
      {provider.capabilities.quota && <Button type="button" variant="link" onClick={refresh}
        disabled={write.busy} aria-label={"刷新" + label + "额度"}>刷新额度</Button>}
    </div>
    {item.ordinary_usage_allowed === false && <span className="quota-unavailable">普通额度不可用</span>}
    {reportedWindows(item).map(w => {
      const title = windowName(w.key);
      return <div className="quota-window" key={w.key} data-low={w.used_percent >= threshold} data-spent={w.used_percent >= 100}>
        <span>{title}</span>
        <Progress role="meter" aria-label={title + "剩余额度"} showValue={false} size="sm"
          tone={w.used_percent >= 100 ? "danger" : w.used_percent >= threshold ? "warning" : "accent"}
          value={100 - w.used_percent} aria-valuetext={"已用 " + percent(w.used_percent) + "，剩余 " + remaining(w)} />
        <span>剩余 {remaining(w)}</span>
        {w.resets_at ? <time dateTime={w.resets_at}>
          {resetLabel(w.resets_at, now)}
        </time> : <small>重置时间未知</small>}
      </div>;
    })}
    {info && <small>{info}</small>}
  </div>;
}
