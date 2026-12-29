import { Button } from "../../ui/Button";
import type { Note } from "./notes";

const states = {
  draft: "草稿", submitted: "已提交返工", reported: "已修改，待复核", resolved: "已解决", ignored: "已忽略",
};

export function activeNote(note: Note) {
  return note.state !== "ignored" && note.state !== "resolved";
}

export function ReviewNote({ note, checked, current, canLocate, busy, selected, toggle, visit, edit, remove, follow, showBatch }: {
  note: Note;
  checked: boolean;
  current: boolean;
  canLocate: boolean;
  busy: boolean;
  selected: boolean;
  toggle: () => void;
  visit: (mode?: "current" | "result") => void;
  edit: () => void;
  remove: () => void;
  follow: () => void;
  showBatch: (id: string) => void;
}) {
  const source = note.version;
  return <article className="review-note" aria-current={selected || undefined}>
    <div className="note-row">
      {activeNote(note) && <input type="checkbox" aria-label={`选择意见 ${note.body}`}
        checked={checked} onChange={toggle} disabled={busy} />}
      <button className="note-target" onClick={() => visit()}>{source.path} · v{source.version}</button>
      <span>{states[note.state]}</span>
    </div>
    <button className="note-position" onClick={() => visit()}>{note.anchor.label}</button>
    {note.anchor.quote && <blockquote>{note.anchor.quote}</blockquote>}
    <p>{note.body}</p>
    {!current && <small>批注基于其他版本，查看原文后再核对。</small>}
    {note.progress && note.progress !== states[note.state] && <small role="status">{note.progress}</small>}
    {note.parts && note.parts > 1 ? <small>第 {note.part} 组，共 {note.parts} 组</small> : null}
    {note.reason && <small className="note-reason">{note.reason}</small>}
    {note.report && <p>修改说明　{note.report}</p>}
    <div className="note-row">
      {canLocate && <Button size="xs" variant="link" onClick={() => visit("current")}>在当前版定位</Button>}
      {note.result_version_id && <Button size="xs" variant="link" onClick={() => visit("result")}>{note.result_deleted ? "查看删除记录" : "比较修改结果"}</Button>}
      {note.batch_id && <Button size="xs" variant="ghost" onClick={() => showBatch(note.batch_id!)}>同批意见</Button>}
      {note.state === "draft" ? <>
        <Button size="xs" variant="ghost" disabled={busy} onClick={edit}>编辑</Button>
        <Button size="xs" variant="ghost" disabled={busy} onClick={remove}>删除草稿</Button>
      </> : <Button size="xs" variant="ghost" disabled={busy} onClick={follow}>继续反馈</Button>}
    </div>
    <details>
      <summary>来源与处理记录</summary>
      <small>{[source.channel_name, source.task_title, source.member_name, source.repository_name].filter(Boolean).join(" · ")}</small>
      <small>运行 {source.run_id}</small>
      {note.parent_id && <small>接续意见 {note.parent_id}</small>}
      {note.batch_id && <small>返工批次 {note.batch_id}</small>}
      {note.instruction && <p>{note.instruction}</p>}
      {note.history?.map((item, i) => <p key={i}>
        <time dateTime={item.at}>{new Date(item.at).toLocaleString("zh-CN")}</time> {states[item.state]} {item.body} {item.report} {item.reason}
      </p>)}
    </details>
  </article>;
}
