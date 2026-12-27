import { useLayoutEffect, useRef, useState } from "react";
import { documentNames, type BotDocument, type DocumentKind } from "../../api/botDocuments";
import type { Bot } from "../../api/types";
import { Icon } from "../../Icon";
import { useSettingsExit } from "../../shell/settingsExit";
import { PageHeader } from "../../ui/PageHeader";
import { Tabs } from "../../ui/Tabs";
import { MemoryEntries } from "./MemoryEntries";
import { DocumentHistory, DocumentVersion } from "./DocumentHistory";
import { useBotDocuments } from "./useBotDocuments";
import "./bot-documents.css";

type Confirmation = { kind: "exit"; leave: () => void } |
  { kind: "merge" | "disk"; revision: string } | { kind: "restore"; revision: string; target: BotDocument };

const actions = { exit: "放弃修改", merge: "确认合并", disk: "确认使用磁盘内容", restore: "确认恢复" };
const documents = (Object.keys(documentNames) as DocumentKind[]).map(value => ({ value, label: documentNames[value] }));

const purposes = {
  user: "用户偏好由工作区内所有 Bot 共享。",
  soul: "角色与行为偏好仅用于此 Bot，跨频道共享。",
  memory: "普通段落供此 Bot 跨频道参考。可在「管理记忆」中限定范围和期限。请保留成对的条目标记。",
};

function DocumentLocation({ path }: { path: string }) {
  const [notice, setNotice] = useState("");
  async function copy() {
    try {
      await navigator.clipboard.writeText(path);
      setNotice("已复制路径");
    } catch {
      setNotice("复制失败，请手动选择路径。");
    }
  }
  return <div className="document-location">
    <code>{path}</code>
    <button type="button" className="icon-button" aria-label="复制路径" onClick={copy}><Icon name="copy" size={15} /></button>
    {notice && <span role="status">{notice}</span>}
  </div>;
}

