import { t } from "../i18n/ui";
import { useState, type ReactNode } from "react";
import { Check, CircleAlert, CircleMinus } from "lucide-react";
import { Disclosure } from "./Accordion";
import { Button } from "./Button";
import { Switch } from "./Switch";
import { useReduce } from "./useReduce";
import "./agent-todos.css";

type TodoLine = {
  id: string;
  title: string;
  time?: ReactNode;
};

type Step = TodoLine & { state: "pending" | "running" | "done" };

export type AgentTodo = TodoLine & {
  detail?: string;
  message?: string;
  agent?: { name: string; steps: readonly Step[] };
  action?: { label: string; onClick: () => void; disabled?: boolean };
} & (
  | { state: "dropped"; change: { kind: "dropped"; reason: string } }
  | {
    state: "pending" | "running" | "waiting" | "done";
    change?: { kind: "added"; reason: string } | { kind: "split"; group: string; reason: string };
  }
);

export type CompactTodo = TodoLine & {
  label: string;
  description: string;
  note: string;
} & (
  | { state: "done" | "pending" }
  | { icon: ReactNode; selected: boolean; onSelect: () => void }
);

const defaultLabels = () => ({
  showChanges: t("显示变更"),
  added: t("新增"),
  split: t("拆分"),
  dropped: t("移除"),
  pending: t("待开始"),
  running: t("进行中"),
  waiting: t("等待你处理"),
  done: t("已完成"),
  progress: (total: number) => t("/ {0} 项已完成", total),
  steps: (done: number, total: number) => t("{0} / {1} 步", done, total),
});

type CardProps = {
  variant?: "card";
  title: string;
  subtitle?: string;
  items: readonly AgentTodo[];
  labels?: Partial<ReturnType<typeof defaultLabels>>;
  showChanges?: boolean;
  onShowChangesChange?: (show: boolean) => void;
  expandedId?: string | null;
  onExpandedChange?: (id: string | null) => void;
};

export type AgentTodosProps = CardProps | { variant: "compact"; items: readonly CompactTodo[] };

function Marker({ state }: { state: AgentTodo["state"] }) {
  return <span className="ui-todo-marker" data-state={state} aria-hidden>
    {state === "done" && <Check size={12} />}
    {state === "waiting" && <CircleAlert size={20} />}
    {state === "dropped" && <CircleMinus size={20} />}
  </span>;
}

function TodoTitle({ item, note }: { item: AgentTodo | CompactTodo; note?: string }) {
  return <span className="ui-todo-title">
    {"icon" in item ? item.icon : <Marker state={item.state} />}
    <span>{item.title}</span>
    {note && <span className="ui-todo-note">{note}</span>}
    {item.time && <span className="ui-todo-time">{item.time}</span>}
  </span>;
}

