import { lazy, Suspense, useState } from "react";
import type { ChangeAttribution, FileChange, RunChanges } from "../../api/types";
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

type Origin = ChangeAttribution | "worktree";
export const originLabels = { confirmed: "成员写入", observed: "仅观察到", worktree: "工作树" };

export function fileOrigin(run: RunChanges, file: FileChange): Origin {
  if (file.attribution) return file.attribution;
  if (run.attribution) return run.attribution;
  if (run.source === "workspace") return "confirmed";
  return run.source === "native" ? "observed" : "worktree";
}

function changeSource(run: RunChanges, origin?: Origin) {
  if (run.source !== "worktree") {
    const label = origin === "observed" ? "运行期间观察到" : origin && originLabels[origin];
    return ["原目录", label, statuses[run.run_state]].filter(Boolean).join(" · ");
  }
  let direct = "工作树未合入";
  if (run.application === "applied") direct = run.branch ? "工作树已合入 " + run.branch : "工作树已合入";
  if (run.application === "confirmed") direct = "工作树合入待核对";
  if (!run.continuation) return direct;
  const { application, branch } = run.continuation;
  const current = run.application === "applied" || run.application === "confirmed" ? "本轮" + direct : "本轮未直接合入";
  return current + " · " + (application === "applied" ? "续办工作树已合入 " + branch : "续办工作树合入待核对");
}

export function changeOverview(run: RunChanges) {
  const groups = new Map<Origin, FileChange[]>();
  for (const file of run.files) {
    const origin = fileOrigin(run, file);
    const group = groups.get(origin);
    if (group) group.push(file);
    else groups.set(origin, [file]);
  }
  const mixed = groups.size > 1;
  const [first] = groups.keys();
  const source = changeSource(run, mixed ? undefined : first);
  const counts = mixed ? Array.from(groups, ([origin, files]) => <span className="change-group" key={origin}>
    {originLabels[origin]} {files.length} 个 <LineCounts files={files} />
  </span>) : <LineCounts files={run.files} />;
  return { source, counts };
}

export function ChangeSummary({ run, onLocate }: ChangeProps) {
  const [open, setOpen] = useState(false);
  if (!run.files.length) return null;
  const { counts, source } = changeOverview(run);
  return <>
    <button type="button" className="change-summary" aria-haspopup="dialog" onClick={() => setOpen(true)}>
      <Icon name="file" size={16} />
      <span>{run.files.length} 个文件有变更</span>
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
