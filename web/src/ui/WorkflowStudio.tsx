import { t } from "../i18n/ui";
import { useId, useLayoutEffect, useMemo, useRef, useState, type ReactNode } from "react";
import { Check, Circle, CircleAlert, CircleCheck, CircleStop, LoaderCircle, Play, Workflow } from "lucide-react";
import { Disclosure } from "./Accordion";
import { Badge } from "./Badge";
import { Button } from "./Button";
import { Progress } from "./Progress";
import { useReduce } from "./useReduce";
import "./workflow-studio.css";

export type WorkflowState = "queued" | "running" | "done" | "skipped" | "failed";

export type WorkflowNode = {
  id: string;
  title: string;
  subtitle?: ReactNode;
  icon?: ReactNode;
  state?: WorkflowState;
  inputs?: readonly { from: string; label?: string; active?: boolean }[];
  offset?: { x: number; y: number };
  label?: string;
  description?: string;
};

export type WorkflowStep = {
  id: string;
  title: string;
  detail?: ReactNode;
  icon?: ReactNode;
  mono?: boolean;
  duration?: string;
  state: WorkflowState;
};

export type WorkflowRun = {
  title: string;
  subtitle?: string;
  icon?: ReactNode;
  state: WorkflowState;
  status: string;
  summary?: string;
  description?: string;
  value: number;
  valueText: string;
  steps: readonly WorkflowStep[];
  time?: string;
  onRun?: () => void;
  runLabel?: string;
  onStop?: () => void;
  stopLabel?: string;
};

export type WorkflowStudioProps = {
  "aria-label": string;
  title?: string;
  subtitle?: string;
  icon?: ReactNode;
  badge?: string;
  arrows?: boolean;
  layers: readonly (readonly WorkflowNode[])[];
  selected?: string;
  onSelect?: (id: string) => void;
  disabled?: boolean;
  run?: WorkflowRun;
  className?: string;
};

function layout(layers: WorkflowStudioProps["layers"], arrows: boolean, available: number) {
  const across = Math.max(1, ...layers.map(layer => layer.length));
  const compact = arrows && layers.length === 2 && available > 0 && available < 444;
  const inset = compact ? 10 : 16;
  const gap = compact ? 28 : 48;
  const width = compact ? Math.max(92, Math.min(182, (available - 2 * inset - gap) / 2)) : 182;
  const height = arrows ? 78 : 62;
  const weights = layers.map((layer, i) => i === 0 ? 0 : layer.some(node => node.inputs?.some(link => link.label)) ? 1.38 : 1);
  const total = weights.reduce<number>((sum, weight) => sum + weight, 0);
  const canvasWidth = Math.max(available, width + 2 * inset + total * (width + gap));
  const spacing = height + 18;
  let canvasHeight = Math.max(2, across) * spacing + 14;
  const positions = new Map<string, { x: number; y: number; level: number; node: WorkflowNode }>();
  let distance = 0;
  layers.forEach((layer, level) => {
    distance += weights[level];
    const row = Math.min(144, across * spacing / layer.length);
    layer.forEach((node, i) => {
      const x = inset + (canvasWidth - width - 2 * inset) * (total ? distance / total : 0.5);
      const y = (canvasHeight - height) / 2 + (i - (layer.length - 1) / 2) * row;
      positions.set(node.id, { node, level, x: x + (node.offset?.x ?? 0), y: y + (node.offset?.y ?? 0) });
    });
  });

  const edges = [];
  for (const { node, x, y, level } of positions.values()) {
    const incoming = (node.inputs ?? []).flatMap(input => {
      const parent = positions.get(input.from);
      return parent ? [{ input, parent }] : [];
    }).sort((a, b) => a.parent.y - b.parent.y);
    for (const [i, { input, parent }] of incoming.entries()) {
      const skip = parent.level + 1 !== level;
      const startX = parent.x + width;
      const startY = parent.y + height / 2;
      const endX = x - (arrows ? 3 : 0);
      const endY = arrows ? y + 8 + (height - 16) * (i + 1) / (incoming.length + 1) : y + height / 2;
      const midX = (startX + endX) / 2;
      const midY = (startY + endY) / 2;
      let path = `M${startX} ${startY}`;
      if (skip) {
        canvasHeight += 12;
        path += ` H${startX + 12} V${canvasHeight - 6} H${endX - 12} V${endY} H${endX}`;
      } else {
        path += ` C${midX} ${startY} ${midX} ${endY} ${endX} ${endY}`;
      }
      const skipped = node.state === "skipped" || parent.node.state === "skipped";
      edges.push({ ...input, key: JSON.stringify([input.from, node.id]), skipped, path, x: midX, y: midY });
    }
  }
  return { positions, edges, width, height, canvasWidth, canvasHeight, compact };
}

