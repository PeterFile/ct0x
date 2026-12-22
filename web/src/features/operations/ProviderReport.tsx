import type { ReactNode } from "react";
import type { ProviderStatus } from "../../api/types";
import { formatDateTime } from "../../ui/format";
import { connectionModelRef } from "../ConnectionModelSelect";
import { badgeTone, Facts } from "./shared";
import "./provider-report.css";

const install = { unchecked: "待检测", missing: "未找到", installed: "已安装", incompatible: "不兼容" };
const account = { unknown: "未知", logged_in: "已登录", logged_out: "未登录", not_required: "无需登录" };
const connectivity = { unchecked: "未检测", available: "可用", unavailable: "不可用", limited: "受限" };
const modelOutcomes = {
  model_response: "模型已响应", model_network_failure: "模型网络异常", model_rate_limited: "模型请求被限流",
  model_quota_exhausted: "账号额度已用尽", model_credits_exhausted: "账号可用积分不足",
  model_key_spend_limited: "密钥已达到消费上限", model_project_spend_limited: "服务商项目已达到消费上限",
  model_organization_spend_limited: "服务商组织已达到消费上限", model_gateway_spend_limited: "服务商网关已达到消费上限",
};
const observedCapabilities = [
  ["resume", "继续会话"], ["append_input", "追加输入"], ["mcp", "MCP"],
  ["compact", "压缩"], ["usage", "用量"], ["sandbox", "沙箱"],
] as const;

export { account, install };

function recorded(at?: string) {
  if (!at) return undefined;
  const date = new Date(at);
  const text = !Number.isFinite(date.getTime()) ? "无效时间" : date.getUTCFullYear() <= 1 ? "未检测" : formatDateTime(at);
  return <button type="button" className="button-link inspection-time" data-tip={at} data-tip-on-click aria-description={at}>
    {date.getUTCFullYear() > 1 ? <time dateTime={at}>{text}</time> : text}
  </button>;
}

function statusWord(status: string, label: string) {
  return <span className="ops-provider-mark" data-tone={badgeTone(status)}>{label}</span>;
}

function limitation(status: ProviderStatus) {
  const native = status.native_execution;
  if (native) return native.ready ? "可启动，执行后仍需核验内核回执。" : native.reason || "原生执行条件未满足。";
}

function foreground(status: ProviderStatus) {
  return status.install !== "installed" || status.account === "logged_out" || status.native_execution?.ready === false ||
    status.connectivity === "limited" || status.connectivity === "unavailable" || (status.transport === "pty" && !status.pty_agent);
}

function containsWarning(text?: string) {
  return !!text && /限制|受限|警告|风险|权限|阻断|禁止|拒绝|无法|不兼容|失败|仅限|需要|凭据|不支持|明文|尚未完成检测|\b(?:only|warning|risk|permission|requires?|denied|blocked|unsupported|insecure)\b/i.test(text);
}

type Field = [string, ReactNode];

function InspectionRecord({ subject, detail }: { subject: Field; detail: Field }) {
  const rows = [subject, detail].filter(([, value]) => value != null && value !== "");
  if (!rows.length) return null;
  return <dl className="ops-facts inspection-record">
    {rows.map(([label, value]) => <div key={label}><dt>{label}</dt><dd>{value}</dd></div>)}
  </dl>;
}

function ModelObservation({ status }: { status: ProviderStatus }) {
  const observed = status.connectivity_evidence;
  if (!observed) return null;
  return <>
    <InspectionRecord subject={["模型连通性事件", modelOutcomes[observed.outcome] || observed.outcome]}
      detail={["模型观测时间", recorded(observed.observed_at)]} />
    {observed.resets_at && <Facts rows={[["额度重置时间", recorded(observed.resets_at)]]} />}
  </>;
}

function activeObservation(status: ProviderStatus) {
  return status.connectivity === "limited" || status.connectivity === "unavailable";
}

function earlyEvidence(status: ProviderStatus) {
  return !!status.evidence && !savedChoice(status) && status.evidence !== status.native_execution?.reason &&
    (foreground(status) || containsWarning(status.evidence));
}

function LocalInspection({ status }: { status: ProviderStatus }) {
  return <InspectionRecord subject={["本地检测证据", savedChoice(status) ? undefined : status.evidence]}
    detail={["本地检测时间", recorded(status.checked_at)]} />;
}

function savedChoice(status: ProviderStatus) {
  if (status.evidence === "提供方选择已保存，尚未完成检测") return "binary";
  if (status.evidence === "模型选择已保存，尚未完成检测") return "model";
}

