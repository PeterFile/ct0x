import { useLayoutEffect, useRef, useState } from "react";
import { budgetsPath, type BudgetLimit, type BudgetPending, type BudgetRate, type BudgetReport, type BudgetScope, type BudgetUsage } from "../../api/budgets";
import { Icon } from "../../Icon";
import { Disclosure } from "../../ui/Accordion";
import { Button } from "../../ui/Button";
import { EmptyState } from "../../ui/EmptyState";
import { formatDateTime } from "../../ui/format";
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
  | { kind: "limit"; initial?: BudgetUsage }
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

function Editor({ edit, report, context, onClose, onSave }: {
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
        { turn_id: edit.initial.turn_id, actual_usd: Number(value(data, "actual_usd")) }, "已核对费用。");
      if (result) onSave("已按实际费用结算预留。");
      return;
    }
    const limits: BudgetLimit[] = report.limits.filter(row => row !== edit.initial)
      .map(({ scope, target_id, limit_usd }) => ({ scope, target_id, limit_usd }));
    const rates = report.rates.filter(row => row !== edit.initial);
    if (edit.kind === "limit") {
      const scope = edit.initial?.scope ?? (value(data, "scope") as BudgetScope);
      const target_id = edit.initial?.target_id ?? value(data, "target_id");
      if (scope !== "workspace" && !target_id) return setValidation("请先选择要限制的对象。");
      if (limits.some(row => row.scope === scope && row.target_id === target_id)) return setValidation("已有这项预算，请直接编辑。");
      limits.push({ scope, target_id, limit_usd: Number(value(data, "limit_usd")) });
    } else if (edit.kind === "rate") {
      const provider_id = edit.initial?.provider_id ?? value(data, "provider_id");
      const model = edit.initial?.model ?? value(data, "model");
      const input = Number(value(data, "input_usd_per_million"));
      const output = Number(value(data, "output_usd_per_million"));
      if (!provider_id) return setValidation("请先选择服务商。");
      if (input === 0 && output === 0) return setValidation("输入和输出单价不能同时为零。");
      if (rates.some(row => row.provider_id === provider_id && row.model === model)) return setValidation("已设置此模型的价格，请直接编辑。");
      rates.push({ provider_id, model, input_usd_per_million: input, output_usd_per_million: output,
        input_tokens: Number(value(data, "input_tokens")), output_tokens: Number(value(data, "output_tokens")) });
    }
    const result = await write.send<BudgetReport>(budgetsPath, "PUT", { revision: report.revision, limits, rates }, "设置已保存。");
    if (result) onSave(removing ? "已移除设置。" : "设置已保存。");
  }
  const submitLabel = removing ? "确认移除" : edit.kind === "settle" ? "确认结算" : edit.kind === "limit" ? "保存预算" : "保存价格";
  return <Form onSubmit={save}>
    <fieldset className="budget-editor" disabled={write.busy}>
      {edit.kind === "limit" && <LimitFields context={context} initial={edit.initial} />}
      {edit.kind === "rate" && <RateFields context={context} initial={edit.initial} />}
      {edit.kind === "removeLimit" && <p className="budget-wide">移除「{limitName(edit.initial, limitLabels)}」后，新一轮执行不再受此预算限制。</p>}
      {edit.kind === "removeRate" && <p className="budget-wide">移除「{rateName(edit.initial)}」的价格后，受预算限制的成员将无法使用该模型。</p>}
      {edit.kind === "settle" && <>
        <div className="budget-wide budget-identity">
          <strong>{rateName(edit.initial)} 预留 {money(edit.initial.reserved_usd)}</strong>
          <p>{formatDateTime(edit.initial.created_at)} 执行 <code>{edit.initial.turn_id}</code></p>
        </div>
        <p className="budget-wide">请按账单填写实际费用。确认后将结算本轮预留，无法撤销。</p>
        <NumberInput label="实际费用（美元）" {...amount} name="actual_usd" autoFocus />
      </>}
      <div className="budget-wide button-row">
        <Button type="button" variant="secondary" onClick={onClose} autoFocus={removing}>取消</Button>
        <Submit busy={write.busy} tone={removing ? "danger" : undefined} primary={!removing} label={submitLabel} />
      </div>
    </fieldset>
    {validation && <p role="alert">{validation}</p>}
    {write.feedback}
  </Form>;
}

const spending = [
  { id: "actual", label: "实付", color: "var(--color-success)" },
  { id: "estimated", label: "估算", color: "var(--color-mention)" },
  { id: "reserved", label: "预留", color: "var(--color-attention)" },
];

