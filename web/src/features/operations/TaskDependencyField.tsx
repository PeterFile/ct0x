import { t } from "../../i18n/tasks";
import { useState } from "react";
import type { TaskGraph, TaskGraphNode } from "../../api/types";
import { Disclosure } from "../../ui/Accordion";
import { EmptyState } from "../../ui/EmptyState";
import { Button } from "../../ui/Button";
import { Input } from "../../ui/Input";
import { Data } from "../../ui/ReadState";
import { useRead, type ApiRequest } from "./shared";
import { taskStatusLabel } from "./task-status";
import "./task-dependency-field.css";

type Selection = {
  selected: string[];
  onChange: (ids: string[]) => void;
  disabled?: boolean;
};

export function DependencyChoices({ nodes, selected, onChange, disabled, descendants }: Selection & {
  nodes: TaskGraphNode[];
  descendants?: Set<string>;
}) {
  const [filter, setFilter] = useState("");
  const keyword = filter.trim().toLocaleLowerCase();
  const matches = nodes.filter(task => task.title.toLocaleLowerCase().includes(keyword));
  const full = selected.length >= 32;
  const missing = selected.filter(id => !nodes.some(task => task.id === id));
  return <fieldset className="dependency-choices" aria-label={t("前置任务")} disabled={disabled}>
    {(nodes.length > 8 || filter) && <Input type="search" aria-label={t("筛选前置任务")} placeholder={t("按任务名筛选")} value={filter}
      onChange={event => setFilter(event.target.value)} onKeyDown={event => {
        if (event.nativeEvent.isComposing || event.nativeEvent.keyCode === 229) return;
        if (event.key === "Enter") event.preventDefault();
        if (event.key === "Escape" && filter) {
          event.preventDefault();
          event.stopPropagation();
          setFilter("");
        }
      }} />}
    {missing.map(id => <Button key={id} type="button" variant="link" onClick={() => onChange(selected.filter(v => v !== id))}>
      {t("移除不可用的前置任务 {0}", id)}
    </Button>)}
    {full && <p role="status">{t("最多选择 32 项前置任务。")}</p>}
    {matches.length ? <div className="dependency-options">
      {matches.map(task => {
        const checked = selected.includes(task.id);
        const reason = descendants?.has(task.id) ? t("会形成环") : !task.assignee_member_id ? t("未分派") : "";
        return <label className="ops-check" key={task.id}>
          <input type="checkbox" checked={checked} aria-label={task.title} aria-description={reason || taskStatusLabel(task)}
            disabled={!checked && (!!reason || full)} onChange={event => onChange(event.target.checked
              ? [...selected, task.id] : selected.filter(id => id !== task.id))} />
          <span>{task.title}</span>
          <small>{reason || taskStatusLabel(task)}</small>
        </label>;
      })}
    </div> : <EmptyState compact announce={false} variant={keyword ? "no-results" : "first-use"}
      title={keyword ? t("没有匹配的任务") : t("本频道暂无其他任务")} />}
  </fieldset>;
}

export function TaskDependencyField({ path, request, revision = 0, ...selection }: Selection & {
  path: string;
  request: ApiRequest;
  revision?: number;
}) {
  const count = selection.selected.length;
  const [open, setOpen] = useState(count > 0);
  const graph = useRead<TaskGraph>({ request, revision }, open ? path + "/task-graph" : undefined, "retain");
  return <Disclosure variant="plain" className="task-dependency-field" open={open} onOpenChange={setOpen}
    label={<><span>{t("前置任务")}</span><small>{count ? t("已选 {0} 项", count) : t("选填")}</small></>}>
    {open && <Data {...graph} label={t("前置任务")}>
      {graph.data && <DependencyChoices {...selection} nodes={graph.data.nodes} disabled={selection.disabled || !!graph.error} />}
    </Data>}
  </Disclosure>;
}
