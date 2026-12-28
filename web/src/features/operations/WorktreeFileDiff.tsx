import { useLayoutEffect, useRef, useState } from "react";
import { query } from "../../api/client";
import type { WorktreeDiffFile, WorktreeDiffPage } from "../../api/types";
import { Patch } from "../changes/Patch";
import { AlertBanner } from "../../ui/Alert";
import { Button } from "../../ui/Button";
import { useRead, type PanelContext } from "./shared";

type Props = {
  path?: string;
  file?: Pick<WorktreeDiffFile, "path" | "old_path">;
  context: PanelContext;
  conflict?: boolean;
};

export function useWorktreeFileDiff({ path, file, context, conflict }: Props) {
  const [position, setPosition] = useState({ path, cursors: [""] });
  const cursors = position.path === path ? position.cursors : [""];
  const cursor = cursors.at(-1);
  const { data, error, retry, loading } = useRead<WorktreeDiffPage>(context, path && query(path, { cursor }), true);
  const next = data?.next_cursor;
  const forward = next && !cursors.includes(next);
  const region = useRef<HTMLDivElement>(null);
  const scroll = useRef({ top: 0, left: 0 });
  const label = conflict ? "冲突差异" : "文件差异";

  useLayoutEffect(() => {
    if (position.path !== path) {
      scroll.current = { top: 0, left: 0 };
      setPosition({ path, cursors: [""] });
    }
    if (data && region.current) {
      region.current.scrollTop = scroll.current.top;
      region.current.scrollLeft = scroll.current.left;
    }
  }, [path, data, position.path]);

  function navigate(history: string[]) {
    scroll.current = { top: 0, left: 0 };
    setPosition({ path, cursors: history });
    region.current?.focus({ preventScroll: true });
  }

  const content = file && <div key={path} className="worktree-review-diff" role="region" aria-label={label} tabIndex={0} ref={region}
    onScroll={event => {
      if (data) scroll.current = { top: event.currentTarget.scrollTop, left: event.currentTarget.scrollLeft };
    }}>
    <div className="worktree-file-heading">
      <h3>{conflict && <span>冲突差异 · </span>}{file.path}</h3>
      {file.old_path && <p>原文件 <code>{file.old_path}</code></p>}
    </div>
    {error && <AlertBanner size="sm" variant="danger" className="worktree-review-pages"
      title={label + "读取失败：" + error} action={{ label: "重试读取" + label, onClick: retry }} />}
    {!data && !error && <p role="status">正在读取{label}…</p>}
    {data?.partial && <p className="muted">仅显示本段补丁原文。</p>}
    {data && <Patch data={data} />}
    {(cursors.length > 1 || forward) && <div className="worktree-review-pages button-row">
      {cursors.length > 1 && <Button variant="secondary" size="sm" type="button" onClick={() => navigate(cursors.slice(0, -1))}>上一段差异</Button>}
      {forward && <>
        <span className="muted">此文件还有差异</span>
        <Button variant="secondary" size="sm" type="button" onClick={() => navigate([...cursors, next])}>下一段差异</Button>
      </>}
    </div>}
  </div>;
  return { content, ready: !!data && typeof data.patch === "string" && !error && !loading };
}
