import { t } from "../../i18n/accounts";
import { useState } from "react";
import { budgetsPath, type BudgetReport, type ModelSelection } from "../../api/budgets";
import { routingPath, type RoutingReport } from "../../api/routing";
import type { ProviderStatus } from "../../api/types";
import { Button } from "../../ui/Button";
import { Form } from "../../ui/FormControls";
import { Data } from "../../ui/ReadState";
import { Select } from "../../ui/Select";
import { useRead, useWrite, type PanelContext } from "../operations/shared";
import { connectionCandidates, connectionModelRef } from "../ConnectionModelSelect";
import { targetLabels } from "./BudgetEditors";
import { money } from "./costs";

type Props = {
  context: PanelContext;
  report: BudgetReport;
  onSave: (message: string) => void;
  onClose: () => void;
};

export function ModelSelector(props: Props) {
  const { context, report, onClose } = props;
  const routing = useRead<RoutingReport>(context, routingPath);
  const providers = useRead<ProviderStatus[]>(context, "/api/v1/providers");
  const [memberId, setMember] = useState("");
  const [alternate, setProvider] = useState("");
  const members = routing.data?.items ?? [];
  const suffixes = targetLabels(members.map(m => ({
    id: m.member_id,
    label: [m.name, m.project, m.channel].filter(Boolean).join(" "),
  })));
  const member = members.find(item => item.member_id === memberId);
  const backups = member?.auto_provider ? member.providers : [];
  const fallback = backups.find(row => row.provider_id === alternate);
  const provider = fallback?.provider_id ?? member?.provider_id;
  const source = providers.data?.find(item => item.id === provider);
  return <section aria-label={t("设置选模策略")}>
    <div className="budget-heading">
      <h3>{t("按预算选模")}</h3>
      <Button type="button" variant="secondary" size="xs" onClick={onClose}>{t("返回预算")}</Button>
    </div>
    <Data {...routing} label={t("成员")}>
      <fieldset className="budget-editor">
        <label>{t("选择成员")}<Select value={memberId} onChange={e => { setMember(e.target.value); setProvider(""); }}>
          <option value="">{members.length ? t("请选择成员") : t("没有可设置的成员")}</option>
          {members.map(m => <option key={m.member_id} value={m.member_id}>
            {[m.name, m.project, m.channel, suffixes.get(m.member_id)].filter(Boolean).join(" ")}
            {report.selections?.some(p => p.member_id === m.member_id) ? t(" 已设置") : ""}
          </option>)}
        </Select></label>
        {member && <label>{t("执行服务商")}<Select value={provider} onChange={e => setProvider(e.target.value)}>
          <option value={member.provider_id}>{member.provider_id}{t(" 主用")}</option>
          {[...new Set(backups.map(row => row.provider_id))].map(id => <option value={id} key={id}>{id}{t(" 备用")}</option>)}
        </Select></label>}
      </fieldset>
    </Data>
    {provider && member && <Data {...providers} label={t("服务商模型")}>
      <Choices key={memberId + ":" + provider} {...props} member={memberId} provider={provider} source={source}
        configured={fallback?.model ?? member.model} />
    </Data>}
  </section>;
}

