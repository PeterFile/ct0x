import { t } from "../../i18n/remote";
import { ArtifactLink } from "../artifacts/ArtifactNavigation";
import { useContext, useEffect, useId, useRef, useState, type RefObject } from "react";
import { createPortal } from "react-dom";
import { projectPath, query } from "../../api/client";
import { useQuery } from "../../api/queries";
import type { FileChange, RunChanges, WorktreeDiffPage } from "../../api/types";
import { Icon } from "../../Icon";
import { Disclosure } from "../../ui/Accordion";
import { AlertBanner } from "../../ui/Alert";
import { Button } from "../../ui/Button";
import { Badge } from "../../ui/Badge";
import { DialogSurface, useDialogExit } from "../../ui/Dialog";
import { formatDateTime } from "../../ui/format";
import { useScrollableContent } from "../../ui/useScrollableContent";
import { ChangeProjects } from "./ChangeProjects";
import { changeOverview, knownLines, LineCounts, worktreeSource, type ChangeProps } from "./ChangeSummary";
import { changeLabels, changeTones, Patch } from "./Patch";
import "../operations/worktree-review.css";

function RecordedDiff({ run, file }: { run: RunChanges; file: FileChange }) {
  const [retry, setRetry] = useState(0);
  const heading = useScrollableContent<HTMLHeadingElement>(file);
  const path = projectPath(run.project_id) + "/changes/" + encodeURIComponent(run.run_id) + "/file";
  const result = useQuery<WorktreeDiffPage>(file.binary ? "" : query(path, { key: file.key }), retry);
  const { data, error } = "revision" in result && result.revision === retry ? result : {};
  return <section className="worktree-review-diff" aria-label={t("文件差异")} tabIndex={0}>
    <h3 ref={heading}>
      {file.tree_id && <span className="change-repository">{file.repository_name || file.repository_id} · </span>}
      {file.old_path && <><span className="muted">{file.old_path}</span> → </>}<span>{file.path}</span>
    </h3>
    {file.tree_id && <p>{worktreeSource(file)}{file.worktree_state === "released" && t(" · 工作树已释放")}</p>}
    {file.attribution === "isolated" ? <p className="muted">{t("{0}本轮的独立副本", run.member_name || run.member_id)}</p> :
      file.attribution === "conflict" ? <p className="change-warning">{t("文件有冲突。这里显示本轮保留的改动，未写入原目录。")}</p> :
      <p className="muted">{t("归属不确定。差异可能包含同时进行的其他改动，例如你或其他程序保存的内容。")}</p>}
    {file.preexisting && <p className="change-warning">{t("运行前原目录已有改动。")}{run.source === "worktree" && t("差异仅显示本次工作树变更。")}</p>}
    {file.preexisting === undefined && <p className="muted">{t("无法确认该文件在运行前是否已有改动。")}</p>}
    {(file.partial || data?.partial) && <p className="change-warning">{t("差异记录不完整。")}</p>}
    {file.binary ? <p>{t("二进制文件，无法显示文本差异。")}</p> : error ?
      <AlertBanner size="sm" variant="danger" title={error}
        action={{ label: t("重试读取差异"), onClick: () => setRetry(n => n + 1) }} />
      : data ? <Patch data={file.partial && !data.partial ? { ...data, partial: true } : data} /> : <p role="status">{t("正在读取差异…")}</p>}
  </section>;
}

