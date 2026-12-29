import { t } from "../../i18n/remote";
import type { AgentRun, Page, RunChanges } from "../../api/types";
import { AlertBanner } from "../../ui/Alert";
import { projectPath, query, useRead, type PanelContext } from "../operations/shared";
import { ChangeSummary } from "./ChangeSummary";

export type RunFiles = { record?: RunChanges; error?: string };

export function useRunFiles(context: PanelContext, run?: AgentRun): RunFiles {
  const path = run?.has_changes && run.project_id && run.channel_id ?
    query(projectPath(run) + "/changes", { channel_id: run.channel_id, run_id: run.id }) : undefined;
  const { data, error } = useRead<Page<RunChanges>>(context, path, true);
  const record = data?.items?.find(item => run && sameRun(item, run));
  return { record, error };
}

function sameRun(item: RunChanges, run: AgentRun) {
  return item.run_id === run.id && item.project_id === run.project_id && item.channel_id === run.channel_id &&
    item.member_id === run.member_id && item.task_id === (run.task_id ?? "") && item.attempt_id === (run.attempt?.id ?? "");
}

export function RunFiles({ run, files }: { run: AgentRun; files: RunFiles }) {
  if (!run.has_changes) return null;
  if (files.error) return <AlertBanner size="sm" variant="danger" title={t("无法读取本轮变更。{0}", files.error)} />;
  return files.record && sameRun(files.record, run) ? <ChangeSummary run={files.record} /> : null;
}