function WorkflowGraph({ "aria-label": label, layers, arrows = false, selected, onSelect, disabled }: WorkflowStudioProps) {
  const marker = useId();
  const view = useRef<HTMLDivElement>(null);
  const current = useRef<HTMLButtonElement>(null);
  const [available, setAvailable] = useState(0);
  const { positions, edges, width, height, canvasWidth, canvasHeight, compact } =
    useMemo(() => layout(layers, arrows, available), [layers, arrows, available]);
  useLayoutEffect(() => {
    const el = view.current;
    if (!el || typeof ResizeObserver === "undefined") return;
    setAvailable(el.clientWidth);
    const observer = new ResizeObserver(([entry]) => setAvailable(entry.contentRect.width));
    observer.observe(el);
    return () => observer.disconnect();
  }, []);
  useLayoutEffect(() => {
    current.current?.scrollIntoView?.({ block: "nearest", inline: "nearest" });
  }, [selected, canvasWidth, canvasHeight]);

  return <>
    <div ref={view} className="ui-workflow-graph" data-compact={compact || undefined}
      data-arrows={arrows || undefined} role="group" aria-label={label}>
      <div className="ui-workflow-canvas" style={{ width: canvasWidth, height: canvasHeight }}>
        <svg aria-hidden="true" width={canvasWidth} height={canvasHeight}>
          <defs>
            <pattern id={marker + "-dots"} width="16" height="16" patternUnits="userSpaceOnUse">
              <circle cx="8" cy="8" r="1" fill="var(--border-soft)" />
            </pattern>
            <marker id={marker} markerWidth="6" markerHeight="6" refX="5" refY="3" orient="auto">
              <path d="M0 0L6 3L0 6Z" fill="var(--fg-muted)" />
            </marker>
          </defs>
          <rect width="100%" height="100%" fill={`url(#${marker}-dots)`} />
          {edges.map(edge => <path key={edge.key} d={edge.path} data-active={edge.active || undefined} data-skipped={edge.skipped || undefined}
            markerEnd={arrows ? `url(#${marker})` : undefined} />)}
        </svg>
        {edges.map(edge => edge.label && <span key={edge.key} className="ui-workflow-label" data-active={edge.active || undefined} data-skipped={edge.skipped || undefined}
          style={{ left: edge.x, top: edge.y }}>{edge.label}</span>)}
        {[...positions.values()].map(({ node, x, y }) => {
          const active = node.id === selected;
          const props = {
            className: "ui-workflow-node", "data-state": node.state, "data-selected": active || undefined,
            style: { left: x, top: y, width, height }, title: node.title,
          };
          const body = <>
            {!compact && node.icon && <b aria-hidden="true">{node.icon}
              {node.state === "done" && <Check size={18} />}
              {node.state === "running" && <LoaderCircle size={16} className="ui-workflow-spinner" />}
            </b>}
            <span>{node.title}</span>
            {node.subtitle && <small>{node.subtitle}</small>}
          </>;
          return onSelect ? <button {...props} key={node.id} type="button" ref={active ? current : null}
            aria-label={node.label ?? node.title} aria-description={node.description}
            disabled={disabled} aria-pressed={active} onClick={() => onSelect(node.id)}>{body}</button>
            : <div {...props} key={node.id}>{body}</div>;
        })}
      </div>
    </div>
    {available > 0 && canvasWidth > available + 1 && <small>{t("横向滚动查看完整流程")}</small>}
  </>;
}