function Choices({ member, provider, source, configured, report, context, onClose, onSave }: Props & {
  member: string; provider: string; source?: ProviderStatus; configured: string;
}) {
  const selections = report.selections ?? [];
  const prior = selections.find(p => p.member_id === member && p.provider_id === provider);
  const [strategy, setStrategy] = useState<ModelSelection["strategy"] | "fixed">(prior?.strategy ?? "fixed");
  const [options, setOptions] = useState(prior?.options ?? []);
  const write = useWrite(context.request, () => {});
  const models = source?.install !== "installed" ? [] : source.models?.length
    ? source.models.filter(m => !m.is_hidden).map(m => m.id)
    : connectionCandidates(source).map(connectionModelRef);
  const allowsSubscription = source?.capabilities?.subscription_models;
  const price = (model: string) => report.rates.find(row => row.provider_id === provider && row.model === model);
  const valid = strategy === "fixed" || (options.length > 0 && options.every(row =>
    models.includes(row.model) && (row.subscription ? allowsSubscription : price(row.model))));
  async function save() {
    if (!valid) return;
    const next = selections.filter(p => p !== prior);
    if (strategy !== "fixed") next.push({ member_id: member, provider_id: provider, strategy, options });
    const limits = report.limits.map(({ scope, target_id, limit_usd }) => ({ scope, target_id, limit_usd }));
    const saved = await write.send<BudgetReport>(budgetsPath, "PUT",
      { revision: report.revision, limits, rates: report.rates, selections: next }, t("选模策略已保存。"));
    if (saved) onSave(t("选模策略已保存，下一轮生效。"));
  }
  return <Form onSubmit={save}>
    <fieldset disabled={write.busy} className="budget-editor">
      <label className="budget-wide">{t("选模策略")}<Select value={strategy} onChange={e => setStrategy(e.target.value as typeof strategy)}>
        <option value="fixed">{t("固定模型 {0}", configured || t("默认模型"))}</option>
        <option value="quality">{t("质量优先 按候选顺序")}</option>
        <option value="cost">{t("预算优先 按预计费用")}</option>
      </Select></label>
      {strategy !== "fixed" && <>
        <p className="budget-wide muted">{t("仅选择符合推理等级和剩余预算的模型。")}{strategy === "quality" ? t("按你设置的顺序尝试。") : t("费用相同时优先使用排在前面的模型。")}{t("没有合适的模型时暂停执行。")}</p>
        {options.map((row, index) => {
          const rate = price(row.model);
          return <div className="budget-wide budget-row" key={row.model}>
            <div>
              <strong>{index + 1}. {row.model}</strong>
              <p>{!models.includes(row.model) ? t("模型不可用") : row.subscription ? allowsSubscription ? t("按订阅额度选用") : t("不支持订阅额度，请移除此候选") : rate
                ? t("每轮预计 {0}", money(Math.ceil(rate.input_tokens * rate.input_usd_per_million + rate.output_tokens * rate.output_usd_per_million) / 1e6))
                : t("请先设置模型价格")}</p>
            </div>
            <div className="button-row">
              {allowsSubscription && <Button type="button" variant="secondary" size="xs" aria-pressed={!!row.subscription}
                onClick={() => setOptions(options.map(o => o === row ? { ...o, subscription: !o.subscription } : o))}>
                {row.subscription ? t("改用计价") : t("标记为订阅内")}</Button>}
              {index > 0 && <Button type="button" variant="secondary" size="xs" aria-label={t("上移 {0}", row.model)} onClick={() => {
                const next = [...options];
                next.splice(index, 1);
                next.splice(index - 1, 0, row);
                setOptions(next);
              }}>{t("上移")}</Button>}
              <Button type="button" variant="secondary" size="xs" aria-label={t("移除 {0}", row.model)} onClick={() => setOptions(options.filter(o => o !== row))}>{t("移除")}</Button>
            </div>
          </div>;
        })}
        <label className="budget-wide">{t("添加候选模型")}<Select value="" disabled={options.length >= 16}
          onChange={e => { if (e.target.value) setOptions([...options, { model: e.target.value }]); }}>
          <option value="">{models.length ? t("从可用模型中选择") : t("请先在「模型与账号」中添加服务")}</option>
          {models.filter(model => !options.some(o => o.model === model)).map(model => <option key={model} value={model}>{model}</option>)}
        </Select></label>
        {allowsSubscription && <p className="budget-wide muted">{t("仅标记套餐覆盖的模型。检测到可用额度时优先选择，不预留金额。额度不明时跳过该模型。服务商仍可能按账号设置额外收费。")}</p>}
      </>}
      <div className="budget-wide button-row">
        <Button type="button" variant="secondary" onClick={onClose}>{t("取消")}</Button>
        <Button type="submit" variant="primary" disabled={!valid}>{t("保存选模策略")}</Button>
      </div>
    </fieldset>
    {write.feedback}
  </Form>;
}
