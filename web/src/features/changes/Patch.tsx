import { useMemo } from "react";
import { Decoration, Diff, Hunk, parseDiff, type FileData } from "react-diff-view";
import type { WorktreeDiffPage } from "../../api/types";
import "react-diff-view/style/index.css";

export const changeLabels = { add: "新增", delete: "删除", modify: "修改", rename: "重命名", copy: "复制" };

function readDiff(patch: string): FileData | undefined {
  try {
    const files = parseDiff(patch);
    return files.length === 1 ? files[0] : undefined;
  } catch {
    return undefined;
  }
}

export function Patch({ data }: { data: WorktreeDiffPage }) {
  const parsed = useMemo(() => data.patch && !data.partial ? readDiff(data.patch) : undefined, [data]);
  return <>
    {data.patch && (data.partial || !parsed) && <pre className="worktree-review-patch">{data.patch}</pre>}
    {(!data.patch || (parsed && !parsed.hunks.length)) && <p className="muted">此文件没有可显示的文本差异。</p>}
    {!!parsed?.hunks.length && <Diff viewType="unified" diffType={parsed.type} hunks={parsed.hunks}>
      {hunks => hunks.flatMap(hunk => [
        <Decoration key={`range:${hunk.content}`} contentClassName="worktree-review-range">
          <span>原行 {hunk.oldStart || "—"} · 新行 {hunk.newStart || "—"}</span>
        </Decoration>,
        <Hunk key={hunk.content} hunk={hunk} />,
      ])}
    </Diff>}
  </>;
}
