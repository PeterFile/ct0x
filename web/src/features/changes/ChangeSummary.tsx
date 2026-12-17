import { lazy, Suspense, useState } from "react";
import type { FileChange, RunChanges } from "../../api/types";
import { Icon } from "../../Icon";
import { statuses } from "../chat/liveStatus";
import "./changes.css";

const ChangesDialog = lazy(() => import("./ChangesDialog"));

export type ChangeProps = { run: RunChanges; onLocate?: (messageId: string) => void };

export function LineCounts({ files }: { files: FileChange[] }) {
  let added = 0;
  let deleted = 0;
  let text = false;
  for (const file of files) {
    if (file.binary) continue;
    if (file.partial && !file.additions && !file.deletions) return <small>行数未知</small>;
    text = true;
    added += file.additions;
    deleted += file.deletions;
  }
  return text ? <span className="change-counts">
    <span>+{added}</span><span>−{deleted}</span>
  </span> : null;
}

function worktreeSource(run: RunChanges) {
  let direct = "工作树未合入";
  if (run.application === "applied") direct = run.branch ? "工作树已合入 " + run.branch : "工作树已合入";
  if (run.application === "confirmed") direct = "工作树合入待核对";
  if (!run.continuation) return direct;
  const { application, branch } = run.continuation;
  const current = run.application === "applied" || run.application === "confirmed" ? "本轮" + direct : "本轮未直接合入";
  return current + " · " + (application === "applied" ? "续办工作树已合入 " + branch : "续办工作树合入待核对");
}

export function changeOverview(run: RunChanges) {
  const changed = run.files.filter(file => file.attribution !== "conflict");
  const conflicts = run.files.length - changed.length;
  const label = [
    conflicts && conflicts + " 个文件有冲突",
    changed.length && changed.length + " 个文件有变更",
  ].filter(Boolean).join(" · ");
  const source = run.source === "native" ? [!conflicts && "原目录"] : [worktreeSource(run)];
  if (conflicts) {
    source.push(changed.length ? "冲突文件未写入原目录" : "未写入原目录");
    if (changed.some(file => file.attribution !== "isolated")) source.push("部分文件归属不确定");
  } else {
    source.push(run.attribution === "isolated" ? (run.member_name || run.member_id) + "的改动" : "运行期间观察到，归属不确定");
  }
  if (run.source === "native") source.push(statuses[run.run_state]);
  return { label, source: source.filter(Boolean).join(" · "), counts: <LineCounts files={changed} /> };
}

export function ChangeSummary({ run, onLocate }: ChangeProps) {
  const [open, setOpen] = useState(false);
  if (!run.files.length) return null;
  const { counts, source, label } = changeOverview(run);
  return <>
    <button type="button" className="change-summary" aria-haspopup="dialog" onClick={() => setOpen(true)}>
      <Icon name="file" size={16} />
      <span>{label}</span>
      {counts}
      {run.partial && <small>记录不完整</small>}
      <span className="change-source">{source}</span>
      <Icon name="expand" size={14} />
    </button>
    {open && <Suspense fallback={<span role="status">正在打开变更…</span>}>
      <ChangesDialog run={run} onLocate={onLocate} onClose={() => setOpen(false)} />
    </Suspense>}
  </>;
}
