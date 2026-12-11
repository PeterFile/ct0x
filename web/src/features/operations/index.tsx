import { lazy, Suspense, useState } from "react";
import type { Scope } from "../../api/types";
import { type PanelContext, useWrite } from "./shared";
import { Grants, PolicySettings } from "./policy";
import { Tasks } from "./tasks";
import { Artifacts, Experiences, Skills } from "./library";
import { Providers, Reconcile, Runs, Sessions } from "./runtime";
import "./operations.css";

const TerminalRuns = lazy(() => import("./terminal").then(module => ({ default: module.TerminalRuns })));

const sections = {
  policy: ["协作策略", PolicySettings, "channel"],
  grants: ["目录授权", Grants, "channel"],
  tasks: ["任务", Tasks, "channel"],
  artifacts: ["成果", Artifacts, "channel"],
  skills: ["技能库", Skills, "global"],
  experiences: ["项目经验", Experiences, "project"],
  runs: ["Agent 运行日志", Runs, "global"],
  providers: ["运行器状态", Providers, "global"],
  reconcile: ["执行对账", Reconcile, "global"],
  sessions: ["会话", Sessions, "channel"],
  terminal: ["终端", TerminalRuns, "channel"],
} as const;

type Props = PanelContext & { section: keyof typeof sections; onClose?: () => void; closeLabel?: string };

export default function OperationsPanel(props: Props) {
  const { section, scope } = props;
  return <OperationsView key={JSON.stringify([section, scope?.project_id, scope?.channel_id, props.focusedDecision, props.focusedTask])} {...props} />;
}

function OperationsView({ section, onClose, closeLabel, ...context }: Props) {
  const [localRevision, setLocalRevision] = useState(0);
  const write = useWrite(context.request, () => setLocalRevision(previous => previous + 1));
  const [title, View, required] = sections[section];
  const missing = required !== "global" && !hasScope(context.scope, required);
  return <div className="ops">
    <header className="ops-header">
      {context.terminalLocation ? <div><h2>{title}</h2><p className="muted">{context.terminalLocation}</p></div> : <h2>{title}</h2>}
      {onClose && <button type="button" onClick={onClose} aria-label={closeLabel ?? `关闭${title}`}>{closeLabel ?? "关闭"}</button>}
    </header>
    {section !== "artifacts" && write.feedback}
    {missing ? <p>{required === "channel" ? "请先打开频道。" : "请先打开项目。"}</p> :
      <Suspense fallback={<p role="status">正在载入…</p>}>
        <View context={{ ...context, revision: context.revision + localRevision }} write={write} />
      </Suspense>}
  </div>;
}

function hasScope(scope: Scope | undefined, required: "project" | "channel") {
  return !!scope?.project_id && (required === "project" || !!scope.channel_id);
}
