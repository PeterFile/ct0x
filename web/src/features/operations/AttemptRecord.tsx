import { useState, useSyncExternalStore, type ReactNode } from "react";
import { pendingWrites, subscribeJournal } from "../../api/client";
import type { Attempt } from "../../api/types";
import { formatDateTime, formatShortDateTime } from "../../ui/format";
import { badgeTone, id, projectPath, timestamp, type Write } from "./shared";
import "./attempt-record.css";

type Props = {
  attempt: Attempt;
  label: string;
  identifier?: string;
  write: Write;
  readOnly?: boolean;
  running: boolean;
  open: (kind: "review" | "discard") => void;
  review: ReactNode;
  discard: ReactNode;
};

export function AttemptRecord({ attempt, label, identifier, write, readOnly, running, open, review, discard }: Props) {
  const endpoint = projectPath(attempt) + "/attempts/" + id(attempt.id);
  const cancel = endpoint + "/cancel";
  const release = endpoint + "/release-worktree";
  const pending = useSyncExternalStore(subscribeJournal, () => pendingWrites().find(entry =>
    entry.method === "POST" && [cancel, release, endpoint + "/worktree/discard", endpoint + "/apply-worktree"].includes(entry.path))?.path);
  const [accepted, setAccepted] = useState<{ at: string; state: Attempt["state"]; result: Attempt }>();
  const result = accepted && accepted.at === attempt.updated_at && accepted.state === attempt.state ? accepted.result : undefined;
  const updated = result?.updated_at || attempt.updated_at;
  const valid = new Date(updated).getUTCFullYear() > 1;
  const time = valid ? formatDateTime(updated) : "未检测";
  const title = identifier ? "执行 " + identifier : "本轮执行";
  const tree = result?.worktree ?? attempt.worktree;
  const requested = result?.cancel_requested_at ?? attempt.cancel_requested_at;
  const active = tree?.state === "active";
  const status = result?.state === "aborted" ? "已终止" : result?.state === "cancel_requested" ? "已请求取消" : label;

  async function submit(action: "cancel" | "release") {
    if (pending || readOnly || write.busy) return;
    const receipt = await write.send<Attempt>(action === "cancel" ? cancel : release, "POST", null, value => {
      const subject = identifier ? title + " · " : attempt.task_revision ? `任务版本 ${attempt.task_revision} · 本轮` : "本轮";
      if (action === "release") return subject + "工作树已释放。";
      return value.state === "aborted" ? subject + "已终止。" : subject + "取消请求已提交，等待执行终态回执。";
    });
    if (receipt) setAccepted({ at: attempt.updated_at, state: attempt.state, result: receipt });
  }

  return <article className="attempt-record" aria-label={title + " · " + status}>
    <div className="attempt-heading">
      <span>本轮执行 · <strong data-tone={badgeTone(result?.state ?? attempt.state)}>{status}</strong></span>
      {valid ? <button type="button" className="attempt-time" data-tip-on-click data-tip={"更新于 " + time}
        aria-label={"更新于 " + time}><time dateTime={updated}>{formatShortDateTime(updated)}</time></button> :
        <span className="muted">更新时间未检测</span>}
    </div>
    {(!!attempt.task_revision || identifier) && <div className="attempt-meta">
      {!!attempt.task_revision && <span>任务版本 {attempt.task_revision}</span>}
      {identifier && <span>执行 {identifier}</span>}
    </div>}
    {requested && <p>请求取消于 {timestamp(requested)}</p>}
    {tree && <div className="attempt-files">
      <span>工作树 · {active ? running ? "使用中" : "已保留" : "已释放"}</span>
      {active && <button type="button" className="button-link" onClick={() => open("review")}>查看本轮变更</button>}
    </div>}
    {review}
    {!readOnly && !requested && !result && (attempt.state === "starting" || attempt.state === "running") &&
      <button type="button" className="danger" disabled={write.busy || !!pending} onClick={() => void submit("cancel")}>
        请求取消本轮执行
      </button>}
    {active && !running && !readOnly && <>
      <div className="attempt-release">
        <button type="button" className="button-secondary" disabled={write.busy || !!pending}
          onClick={() => void submit("release")}>安全释放工作树</button>
        <span>立即申请，检查通过后移除</span>
      </div>
      <button type="button" className="danger" disabled={write.busy || (!!pending && !pending.endsWith("/discard"))}
        onClick={() => open("discard")}>丢弃工作树 · 先核对范围</button>
    </>}
    {discard}
    {pending && !write.busy && <p role="status">请在「写入待确认」核对本轮{pending === cancel ? "取消请求" :
      pending === release ? "释放请求" : pending.endsWith("/discard") ? "丢弃请求" : "合回请求"}。</p>}
  </article>;
}
