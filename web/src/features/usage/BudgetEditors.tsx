import { t } from "../../i18n/accounts";
import { useId, useLayoutEffect, useRef, useState } from "react";
import { budgetsPath, type BudgetRate, type BudgetScope, type BudgetTarget, type BudgetUsage } from "../../api/budgets";
import type { ProviderStatus } from "../../api/types";
import { Input } from "../../ui/Input";
import { NumberInput } from "../../ui/NumberInput";
import { Data } from "../../ui/ReadState";
import { Select } from "../../ui/Select";
import { query, useRead, type PanelContext } from "../operations/shared";
import { connectionCandidates, connectionModelRef } from "../ConnectionModelSelect";

export const scopes = {
  get workspace() { return t("工作区月预算"); },
  get project() { return t("项目月预算"); },
  get member() { return t("成员日预算"); },
  get task() { return t("任务总预算"); },
};

export function targetLabels(items: readonly { id: string; label: string }[]) {
  const groups = new Map<string, string[]>();
  for (const item of items) {
    const ids = groups.get(item.label) ?? [];
    ids.push(item.id);
    groups.set(item.label, ids);
  }
  const result = new Map<string, string>();
  for (const ids of groups.values()) {
    if (ids.length < 2) continue;
    const sorted = [...ids].sort();
    sorted.forEach((id, index) => {
      let length = 8;
      while (length < id.length) {
        const prefix = id.slice(0, length);
        if (!sorted[index - 1]?.startsWith(prefix) && !sorted[index + 1]?.startsWith(prefix)) break;
        length++;
      }
      result.set(id, id.slice(0, length));
    });
  }
  return result;
}

export function limitName(limit: BudgetUsage, labels?: ReadonlyMap<string, string>) {
  if (limit.scope === "workspace") return scopes.workspace;
  const name = limit.target_name || limit.target_id;
  const suffix = limit.target_name ? labels?.get(limit.target_id) : undefined;
  return [scopes[limit.scope], name, suffix].filter(Boolean).join(" ");
}

export function rateName(rate: Pick<BudgetRate, "provider_id" | "model">) {
  return rate.provider_id + " " + (rate.model || t("默认模型"));
}

export const amount = { min: 0, max: 1000000, step: 0.000001, required: true };
const tokens = { min: 1, max: 10000000, step: 1, required: true };

function Targets({ context, scope }: { context: PanelContext; scope: Exclude<BudgetScope, "workspace"> }) {
  const label = { project: t("项目"), member: t("成员"), task: t("任务") }[scope];
  const list = useId();
  const input = useRef<HTMLInputElement>(null);
  const active = useRef<HTMLDivElement>(null);
  const [field, setField] = useState<{ search: string; selected?: string }>({ search: "" });
  const [highlight, setHighlight] = useState<string>();
  const open = highlight !== undefined;
  const targets = useRead<{ items: BudgetTarget[] }>(context,
    query(budgetsPath + "/targets", { scope, q: field.search.trim() }), true);
  const items = (targets.data?.items ?? []).map(item => ({
    id: item.id,
    label: [item.name, item.project_name, item.channel_name].filter(Boolean).join(" "),
  }));
  const suffixes = targetLabels(items);
  const selected = items.find(item => item.id === field.selected);
  const suffix = selected && suffixes.get(selected.id);
  const index = items.findIndex(item => item.id === highlight);
  useLayoutEffect(() => {
    input.current?.setCustomValidity(selected ? "" : t("请从列表中选择{0}。", label));
  }, [selected?.id, label]);
  useLayoutEffect(() => {
    active.current?.scrollIntoView?.({ block: "nearest" });
  }, [highlight, index]);

  function choose(id: string) {
    setField({ search: field.search, selected: id });
    setHighlight(undefined);
  }

  return <>
    <div className="budget-target" onBlur={event => {
      if (!event.currentTarget.contains(event.relatedTarget)) setHighlight(undefined);
    }}>
      <Input ref={input} label={label} role="combobox" autoComplete="off" placeholder={t("搜索{0}", label)} required clearable
        aria-expanded={open} aria-autocomplete="list" aria-controls={open ? list : undefined}
        aria-activedescendant={index >= 0 ? list + "-" + index : undefined}
        aria-describedby={suffix ? list + "-suffix" : undefined} value={selected?.label ?? field.search}
        onFocus={() => setHighlight(selected?.id ?? "")}
        onClick={() => setHighlight(selected?.id ?? "")}
        onValueChange={search => {
          setField({ search });
          setHighlight("");
        }}
        onKeyDown={event => {
          if (event.nativeEvent.isComposing || event.nativeEvent.keyCode === 229) return;
          if (event.key === "ArrowDown" || event.key === "ArrowUp") {
            event.preventDefault();
            if (!items.length) return setHighlight("");
            const next = event.key === "ArrowDown" ? (index + 1) % items.length : index <= 0 ? items.length - 1 : index - 1;
            setHighlight(items[next].id);
          } else if (open && (event.key === "Escape" || event.key === "Enter")) {
            event.preventDefault();
            event.stopPropagation();
            if (event.key === "Escape") setHighlight(undefined);
            else if (index >= 0) choose(items[index].id);
          }
        }} />
      <input type="hidden" name="target_id" value={selected?.id ?? ""} />
      {open && <div className="budget-choices" onMouseDown={event => event.preventDefault()}>
        <div role="listbox" id={list} aria-label={t("{0}候选", label)} aria-busy={targets.loading}>
          {items.map((item, i) => <div role="option" key={item.id} id={list + "-" + i} aria-selected={item.id === selected?.id}
            ref={index === i ? active : undefined} data-highlight={index === i} onClick={() => choose(item.id)}>
            {item.label}{suffixes.has(item.id) && <> <code>{suffixes.get(item.id)}</code></>}
          </div>)}
        </div>
        <Data {...targets} label={label}>
          {!items.length && <p role="status">{t("没有匹配的{0}", label)}</p>}
        </Data>
      </div>}
    </div>
    {suffix && <code className="budget-wide budget-identity" id={list + "-suffix"}>{suffix}</code>}
  </>;
}

