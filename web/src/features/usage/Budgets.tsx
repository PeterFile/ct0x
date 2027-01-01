import { t } from "../../i18n/accounts";
import { useLayoutEffect, useRef, useState } from "react";
import { createPortal } from "react-dom";
import type { ApiRequest } from "../../api/client";
import { Dialog } from "../../ui/Dialog";
import type { BoundBudget } from "./BudgetAction";
import { budgetsPath, type BudgetLimit, type BudgetPending, type BudgetRate, type BudgetReport, type BudgetScope, type BudgetUsage } from "../../api/budgets";
import { Icon } from "../../Icon";
import { Disclosure } from "../../ui/Accordion";
import { Button } from "../../ui/Button";
import { EmptyState } from "../../ui/EmptyState";
import { exactTokens, formatDateTime, formatTokens, tokenHint } from "../../ui/format";
import { Form, Submit, value } from "../../ui/FormControls";
import { NumberInput } from "../../ui/NumberInput";
import { Data } from "../../ui/ReadState";
import { TimeHint } from "../../ui/RecordDisplay";
import { SpendBreakdown } from "../../ui/SpendBreakdown";
import { useRead, useWrite, type PanelContext } from "../operations/shared";
import { amount, LimitFields, limitName, RateFields, rateName, targetLabels } from "./BudgetEditors";
import { money } from "./costs";
import { ModelSelector } from "./ModelSelector";
import "./budgets.css";

type Edit =
  | { kind: "models"; initial?: never }
  | { kind: "limit"; initial?: BudgetUsage; target?: BoundBudget }
  | { kind: "rate"; initial?: BudgetRate }
  | { kind: "removeLimit"; initial: BudgetUsage }
  | { kind: "removeRate"; initial: BudgetRate }
  | { kind: "settle"; initial: BudgetPending };

function actionKey(edit: Edit) {
  const item = edit.initial;
  if (!item) return edit.kind;
  if ("turn_id" in item) return JSON.stringify([edit.kind, item.turn_id]);
  if ("target_id" in item) return JSON.stringify([edit.kind, item.scope, item.target_id]);
  return JSON.stringify([edit.kind, item.provider_id, item.model]);
}

