import { t } from "../../i18n/remote";
import { useDialogEntry } from "../../ui/Dialog";
import { deferredDialog } from "../../ui/deferredView";
import type { FileChange, RunChanges, WorktreeChange } from "../../api/types";
import { Icon } from "../../Icon";
import { statuses } from "../chat/liveStatus";
import { useChangeVisibility, type ChangePlacement } from "./ChangeVisibility";
import "./changes.css";

const ChangesDialog = deferredDialog(() => t("变更"), () => import("./ChangesDialog"));

export type ChangeProps = { run: RunChanges; onLocate?: (messageId: string) => void };

export function knownLines(file: FileChange) {
  return !file.binary && !(file.partial && !file.additions && !file.deletions) &&
    Number.isSafeInteger(file.additions) && file.additions >= 0 &&
    Number.isSafeInteger(file.deletions) && file.deletions >= 0;
}

export function LineCounts({ files }: { files: FileChange[] }) {
  let added = 0;
  let deleted = 0;
  let known = false;
  let unknown = false;
  for (const file of files) {
    if (file.binary) continue;
    if (!knownLines(file)) {
      unknown = true;
      continue;
    }
    known = true;
    added += file.additions;
    deleted += file.deletions;
  }
  if (!known) return unknown ? <small>{t("行数未知")}</small> : null;
  return <>
    <span className="change-counts">
      {unknown && <span>{t("已知")}</span>}<span>+{added}</span><span>−{deleted}</span>
    </span>
    {unknown && <small>{t("部分行数未知")}</small>}
  </>;
}

function destination(application: RunChanges["application"], branch?: string) {
  if (application === "applied") return branch ? t("工作树已合入 {0}", branch) : t("工作树已合入");
  if (application === "confirmed") return branch ? t("工作树合入待核对 目标 {0}", branch) : t("工作树合入待核对");
  return t("工作树未合入");
}

export function worktreeSource(run: WorktreeChange) {
  const direct = destination(run.application, run.branch);
  if (!run.continuation) return direct;
  const { application, branch } = run.continuation;
  const current = run.application === "applied" || run.application === "confirmed" ? t("本轮{0}", direct) : t("本轮未直接合入");
  return t("{0} 续办{1}", current, destination(application, branch));
}

export function changeOverview(run: RunChanges) {
  const changed = run.files.filter(file => file.attribution !== "conflict");
  const conflicts = run.files.length - changed.length;
  const label = [
    conflicts && t("{0} 个文件有冲突", conflicts),
    changed.length && t("{0} 个文件有变更", changed.length),
  ].filter(Boolean).join(" ");
  const source: string[] = [];
  if (conflicts) {
    source.push(changed.length ? t("冲突文件未写入原目录") : t("未写入原目录"));
    if (changed.some(file => file.attribution !== "isolated")) source.push(t("部分文件归属不确定"));
  }
  if (run.source === "worktree") {
    const trees = new Set(run.files.map(file => file.tree_id).filter(Boolean));
    source.push(trees.size ? t("{0} 个仓库，合入情况见各文件", trees.size) : worktreeSource(run));
  }
  else if (!conflicts) source.push(t("原目录"));
  if (!conflicts) {
    const attributed = run.attribution === "isolated" && changed.every(file => file.attribution === "isolated");
    source.push(attributed ? t("{0}的改动", run.member_name || run.member_id) : t("运行期间观察到，归属不确定"));
  }
  if (run.source === "native") source.push(statuses[run.run_state]);
  return { label, source: source.filter(Boolean).join(" "), counts: <LineCounts files={changed} /> };
}

export function ChangeSummary({ run, onLocate, placement }: ChangeProps & { placement?: ChangePlacement }) {
  const [open, setOpen, key] = useDialogEntry<true>();
  const { ref, compact } = useChangeVisibility(run, placement);
  if (!run.files.length) return null;
  const { counts, source, label } = changeOverview(run);
  return <>
    <button type="button" ref={ref} className="change-summary" data-compact={compact || undefined}
      aria-haspopup="dialog" onClick={() => setOpen(true)}>
      <span className="change-content">
        <span className="change-total"><Icon name="file" size={16} />{label}</span>
        {counts}
        {run.partial && <small>{t("记录不完整")}</small>}
        <span className="change-source">{source}</span>
      </span>
      <Icon name="expand" size={14} />
    </button>
    {open && <ChangesDialog key={key} trigger={ref} run={run} onLocate={onLocate} onClose={() => setOpen(undefined)} />}
  </>;
}
