import type { ProviderInstallations, ProviderStatus } from "../../api/types";
import { AlertBanner } from "../../ui/Alert";
import { TechnicalFacts, TimeHint, type FactRows } from "../../ui/RecordDisplay";
import { connectionModelRef } from "../ConnectionModelSelect";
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
  return at ? <TimeHint at={at} className="inspection-time" /> : undefined;
}

function limitation(status: ProviderStatus) {
  const native = status.native_execution;
  if (native) return native.ready ? "可启动，执行后仍需核验内核回执。" : native.reason || "原生执行条件未满足。";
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

function providerWarnings(status: ProviderStatus) {
  const items: string[] = [];
  if (status.install === "missing") items.push("尚未安装程序，运行前请先安装。");
  else if (status.install === "incompatible") items.push("当前版本不兼容，请更换为兼容版本。");
  if (status.account === "logged_out") items.push("当前未登录，请先在本机完成登录。");
  const observed = status.connectivity_evidence;
  if (status.connectivity === "unavailable") {
    items.push(observed ? (modelOutcomes[observed.outcome] || observed.outcome) : "服务商当前不可用。");
  } else if (status.connectivity === "limited") {
    items.push(observed ? (modelOutcomes[observed.outcome] || observed.outcome) : "服务商当前受限。");
  }
  if (status.transport === "pty" && !status.pty_agent) {
    items.push("此终端仅供人工控制，不能用于成员执行。");
  }
  if (status.native_execution?.ready === false) {
    items.push(status.native_execution.reason || "原生执行条件未满足。");
  }
  return items;
}

export function ProviderSummary({ status, description, inlineReceipt }: {
  status: ProviderStatus; description?: string; inlineReceipt?: boolean;
}) {
  const warnings = providerWarnings(status);
  if (description && /限制|受限|警告|风险|权限|阻断|禁止|拒绝|无法|不兼容|失败|仅限|需要|凭据|不支持|明文|尚未完成检测|\b(?:only|warning|risk|permission|requires?|denied|blocked|unsupported|insecure)\b/i.test(description)) {
    warnings.push(description);
  }
  const pending = pendingInspection(status);
  const showPending = pending && !inlineReceipt;
  if (!warnings.length && !showPending) return null;
  return <div className="provider-findings">
    {warnings.length > 0 && <AlertBanner size="sm" variant="warning" title={warnings[0]}>
      {warnings.length > 1 && warnings.slice(1).map(item => <p key={item}>{item}</p>)}
    </AlertBanner>}
    {showPending && <p role="status" className="provider-pending">
      {pending === "model" ? `${status.display_name || status.id} 模型选择已保存，检测尚未完成。` : "服务商选择已保存，检测尚未完成。"}
    </p>}
  </div>;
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

export function ProviderReport({ status, candidates }: {
  status: ProviderStatus;
  candidates?: ProviderInstallations["candidates"];
}) {
  const { last_run: last, resolved_model: resolved, route, account_provider: vendor } = status.connection ?? {};
  const verified = route && new Date(route.observed_at).getUTCFullYear() > 1;
  const routing = route?.reason || (verified ? "已验证" : status.capabilities?.machine_model ? "未验证" : undefined);
  const observed = status.connectivity_evidence;
  const transport = status.transport === "pty" ? (status.pty_agent ? "终端（支持成员执行）" : "终端（人工控制）") : status.transport;
  const discoveredPaths = candidates?.map(item => item.path).filter(path => path && path !== status.path);
  const rows: FactRows = [
    ["安装状态", install[status.install]],
    ["账户状态", account[status.account]],
    ["账户厂商", vendor],
    ["连通性", connectivity[status.connectivity]],
    ["当前模型", connectionModelRef(resolved)],
    ["最近实际模型", connectionModelRef(last?.connection?.resolved_model)],
    ["最近模型回执", recorded(last?.observed_at)],
    ["模型连通性事件", observed && (modelOutcomes[observed.outcome] || observed.outcome)],
    ["模型观测时间", recorded(observed?.observed_at)],
    ["额度重置时间", recorded(observed?.resets_at)],
    ["后台结构化选人", routing],
    ["选人核验时间", recorded(route?.observed_at)],
    ["原生执行", limitation(status)],
    ["检测路径", status.path],
    ["检测版本", status.version],
    ["本机发现路径", discoveredPaths?.length ? discoveredPaths.join("\n") : undefined],
    ["传输协议", transport],
    ["能力", <Abilities status={status} />],
    ["本地检测证据", savedChoice(status) ? undefined : status.evidence],
    ["本地检测时间", recorded(status.checked_at)],
    ["最近运行账户厂商", last?.connection?.account_provider],
  ];
  return <div className="provider-inspection">
    <TechnicalFacts label="诊断详情" rows={rows} />
  </div>;
}
