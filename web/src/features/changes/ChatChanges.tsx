import { t } from "../../i18n/remote";
import { ArtifactLink } from "../artifacts/ArtifactNavigation";
import { useId, useMemo, useRef, useState } from "react";
import { HoverCard, HoverCardGroup } from "../../ui/HoverCard";
import { deferredDialog } from "../../ui/deferredView";
import { useDialogEntry } from "../../ui/Dialog";
import type { FileChange, RunChanges } from "../../api/types";
import { Icon } from "../../Icon";
import { Badge } from "../../ui/Badge";
import { ChangeSummary, knownLines } from "./ChangeSummary";
import { DiffStat, SignedCounts } from "./DiffStat";
import "./changes.css";

const ChangesDialog = deferredDialog(() => t("变更"), () => import("./ChangesDialog"));

export type ChatChangesProps = {
  run: RunChanges;
  onLocate?: (messageId: string) => void;
  onSelectFile?: (run: RunChanges, file: FileChange) => void;
};

function summarizeRun(files: FileChange[]) {
  let additions = 0;
  let deletions = 0;
  let known = false;
  let unknown = false;
  for (const file of files) {
    if (file.binary) continue;
    if (!knownLines(file)) {
      unknown = true;
      continue;
    }
    known = true;
    additions += file.additions;
    deletions += file.deletions;
  }
  return { additions, deletions, known, unknown };
}

export function ChatChanges({ run, onLocate, onSelectFile }: ChatChangesProps) {
  const [expanded, setExpanded] = useState(false);
  const [dialogFile, setDialogFile, dialogKey] = useDialogEntry<string>();
  const triggerRef = useRef<HTMLButtonElement>(null);
  const listId = useId();
  const totals = useMemo(() => summarizeRun(run.files), [run.files]);

  if (!run.files.length) return null;

  function openFile(file: FileChange, button: HTMLButtonElement) {
    if (onSelectFile && !file.tree_id) {
      onSelectFile(run, file);
      return;
    }
    triggerRef.current = button;
    setDialogFile(file.key);
  }

  return <>
    <section className="chat-changes" data-expanded={expanded || undefined} aria-label={t("变更文件，共 {0} 个", run.files.length)}>
      <button
        type="button"
        className="chat-changes-toggle"
        aria-expanded={expanded}
        aria-controls={listId}
        onClick={() => setExpanded(open => !open)}
      >
        <span className="chat-changes-heading">
          <Icon name="fileCode" size={16} className="chat-changes-icon" />
          <span className="chat-changes-title">{t("变更文件")}</span>
          <span className="chat-changes-count">{run.files.length}</span>
          {run.partial && <Badge size="sm" tone="warning">{t("部分记录")}</Badge>}
        </span>
        <span className="chat-changes-summary">
          {!expanded && (totals.known ? <SignedCounts additions={totals.additions} deletions={totals.deletions} /> :
            totals.unknown ? <Badge size="sm">{t("行数未知")}</Badge> : null)}
          <Icon name="down" size={14} className="chat-changes-chevron" />
        </span>
      </button>
      <div id={listId} className="chat-changes-drawer" aria-hidden={!expanded}>
        <div className="chat-changes-drawer-inner">
          {expanded && <ChangeSummary run={run} onLocate={onLocate} placement="chat" />}
          <HoverCardGroup><ul className="chat-changes-list">
            {run.files.map(file => {
              const repo = file.repository_name || (file.repository_id && t("未命名仓库"));
              const label = (repo ? repo + " · " : "") + (file.old_path ? `${file.old_path} → ${file.path}` : file.path);
              const row = <button
                type="button"
                className="chat-changes-row"
                tabIndex={expanded ? 0 : -1}
                onClick={event => openFile(file, event.currentTarget)}
              >
                <span className="chat-changes-path">
                  {repo && <span className="change-repository">{repo} · </span>}
                  {file.old_path && <><span className="chat-changes-old">{file.old_path}</span><span className="chat-changes-old"> → </span></>}
                  {file.path}
                </span>
                <span className="chat-changes-metrics">
                  {file.binary ? <Badge size="sm">{t("二进制")}</Badge> :
                    knownLines(file) ? <>
                      <SignedCounts additions={file.additions} deletions={file.deletions} />
                      <DiffStat additions={file.additions} deletions={file.deletions} scale="ratio" />
                    </> : <Badge size="sm">{t("行数未知")}</Badge>}
                </span>
              </button>;
              return <li key={file.key} className="chat-changes-item">
                {expanded ? <HoverCard trigger={row} aria-label={t("文件变更预览")} disabled={!!dialogFile}
                  width={320} openDelay={500} closeDelay={200}>
                  <div className="chat-changes-preview">
                    <strong>{label}</strong>
                    <span>{file.binary ? t("二进制") : knownLines(file)
                      ? <SignedCounts additions={file.additions} deletions={file.deletions} />
                      : t("行数未知")}</span>
                  </div>
                </HoverCard> : row}
              </li>;
            })}
          </ul></HoverCardGroup>
          {expanded && <ArtifactLink target={{ project_id: run.project_id, channel_id: run.channel_id, run_id: run.run_id }}>{t("本轮产物")}</ArtifactLink>}
        </div>
      </div>
    </section>
    {dialogFile && <ChangesDialog key={dialogKey} trigger={triggerRef} run={run} initialKey={dialogFile} onLocate={onLocate}
      onSelectFile={onSelectFile} onClose={() => setDialogFile(undefined)} />}
  </>;
}
