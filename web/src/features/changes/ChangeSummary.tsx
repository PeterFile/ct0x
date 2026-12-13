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

export function changeSource(run: RunChanges) {
  if (run.source === "native" || run.attribution === "observed") {
    const state = statuses[run.run_state];
    return "原目录 · 运行期间观察到" + (state ? " · " + state : "");
  }
  if (run.source === "workspace") return "原目录 · 已写入";
  if (run.application === "applied") return run.branch ? "已合入 " + run.branch : "已合入";
  if (run.application === "confirmed") return "合入待核对";
  return "工作树未合入";
}

export function ChangeSummary({ run, onLocate }: ChangeProps) {
  const [open, setOpen] = useState(false);
  if (!run.files.length) return null;
  return <>
    <button type="button" className="change-summary" aria-haspopup="dialog" onClick={() => setOpen(true)}>
      <Icon name="file" size={16} />
      <span>{run.files.length} 个文件有变更</span>
      <LineCounts files={run.files} />
      {run.partial && <small>记录不完整</small>}
      <span className="change-source">{changeSource(run)}</span>
      <Icon name="expand" size={14} />
    </button>
    {open && <Suspense fallback={<span role="status">正在打开变更…</span>}>
      <ChangesDialog run={run} onLocate={onLocate} onClose={() => setOpen(false)} />
    </Suspense>}
  </>;
}
