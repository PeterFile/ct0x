import { t } from "../../i18n/accounts";
import type { ProviderStatus } from "../../api/types";
import { AlertBanner } from "../../ui/Alert";
import "./provider-report.css";

const modelOutcomes = {
  model_response: "模型已响应", model_network_failure: "模型网络异常", model_rate_limited: "模型请求被限流",
  model_quota_exhausted: "账号额度已用尽", model_credits_exhausted: "账号可用积分不足",
  model_key_spend_limited: "密钥已达到消费上限", model_project_spend_limited: "服务商项目已达到消费上限",
  model_organization_spend_limited: "服务商组织已达到消费上限", model_gateway_spend_limited: "服务商网关已达到消费上限",
} as const;
function savedChoice(status: ProviderStatus) {
  if (status.evidence === "提供方选择已保存，尚未完成检测") return "binary";
  if (status.evidence === "模型选择已保存，尚未完成检测") return "model";
}

export function pendingInspection(status?: ProviderStatus) {
  if (!status || status.account !== "unknown" || status.connectivity !== "unchecked" || status.connectivity_evidence ||
      new Date(status.checked_at).getUTCFullYear() !== 1) return;
  return savedChoice(status);
}

function outcomeLabel(outcome: keyof typeof modelOutcomes) {
  return Object.hasOwn(modelOutcomes, outcome) ? t(modelOutcomes[outcome]) : t("服务商当前不可用。");
}

function providerWarnings(status: ProviderStatus) {
  const items: string[] = [];
  if (status.install === "missing") items.push(t("尚未安装程序，运行前请先安装。"));
  else if (status.install === "incompatible") items.push(t("当前版本不兼容，请更换为兼容版本。"));
  if (status.account === "logged_out") items.push(t("当前未登录，请先在本机完成登录。"));
  const observed = status.connectivity_evidence;
  if (status.connectivity === "unavailable") {
    items.push(observed ? outcomeLabel(observed.outcome) : t("服务商当前不可用。"));
  } else if (status.connectivity === "limited") {
    items.push(observed ? outcomeLabel(observed.outcome) : t("服务商当前受限。"));
  }
  if (status.transport === "pty" && !status.pty_agent) {
    items.push(t("此终端仅供人工控制，不能用于成员执行。"));
  }
  if (status.native_execution?.ready === false) {
    items.push(t("当前无法运行此服务，请检查本机权限。"));
  }
  return items;
}

export function ProviderSummary({ status, description, inlineReceipt }: {
  status: ProviderStatus; description?: string; inlineReceipt?: boolean;
}) {
  const warnings = providerWarnings(status);
  if (description && /限制|受限|警告|风险|权限|阻断|禁止|拒绝|无法|不兼容|失败|仅限|需要|凭据|不支持|明文|尚未完成检测|\b(?:only|warning|risk|permission|requires?|denied|blocked|unsupported|insecure)\b/i.test(description)) {
    warnings.push(t("此服务有额外限制，连接前请查看服务说明。"));
  }
  const pending = pendingInspection(status);
  const showPending = pending && !inlineReceipt;
  if (!warnings.length && !showPending) return null;
  return <div className="provider-findings">
    {warnings.length > 0 && <AlertBanner size="sm" variant="warning" title={warnings[0]}>
      {warnings.length > 1 && warnings.slice(1).map(item => <p key={item}>{item}</p>)}
    </AlertBanner>}
    {showPending && <p role="status" className="provider-pending">
      {pending === "model" ? t("{0} 模型选择已保存，检测尚未完成。", status.display_name || status.id) : t("服务商选择已保存，检测尚未完成。")}
    </p>}
  </div>;
}
