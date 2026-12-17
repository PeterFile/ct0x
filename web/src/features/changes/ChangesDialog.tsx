import { useEffect, useRef, useState } from "react";
import { createPortal } from "react-dom";
import { projectPath, query } from "../../api/client";
import { useQuery } from "../../api/queries";
import type { FileChange, RunChanges, WorktreeDiffPage } from "../../api/types";
import { Icon } from "../../Icon";
import { formatDateTime } from "../../ui/format";
import { changeOverview, LineCounts, type ChangeProps } from "./ChangeSummary";
import { changeLabels, Patch } from "./Patch";
import "../operations/worktree-review.css";

const changeTones = { add: "success", delete: "danger", modify: "brand", rename: "warning", copy: "brand" } as const;

function RecordedDiff({ run, file }: { run: RunChanges; file: FileChange }) {
  const [retry, setRetry] = useState(0);
  const path = projectPath(run.project_id) + "/changes/" + encodeURIComponent(run.run_id) + "/file";
  const { data, error } = useQuery<WorktreeDiffPage>(file.binary ? "" : query(path, { key: file.key }), retry);
  return <section className="worktree-review-diff" aria-label="文件差异" tabIndex={0}>
    <h3>{file.path}</h3>
    {file.old_path && <p>原路径 <code>{file.old_path}</code></p>}
    {file.attribution === "isolated" ? <p className="muted">差异来自{run.member_name || run.member_id}本轮的独立副本。</p> :
      file.attribution === "conflict" ? <p className="change-warning">文件有冲突。这里显示本轮保留的改动，未写入原目录。</p> :
      <p className="muted">归属不确定。运行前后的差异可能包含同时进行的其他改动，例如你或其他程序保存的内容。</p>}
    {file.preexisting && <p className="change-warning">运行前原目录已有改动。{run.source === "worktree" && "差异仅显示本次工作树变更。"}</p>}
    {file.preexisting === undefined && <p className="muted">无法确认该文件在运行前是否已有改动。</p>}
    {(file.partial || data?.partial) && <p className="change-warning">差异记录不完整。</p>}
    {file.binary ? <p>二进制文件，无法显示文本差异。</p> : error ?
      <p role="alert">{error} <button type="button" onClick={() => setRetry(n => n + 1)}>重试读取差异</button></p>
      : data ? <Patch data={data} /> : <p role="status">正在读取差异…</p>}
  </section>;
}

export default function ChangesDialog({ run, onLocate, onClose }: ChangeProps & { onClose: () => void }) {
  const { counts, source, label } = changeOverview(run);
  const dialog = useRef<HTMLDialogElement>(null);
  const [selected, setSelected] = useState<string>();
  const current = run.files.find(file => file.key === selected) ?? run.files[0];
  useEffect(() => {
    if (!dialog.current?.open) dialog.current?.showModal();
  }, []);

  return createPortal(<dialog ref={dialog} className="ui-dialog worktree-review changes-dialog" aria-label="本次变更" onClose={onClose}
    onClick={event => { if (event.target === event.currentTarget) dialog.current?.close(); }}>
    <div className="worktree-review-layout">
      <header className="ui-dialog-header worktree-review-header">
        <div>
          <h2>本次变更 {counts}</h2>
          <p>本轮由 <strong title={run.member_id}>{run.member_name || run.member_id}</strong> 执行 · <time dateTime={run.created_at} title={run.created_at}>
            {formatDateTime(run.created_at)}</time> · {source}
            {run.worktree_state === "released" && " · 工作树已释放"}</p>
          {run.continuation && <p className="muted">这里显示本轮差异。续办时可能已修改或删除本轮内容。</p>}
          {run.partial && <p className="change-warning">记录不完整，仅显示已保留的变更。</p>}
        </div>
        <button type="button" className="icon-button" aria-label="关闭变更" onClick={() => dialog.current?.close()}>
          <Icon name="close" size={16} />
        </button>
      </header>
      <div className="worktree-review-body">
        <nav className="worktree-review-files" aria-label="变更文件">
          <h3>{run.attribution === "conflict" ? label : run.files.length + " 个文件"}</h3>
          <ul>{run.files.map(file => <li key={file.key}>
            <button type="button" aria-pressed={current.key === file.key} onClick={() => setSelected(file.key)}>
              <span className="change-path">
                {file.old_path && <span>{file.old_path} → </span>}{file.path}
                {file.attribution === "conflict" ? <small>副本 · 有冲突</small> :
                  <small>{run.source === "native" ? "原目录" : "工作树"} · {file.attribution === "isolated" ? "本轮改动" : "归属不确定"}</small>}
              </span>
              <small className="ui-badge" data-change={file.type} data-tone={changeTones[file.type]}>{changeLabels[file.type]}</small>
              {file.binary ? <small>二进制</small> : <LineCounts files={[file]} />}
            </button>
          </li>)}</ul>
        </nav>
        <RecordedDiff key={current.key} run={run} file={current} />
      </div>
      <footer className="changes-origin">
        {onLocate && run.trigger_message_id && <button type="button" className="button-secondary" onClick={() => {
          dialog.current?.close();
          onLocate(run.trigger_message_id);
        }}>定位来源消息</button>}
        <details className="changes-origin-details"><summary>查看来源</summary>
          <dl>{[
            ["任务", run.task_id], ["运行", run.run_id], ["执行尝试", run.attempt_id],
            ["续办尝试", run.continuation?.attempt_id],
            ["来源消息", run.trigger_message_id], ["回复", run.reply_message_id], ["起始提交", run.base_commit],
          ].map(([label, value]) => value && <div key={label}><dt>{label}</dt><dd>{value}</dd></div>)}</dl>
        </details>
      </footer>
    </div>
  </dialog>, document.body);
}
