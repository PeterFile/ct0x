import { useId, useLayoutEffect, useMemo, useRef } from "react";
import type { TaskGraphNode } from "../../api/types";
import { StatusMark } from "./StatusMark";
import { taskStatusLabel, taskStatusState } from "./task-status";

const width = 136;
const height = 78;
const column = width + 16;
const row = height + 42;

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

function layout({ tasks, children }: Graph, selected: string) {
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
  let columns = 0;
  for (let layer = first; layer.length;) {
    layers.push(layer);
    columns = Math.max(columns, layer.length);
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

  const positions = new Map<string, { x: number; y: number; node: TaskGraphNode }>();
  layers.forEach((layer, level) => layer.forEach((node, i) => {
    positions.set(node.id, { node, x: (columns - layer.length) * column / 2 + i * column, y: level * row });
  }));
  const edges = [];
  let canvasWidth = columns * column - 16;
  for (const { x, y, node } of positions.values()) {
    const parents = node.depends_on.map(id => positions.get(id)!).sort((a, b) => a.x - b.x);
    for (const [i, parent] of parents.entries()) {
      const startX = parent.x + width / 2;
      const startY = parent.y + height;
      const endX = x + 12 + (width - 24) * (i + 1) / (node.depends_on.length + 1);
      const endY = y - 3;
      const skip = parent.y + row !== y;
      if (skip) canvasWidth += 12;
      const path = skip
        ? `M${startX} ${startY} V${startY + 12} H${canvasWidth - 2} V${endY - 12} H${endX} V${endY}`
        : `M${startX} ${startY} C${startX} ${startY + 22} ${endX} ${endY - 22} ${endX} ${endY}`;
      edges.push({ from: parent.node.id, to: node.id, path });
    }
  }
  return { positions, edges, canvasWidth, canvasHeight: (layers.length - 1) * row + height };
}

export function TaskDependencyMap({ graph, selected, onSelect, disabled }: {
  graph: Graph; selected: string; onSelect: (id: string) => void; disabled: boolean;
}) {
  const marker = useId();
  const current = useRef<HTMLButtonElement>(null);
  const { positions, edges, canvasWidth, canvasHeight } = useMemo(() => layout(graph, selected), [graph, selected]);
  useLayoutEffect(() => {
    current.current?.scrollIntoView?.({ block: "nearest", inline: "nearest" });
  }, [selected]);
  return <div className="dependency-map" role="group" aria-label="任务关系，箭头从前置任务指向下游任务">
    <div className="dependency-canvas" style={{ width: canvasWidth, height: canvasHeight }}>
      <svg width={canvasWidth} height={canvasHeight} aria-hidden="true">
        <defs><marker id={marker} markerWidth="6" markerHeight="6" refX="5" refY="3" orient="auto">
          <path d="M0 0L6 3L0 6Z" fill="var(--color-secondary)" />
        </marker></defs>
        {edges.map(({ from, to, path }) => <path key={JSON.stringify([from, to])} d={path}
          stroke={from === selected || to === selected ? "var(--color-link)" : "var(--color-muted)"}
          strokeWidth="1.5" fill="none" markerEnd={`url(#${marker})`} />)}
      </svg>
      {[...positions.values()].map(({ node, x, y }) => {
        const parents = node.depends_on.map(id => graph.tasks.get(id)?.title).join("、");
        return <button key={node.id} type="button" ref={node.id === selected ? current : null}
          disabled={disabled} aria-label={`选择任务 ${node.title}`} aria-pressed={node.id === selected}
          aria-description={taskStatusLabel(node) + (parents ? "，前置任务为" + parents : "，没有前置任务")}
          style={{ left: x, top: y, width, height }} onClick={() => onSelect(node.id)}>
          <span>{node.title}</span>
          <small><StatusMark state={taskStatusState(node)} />{taskStatusLabel(node)}</small>
        </button>;
      })}
    </div>
  </div>;
}