function BudgetList({ report, onEdit, readOnly }: {
  report: BudgetReport; onEdit: (edit: Edit) => void; readOnly?: boolean;
}) {
  const action = (edit: Edit) => ({ "data-budget-action": actionKey(edit), onClick: () => onEdit(edit) });
  const labels = targetLabels(report.limits.filter(row => row.scope !== "workspace").map(row => ({
    id: row.target_id,
    label: row.scope + ":" + (row.target_name || row.target_id),
  })));
  const showModelSelection = report.limits.length > 0 || report.rates.length > 0 || Boolean(report.selections?.length);
  return <>
    {!!report.pending.length && <section aria-label="待核对费用">
      <h3>待核对费用</h3>
      {report.pending.map(row => <div className="budget-row" key={row.turn_id}>
        <div>
          <strong>{rateName(row)} 预留 {money(row.reserved_usd)}</strong>
          <p><TimeHint at={row.created_at} className="budget-time" /> 执行 {row.turn_id}</p>
        </div>
        {!readOnly && <Button type="button" variant="secondary" size="xs" aria-description={"执行 " + row.turn_id} {...action({ kind: "settle", initial: row })}>核对费用</Button>}
      </div>)}
    </section>}
    <section aria-label="当前预算">
      <div className="budget-heading">
        <h3>当前预算</h3>
        {!readOnly && report.limits.length > 0 && <Button type="button" variant="secondary" size="xs" {...action({ kind: "limit" })}><Icon name="plus" size={14} />添加预算</Button>}
      </div>
      {!report.limits.length && <EmptyState compact announce={false} title="尚未限制成员执行费用。"
        primaryAction={!readOnly ? { label: "添加预算", onClick: () => onEdit({ kind: "limit" }) } : undefined} />}
      {report.limits.map(row => <div className="budget-row" key={row.scope + row.target_id}>
        <SpendBreakdown icon={false} title={limitName(row, labels)}
          budget={row.limit_usd} categories={spending} formatAmount={money}
          summary={{
            remaining: row.remaining_usd,
            breakdown: { actual: row.actual_usd, estimated: row.estimated_usd, reserved: row.reserved_usd },
          }}
          formatRemaining={(remaining, limit) => <span className="budget-balance" data-low={remaining <= 0}>
            {remaining < 0 ? "超出" : "可用"} {money(Math.abs(remaining))} / {money(limit)}
          </span>} />
        {!readOnly && <div className="button-row">
          <Button type="button" variant="secondary" size="xs" aria-label={"编辑" + limitName(row, labels)} {...action({ kind: "limit", initial: row })}>编辑</Button>
          <Button type="button" variant="icon" data-tip="移除" aria-label={"移除" + limitName(row, labels)} {...action({ kind: "removeLimit", initial: row })}><Icon name="trash" size={14} /></Button>
        </div>}
      </div>)}
    </section>
    <section aria-label="模型价格">
      <div className="budget-heading">
        <h3>模型价格</h3>
        {!readOnly && report.rates.length > 0 && <Button type="button" variant="secondary" size="xs" {...action({ kind: "rate" })}><Icon name="plus" size={14} />添加价格</Button>}
      </div>
      {!report.rates.length && <EmptyState compact announce={false} title="尚未设置模型价格。"
        description="受预算限制的付费模型需要先设置价格。"
        primaryAction={!readOnly && report.limits.length > 0 ? { label: "添加价格", onClick: () => onEdit({ kind: "rate" }) } : undefined}
        secondaryAction={!readOnly && !report.limits.length ? { label: "添加价格", onClick: () => onEdit({ kind: "rate" }) } : undefined} />}
      {report.rates.map(row => <div className="budget-row" key={JSON.stringify([row.provider_id, row.model])}>
        <div>
          <strong>{rateName(row)}</strong>
          <p>每百万 Token 输入 {money(row.input_usd_per_million)}，输出 {money(row.output_usd_per_million)}</p>
          <p>每轮预计输入 {row.input_tokens}、输出 {row.output_tokens} Token</p>
        </div>
        {!readOnly && <div className="button-row">
          <Button type="button" variant="secondary" size="xs" aria-label={"编辑价格 " + rateName(row)} {...action({ kind: "rate", initial: row })}>编辑</Button>
          <Button type="button" variant="icon" data-tip="移除" aria-label={"移除价格 " + rateName(row)} {...action({ kind: "removeRate", initial: row })}><Icon name="trash" size={14} /></Button>
        </div>}
      </div>)}
    </section>
    {showModelSelection && <section aria-label="成员选模">
      <div className="budget-heading">
        <h3>按预算选模</h3>
        {!readOnly && <Button type="button" variant="secondary" size="xs" {...action({ kind: "models" })}>设置选模策略</Button>}
      </div>
      <p className="muted">{report.selections?.length ? "已设置 " + report.selections.length + " 项策略。" : "默认沿用成员的固定模型。"}</p>
    </section>}
    <Disclosure variant="plain" className="budget-help" label="计费与预算说明">
      <p className="muted">按本机日历统计启用预算后的成员执行，辅助调用除外。预留金额由模型价格和预计用量计算，实际费用可能超过预算。</p>
      <p className="muted">启用预算后，按量付费的候选模型需要先设置价格；选模策略可按质量顺序或预计费用自动挑选模型。</p>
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
      ? section.current.querySelector<HTMLButtonElement>('section[aria-label="当前预算"] button')
      : restore.current === "rate"
        ? section.current.querySelector<HTMLButtonElement>('section[aria-label="模型价格"] button')
        : null;
    (target ?? fallback ?? section.current.querySelector<HTMLButtonElement>("button"))?.focus();
    restore.current = null;
  }, [editor]);
  function close() {
    restore.current = editor ? actionKey(editor.edit) : null;
    setEditor(undefined);
  }
  return <section className="budgets" aria-label="预算管理" ref={section}>
    {editor && !context.readOnly ? <Editor {...editor} context={context} onClose={close}
      onSave={text => { close(); setMessage(text); setRefresh(n => n + 1); }} /> :
      <Data {...report} label="预算" skeleton="rows">
        {message && <p role="status">{message}</p>}
        {data && <BudgetList report={data} readOnly={context.readOnly || report.loading}
          onEdit={edit => { setEditor({ edit, report: data }); setMessage(""); }} />}
      </Data>}
  </section>;
}