function Editor({ edit, report, context, onClose, onSave, onRemove }: {
  onRemove?: () => void;
  edit: Edit; report: BudgetReport; context: PanelContext; onClose: () => void; onSave: (message: string) => void;
}) {
  const [validation, setValidation] = useState("");
  const write = useWrite(context.request, () => setValidation(""));
  if (edit.kind === "models") return <ModelSelector {...{ context, report, onClose, onSave }} />;
  const removing = edit.kind === "removeLimit" || edit.kind === "removeRate";
  const limitLabels = targetLabels(report.limits.filter(row => row.scope !== "workspace").map(row => ({
    id: row.target_id,
    label: row.scope + ":" + (row.target_name || row.target_id),
  })));
  async function save(data: FormData) {
    setValidation("");
    if (edit.kind === "settle") {
      const result = await write.send<BudgetReport>(budgetsPath + "/settle", "POST",
        { turn_id: edit.initial.turn_id, actual_usd: Number(value(data, "actual_usd")) }, t("已核对费用。"));
      if (result) onSave(t("已按实际费用结算预留。"));
      return;
    }
    const limits: BudgetLimit[] = report.limits.filter(row => row !== edit.initial)
      .map(({ scope, target_id, limit_usd }) => ({ scope, target_id, limit_usd }));
    const rates = report.rates.filter(row => row !== edit.initial);
    if (edit.kind === "limit") {
      const scope = edit.initial?.scope ?? edit.target?.scope ?? (value(data, "scope") as BudgetScope);
      const target_id = edit.initial?.target_id ?? edit.target?.target_id ?? value(data, "target_id");
      if (scope !== "workspace" && !target_id) return setValidation(t("请先选择要限制的对象。"));
      if (limits.some(row => row.scope === scope && row.target_id === target_id)) return setValidation(t("已有这项预算，请直接编辑。"));
      limits.push({ scope, target_id, limit_usd: Number(value(data, "limit_usd")) });
    } else if (edit.kind === "rate") {
      const provider_id = edit.initial?.provider_id ?? value(data, "provider_id");
      const model = edit.initial?.model ?? value(data, "model");
      const input = Number(value(data, "input_usd_per_million"));
      const output = Number(value(data, "output_usd_per_million"));
      if (!provider_id) return setValidation(t("请先选择服务商。"));
      if (input === 0 && output === 0) return setValidation(t("输入和输出单价不能同时为零。"));
      if (rates.some(row => row.provider_id === provider_id && row.model === model)) return setValidation(t("已设置此模型的价格，请直接编辑。"));
      rates.push({ provider_id, model, input_usd_per_million: input, output_usd_per_million: output,
        input_tokens: Number(value(data, "input_tokens")), output_tokens: Number(value(data, "output_tokens")) });
    }
    const result = await write.send<BudgetReport>(budgetsPath, "PUT", { revision: report.revision, limits, rates }, t("设置已保存。"));
    if (result) onSave(removing ? t("已移除设置。") : t("设置已保存。"));
  }
  const submitLabel = removing ? t("确认移除") : edit.kind === "settle" ? t("确认结算") : edit.kind === "limit" ? t("保存预算") : t("保存价格");
  return <Form onSubmit={save}>
    <fieldset className="budget-editor" disabled={write.busy}>
      {edit.kind === "limit" && <LimitFields context={context} initial={edit.initial} target={edit.target} />}
      {edit.kind === "rate" && <RateFields context={context} initial={edit.initial} />}
      {edit.kind === "removeLimit" && <p className="budget-wide">{t("移除「{0}」后，新一轮执行不再受此预算限制。", limitName(edit.initial, limitLabels))}</p>}
      {edit.kind === "removeRate" && <p className="budget-wide">{t("移除「{0}」的价格后，受预算限制的成员将无法使用该模型。", rateName(edit.initial))}</p>}
      {edit.kind === "settle" && <>
        <div className="budget-wide budget-identity">
          <strong>{t("{0} 预留 {1}", rateName(edit.initial), money(edit.initial.reserved_usd))}</strong>
          <p>{formatDateTime(edit.initial.created_at)} · {t("第 {0} 项", report.pending.indexOf(edit.initial) + 1)}</p>
        </div>
        <p className="budget-wide">{t("请按账单填写实际费用。确认后将结算本轮预留，无法撤销。")}</p>
        <NumberInput label={t("实际费用（美元）")} {...amount} name="actual_usd" autoFocus />
      </>}
      <div className="budget-wide button-row">
        <Button type="button" variant="secondary" onClick={onClose} autoFocus={removing}>{t("取消")}</Button>
        {onRemove && <Button variant="link" onClick={onRemove}>{t("移除消费上限")}</Button>}
        <Submit busy={write.busy} tone={removing ? "danger" : undefined} primary={!removing} label={submitLabel} />
      </div>
    </fieldset>
    {validation && <p role="alert">{validation}</p>}
    {write.feedback}
  </Form>;
}

export function BoundBudgetDialog({ target, trigger, request, onClose }: {
  target: BoundBudget; trigger: HTMLElement | null; request: ApiRequest; onClose: () => void;
}) {
  const context = { members: [], request, revision: 0 };
  const report = useRead<BudgetReport>(context, budgetsPath);
  const existing = report.data?.limits.find(row => row.scope === target.scope && row.target_id === target.target_id);
  const [removing, setRemoving] = useState(false);
  return createPortal(<Dialog open title={t("设置消费上限")} trigger={trigger} onDismiss={onClose}
    onSubmit={event => event.stopPropagation()} onChange={event => event.stopPropagation()}>
    <Data {...report} label={t("预算")}>
      {report.data && <>
        <Editor key={String(removing)} edit={removing && existing ? { kind: "removeLimit", initial: existing }
          : { kind: "limit", initial: existing, target }} report={report.data} context={context}
          onRemove={existing && !removing ? () => setRemoving(true) : undefined}
          onClose={removing ? () => setRemoving(false) : onClose} onSave={onClose} />
      </>}
    </Data>
  </Dialog>, document.body);
}