export function LimitFields({ context, initial }: { context: PanelContext; initial?: BudgetUsage }) {
  const [scope, setScope] = useState<BudgetScope>("workspace");
  return <>
    {initial ? <strong>{limitName(initial)}</strong> : <>
      <label>{t("预算范围")}<Select name="scope" value={scope} onChange={e => setScope(e.target.value as BudgetScope)}>
        {Object.entries(scopes).map(([key, title]) => <option key={key} value={key}>{title}</option>)}
      </Select></label>
      {scope !== "workspace" && <Targets key={scope} context={context} scope={scope} />}
    </>}
    <NumberInput label={t("预算上限（美元）")} {...amount} min={amount.step} name="limit_usd" defaultValue={initial?.limit_usd} />
  </>;
}

export function RateFields({ context, initial }: { context: PanelContext; initial?: BudgetRate }) {
  const [provider, setProvider] = useState("");
  const providers = useRead<ProviderStatus[]>(context, initial ? undefined : "/api/v1/providers");
  const selected = providers.data?.find(entry => entry.id === provider);
  const models = selected?.models?.length ? selected.models.map(model => model.id) : connectionCandidates(selected).map(connectionModelRef);
  return <>
    {initial ? <strong className="budget-wide">{rateName(initial)}</strong> : <>
      <Data {...providers} label={t("服务商")}>
        <label>{t("服务商")}<Select required name="provider_id" value={provider} onChange={e => setProvider(e.target.value)}>
          <option value="" disabled>{t("选择服务商")}</option>
          {providers.data?.filter(p => p.transport !== "pty" || p.pty_agent).map(p =>
            <option key={p.id} value={p.id}>{p.display_name || p.id}</option>)}
        </Select></label>
      </Data>
      <Input label={t("模型名称")} key={provider} list="budget-models" name="model" placeholder={t("留空使用默认模型")} />
      <datalist id="budget-models">{models.map(model => <option key={model} value={model} />)}</datalist>
    </>}
    <NumberInput label={t("输入单价（美元 / 百万 Token）")} {...amount} name="input_usd_per_million" defaultValue={initial?.input_usd_per_million} />
    <NumberInput label={t("输出单价（美元 / 百万 Token）")} {...amount} name="output_usd_per_million" defaultValue={initial?.output_usd_per_million} />
    <NumberInput label={t("每轮预计输入 Token")} {...tokens} name="input_tokens" defaultValue={initial?.input_tokens} />
    <NumberInput label={t("每轮预计输出 Token")} {...tokens} name="output_tokens" defaultValue={initial?.output_tokens} />
  </>;
}
