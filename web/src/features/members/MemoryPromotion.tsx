import { useEffect, useLayoutEffect, useRef, useState, type ChangeEvent, type RefObject } from "react";
import type { BotMemory, MemoryItem } from "../../api/botMemory";
import { ApiError, errorText } from "../../api/client";
import { activeMemory, confirmPromotion, previewPromotion, type PromotionFields,
  type PromotionPreview, type PromotionSource } from "../../api/memoryPromotion";
import { TechnicalFacts } from "../../ui/RecordDisplay";
import { Select } from "../../ui/Select";
import { useMemoryScopes, type Scopes } from "./MemoryScopes";
import "./memory-promotion.css";

type Step = { kind: "edit"; error?: string } | { kind: "loading"; controller: AbortController } |
  { kind: "review" | "saving" | "saved"; preview: PromotionPreview } |
  { kind: "pending"; preview: PromotionPreview; key: string; error: string };

type Props = {
  initial: PromotionSource;
  disk: BotMemory;
  readError?: string;
  reload: () => void;
  exit: RefObject<(() => void) | null>;
  close: () => void;
};

const labels = { problem: "问题", decision: "确认的结论", component: "适用组件",
  applicable_version: "适用版本", conditions: "适用或失效条件" };

function formFields(item: MemoryItem): PromotionFields {
  return { project_id: item.project_id ?? "", channel_id: item.channel_id ?? "", problem: "",
    decision: item.content, component: "", applicable_version: "", conditions: "" };
}

function PromotionForm({ source, draft, edit, scopes, disabled }: {
  source: MemoryItem; draft: PromotionFields; edit: (fields: PromotionFields) => void; scopes: Scopes; disabled: boolean;
}) {
  function field(name: keyof typeof labels, rows?: number) {
    const props = { name, "aria-label": labels[name], value: draft[name] ?? "", autoComplete: "off",
      required: name !== "conditions", spellCheck: false,
      onChange: (event: ChangeEvent<HTMLInputElement | HTMLTextAreaElement>) =>
        edit({ ...draft, [name]: event.currentTarget.value }) };
    return <label className="ws-field"><span>{labels[name]}{!props.required && "（选填）"}</span>
      {rows ? <textarea rows={rows} {...props} /> : <input {...props} />}
    </label>;
  }
  const { projects, channels, loading, error } = scopes;
  const { project_id, channel_id } = draft;
  const unavailable = !loading && !error && (project_id && !projects.has(project_id) || channel_id && !channels?.has(channel_id));
  return <fieldset className="ws-form" disabled={disabled}>
    <p className="document-purpose">只有下列字段会收录到所选频道，供后续对话参考。请先删去私密内容，原记忆不变。</p>
    <div className="memory-scopes">
      <label className="ws-field">目标项目
        <Select value={project_id} disabled={!!source.project_id || scopes.projectsLocked}
          onChange={event => edit({ ...draft, project_id: event.currentTarget.value, channel_id: "" })}>
          <option value="">选择项目</option>
          {project_id && !projects.has(project_id) && <option disabled value={project_id}>{project_id}</option>}
          {[...projects].filter(([id]) => !source.project_id || source.project_id === id)
            .map(([id, name]) => <option key={id} value={id}>{name}</option>)}
        </Select>
      </label>
      <label className="ws-field">目标频道
        <Select value={channel_id} disabled={!!source.channel_id || loading || !!error || !channels}
          onChange={event => edit({ ...draft, channel_id: event.currentTarget.value })}>
          <option value="">{project_id ? "选择频道" : "先选择项目"}</option>
          {channel_id && !channels?.has(channel_id) && <option disabled value={channel_id}>{channel_id}</option>}
          {channels && [...channels].filter(([id]) => !source.channel_id || source.channel_id === id)
            .map(([id, name]) => <option key={id} value={id}>{name}</option>)}
        </Select>
      </label>
    </div>
    {loading && <p role="status">正在读取项目和频道…</p>}
    {(error || unavailable) && <p role="alert">{error || "原项目或频道已不可用。"}
      <button type="button" className="button-link" onClick={scopes.retry}>重新读取范围</button></p>}
    {field("problem")}
    {field("decision", 4)}
    <div className="memory-scopes">{field("component")}{field("applicable_version")}</div>
    {field("conditions", 2)}
  </fieldset>;
}

function Destination({ preview }: { preview: PromotionPreview }) {
  return <strong><bdi>{preview.project_name}</bdi> · #<bdi>{preview.channel_name}</bdi></strong>;
}

