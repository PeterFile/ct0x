import { t } from "../../i18n/remote";
import { useMemo } from "react";
import { Decoration, Diff, Hunk, parseDiff, type FileData } from "react-diff-view";
import type { WorktreeDiffPage } from "../../api/types";
import { EmptyState } from "../../ui/EmptyState";
import "react-diff-view/style/index.css";

export const changeLabels = {
  get add() { return t("新增"); },
  get delete() { return t("删除"); },
  get modify() { return t("修改"); },
  get rename() { return t("重命名"); },
  get copy() { return t("复制"); },
};
export const changeTones = { add: "success", delete: "danger", modify: "brand", rename: "warning", copy: "brand" } as const;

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
  if (data.patch && !parsed) return <pre className="worktree-review-patch">{data.patch}</pre>;
  if (!parsed?.hunks.length) return <EmptyState compact announce={false} variant="no-results" title={t("此文件没有可显示的文本差异。")} />;
  return <Diff viewType="unified" diffType={parsed.type} hunks={parsed.hunks}>
    {hunks => hunks.flatMap(hunk => [
      <Decoration key={`range:${hunk.content}`} contentClassName="worktree-review-range">
        <span>{t("原行 {0} 新行 {1}", hunk.oldStart || "—", hunk.newStart || "—")}</span>
      </Decoration>,
      <Hunk key={hunk.content} hunk={hunk} />,
    ])}
  </Diff>;
}
