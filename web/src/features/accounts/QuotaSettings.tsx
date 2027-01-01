import { t } from "../../i18n/accounts";
import { useContext, useEffect, useId, useRef, useState } from "react";
import { providerName, type ProviderAccount } from "../../api/accounts";
import { quotasPath, type QuotaAlert, type QuotaReport } from "../../api/quotas";
import type { DriverSpec } from "../../api/types";
import { AlertBanner } from "../../ui/Alert";
import { Button } from "../../ui/Button";
import { formatDateTime } from "../../ui/format";
import { NumberInput } from "../../ui/NumberInput";
import { Progress } from "../../ui/Progress";
import { Data } from "../../ui/ReadState";
import { TimeHint } from "../../ui/RecordDisplay";
import { Switch } from "../../ui/Switch";
import type { Write } from "../operations/shared";
import { usePendingSetting } from "./usePendingSetting";
import { percent, Quotas, remaining } from "./QuotaMonitor";
import {
  formatQuotaDetails,
  formatResetCountdown,
  quotaRemainingPercent,
  quotaWindowName,
  reportedWindows,
} from "./quotaFormat";

function AlertRow({ alert, report, providers, write }: { alert: QuotaAlert; report: QuotaReport; providers: DriverSpec[]; write: Write }) {
  const state = useContext(Quotas);
  const titleId = useId();
  const item = report.items?.find(q => q.provider_id === alert.provider_id && q.account_id === alert.account_id);
  const label = providerName(providers, alert.provider_id) + " " + (item?.label || t("本机配置")) + " " + quotaWindowName(alert.key);
  return <AlertBanner
    size="sm"
    variant={alert.threshold === 100 ? "danger" : "warning"}
    title={<span id={titleId}>{t("{0}剩余 {1}，{2}", label, percent(100 - alert.used_percent), alert.threshold === 100 ? t("额度已耗尽") : t("剩余不高于 {0}% 时提醒", 100 - alert.threshold))}</span>}
    action={{
      label: t("知道了"),
      disabled: write.busy,
      describedBy: titleId,
      onClick: async () => {
        if (await write.send(quotasPath + "/dismiss", "POST", { id: alert.id }, t("已关闭本次提醒。"))) state?.reload();
      },
    }}
  />;
}

type QuotaOptions = Pick<QuotaReport, "monitoring" | "threshold">;

export function useQuotaEditor(write: Write) {
  const state = useContext(Quotas);
  const uncertain = usePendingSetting(item => item.path === quotasPath && item.method === "PUT");
  const [override, setOverride] = useState<QuotaOptions>();
  const pending = useRef<QuotaOptions | undefined>(undefined);
  const data = state?.data;
  useEffect(() => {
    if (!pending.current) setOverride(undefined);
  }, [data]);
  if (!state) return null;
  const { reload } = state;
  const monitoring = override?.monitoring ?? data?.monitoring ?? false;
  const threshold = override?.threshold ?? data?.threshold ?? 80;
  const disabled = uncertain || write.busy && write.path !== quotasPath;

  async function save(next: QuotaOptions) {
    if (!data || disabled) return;
    setOverride(next);
    const saving = !!pending.current;
    pending.current = next;
    if (saving) return;
    let confirmed = override;
    while (pending.current) {
      const target: QuotaOptions = pending.current;
      const saved = await write.send(quotasPath, "PUT", target, "");
      if (!saved) {
        pending.current = undefined;
        setOverride(confirmed);
        if (confirmed) reload();
        return;
      }
      confirmed = target;
      if (pending.current.monitoring === target.monitoring && pending.current.threshold === target.threshold) {
        pending.current = undefined;
      }
    }
    reload();
  }

  return { state, write, disabled, monitoring, threshold, save, uncertain };
}

export function QuotaSettings({ providers, editor }: { providers: DriverSpec[]; editor: NonNullable<ReturnType<typeof useQuotaEditor>> }) {
  const { state: { data, error, reload }, write, disabled, monitoring, threshold, save } = editor;
  return <Data data={data} error={error} label={t("额度")} retry={reload} skeleton="rows">
    {data && <section aria-label={t("额度监控")} className="quota-settings">
      <div className="quota-controls">
        <Switch
          checked={monitoring}
          disabled={disabled}
          label={t("额度低时提醒")}
          aria-description={monitoring ? t("同一周期剩余额度降至提醒线、5% 和 0% 时各提醒一次。") : t("开启后自动刷新并提醒，关闭时仍可手动刷新。")}
          onCheckedChange={checked => void save({ monitoring: checked, threshold })}
        />
        {monitoring && <div className="quota-threshold">
          <span>{t("剩余不高于")}</span>
          <NumberInput
            name="threshold"
            aria-label={t("剩余不高于 % 时提醒")}
            unit="%"
            size="sm"
            disabled={disabled}
            required
            min={6}
            max={99}
            step={1}
            value={100 - threshold}
            onValueChange={next => {
              if (!Number.isInteger(next) || next < 6 || next > 99) return;
              void save({ monitoring, threshold: 100 - next });
            }}
          />
          <span>{t("时提醒")}</span>
        </div>}
      </div>
      {editor.uncertain && <p role="status">{t("正在确认是否保存。可在收件箱查看原操作。")}</p>}
      {monitoring && data.alerts?.map(alert => <AlertRow key={alert.id} alert={alert} report={data} providers={providers} write={write} />)}
    </section>}
  </Data>;
}