function TodoCard({ items, title, subtitle, labels, showChanges, onShowChangesChange, expandedId, onExpandedChange }: CardProps) {
  const [show, setShow] = useState(true);
  const [expanded, setExpanded] = useState<string | null>(null);
  const changes = showChanges ?? show;
  const active = expandedId === undefined ? expanded : expandedId;
  const copy = { ...defaultLabels(), ...labels };
  const current = items.filter(item => item.state !== "dropped");
  const done = current.filter(item => item.state === "done").length;
  const state = current.some(item => item.state === "running") ? "running"
    : current.some(item => item.state === "waiting") ? "waiting"
    : current.length && done === current.length ? "done" : "pending";
  const groups = new Set<string>();
  const added = current.filter(item => item.change?.kind === "added").length;
  for (const { change } of current) if (change?.kind === "split") groups.add(change.group);
  const counts = { added, split: groups.size, dropped: items.length - current.length };

  return <>
    <div className="ui-todos-header">
      <div><h3>{title}</h3>{subtitle && <p>{subtitle}</p>}</div>
      {!!(added || counts.split || counts.dropped) && <Switch side="left" label={copy.showChanges} checked={changes}
        onCheckedChange={next => {
          if (showChanges === undefined) setShow(next);
          onShowChangesChange?.(next);
        }} />}
    </div>
    <div className="ui-todos-summary">
      <span><strong>{done}</strong> {copy.progress(current.length)}</span>
      {(["added", "split", "dropped"] as const).map(kind => counts[kind] > 0 &&
        <span key={kind} className="ui-todos-count" data-change={kind}>{counts[kind]} {copy[kind].toLocaleLowerCase()}</span>)}
    </div>
    {current.length > 0 && <div className="ui-todos-progress" role="progressbar" aria-label={title}
      aria-valuemin={0} aria-valuemax={current.length} aria-valuenow={done}>
      {current.map(item => <span key={item.id} data-state={item.state} />)}
    </div>}
    <ul className="ui-todos-list">
      {items.map((item, index) => {
        const { id, state, change, agent, action } = item;
        const open = active === id;
        const before = items[index - 1]?.change;
        const after = items[index + 1]?.change;
        const split = change?.kind === "split";
        const joined = split && before?.kind === "split" && before.group === change.group;
        const continues = split && after?.kind === "split" && after.group === change.group;
        const hidden = state === "dropped" && !changes;
        const showReason = changes && (!joined || open);
        const steps = agent && copy.steps(agent.steps.filter(step => step.state === "done").length, agent.steps.length);
        const description = [copy[state], item.message, showReason && change?.reason, agent?.name, steps,
          typeof item.time === "string" && item.time].filter(Boolean).join(t("，"));
        const head = <>
          <TodoTitle item={item} />
          {item.message && <span className="ui-todo-message">{item.message}</span>}
          {change && <span className="ui-todo-slide" aria-hidden={!showReason}>
            <span><span className="ui-todo-reason"><b>{copy[change.kind]}</b> · {change.reason}</span></span>
          </span>}
          {agent && <span className="ui-todo-agent">
            <span><b aria-hidden>{Array.from(agent.name)[0]}</b>{agent.name}</span>
            {steps}
          </span>}
        </>;
        return <li key={id} className="ui-todo-slide" aria-hidden={hidden} inert={hidden}>
          <div>
            <div className="ui-todo-entry" data-state={state} data-change={changes ? change?.kind : undefined}
              data-joined={joined || undefined} data-continues={continues || undefined}>
              {item.detail || agent?.steps.length ?
                <Disclosure variant="plain" chevron={false} open={open} label={head}
                  summaryProps={{ "aria-label": item.title, "aria-description": description }}
                  onOpenChange={next => {
                    if (expandedId === undefined) setExpanded(next ? id : null);
                    onExpandedChange?.(next ? id : null);
                  }}>
                  {item.detail && <p className="ui-todo-detail">{item.detail}</p>}
                  {!!agent?.steps.length && <ol className="ui-todo-steps">
                    {agent.steps.map(step => <li key={step.id} data-state={step.state} aria-description={copy[step.state]}>
                      <Marker state={step.state} />{step.title}{step.time && <span>{step.time}</span>}
                    </li>)}
                  </ol>}
                </Disclosure> : <div role="group" aria-label={item.title} aria-description={description}>{head}</div>}
              {action && <Button variant="ghost" size="sm" className="ui-todo-action"
                disabled={action.disabled} onClick={action.onClick}>{action.label}</Button>}
            </div>
          </div>
        </li>;
      })}
    </ul>
    <div className="ui-todos-status" role="status" data-state={state}>{copy[state]}</div>
  </>;
}

export function AgentTodos(props: AgentTodosProps) {
  const reduce = useReduce();
  if (props.variant === "compact") {
    return <ul className="ui-kit ui-todos-list ui-todos-compact">
      {props.items.map(item => {
        const label = <TodoTitle item={item} note={item.note} />;
        return <li key={item.id}>
          {"onSelect" in item ?
            <button type="button" aria-label={item.label} aria-description={item.description}
              aria-pressed={item.selected} onClick={item.onSelect}>{label}</button> :
            <div className="todo-row" role="group" tabIndex={0} aria-label={item.label}
              aria-description={item.description}>{label}</div>}
        </li>;
      })}
    </ul>;
  }
  return <section className="ui-kit ui-agent-todos" data-reduce={reduce || undefined} aria-label={props.title}>
    <TodoCard {...props} />
  </section>;
}
