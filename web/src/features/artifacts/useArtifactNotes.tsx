import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { ApiError, errorText, projectPath, readPages, type ApiRequest } from "../../api/client";
import { useRead } from "../operations/shared";
import { Button } from "../../ui/Button";
import { Select } from "../../ui/Select";
import { Textarea } from "../../ui/Textarea";
import { ReviewNote, activeNote } from "./ReviewNote";
import type { Anchor, ArtifactVersion, PreviewProps } from "./preview";
import type { Note, NoteAction } from "./notes";
import "./notes.css";

interface Props {
  projectID: string;
  access?: number;
  turnRevision?: number;
  request: ApiRequest;
  version?: ArtifactVersion;
  compare?: ArtifactVersion;
  onOpen: (versionID: string, compareID?: string) => void;
}

type Draft = {
  version: ArtifactVersion;
  anchor: Anchor;
  body: string;
  edit?: Note;
  parentID?: string;
};
type Editor = Draft & { access: number };
type Filter = "file" | "draft" | "pending" | "closed" | "all";
type Location = "original" | "located" | "uncertain";
type Receipt = { items: Note[]; batch_id?: string };

const byteLength = (value: string) => new TextEncoder().encode(value).length;
const noteKey = ({ id, revision }: Note) => ({ id, revision });
const message = {
  create: "已保存草稿", edit: "已更新草稿", delete: "已删除草稿",
  submit: "已提交返工", resolve: "已解决", ignore: "已忽略",
};

function visible(note: Note, filter: Filter, version?: ArtifactVersion) {
  switch (filter) {
    case "file": return note.artifact_id === version?.artifact_id;
    case "draft": return note.state === "draft";
    case "pending": return note.state === "submitted" || note.state === "reported";
    case "closed": return !activeNote(note);
    case "all": return true;
  }
}

function useNotes(path: string, request: ApiRequest, access: number, open: boolean, turnRevision: number) {
  const [list, setList] = useState<{ path: string; access: number; notes: Note[] }>();
  const [error, setError] = useState("");
  const [revision, refresh] = useState(0);
  const reload = useCallback(() => refresh(previous => previous + 1), []);
  useEffect(() => {
    const controller = new AbortController();

    async function load() {
      try {
        const notes = await readPages<Note>(path, controller.signal, request);
        if (controller.signal.aborted) return;
        setList({ path, access, notes });
        setError("");
      } catch (cause) {
        if (controller.signal.aborted) return;
        if (cause instanceof ApiError && cause.status >= 400 && cause.status < 500) setList(undefined);
        setError(errorText(cause));
      }
    }
    void load();
    return () => controller.abort();
  }, [path, request, revision, access]);
  const notes = list?.path === path && list.access === access ? list.notes : undefined;
  const previous = useRef(turnRevision);
  useEffect(() => {
    if (turnRevision === previous.current) return;
    previous.current = turnRevision;
    if (open && notes?.some(note => note.state === "submitted")) reload();
  }, [turnRevision, notes, open, reload]);
  return { notes, error, reload };
}

function useEditorAccess(editor: Editor | undefined, projectID: string, access: number, request: ApiRequest, notes?: Note[]) {
  const original = editor?.version;
  const path = original?.project_id === projectID && editor?.access !== access
    ? projectPath(projectID) + "/artifacts/versions/" + encodeURIComponent(original.id) : undefined;
  const source = useRead<ArtifactVersion>({ request, revision: access }, path, true);
  const current = source.data;
  const edit = editor?.edit;
  const mismatch = current && original && (current.id !== original.id || current.project_id !== projectID ||
    current.channel_id !== original.channel_id || current.artifact_id !== original.artifact_id ||
    current.run_id !== original.run_id || current.digest !== original.digest);
  const missing = notes && (edit && !notes.some(note => note.id === edit.id && note.revision === edit.revision &&
    note.version_id === original?.id && note.state === "draft") ||
    editor?.parentID && !notes.some(note => note.id === editor.parentID && note.version_id === original?.id));
  const invalid = !!path && (mismatch || !!missing || source.status === 403 || source.status === 404);
  const ready = original?.project_id === projectID && (!path || current && notes && !invalid);
  return { ready, invalid, error: source.error, retry: source.retry };
}