const statuses = { ok: "", unknown: "暂未取得额度", login: "请重新登录", unsupported: "暂不支持查询额度" } as const;

export function quotaRefresh(provider: DriverSpec, account: ProviderAccount | undefined, write: Write,
  state: NonNullable<ReturnType<typeof useQuotaEditor>>["state"] | undefined) {
  const item = state?.data?.items?.find(q => q.provider_id === provider.id && q.account_id === (account?.id ?? "")
    && (!account || q.auth_revision === account.auth_revision));
  if (!provider.capabilities.quota || !state?.data || item?.status === "unsupported") return [];
  const name = provider.display_name + " " + (account?.label || t("本机配置"));
  return [{ id: "refresh", label: t("刷新额度"), disabled: write.busy, onSelect: async () => {
    const target = { provider_id: provider.id, account_id: account?.id ?? "" };
    if (await write.send<QuotaReport>(quotasPath + "/refresh", "POST", target, t("已检查{0}的额度。", name))) state.reload();
  } }];
}

export function AccountUsage({ provider, account, write, inMenu = false }: {
  provider: DriverSpec; account?: ProviderAccount; write: Write; inMenu?: boolean;
}) {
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
  if (!state?.data) return null;
  if (!item) return <small>{t("暂未取得额度")}</small>;
  const label = (provider.display_name || provider.id) + " " + (account?.label || t("本机配置"));
  const stale = Boolean(item.stale || state.error);
  const info = formatQuotaDetails(item, { includePlan: true });
  const threshold = state.data.threshold;
  const statusText = item.status === "ok" ? !reportedWindows(item).length && !info ? t("暂未取得额度") : "" : t(statuses[item.status]);
  const captionText = [!account && t("本机配置"), statusText, stale && !item.updated_at && t("数据已过期")].filter(Boolean).join(" ");
  const refresh = inMenu ? undefined : quotaRefresh(provider, account, write, state)[0];

  return <div
    className={"quota-details" + (account ? "" : " quota-host")}
    role="group"
    aria-label={t("{0}额度", label)}
    aria-description={item.updated_at ? t("更新于 {0}", formatDateTime(item.updated_at)) : undefined}
  >
    {(captionText || (stale && item.updated_at) || refresh) && <div className="quota-caption">
      <small>
        {captionText}
        {stale && item.updated_at && <>
          {captionText ? " " : ""}
          <span>{t("上次数据 ")}</span>
          <TimeHint at={item.updated_at} short />
        </>}
      </small>
      {refresh && <Button type="button" variant="link" onClick={refresh.onSelect}
        disabled={write.busy} aria-label={t("刷新{0}额度", label)}>{t("刷新额度")}</Button>}
    </div>}
    {item.ordinary_usage_allowed === false && <span className="quota-unavailable">{t("普通额度不可用")}</span>}
    {reportedWindows(item).map(w => {
      const title = quotaWindowName(w.key);
      const countdown = w.resets_at ? formatResetCountdown(w.resets_at, now) : undefined;
      return <div className="quota-window" key={w.key} data-low={w.used_percent >= threshold} data-spent={w.used_percent >= 100}>
        <span>{title}</span>
        <Progress role="meter" aria-label={t("{0}剩余额度", title)} showValue={false} size="sm"
          tone={w.used_percent >= 100 ? "danger" : w.used_percent >= threshold ? "warning" : "accent"}
          value={quotaRemainingPercent(w)} aria-valuetext={t("已用 {0}，剩余 {1}", percent(w.used_percent), remaining(w))} />
        <span>{t("剩余 {0}", remaining(w))}</span>
        {countdown ? (countdown.expired
          ? <span className="quota-reset-expired">{countdown.text}</span>
          : <time dateTime={w.resets_at}>{t("距重置 {0}", countdown.text)}</time>) : <span />}
      </div>;
    })}
    {info && <small>{info}</small>}
  </div>;
}