export function pendingInspection(status?: ProviderStatus) {
  if (!status || status.account !== "unknown" || status.connectivity !== "unchecked" || status.connectivity_evidence ||
      new Date(status.checked_at).getUTCFullYear() !== 1) return;
  return savedChoice(status);
}

export function ProviderSummary({ status, description, website, inlineReceipt }: {
  status: ProviderStatus; description?: string; website?: ReactNode; inlineReceipt?: boolean;
}) {
  const { last_run: last, resolved_model: resolved, route, account_provider: vendor } = status.connection ?? {};
  const verified = route && new Date(route.observed_at).getUTCFullYear() > 1;
  const routing = route?.reason || (verified ? "已验证" : status.capabilities?.machine_model ? "未验证" : undefined);
  const warning = containsWarning(description);
  const showSite = !description || status.install === "missing" || status.install === "incompatible" || warning;
  const manual = status.transport === "pty" && !status.pty_agent;
  const pending = pendingInspection(status);
  return <>
    {warning && <p className="inspection-warning">{description}</p>}
    {description && !warning && <details className="provider-description">
      <summary>本机发现说明</summary>
      <p>{description}</p>
      {!showSite && website}
    </details>}
    {showSite && website && <Facts rows={[["官方网站", website]]} />}
    <div className="provider-health">
      <dl>
        <div><dt>安装</dt><dd>{statusWord(status.install, install[status.install])}</dd></div>
        <div><dt>账户</dt><dd>{statusWord(status.account, account[status.account])}</dd>
          {vendor && <><dt className="sr-only">账户厂商</dt><dd>{vendor}</dd></>}
        </div>
        <div><dt>连通性</dt><dd>{statusWord(status.connectivity, connectivity[status.connectivity])}</dd></div>
      </dl>
    </div>
    <div className="provider-findings">
      {manual && <p className="inspection-warning">此终端仅供人工控制，不能用于成员执行。</p>}
      {status.native_execution && <p className={status.native_execution.ready ? undefined : "inspection-warning"}>
        <span>原生执行</span>{limitation(status)}
      </p>}
      {earlyEvidence(status) && <LocalInspection status={status} />}
      {activeObservation(status) && <ModelObservation status={status} />}
      {status.capabilities?.connection_config && <>
        <InspectionRecord subject={["后台结构化选人", routing]} detail={["选人核验时间", recorded(route?.observed_at)]} />
        {resolved && <Facts rows={[["当前模型", connectionModelRef(resolved)]]} />}
        <InspectionRecord subject={["最近实际模型", connectionModelRef(last?.connection?.resolved_model)]}
          detail={["最近模型回执", recorded(last?.observed_at)]} />
      </>}
      {pending && !inlineReceipt && <p role="status">{pending === "model" ? `${status.display_name || status.id} 模型选择已保存，检测尚未完成。` : "服务商选择已保存，检测尚未完成。"}</p>}
    </div>
  </>;
}

function Abilities({ status }: { status: ProviderStatus }) {
  return <div className="inspection-abilities">
    {[true, false].map(available => {
      const items = observedCapabilities.filter(([key]) => !!status.observed_capabilities?.[key] === available);
      const group = available ? "支持" : "未证实支持";
      return items.length > 0 && <div key={group}>
        <span>{group}</span>
        <ul aria-label={group}>{items.map(([key, label]) => <li key={key}>{label}</li>)}</ul>
      </div>;
    })}
  </div>;
}

export function ProviderReport({ status }: { status: ProviderStatus }) {
  const transport = status.transport === "pty" ? (status.pty_agent ? "终端（支持成员执行）" : "终端（人工控制）") : status.transport;
  return <details className="provider-inspection">
    <summary>检测详情与回执</summary>
    {!activeObservation(status) && <ModelObservation status={status} />}
    <Facts rows={[["能力", <Abilities status={status} />]]} />
    <InspectionRecord subject={["本次检测路径", status.path && <code>{status.path}</code>]}
      detail={["本次检测版本", status.version]} />
    <Facts rows={[
      ["传输协议", transport],
      ["当前配置版本", status.connection?.config_revision],
      ["最近运行配置版本", status.connection?.last_run?.connection?.config_revision],
      ["最近运行账户厂商", status.connection?.last_run?.connection?.account_provider],
    ]} />
    {!earlyEvidence(status) && <LocalInspection status={status} />}
  </details>;
}
