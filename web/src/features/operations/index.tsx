import { t } from "../../i18n/ops";
import { type ReactNode, useState } from "react";
import { createPortal } from "react-dom";
import { Icon } from "../../Icon";
import { Button } from "../../ui/Button";
import { PageHeader } from "../../ui/PageHeader";
import type { Scope } from "../../api/types";
import { type PanelContext, ResourceScope, useWrite } from "./shared";
import { deferredPage } from "./deferredPage";
import { Tasks } from "./tasks";
import { ProjectChanges } from "../changes/ChangeHistory";
import { Experiences, Skills } from "./library";
import { Providers, Reconcile, Runs } from "./runtime";
import { Sessions } from "./Sessions";
import "./operations.css";

const Accounts = deferredPage("账号与额度", () => import("../accounts/Accounts"), "accounts");
const WorkspaceUsage = deferredPage("工作区用量", () => import("../usage/WorkspaceUsage"), "usage");
const TerminalRuns = deferredPage("终端", () => import("./terminal").then(module => ({ default: module.TerminalRuns })), "detail");

const sections = {
  tasks: ["任务", Tasks, "channel"],
  skills: ["技能库", Skills, "global"],
  changes: ["项目变更", ProjectChanges, "project"],
  experiences: ["项目经验", Experiences, "project"],
  usage: ["工作区用量", WorkspaceUsage, "global"],
  runs: ["Agent 运行日志", Runs, "global"],
  providers: ["服务商", Providers, "global"],
  accounts: ["账号与额度", Accounts, "global"],
  reconcile: ["核对执行结果", Reconcile, "global"],
  sessions: ["会话", Sessions, "channel"],
  terminal: ["终端", TerminalRuns, "channel"],
} as const;

type Props = PanelContext & { navigation?: ReactNode; section: keyof typeof sections; onClose?: () => void; closeLabel?: string };

export default function OperationsPanel(props: Props) {
  const { section, scope } = props;
  return <OperationsView key={JSON.stringify([section, scope?.project_id, scope?.channel_id, props.focusedTask, props.focusedDecision, props.focusedRun?.member, props.focusedRun?.id])} {...props} />;
}

function OperationsView({ navigation, section, onClose, closeLabel, ...context }: Props) {
  const [localRevision, setLocalRevision] = useState(0);
  const [feedbackSlot, setFeedbackSlot] = useState<HTMLDivElement | null>(null);
  const write = useWrite(context.request, () => setLocalRevision(previous => previous + 1));
  const [title, View, required] = sections[section];
  const missing = required !== "global" && !hasScope(context.scope, required);
  const pageName = section === "skills" && context.scope ? t("项目技能") : t(title);
  const resource = context.scope && (section === "changes" || section === "experiences" || section === "skills");
  const close = closeLabel ?? t("关闭{0}", pageName);
  const feedback = section !== "reconcile" && section !== "providers"
    ? (feedbackSlot ? createPortal(write.feedback, feedbackSlot) : write.feedback)
    : null;
  const globalView = required === "global" && !context.scope && !onClose && !navigation;
  return <div className="ops" data-section={section}>
    {globalView ? <>
      <h2 className="sr-only">{pageName}</h2>
      {feedback}
    </> : <PageHeader className="ops-header" rowClassName="ops-title"
      title={navigation ?? <>
        <Icon name={section} />
        <h2>{pageName}</h2>
        {context.terminalLocation && <span className="muted">{context.terminalLocation}</span>}
      </>}
      actions={onClose && <Button type="button" variant="icon" onClick={onClose} aria-label={close}
        aria-description={resource ? pageName : undefined}><Icon name="close" /></Button>}>
      {feedback}
    </PageHeader>}
    <div className="ops-body" tabIndex={-1}>
      {resource && context.readOnly && <p className="resource-archive" role="status">
        {context.archivedScope === "project" ? t("项目已归档，历史记录只读。") : t("频道已归档，历史记录只读。")}
      </p>}
      {!missing && section === "changes" && <ResourceScope context={context} crossChannel />}
      {missing ? <p>{required === "channel" ? t("请先打开频道。") : t("请先打开项目。")}</p> :
        <View context={{ ...context, feedbackSlot: setFeedbackSlot, revision: context.revision + localRevision }} write={write} />}
    </div>
  </div>;
}

function hasScope(scope: Scope | undefined, required: "project" | "channel") {
  return !!scope?.project_id && (required === "project" || !!scope.channel_id);
}