export function BotDocuments({ bot, close, revision = 0 }: { bot: Pick<Bot, "id" | "name">; close: () => void; revision?: number }) {
  const { kind, select, file, busy, dirty, waiting, pending, conflict, edit, save, reload, refresh,
    memory, manage, browseMemory, editMemory, previewMemory, saveMemory } = useBotDocuments(bot.id);
  const { disk, draft, readError, result } = file;
  const [history, setHistory] = useState(false);
  const [confirmation, setConfirmation] = useState<Confirmation>();
  const cancel = useRef<HTMLButtonElement>(null);
  const historyButton = useRef<HTMLButtonElement>(null);
  const editor = useRef<HTMLTextAreaElement>(null);
  const memoryButton = useRef<HTMLButtonElement>(null);
  const promotionExit = useRef<(() => void) | null>(null);
  const name = documentNames[kind];
  const content = draft?.content ?? disk?.content ?? "";
  const modified = [...dirty, ...waiting].join("、");
  const tooLarge = new TextEncoder().encode(content).byteLength > 65536;
  const locked = !!pending || !!readError;
  const changed = confirmation && confirmation.kind !== "exit" && confirmation.revision !== disk?.revision;

  useLayoutEffect(() => {
    if (confirmation) cancel.current?.focus();
  }, [confirmation]);

  function continueEditing() {
    setConfirmation(undefined);
    requestAnimationFrame(() => (editor.current ?? memoryButton.current)?.focus());
  }

  function leave(action: () => void) {
    if (busy) return;
    if (promotionExit.current) return promotionExit.current();
    if (confirmation) continueEditing();
    else if (modified) setConfirmation({ kind: "exit", leave: action });
    else action();
  }

  useSettingsExit(leave);

  function confirm() {
    if (!confirmation || changed) return;
    setConfirmation(undefined);
    if (confirmation.kind === "exit") return confirmation.leave();
    if (confirmation.kind === "restore") {
      setHistory(false);
      void save(confirmation.target);
    } else void save(confirmation.kind === "disk" ? "disk" : "edit");
    requestAnimationFrame(() => editor.current?.focus());
  }

  const warning = confirmation?.kind === "exit" ?
    "离开会放弃 " + modified + " 的草稿。" + (waiting.length ? "部分写入尚未确认，离开后无法重试原请求。" : "") :
    changed ? "磁盘内容又有变化，请重新核对。" :
    confirmation?.kind === "restore" ? "将" + (confirmation.target.missing ? "删除磁盘文件 " : "替换磁盘文件 ") +
      name + "，恢复到版本 " + confirmation.target.revision + "。" + (draft ? "当前草稿也会丢失。" : "") :
    confirmation?.kind === "disk" ? "将放弃 " + name + " 的草稿，" + (disk?.missing ? "保留删除状态。" : "保留磁盘内容。") :
    "将用编辑框中的内容替换磁盘上的 " + name + "。请确认已合并所需修改。";

  return <section className="bot-documents ws-stack" aria-label="Bot 文档" onKeyDown={event => {
    if (event.key !== "Escape" || event.nativeEvent.isComposing || event.nativeEvent.keyCode === 229) return;
    event.preventDefault();
    event.stopPropagation();
    if (confirmation) continueEditing();
    else if (history) {
      setHistory(false);
      historyButton.current?.focus();
    } else if (memory?.preview && memory.result?.kind !== "pending") {
      previewMemory();
    } else if (memory && !memory.draft && memory.result?.kind !== "pending") {
      manage(false);
      memoryButton.current?.focus();
    } else leave(close);
  }}>
    {confirmation && <div className="template-exit">
      <p role="alert">{warning}</p>
      <div className="button-row">
        <button type="button" ref={cancel} className="button-secondary" onClick={continueEditing}>继续编辑</button>
        {!changed && <button type="button" className={confirmation.kind === "merge" ? "primary" : "danger"}
          disabled={confirmation.kind !== "exit" && locked} onClick={confirm}>{actions[confirmation.kind]}</button>}
      </div>
    </div>}
    <fieldset className="ws-stack" disabled={busy || !!confirmation} aria-busy={busy}>
      <PageHeader rowClassName="page-heading" title={<h2>{bot.name}的文档</h2>}
        actions={<button type="button" className="button-secondary" autoFocus onClick={() => leave(close)}>返回 Bot 列表</button>} />
      <Tabs label="文档" items={documents} value={kind} className="document-tabs" panelClassName="ws-stack"
        activationMode="manual" focusPanel={false} onValueChange={next => { select(next); setHistory(false); }}>
        {kind === "memory" && <PageHeader rowClassName="page-heading" title={<h3>{memory ? "管理记忆" : "Markdown 原文"}</h3>}
          actions={<button type="button" className="button-secondary" ref={memoryButton}
            disabled={!!draft || !!pending || !!memory?.draft || !!memory?.preview || memory?.result?.kind === "pending" || !!conflict}
            onClick={() => { setHistory(false); manage(!memory); }}>{memory ? "编辑原文" : "管理记忆"}</button>} />}
        {!memory && <p className="document-purpose">{purposes[kind]}可直接修改磁盘文件，界面会自动同步。适用内容会发送到 Bot 所在的执行主机和所选模型，请勿填写密钥。
          {kind === "memory" && (draft || pending || conflict) && "请先完成原文编辑，再管理记忆。"}
        </p>}
        {readError && <div role="alert">{readError}
          <button type="button" className="button-link" onClick={reload}>重新读取文档</button>
        </div>}
        {memory ? <MemoryEntries state={memory} browse={browseMemory} edit={editMemory} save={saveMemory} busy={busy}
          preview={previewMemory}
          promotionExit={promotionExit}
          reload={reload} refresh={revision + refresh} exiting={!!confirmation} editor={editor} /> :
          !disk ? !readError && <p role="status">正在读取文档…</p> : <>
          <DocumentLocation key={disk.path} path={disk.path} />
          {disk.invalid_backup && <p className="document-conflict" role="alert">
            有一份旧文件副本超出大小限制或格式不符，尚未写入历史。请先备份，再将副本修正为 64 KiB 以内的 UTF-8 文本。
            <code>{disk.invalid_backup}</code>
          </p>}
          <div className="page-heading">
            <DocumentVersion file={disk} />
            <button type="button" ref={historyButton} className="button-link" aria-expanded={history}
              onClick={() => setHistory(value => !value)}><Icon name="journal" size={14} />版本历史</button>
          </div>
          {history && <DocumentHistory key={disk.revision} bot={bot.id} disk={disk} disabled={locked}
            restore={target => setConfirmation({ kind: "restore", target, revision: disk.revision })} />}
          {conflict && <p className="document-conflict" role="alert">
            {disk.missing ? "磁盘文件已删除。" : "磁盘内容已变更。"}
            {draft ? "草稿已保留。请在编辑框中合并修改，或使用磁盘内容。" : "请核对磁盘内容。"}
            {disk.conflict && "可在版本历史中查看冲突副本。"}
          </p>}
          <div className="document-editors">
            {conflict && <label className="ws-field">
              <span>磁盘内容</span>
              <textarea rows={10} readOnly value={disk.content} placeholder={disk.missing ? "文件已删除" : "空文件"} />
            </label>}
            <label className="ws-field">
              <span>{name} 内容</span>
              <textarea ref={editor} rows={10} spellCheck={false} autoComplete="off" value={content.replace(/\r\n?/g, "\n")}
                placeholder="在此编辑 Markdown 原文" readOnly={!!pending} aria-invalid={tooLarge || undefined}
                onChange={event => edit(event.currentTarget.value)} />
            </label>
          </div>
          {tooLarge && <p role="alert">文档不能超过 64 KiB，请缩短内容。</p>}
          {!busy && (result?.kind === "error" || result?.kind === "pending") &&
            <p role="alert">{result.message}{pending && " 原请求仅在本次编辑期间保留。"}</p>}
          <div className="button-row document-actions">
            <span role="status">{busy ? "正在保存…" : result?.kind === "saved" ? result.message : ""}</span>
            {pending ? <button type="button" className="primary" onClick={() => save("retry")}>重试原请求</button> :
              conflict ? <>
                <button type="button" className="button-secondary" disabled={locked}
                  onClick={() => setConfirmation({ kind: "disk", revision: disk.revision })}>使用磁盘内容</button>
                <button type="button" className="primary" disabled={locked || !draft || tooLarge}
                  onClick={() => setConfirmation({ kind: "merge", revision: disk.revision })}>保存合并结果</button>
              </> : <button type="button" className="primary" disabled={locked || !draft || tooLarge}
                onClick={() => save("edit")}>保存文档</button>}
          </div>
        </>}
      </Tabs>
      {!!dirty.length && <span className="document-unsaved">未保存 · {dirty.join("、")}</span>}
      {!!waiting.length && <span className="document-unsaved">保存待确认 · {waiting.join("、")}</span>}
    </fieldset>
  </section>;
}
