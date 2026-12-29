import { t } from "../../i18n/tasks";
import { useLocale } from "../../i18n";
import { useMemo } from "react";
import { Icon } from "../../Icon";
import type { TaskGraphNode } from "../../api/types";
import { WorkflowStudio, type WorkflowNode, type WorkflowState } from "../../ui/WorkflowStudio";
import { StatusMark } from "./StatusMark";
import { taskStatusLabel, taskStatusState } from "./task-status";

export function indexTasks(nodes: TaskGraphNode[]) {
  const tasks = new Map(nodes.map(node => [node.id, node]));
  const children = new Map<string, string[]>();
  for (const node of nodes) {
    for (const parent of node.depends_on) {
      const targets = children.get(parent) ?? [];
      targets.push(node.id);
      children.set(parent, targets);
    }
  }
  return { tasks, children };
}

type Graph = ReturnType<typeof indexTasks>;

export function downstream(graph: Graph, id: string) {
  const ids = new Set([id]);
  for (const task of ids) {
    for (const child of graph.children.get(task) ?? []) ids.add(child);
  }
  return ids;
}

function taskLayers({ tasks, children }: Graph, selected: string) {
  const visible = new Set([selected]);
  for (const id of visible) {
    for (const parent of tasks.get(id)?.depends_on ?? []) visible.add(parent);
    for (const child of children.get(id) ?? []) visible.add(child);
  }

  const remaining = new Map<string, number>();
  const first: TaskGraphNode[] = [];
  for (const node of tasks.values()) {
    if (!visible.has(node.id)) continue;
    remaining.set(node.id, node.depends_on.length);
    if (!node.depends_on.length) first.push(node);
  }
  const layers: TaskGraphNode[][] = [];
  for (let layer = first; layer.length;) {
    layers.push(layer);
    const next: TaskGraphNode[] = [];
    for (const task of layer) {
      for (const id of children.get(task.id) ?? []) {
        const count = remaining.get(id)! - 1;
        remaining.set(id, count);
        if (count === 0) next.push(tasks.get(id)!);
      }
    }
    layer = next;
  }

  return layers;
}

function progressState(node: TaskGraphNode): WorkflowState {
  switch (taskStatusState(node)) {
    case "completed": return "done";
    case "running": return "running";
    case "failed":
    case "dependency_failed":
    case "stopped":
    case "blocked": return "failed";
    default: return "queued";
  }
}

export function TaskDependencyMap({ graph, selected, onSelect, disabled }: {
  graph: Graph; selected: string; onSelect: (id: string) => void; disabled: boolean;
}) {
  const locale = useLocale();
  const layers = useMemo(() => taskLayers(graph, selected).map(layer => layer.map((node): WorkflowNode => {
    const parents = node.depends_on.map(id => graph.tasks.get(id)?.title).join(t("、"));
    const state = progressState(node);
    return {
      id: node.id, title: node.title, subtitle: taskStatusLabel(node), state,
      icon: state === "running" || state === "done" ? <Icon name="tasks" size={18} /> : <StatusMark state={taskStatusState(node)} />,
      label: t("选择任务 {0}", node.title),
      description: parents ? t("{0}，前置任务为{1}", taskStatusLabel(node), parents) : t("{0}，没有前置任务", taskStatusLabel(node)),
      inputs: node.depends_on.map(from => ({ from, active: from === selected || node.id === selected })),
    };
  })), [graph, selected, locale]);
  const current = graph.tasks.get(selected);
  if (!current) return null;
  const steps = current.depends_on.flatMap(id => {
    const parent = graph.tasks.get(id);
    return parent ? [{ id, title: parent.title, detail: taskStatusLabel(parent), state: progressState(parent) }] : [];
  });
  const done = steps.filter(step => step.state === "done").length;
  const total = current.depends_on.length;
  return <WorkflowStudio className="dependency-map" aria-label={t("任务关系，箭头从前置任务指向下游任务")}
    title={current.title} subtitle={taskStatusLabel(current)} arrows layers={layers}
    selected={selected} onSelect={onSelect} disabled={disabled}
    run={total ? {
      title: t("前置任务进度"), state: done === total ? "done" : "queued",
      status: done === total ? t("全部完成") : t("未全部完成"),
      value: done / total * 100, valueText: t("已完成 {0} / {1}", done, total), steps,
    } : undefined} />;
}
