import { Fragment, useMemo } from "react";
import { Decoration, Diff, Hunk, parseDiff, type FileData } from "react-diff-view";
import type { WorktreeDiffPage } from "../../api/types";
import "react-diff-view/style/index.css";

export const changeLabels = { add: "新增", delete: "删除", modify: "修改", rename: "重命名", copy: "复制" };

function readDiff(patch: string, interleaved: boolean): FileData[] | undefined {
  try {
    const files = parseDiff(patch);
    return files.length === 1 || (interleaved && files.length > 1) ? files : undefined;
  } catch {
    return undefined;
  }
}

export function Patch({ data, interleaved = false }: { data: WorktreeDiffPage; interleaved?: boolean }) {
  const parsed = useMemo(() => data.patch && !data.partial ? readDiff(data.patch, interleaved) : undefined, [data, interleaved]);
  if (data.patch && !parsed) return <pre className="worktree-review-patch">{data.patch}</pre>;
  if (!parsed) return <p className="muted">此文件没有可显示的文本差异。</p>;
  return parsed.map((part, index) => <Fragment key={index}>
    {parsed.length > 1 && <h4>第 {index + 1} 段写入</h4>}
    {part.hunks.length ? <Diff viewType="unified" diffType={part.type} hunks={part.hunks}>
      {hunks => hunks.flatMap(hunk => [
        <Decoration key={`range:${hunk.content}`} contentClassName="worktree-review-range">
          <span>原行 {hunk.oldStart || "—"} · 新行 {hunk.newStart || "—"}</span>
        </Decoration>,
        <Hunk key={hunk.content} hunk={hunk} />,
      ])}
    </Diff> : <p className="muted">没有可显示的文本差异。</p>}
  </Fragment>);
}