function PublicFields({ preview }: { preview: PromotionPreview }) {
  function field(name: keyof typeof labels) {
    return <div><dt>{labels[name]}</dt><dd><bdi>{preview[name] || "未填写"}</bdi></dd></div>;
  }
  return <>
    <h3><Destination preview={preview} /> 将收录以下内容</h3>
    <dl className="promotion-fields">
      {field("problem")}{field("decision")}{field("component")}{field("applicable_version")}{field("conditions")}
    </dl>
    <p className="document-purpose">撤销原记忆不会删除已确认的经验。如需停用，请到该频道的「项目经验」操作。</p>
  </>;
}

export function MemoryPromotion({ initial, disk, readError, reload, exit, close }: Props) {
  const modal = useRef<HTMLDialogElement>(null);
  const body = useRef<HTMLDivElement>(null);
  const focus = useRef<HTMLButtonElement>(null);
  const [source, setSource] = useState(initial);
  const [draft, setDraft] = useState(() => formFields(initial.item));
  const [step, setStep] = useState<Step>({ kind: "edit" });
  const [discard, setDiscard] = useState(false);
  const scopes = useMemoryScopes(undefined, draft);
  const latest = disk.bot_id === source.bot && !disk.conflict ?
    disk.items.find(item => item.id === source.item.id && activeMemory(item)) : undefined;
  const stale = !latest || disk.revision !== source.revision || latest.source_revision !== source.item.source_revision;
  const blocked = !!readError || stale;
  const pending = step.kind === "pending";
  const saved = step.kind === "saved";
  const saving = step.kind === "saving";
  const preview = "preview" in step ? step.preview : undefined;
  const dirty = !saved && (pending || saving || !!draft.problem || !!draft.component || !!draft.applicable_version ||
    !!draft.conditions || draft.decision !== source.item.content || draft.project_id !== (source.item.project_id ?? "") ||
    draft.channel_id !== (source.item.channel_id ?? ""));
  const valid = !scopes.loading && !scopes.error && scopes.projects.has(draft.project_id) && scopes.channels?.has(draft.channel_id) &&
    (!source.item.project_id || source.item.project_id === draft.project_id) &&
    (!source.item.channel_id || source.item.channel_id === draft.channel_id) &&
    draft.problem.trim() && draft.decision.trim() && draft.component.trim() && draft.applicable_version.trim();

  useLayoutEffect(() => {
    const dialog = modal.current!;
    dialog.showModal();
    return () => dialog.close();
  }, []);

  useLayoutEffect(() => {
    if (body.current) body.current.scrollTop = 0;
    if (focus.current) focus.current.focus();
    else body.current?.querySelector<HTMLElement>("select:enabled, input:enabled")?.focus();
  }, [step.kind, discard, source.revision]);

  useLayoutEffect(() => {
    exit.current = cancel;
    return () => { exit.current = null; };
  });

  useEffect(() => {
    if (!dirty) return;
    const warn = (event: BeforeUnloadEvent) => event.preventDefault();
    window.addEventListener("beforeunload", warn);
    return () => window.removeEventListener("beforeunload", warn);
  }, [dirty]);

  useEffect(() => () => {
    if (step.kind === "loading") step.controller.abort();
  }, [step]);

  function finish() {
    modal.current?.close();
    close();
  }

  function cancel() {
    if (saving) return;
    if (step.kind === "loading") {
      step.controller.abort();
      setStep({ kind: "edit" });
    }
    if (discard) setDiscard(false);
    else if (dirty) setDiscard(true);
    else finish();
  }

  function fail(error: unknown) {
    setStep({ kind: "edit", error: errorText(error) });
    if (error instanceof ApiError && [403, 404, 409, 412, 428].includes(error.status)) {
      reload();
      scopes.retry();
    }
  }

  async function review() {
    if (blocked || !valid || step.kind !== "edit") return;
    const controller = new AbortController();
    setStep({ kind: "loading", controller });
    try {
      const result = await previewPromotion(source, draft, controller.signal);
      if (!controller.signal.aborted) setStep({ kind: "review", preview: result });
    } catch (error) {
      if (!controller.signal.aborted) fail(error);
    }
  }

  async function confirm() {
    if (!pending && (step.kind !== "review" || blocked)) return;
    const { preview } = step;
    const key = pending ? step.key : crypto.randomUUID();
    setStep({ kind: "saving", preview });
    try {
      await confirmPromotion(preview, key);
      setStep({ kind: "saved", preview });
    } catch (error) {
      if (error instanceof ApiError && error.status >= 400 && error.status < 500) fail(error);
      else setStep({ kind: "pending", preview, key, error: errorText(error) });
    }
  }

  function resume(item: MemoryItem) {
    setSource({ bot: disk.bot_id, revision: disk.revision, item });
    const project_id = item.project_id ?? draft.project_id;
    setDraft({ ...draft, project_id, channel_id: item.channel_id ?? (project_id === draft.project_id ? draft.channel_id : "") });
    setStep({ kind: "edit" });
    scopes.retry();
  }

  return <dialog className="ui-dialog memory-promotion" ref={modal} aria-label="提升为项目经验"
    onCancel={event => { event.preventDefault(); cancel(); }}
    onKeyDown={event => {
      if (event.key !== "Escape") return;
      event.stopPropagation();
      if (event.target instanceof HTMLSelectElement) return;
      event.preventDefault();
      if (!event.nativeEvent.isComposing && event.nativeEvent.keyCode !== 229) cancel();
    }}>
    <header className="ui-dialog-header"><h2>提升为项目经验</h2></header>
    <div className="ui-dialog-body ws-stack" ref={body}>
      {saved ? <p role="status">已提升为项目经验。可在 <Destination preview={step.preview} /> 的「项目经验」中查看或停用。</p> :
        discard ? <p role="alert">{pending ? "写入结果尚未确认。退出后无法重试原请求，请先到目标频道核对项目经验。" :
          "将放弃这份项目经验草稿，不会更改记忆或在频道留言。"}</p> : <>
        {preview ? <PublicFields preview={preview} /> :
          <PromotionForm source={source.item} draft={draft} scopes={scopes} disabled={step.kind === "loading"}
            edit={fields => { setDraft(fields); setStep({ kind: "edit" }); }} />}
        <TechnicalFacts label="查看来源与目标标识" rows={[
          ["Bot ID", source.bot], ["记忆 ID", source.item.id], ["来源版本", source.item.source_revision],
          ["项目 ID", preview?.project_id ?? draft.project_id], ["频道 ID", preview?.channel_id ?? draft.channel_id],
        ]} />
      </>}
    </div>
    <footer className="ui-dialog-footer">
      {!discard && !saved && <>
        {preview && <p className="promotion-impact">{preview.notice ?
          <>确认后，将在 <strong>#{preview.channel_name}</strong> 留下一条系统确认记录，不会唤醒成员。<bdi>{preview.notice}</bdi></> :
          <>复用原始消息 <code>{preview.original_message_id}</code>，不会新增频道消息或唤醒成员。</>}</p>}
        {"error" in step && step.error && <p role="alert">{step.error}
          {pending ? "原请求仅在本次编辑期间保留。" : "草稿已保留，请核对后重新预览。"}</p>}
        {!pending && !saving && (readError ? <p role="alert">{readError}
          <button type="button" className="button-link" onClick={reload}>重新读取记忆</button></p> :
          stale && <div role="alert">记忆已变更，草稿已保留。{latest ? <>
            <bdi className="memory-text">最新记忆　{latest.content}</bdi>
            <button type="button" className="button-link" disabled={step.kind === "loading"} onClick={() => resume(latest)}>
              保留草稿并按最新版本编辑</button></> : "原条目已不可用，请复制草稿后取消。"}</div>)}
      </>}
      <div className="button-row">
        {saved ? <button type="button" className="primary" ref={focus} onClick={finish}>完成</button> : discard ? <>
          <button type="button" className="button-secondary" ref={focus} onClick={cancel}>继续编辑</button>
          <button type="button" className="danger-solid" onClick={finish}>{pending ? "放弃重试并退出" : "放弃草稿"}</button>
        </> : <>
          <button type="button" className="button-ghost" disabled={saving} onClick={cancel}>取消</button>
          {pending ? <button type="button" className="primary" ref={focus} onClick={confirm}>重试原请求</button> : preview ? <>
            <button type="button" className="button-secondary" ref={focus} disabled={saving}
              onClick={() => setStep({ kind: "edit" })}>返回编辑</button>
            <button type="button" className="primary" disabled={saving || blocked} onClick={confirm}>
              {saving ? "正在提升…" : "确认提升"}</button>
          </> : <button type="button" className="primary" disabled={step.kind === "loading" || !valid || blocked} onClick={review}>
            {step.kind === "loading" ? "正在预览…" : "预览提升"}</button>}
        </>}
      </div>
    </footer>
  </dialog>;
}
