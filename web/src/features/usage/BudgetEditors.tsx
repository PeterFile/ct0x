import { useState } from "react";
import { budgetsPath, type BudgetRate, type BudgetScope, type BudgetTarget, type BudgetUsage } from "../../api/budgets";
import type { ProviderStatus } from "../../api/types";
import { Data, query, useRead, type PanelContext } from "../operations/shared";
import { connectionCandidates, connectionModelRef } from "../ConnectionModelSelect";

export const scopes = { workspace: "工作区月预算", project: "项目月预算", member: "成员日预算", task: "任务总预算" };

export function limitName(limit: BudgetUsage) {
  return limit.scope === "workspace" ? scopes.workspace : [scopes[limit.scope], limit.target_name, limit.target_id.slice(0, 8)].filter(Boolean).join(" · ");
}

export function rateName(rate: Pick<BudgetRate, "provider_id" | "model">) {
  return rate.provider_id + " · " + (rate.model || "默认模型");
}

export const amount = { type: "number", min: 0, max: 1000000, step: 0.000001, required: true };
const tokens = { type: "number", min: 1, max: 10000000, step: 1, required: true };

function Targets({ context, scope }: { context: PanelContext; scope: Exclude<BudgetScope, "workspace"> }) {
  const [search, setSearch] = useState("");
  const targets = useRead<{ items: BudgetTarget[] }>(context, query(budgetsPath + "/targets", { scope, q: search.trim() }));
  const label = { project: "项目", member: "成员", task: "任务" }[scope];
  return <>
    <label>搜索{label}<input type="search" value={search} onChange={e => setSearch(e.target.value)} placeholder="按名称查找" /></label>
    <Data {...targets} label={label}>
      <label>选择{label}
        <select key={search} required name="target_id" defaultValue="">
          <option value="" disabled>{targets.data?.items?.length ? "请选择" + label : "没有匹配的" + label}</option>
          {targets.data?.items?.map(item => <option key={item.id} value={item.id}>
            {[item.name, item.project_name, item.channel_name, item.id.slice(0, 8)].filter(Boolean).join(" · ")}
          </option>)}
        </select>
      </label>
    </Data>
  </>;
}

export function LimitFields({ context, initial }: { context: PanelContext; initial?: BudgetUsage }) {
  const [scope, setScope] = useState<BudgetScope>("workspace");
  return <>
    {initial ? <strong>{limitName(initial)}</strong> : <>
      <label>预算范围<select name="scope" value={scope} onChange={e => setScope(e.target.value as BudgetScope)}>
        {Object.entries(scopes).map(([key, title]) => <option key={key} value={key}>{title}</option>)}
      </select></label>
      {scope !== "workspace" && <Targets key={scope} context={context} scope={scope} />}
    </>}
    <label>预算上限（美元）<input {...amount} min={amount.step} name="limit_usd" defaultValue={initial?.limit_usd} /></label>
  </>;
}

export function RateFields({ context, initial }: { context: PanelContext; initial?: BudgetRate }) {
  const [provider, setProvider] = useState("");
  const providers = useRead<ProviderStatus[]>(context, initial ? undefined : "/api/v1/providers");
  const selected = providers.data?.find(entry => entry.id === provider);
  const models = selected?.models?.length ? selected.models.map(model => model.id) : connectionCandidates(selected).map(connectionModelRef);
  return <>
    {initial ? <strong className="budget-wide">{rateName(initial)}</strong> : <>
      <Data {...providers} label="服务商">
        <label>服务商<select required name="provider_id" value={provider} onChange={e => setProvider(e.target.value)}>
          <option value="" disabled>选择服务商</option>
          {providers.data?.filter(p => p.transport !== "pty" || p.pty_agent).map(p =>
            <option key={p.id} value={p.id}>{p.display_name || p.id}</option>)}
        </select></label>
      </Data>
      <label>模型 ID<input key={provider} list="budget-models" name="model" placeholder="留空使用默认模型" /></label>
      <datalist id="budget-models">{models.map(model => <option key={model} value={model} />)}</datalist>
    </>}
    <label>输入单价（美元 / 百万 Token）<input {...amount} name="input_usd_per_million" defaultValue={initial?.input_usd_per_million} /></label>
    <label>输出单价（美元 / 百万 Token）<input {...amount} name="output_usd_per_million" defaultValue={initial?.output_usd_per_million} /></label>
    <label>每轮预计输入 Token<input {...tokens} name="input_tokens" defaultValue={initial?.input_tokens} /></label>
    <label>每轮预计输出 Token<input {...tokens} name="output_tokens" defaultValue={initial?.output_tokens} /></label>
  </>;
}