export function useArtifactNotes({ projectID, access = 0, turnRevision = 0, request, version, compare, onOpen }: Props) {
  const path = projectPath(projectID) + "/artifacts/notes";
  const [open, setOpen] = useState(false);
  const { notes, error, reload } = useNotes(path, request, access, open, turnRevision);
  const [editors, setEditors] = useState<Editor[]>([]);
  const active = editors[0];
  const check = useEditorAccess(active, projectID, access, request, notes);
  const draft = check.ready && !error ? active : undefined;
  useEffect(() => {
    if (check.invalid) setEditors(items => items.filter(item => item !== active));
  }, [active, check.invalid]);
  const [instruction, setInstruction] = useState("");
  const [filter, setFilter] = useState<Filter>("file");
  const [batch, setBatch] = useState("");
  const [chosen, setChosen] = useState<Map<string, number>>(new Map());
  const [selection, setSelection] = useState<{ id?: string }>();
  const target = selection?.id;
  const [location, setLocation] = useState<Location>("uncertain");
  const [busy, setBusy] = useState(false);
  const [notice, setNotice] = useState("");
  const [problem, setProblem] = useState("");
  const pending = useRef(false);
  const trigger = useRef<HTMLButtonElement>(null);
  const editor = useRef<HTMLTextAreaElement>(null);
  const close = useRef<HTMLButtonElement>(null);
  useEffect(() => {
    setEditors([]);
    setInstruction("");
    setChosen(new Map());
    setSelection(undefined);
    setNotice("");
    setBatch("");
  }, [projectID]);
  useEffect(() => setProblem(""), [projectID, access]);
  const list = notes ?? [];
  const unresolved = useMemo(() => new Set(notes?.filter(activeNote).map(note => note.artifact_id)), [notes]);
  const focused = list.find(note => note.id === target && note.artifact_id === version?.artifact_id);
  const focus = useMemo(() => focused && { ...focused, anchor: { ...focused.anchor } },
    [focused?.id, focused?.revision, selection]);
  const originalVisible = location === "original" && compare && focus?.version_id === compare.id;
  const relatedResult = !!version?.task_id && version.source === "task" && compare?.source === "task"
    && compare.task_id === version.task_id && compare.channel_id === version.channel_id
    && compare.artifact_id !== version.artifact_id
    && list.some(note => note.id === target && note.version_id === compare.id && note.result_version_id === version.id);
  const marks = useMemo(() => notes?.filter(note => note.artifact_id === version?.artifact_id && activeNote(note)),
    [notes, version?.artifact_id]);
  const draftCount = list.filter(note => note.state === "draft").length;
  const shown = list.filter(note => visible(note, filter, version) && (!batch || note.batch_id === batch));
  const batchNotes = batch ? list.filter(note => note.batch_id === batch) : [];
  const awaiting = batchNotes.filter(note => note.state === "reported").length;
  const closed = batchNotes.filter(note => !activeNote(note)).length;
  const selected = list.filter(note => chosen.get(note.id) === note.revision && activeNote(note));
  const outside = selected.length - shown.filter(note => chosen.get(note.id) === note.revision && activeNote(note)).length;
  const selectedDrafts = selected.filter(note => note.state === "draft").length;
  const draftOnly = selectedDrafts > 0 && selected.length === selectedDrafts;
  const stale = selected.length !== chosen.size;
  useEffect(() => {
    if (notes && stale) setInstruction("");
  }, [notes, stale]);
  const overLimit = selected.length > 500;
  const blocked = busy || stale || overLimit || !!error || outside > 0;

  useEffect(() => {
    if (open) (editor.current ?? close.current)?.focus();
  }, [open, !!draft]);
  const closePanel = useCallback(() => {
    setOpen(false);
    trigger.current?.focus();
  }, []);
  const start = useCallback((value: Draft) => {
    setEditors(current => {
      const existing = value.edit && current.find(item => item.edit?.id === value.edit?.id &&
        item.edit?.revision === value.edit?.revision && item.version.id === value.version.id);
      return [existing ?? { ...value, access }, ...current.filter(item => item.body.trim() && (!value.edit || item.edit?.id !== value.edit.id))];
    });
    setProblem("");
    setNotice("");
    setBatch("");
    setFilter("file");
    setOpen(true);
  }, [access]);
  const onAnnotate = useCallback((anchor: Anchor, versionID?: string) => {
    const source = versionID && versionID === compare?.id ? compare : version;
    if (!source || versionID && source.id !== versionID) return;
    start({ version: source, anchor, body: "" });
  }, [compare, version, start]);
  const onSelectMark = useCallback((id: string) => {
    setLocation("uncertain");
    setSelection({ id });
    setOpen(true);
    setFilter("file");
    setBatch("");
  }, []);
  const preview: Pick<PreviewProps, "marks" | "focus" | "onLocation" | "onAnnotate" | "onSelectMark"> = {
    marks, focus, onLocation: setLocation, onAnnotate, onSelectMark,
  };

  async function send(action: NoteAction) {
    if (pending.current) return;
    pending.current = true;
    setBusy(true);
    setProblem("");
    setNotice("");
    try {
      const receipt = await request<Receipt>(path, { method: "POST", body: action });
      if (action.action === "create" || action.action === "edit") {
        setEditors(current => current.filter(item => item !== draft));
        setLocation("uncertain");
        setSelection({ id: receipt.items[0]?.id });
      }
      if (action.action === "submit") {
        setInstruction("");
        setFilter("all");
        setBatch(receipt.batch_id ?? "");
      }
      if (action.items) {
        setChosen(previous => {
          const next = new Map(previous);
          for (const item of action.items ?? []) next.delete(item.id);
          return next;
        });
      }
      setNotice(message[action.action]);
      reload();
    } catch (cause) {
      setProblem(errorText(cause));
      reload();
    } finally {
      pending.current = false;
      setBusy(false);
    }
  }

  function save(value: Draft) {
    const fields = { body: value.body, anchor: value.anchor };
    void send(value.edit
      ? { action: "edit", items: [noteKey(value.edit)], ...fields }
      : { action: "create", version_id: value.version.id, parent_id: value.parentID, ...fields });
  }

  function act(action: "resolve" | "ignore" | "submit") {
    if (blocked || !selected.length) return;
    void send({ action, items: selected.map(noteKey), instruction: action === "submit" ? instruction : undefined });
  }

  function visit(note: Note, mode?: "result" | "current") {
    setLocation("uncertain");
    setSelection({ id: note.id });
    if (mode === "result" && note.result_version_id) onOpen(note.result_version_id, note.result_deleted || note.version.deleted ? undefined : note.version_id);
    else if (mode === "current" && version) onOpen(version.id);
    else onOpen(note.version_id);
    closePanel();
  }

  const toolbar = <>
    {!open && focus && focus.version_id !== version?.id && <Button size="xs" variant="link" onClick={() => visit(focus)}>
      {originalVisible ? "查看原版" : location === "located" ? "已定位 · 原版" : "位置待核对 · 原版"}
    </Button>}
    {version && <Button size="xs" variant="ghost" disabled={busy} onClick={() =>
      onAnnotate({ kind: "file", label: "整个文件" })}>批注文件</Button>}
    <Button ref={trigger} size="xs" variant="ghost" aria-expanded={open} onClick={() => {
      if (open) closePanel();
      else {
        if (!version) setFilter("all");
        setOpen(true);
        reload();
      }
    }}>意见{draftCount ? ` · ${draftCount} 草稿` : ""}</Button>
  </>;

  const panel = open ? <aside className="artifact-notes" aria-label="审阅意见">
    <div className="note-row note-heading">
      <Select aria-label="筛选意见" value={filter} onChange={event => {
        setFilter(event.target.value as Filter);
        setBatch("");
      }}>
        <option value="file" disabled={!version}>当前文件</option>
        <option value="draft">全部草稿 · {draftCount}</option>
        <option value="pending">返工与复核</option>
        <option value="closed">已解决或忽略</option>
        <option value="all">项目全部意见</option>
      </Select>
      <Button size="xs" variant="ghost" onClick={() => { reload(); if (check.error) check.retry(); }}>刷新</Button>
      <Button ref={close} size="xs" variant="ghost" onClick={closePanel}>收起意见</Button>
    </div>
    {error && <p className="note-reason" role="alert">意见读取失败，{error}</p>}
    {check.error && <p className="note-reason" role="alert">{check.error}</p>}
    {problem && <p className="note-reason" role="alert">{problem}</p>}
    {notes && !error && notice && <p role="status">{notice}</p>}
    <div className="note-list">
      {draft && <div className="note-compose">
        {editors.length > 1 && <Button size="xs" variant="link" disabled={busy}
          onClick={() => setEditors(items => [...items.slice(1), items[0]])}>切换未保存意见 · {editors.length}</Button>}
        <small>{draft.version.path} · v{draft.version.version}</small>
        <p>{draft.anchor.label}</p>
        {draft.anchor.quote && <blockquote>{draft.anchor.quote}</blockquote>}
        <Textarea ref={editor} label="修改意见" value={draft.body} disabled={busy} autoGrow={false} rows={4}
          onValueChange={body => setEditors(current => current.map(item => item === draft ? { ...draft, body } : item))} />
        {byteLength(draft.body) > 8192 && <p role="alert">意见已超过 8192 字节，请拆分。</p>}
        <div className="note-row">
          <Button size="sm" disabled={busy || !draft.body.trim() || byteLength(draft.body) > 8192}
            onClick={() => save(draft)}>保存草稿</Button>
          <Button size="sm" variant="ghost" disabled={busy} onClick={() => setEditors(items => items.slice(1))}>取消</Button>
        </div>
      </div>}
      {batch && batchNotes.length > 0 && <div className="note-batch">
        <p>本批 {batchNotes.length} 条 · 待复核 {awaiting} · 已处理 {closed}</p>
        <Button size="xs" variant="link" onClick={() => setBatch("")}>退出批次筛选</Button>
      </div>}
      {shown.some(activeNote) && <div className="note-row">
        <Button size="xs" variant="ghost" disabled={busy} onClick={() => setChosen(
          new Map(shown.filter(activeNote).map(note => [note.id, note.revision])))}>全选当前列表</Button>
      </div>}
      {focus && focus.version_id !== version?.id && <p role="status">{originalVisible ? "已在原版标出批注。" : location === "located"
        ? "已定位到当前版本，请核对内容。" : "当前位置无法确认，请查看原版。"}</p>}
      {!error && !notes && <p role="status">正在读取意见…</p>}
      {!error && notes && !shown.length && !draft && <p>暂无符合条件的意见</p>}
      {shown.map(note => <ReviewNote key={note.id} note={note} checked={chosen.get(note.id) === note.revision && activeNote(note)}
        current={note.version_id === version?.id || note.version_id === compare?.id}
        canLocate={note.artifact_id === version?.artifact_id && note.version_id !== version?.id}
        selected={target === note.id} busy={busy}
        showBatch={id => { setFilter("all"); setBatch(id); }}
        toggle={() => setChosen(previous => {
          const next = new Map(previous);
          if (next.get(note.id) === note.revision) next.delete(note.id);
          else next.set(note.id, note.revision);
          return next;
        })}
        visit={result => visit(note, result)}
        edit={() => start({ version: note.version, anchor: note.anchor, body: note.body, edit: note })}
        remove={() => void send({ action: "delete", items: [noteKey(note)] })}
        follow={() => start({ version: note.version, anchor: note.anchor, body: "", parentID: note.id })} />)}
    </div>
    {notes && !error && !!chosen.size && <div className="note-bulk">
      <div className="note-row">
        <span>已选 {chosen.size} 条</span>
        <Button size="xs" variant="ghost" disabled={busy} onClick={() => setChosen(new Map())}>清空选择</Button>
      </div>
      {outside > 0 && <div className="note-row">
        <span>其中 {outside} 条在当前列表外</span>
        <Button size="xs" variant="link" onClick={() => { setFilter("all"); setBatch(""); }}>查看全部意见</Button>
        <Button size="xs" variant="ghost" onClick={() => setChosen(new Map(shown.filter(note =>
          chosen.get(note.id) === note.revision).map(note => [note.id, note.revision])))}>只保留列表内</Button>
      </div>}
      {stale && <p role="alert">意见已更新，请重新选择。</p>}
      {overLimit && <p role="alert">单次最多处理 500 条，请分批操作。</p>}
      {draftOnly && !stale && <Textarea label="整体要求（可选）" autoGrow={false} rows={2}
        value={instruction} disabled={busy} onValueChange={setInstruction} />}
      {draftOnly && !stale && byteLength(instruction) > 8192 && <p role="alert">整体要求已超过 8192 字节。</p>}
      {selectedDrafts > 0 && !draftOnly && <p>草稿需单独选择后提交。</p>}
      <div className="note-row">
        {draftOnly && <Button size="sm" disabled={blocked || byteLength(instruction) > 8192}
          onClick={() => act("submit")}>提交返工</Button>}
        {!selectedDrafts && <Button size="sm" disabled={blocked} onClick={() => act("resolve")}>标记已解决</Button>}
        <Button size="sm" variant="ghost" disabled={blocked} onClick={() => act("ignore")}>忽略</Button>
      </div>
    </div>}
  </aside> : null;
  return { toolbar, panel, preview, unresolved, open, closePanel, relatedResult };
}