function BudgetList({ report, onEdit, readOnly }: {
  report: BudgetReport; onEdit: (edit: Edit) => void; readOnly?: boolean;
}) {
  const spending = [
    { id: "actual", label: t("实付"), color: "var(--color-success)" },
    { id: "estimated", label: t("估算"), color: "var(--color-mention)" },
    { id: "reserved", label: t("预留"), color: "var(--color-attention)" },
  ];
  const action = (edit: Edit) => ({ "data-budget-action": actionKey(edit), onClick: () => onEdit(edit) });
  const labels = targetLabels(report.limits.filter(row => row.scope !== "workspace").map(row => ({
    id: row.target_id,
    label: row.scope + ":" + (row.target_name || row.target_id),
  })));
  const showModelSelection = report.limits.length > 0 || report.rates.length > 0 || Boolean(report.selections?.length);
  return <>
    {!!report.pending.length && <section aria-label={t("待核对费用")}>
      <h3>{t("待核对费用")}</h3>
      {report.pending.map((row, index) => <div className="budget-row" key={row.turn_id}>
        <div>
          <strong>{t("{0} 预留 {1}", rateName(row), money(row.reserved_usd))}</strong>
          <p><TimeHint at={row.created_at} className="budget-time" /> · {t("第 {0} 项", index + 1)}</p>
        </div>
        {!readOnly && <Button type="button" variant="secondary" size="xs" aria-description={t("第 {0} 项", index + 1)} {...action({ kind: "settle", initial: row })}>{t("核对费用")}</Button>}
      </div>)}
    </section>}
    <section data-budget-section="limit" aria-label={t("当前预算")}>
      <div className="budget-heading">
        <h3>{t("当前预算")}</h3>
        {!readOnly && report.limits.length > 0 && <Button type="button" variant="secondary" size="xs" {...action({ kind: "limit" })}><Icon name="plus" size={14} />{t("添加预算")}</Button>}
      </div>
      {!report.limits.length && <EmptyState compact announce={false} title={t("尚未限制成员执行费用。")}
        primaryAction={!readOnly ? { label: t("添加预算"), onClick: () => onEdit({ kind: "limit" }) } : undefined} />}
      {report.limits.map(row => <div className="budget-row" key={row.scope + row.target_id}>
        <SpendBreakdown icon={false} title={limitName(row, labels)}
          budget={row.limit_usd} categories={spending} formatAmount={money}
          summary={{
            remaining: row.remaining_usd,
            breakdown: { actual: row.actual_usd, estimated: row.estimated_usd, reserved: row.reserved_usd },
          }}
          formatRemaining={(remaining, limit) => <span className="budget-balance" data-low={remaining <= 0}>
            {remaining < 0 ? t("超出") : t("可用")} {money(Math.abs(remaining))} / {money(limit)}
          </span>} />
        {!readOnly && <div className="button-row">
          <Button type="button" variant="secondary" size="xs" aria-label={t("编辑{0}", limitName(row, labels))} {...action({ kind: "limit", initial: row })}>{t("编辑")}</Button>
          <Button type="button" variant="icon" data-tip={t("移除")} aria-label={t("移除{0}", limitName(row, labels))} {...action({ kind: "removeLimit", initial: row })}><Icon name="trash" size={14} /></Button>
        </div>}
      </div>)}
    </section>
    <section data-budget-section="rate" aria-label={t("模型价格")}>
      <div className="budget-heading">
        <h3>{t("模型价格")}</h3>
        {!readOnly && report.rates.length > 0 && <Button type="button" variant="secondary" size="xs" {...action({ kind: "rate" })}><Icon name="plus" size={14} />{t("添加价格")}</Button>}
      </div>
      {!report.rates.length && <EmptyState compact announce={false} title={t("尚未设置模型价格。")}
        description={t("受预算限制的付费模型需要先设置价格。")}
        primaryAction={!readOnly && report.limits.length > 0 ? { label: t("添加价格"), onClick: () => onEdit({ kind: "rate" }) } : undefined}
        secondaryAction={!readOnly && !report.limits.length ? { label: t("添加价格"), onClick: () => onEdit({ kind: "rate" }) } : undefined} />}
      {report.rates.map(row => <div className="budget-row" key={JSON.stringify([row.provider_id, row.model])}>
        <div>
          <strong>{rateName(row)}</strong>
          <p>{t("每百万 Token 输入 {0}，输出 {1}", money(row.input_usd_per_million), money(row.output_usd_per_million))}</p>
          <p {...tokenHint([row.input_tokens, row.output_tokens],
            t("每轮预计输入 {0}、输出 {1} Token", exactTokens(row.input_tokens), exactTokens(row.output_tokens)))}>
            {t("每轮预计输入 {0}、输出 {1} Token", formatTokens(row.input_tokens), formatTokens(row.output_tokens))}
          </p>
        </div>
        {!readOnly && <div className="button-row">
          <Button type="button" variant="secondary" size="xs" aria-label={t("编辑价格 {0}", rateName(row))} {...action({ kind: "rate", initial: row })}>{t("编辑")}</Button>
          <Button type="button" variant="icon" data-tip={t("移除")} aria-label={t("移除价格 {0}", rateName(row))} {...action({ kind: "removeRate", initial: row })}><Icon name="trash" size={14} /></Button>
        </div>}
      </div>)}
    </section>
    {showModelSelection && <section aria-label={t("成员选模")}>
      <div className="budget-heading">
        <h3>{t("按预算选模")}</h3>
        {!readOnly && <Button type="button" variant="secondary" size="xs" {...action({ kind: "models" })}>{t("设置选模策略")}</Button>}
      </div>
      <p className="muted">{report.selections?.length ? t("已设置 {0} 项策略。", report.selections.length) : t("默认沿用成员的固定模型。")}</p>
    </section>}
    <Disclosure variant="plain" className="budget-help" label={t("计费与预算说明")}>
      <p className="muted">{t("按本机日历统计启用预算后的成员执行，辅助调用除外。预留金额由模型价格和预计用量计算，实际费用可能超过预算。")}</p>
      <p className="muted">{t("启用预算后，按量付费的候选模型需要先设置价格；选模策略可按质量顺序或预计费用自动挑选模型。")}</p>
    </Disclosure>
  </>;
}