const marks = { queued: Circle, running: LoaderCircle, done: CircleCheck, failed: CircleAlert, skipped: CircleStop };
const tones = { queued: "neutral", running: "neutral", done: "success", failed: "danger", skipped: "neutral" } as const;

function RunDetails({ run, disabled }: { run: WorkflowRun; disabled?: boolean }) {
  const [expanded, setExpanded] = useState(true);
  return <Disclosure className="ui-workflow-history" open={expanded} onOpenChange={setExpanded}
    label={<>
      {run.icon && <span className="ui-workflow-icon" aria-hidden="true">{run.icon}</span>}
      <span>{run.subtitle && <small>{run.subtitle}</small>}<strong>{run.title}</strong></span>
    </>}>
    <div className="ui-workflow-progress">
      <Badge className="ui-workflow-badge" tone={tones[run.state]} dot icon={run.state === "running" ? <LoaderCircle className="ui-workflow-spinner" /> : undefined}>{run.status}</Badge>
      <Progress aria-label={run.title} value={run.value} valueText={run.valueText} size="sm" showValue={false} />
      <span>{run.valueText}</span>
    </div>
    <ol className="ui-workflow-steps">
      {run.steps.map(step => {
        const Mark = marks[step.state];
        return <li key={step.id} data-state={step.state} aria-current={step.state === "running" ? "step" : undefined}>
          <Mark size={20} className={step.state === "running" ? "ui-workflow-spinner" : undefined} aria-hidden="true" />
          {step.icon && <span aria-hidden="true">{step.icon}</span>}
          <div>{step.title}{step.detail && <small data-mono={step.mono || undefined}>{step.detail}</small>}</div>
          {step.duration && <span>{step.duration}</span>}
        </li>;
      })}
    </ol>
    {(run.time || run.onStop) && <div className="ui-workflow-foot">
      <span>{run.time}</span>
      {run.state === "running" && run.onStop && <Button variant="secondary" disabled={disabled} leadingIcon={<CircleStop />} onClick={run.onStop}>
        {run.stopLabel ?? t("停止")}
      </Button>}
    </div>}
  </Disclosure>;
}

export function WorkflowStudio(props: WorkflowStudioProps) {
  const { title, icon, subtitle, badge, run, disabled, className = "" } = props;
  const reduce = useReduce();
  const busy = run?.state === "running";
  return <div className={`ui-kit ui-workflow ${className}`} data-reduce={reduce || undefined}>
    <div className="ui-workflow-board">
      {title && <div className="ui-workflow-heading">
        <span className="ui-workflow-icon" aria-hidden="true">{icon ?? <Workflow size={19} />}</span>
        <div><strong>{title}</strong>{subtitle && <small>{subtitle}</small>}</div>
        {badge && <Badge className="ui-workflow-badge" dot tone="success">{badge}</Badge>}
      </div>}
      <WorkflowGraph {...props} />
      {run && (run.summary || run.onRun) && <div className="ui-workflow-summary">
        <div role="status">
          {busy ? <LoaderCircle className="ui-workflow-spinner" size={20} /> : run.state === "done" ? <Check size={20} /> : <Play size={20} />}
          <strong>{run.summary}</strong>
          {run.description && <small>{run.description}</small>}
        </div>
        {run.onRun && <Button disabled={disabled} aria-disabled={busy || disabled} onClick={busy ? undefined : run.onRun}
          leadingIcon={busy ? <LoaderCircle className="ui-workflow-spinner" /> : <Play />}>
          {run.runLabel ?? (busy ? t("运行中") : run.state === "queued" ? t("运行") : t("再次运行"))}
        </Button>}
      </div>}
    </div>
    {run && <RunDetails run={run} disabled={disabled} />}
  </div>;
}