export default function ChangesDialog({ trigger, run, initialKey, onLocate, onSelectFile, onClose }: ChangeProps & {
  trigger: RefObject<HTMLButtonElement | null>;
  initialKey?: string;
  onSelectFile?: (run: RunChanges, file: FileChange) => void;
  onClose: () => void;
}) {
  const { counts, source, label } = changeOverview(run);
  const project = useContext(ChangeProjects)?.find(item => item.id === run.project_id);
  const scope = [project?.name, run.channel_name && "#" + run.channel_name, run.task_title || (run.task_id && t("任务 {0}", run.task_id))]
    .filter(Boolean).join(" ") || t("项目 {0}", run.project_id);
  const countId = useId();
  const context = useScrollableContent<HTMLDivElement>(run);
  const files = useScrollableContent<HTMLElement>(run);
  const details = useScrollableContent<HTMLElement>(run);
  const dialog = useDialogExit(onClose);
  const origin = useRef<HTMLParagraphElement>(null);
  const [visible, setVisible] = useState(false);
  const [selected, setSelected] = useState<string | undefined>(initialKey);
  const current = run.files.find(file => file.key === selected) ?? run.files[0];
  const sourceTree = current.tree_id ? current : run;
  const single = run.files.length === 1;
  const sharedCount = single && current.attribution !== "conflict" && knownLines(current);
  const sharedOrigin = visible && run.files.every(file => file.attribution && file.attribution !== "conflict");
  const date = new Date(run.created_at);
  const conflicts = run.files.some(file => file.attribution === "conflict");
  useEffect(() => {
    if (!origin.current || typeof IntersectionObserver === "undefined") return;
    const observer = new IntersectionObserver(([entry]) => {
      setVisible(entry.isIntersecting && entry.intersectionRatio === 1);
    }, { threshold: 1 });
    observer.observe(origin.current);
    return () => observer.disconnect();
  }, []);

  return createPortal(<DialogSurface {...dialog} trigger={trigger.current} className="ui-dialog worktree-review changes-dialog"
    aria-label={t("本次变更")} data-single={single || undefined}>
    <div className="worktree-review-layout">
      <header className="ui-dialog-header worktree-review-header">
        <div>
          <h2>{t("本次变更")} <span id={countId}>{counts}</span></h2>
          <div className="change-context" ref={context}>
            <p>{t("执行者")} <strong>{run.member_name || run.member_id}</strong> <time dateTime={run.created_at}>
              {date.getUTCFullYear() > 1 ? formatDateTime(run.created_at) : t("执行时间未知")}</time> {scope}</p>
            <p ref={origin}>{source}{!current.tree_id && run.worktree_state === "released" && t(" 工作树已释放")}</p>
            {sourceTree.continuation && <p>{t("这里显示本轮差异。续办时可能已修改或删除本轮内容。")}</p>}
            {run.partial && <p className="change-warning">{t("记录不完整，仅显示已保留的变更。")}</p>}
          </div>
        </div>
        <Button type="button" variant="icon" aria-label={t("关闭变更")} onClick={dialog.onDismiss}>
          <Icon name="close" size={16} />
        </Button>
      </header>
      <div className="worktree-review-body">
        <nav ref={files} className="worktree-review-files" aria-label={t("变更文件")} data-shared-origin={sharedOrigin || undefined}>
          <h3>{t("{0} 个文件", run.files.length)}{conflicts && " " + label}</h3>
          <ul>{run.files.map(file => <li key={file.key}>
            <button type="button" aria-pressed={current.key === file.key} aria-describedby={sharedCount ? countId : undefined}
              onClick={() => setSelected(file.key)}>
              <span className="change-path">
                {file.tree_id && <span className="change-repository">{file.repository_name || file.repository_id} · </span>}
                {file.old_path && <span>{file.old_path} → </span>}{file.path}
                {file.attribution === "conflict" ? <small>{t("副本 有冲突")}</small> :
                  <small><span className="change-file-source">{run.source === "native" ? t("原目录") : t("工作树")} </span>
                    {file.attribution === "isolated" ? t("本轮改动") : t("归属不确定")}</small>}
              </span>
              <Badge data-change={file.type} data-tone={changeTones[file.type]}>{changeLabels[file.type]}</Badge>
              {file.binary ? <small>{t("二进制")}</small> : !sharedCount && <LineCounts files={[file]} />}
            </button>
          </li>)}</ul>
        </nav>
        <RecordedDiff key={JSON.stringify([run.run_id, run.revision, current.key])} run={run} file={current} />
      </div>
      <footer ref={details} className="changes-origin">
        <ArtifactLink onLeave={onClose} target={{ project_id: run.project_id, channel_id: run.channel_id, run_id: run.run_id, file_key: current.key }}>
          {t("查看产物")}
        </ArtifactLink>
        {onSelectFile && <Button type="button" variant="secondary" onClick={() => {
          dialog.onDismiss();
          onSelectFile(run, current);
        }}>{t("打开项目变更")}</Button>}
        {onLocate && run.trigger_message_id && <Button type="button" variant="secondary" onClick={() => {
          dialog.onDismiss();
          onLocate(run.trigger_message_id);
        }}>{t("定位触发消息")}</Button>}
        <Disclosure variant="plain" className="changes-origin-details" label={t("查看来源标识")}>
          <dl>{[
            [t("执行者"), run.member_id], [t("执行时间"), run.created_at], [t("项目"), run.project_id], [t("频道"), run.channel_id],
            [t("任务"), run.task_id], [t("运行"), run.run_id], [t("执行尝试"), run.attempt_id],
            [t("仓库"), current.repository_id], [t("工作树"), current.tree_id],
            [current.tree_id ? t("续办工作树") : t("续办尝试"), sourceTree.continuation?.attempt_id],
            [t("触发消息"), run.trigger_message_id], [t("成员回复"), run.reply_message_id], [t("起始提交"), sourceTree.base_commit],
            [t("差异版本"), sourceTree.revision],
          ].map(([label, value]) => value && <div key={label}><dt>{label}</dt><dd>{value}</dd></div>)}</dl>
        </Disclosure>
      </footer>
    </div>
  </DialogSurface>, document.body);
}