export function Budgets({ context }: { context: PanelContext }) {
  const [editor, setEditor] = useState<{ edit: Edit; report: BudgetReport }>();
  const [message, setMessage] = useState("");
  const [refresh, setRefresh] = useState(0);
  const report = useRead<BudgetReport>({ ...context, revision: context.revision + refresh }, budgetsPath);
  const data = report.data;
  const section = useRef<HTMLElement>(null);
  const restore = useRef<string | null>(null);
  useLayoutEffect(() => {
    if (editor || restore.current === null || !section.current) return;
    const targets = section.current.querySelectorAll<HTMLButtonElement>("button[data-budget-action]");
    const target = Array.from(targets).find(node => node.dataset.budgetAction === restore.current);
    const fallback = restore.current === "limit"
      ? section.current.querySelector<HTMLButtonElement>('section[data-budget-section="limit"] button')
      : restore.current === "rate"
        ? section.current.querySelector<HTMLButtonElement>('section[data-budget-section="rate"] button')
        : null;
    (target ?? fallback ?? section.current.querySelector<HTMLButtonElement>("button"))?.focus();
    restore.current = null;
  }, [editor]);
  function close() {
    restore.current = editor ? actionKey(editor.edit) : null;
    setEditor(undefined);
  }
  return <section className="budgets" aria-label={t("预算管理")} ref={section}>
    {editor && !context.readOnly ? <Editor {...editor} context={context} onClose={close}
      onSave={text => { close(); setMessage(text); setRefresh(n => n + 1); }} /> :
      <Data {...report} label={t("预算")} skeleton="rows">
        {message && <p role="status">{message}</p>}
        {data && <BudgetList report={data} readOnly={context.readOnly || report.loading}
          onEdit={edit => { setEditor({ edit, report: data }); setMessage(""); }} />}
      </Data>}
  </section>;
}
