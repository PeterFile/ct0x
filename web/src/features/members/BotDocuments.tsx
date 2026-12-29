import { useLayoutEffect, useRef, useState } from "react";
import { documentNames, type BotDocument, type DocumentKind } from "../../api/botDocuments";
import type { Bot } from "../../api/types";
import { Icon } from "../../Icon";
import { useSettingsExit } from "../../shell/settingsExit";
import { AlertBanner } from "../../ui/Alert";
import { Button } from "../../ui/Button";
import { Data } from "../../ui/ReadState";
import { TechnicalFacts } from "../../ui/RecordDisplay";
import { Tabs } from "../../ui/Tabs";
import { Textarea } from "../../ui/Textarea";
import { MemoryEntries } from "./MemoryEntries";
import { DocumentHistory, DocumentVersion } from "./DocumentHistory";
import { useBotDocuments } from "./useBotDocuments";
import "./bot-documents.css";

type Confirmation = { kind: "exit"; leave: () => void } |
  { kind: "merge" | "disk"; revision: string } | { kind: "restore"; revision: string; target: BotDocument };

const actions = { exit: "放弃修改", merge: "确认合并", disk: "确认使用磁盘内容", restore: "确认恢复" };
const titles = { user: "用户偏好", soul: "角色设定", memory: "记忆" };
const documents = (Object.keys(documentNames) as DocumentKind[]).map(value => ({ value, label: titles[value] }));

const purposes = {
  user: "用户偏好由工作区内所有 Bot 共享。",
  soul: "角色与行为偏好仅用于此 Bot，跨频道共享。",
  memory: "普通段落供此 Bot 跨频道参考。可单独设置每条记忆的范围和期限。",
};

function DocumentLocation({ path, name }: { path: string; name: string }) {
  const [notice, setNotice] = useState("");
  async function copy() {
    try {
      await navigator.clipboard.writeText(path);
      setNotice("已复制路径");
    } catch {
      setNotice("复制失败，请在文件详情中选择路径。");
    }
  }
  return <div className="document-location">
    <Button type="button" variant="icon" data-tip="复制" aria-description={name} aria-label="复制路径" onClick={copy}><Icon name="copy" size={15} /></Button>
    {notice && <span role="status">{notice}</span>}
  </div>;
}

export function BotDocuments({ bot, close, revision = 0, initialMemory }: {
  bot: Pick<Bot, "id" | "name">; close: () => void; revision?: number; initialMemory?: boolean;
}) {
  const { kind, select, file, busy, dirty, waiting, pending, conflict, edit, save, reload, refresh,
    memory, manage, browseMemory, editMemory, previewMemory, saveMemory } = useBotDocuments(bot.id, initialMemory);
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
  const showComparison = conflict && !readError;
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
    if (promotionExit.current) promotionExit.current();
    else if (confirmation) continueEditing();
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
    <fieldset className="ws-stack" disabled={busy || !!confirmation} aria-busy={busy}>
      <div className="page-heading document-heading">
        <Button type="button" variant="icon" autoFocus aria-label="返回 Bot 列表" data-tip="返回"
          onClick={() => leave(close)}><Icon name="back" size={16} /></Button>
        <h2>{bot.name}的文档</h2>
        {!memory && disk && <>
          <DocumentLocation key={disk.path} path={disk.path} name={name} />
          <Button type="button" ref={historyButton} variant="icon" aria-expanded={history} aria-label="版本历史" data-tip="历史"
            onClick={() => setHistory(value => !value)}><Icon name="journal" size={16} /></Button>
        </>}
        {kind === "memory" && <Button type="button" variant="secondary" size="sm" ref={memoryButton}
          disabled={!!draft || !!pending || !!memory?.draft || !!memory?.preview || memory?.result?.kind === "pending" || !!conflict}
          onClick={() => {
            if (promotionExit.current) return promotionExit.current();
            setHistory(false);
            manage(!memory);
          }}>{memory ? "编辑原文" : "管理记忆"}</Button>}
      </div>
      <Tabs label="文档" items={documents} value={kind} className="document-tabs" panelClassName="ws-stack" size="sm"
        activationMode="manual" focusPanel={false} onValueChange={next => {
          if (promotionExit.current) return promotionExit.current();
          select(next);
          setHistory(false);
        }}>
        {readError && <AlertBanner size="sm" variant="danger" title={readError}
          action={{ label: "重新读取文档", onClick: reload }} />}
        {memory ? <MemoryEntries state={memory} browse={browseMemory} edit={editMemory} save={saveMemory} busy={busy}
          preview={previewMemory}
          promotionExit={promotionExit}
          reload={reload} refresh={revision + refresh} exiting={!!confirmation} editor={editor} /> :
          !disk ? !readError && <Data data={undefined} label="文档" skeleton="detail" /> : <>
          {kind === "memory" && (draft || pending || conflict) && <p className="document-purpose">请先完成原文编辑，再管理记忆。</p>}
          {disk.invalid_backup && <p className="document-conflict" role="alert">
            有一份旧文件副本超出大小限制或格式不符，尚未写入历史。请先备份，再将副本修正为 64 KiB 以内的 UTF-8 文本。
            <code>{disk.invalid_backup}</code>
          </p>}
          {disk.missing && !conflict && <p className="document-purpose">文件已删除</p>}
          {history && <DocumentHistory key={disk.revision} bot={bot.id} disk={disk} disabled={locked}
            restore={target => setConfirmation({ kind: "restore", target, revision: disk.revision })} />}
          {showComparison && <AlertBanner size="sm" variant="warning" title={<>
            {disk.missing ? "磁盘文件已删除。" : "磁盘内容已变更。"}
            {draft ? "草稿已保留。请在编辑框中合并修改，或使用磁盘内容。" : "请核对磁盘内容。"}
            {disk.conflict && "可在版本历史中查看冲突副本。"}
          </>} />}
          <div className="document-editors">
            {showComparison && <Textarea label="磁盘内容" rows={10} autoGrow={false} readOnly value={disk.content}
              placeholder={disk.missing ? "文件已删除" : "空文件"} />}
            <Textarea ref={editor} aria-label={name + " 内容"} rows={10} autoGrow={false} spellCheck={false} autoComplete="off"
              value={content.replace(/\r\n?/g, "\n")} placeholder="在此编辑 Markdown 原文" readOnly={!!pending}
              error={tooLarge && "文档不能超过 64 KiB，请缩短内容。"} onValueChange={edit} />
          </div>
          {!busy && (result?.kind === "error" || result?.kind === "pending") &&
            <AlertBanner size="sm" variant="danger" title={<>{result.message}{pending && " 原请求仅在本次编辑期间保留。"}</>} />}
          <p className="document-purpose">{purposes[kind]}适用内容会发送到执行主机和所选模型，请勿填写密钥。</p>
          <TechnicalFacts label="文件详情" rows={[["文件路径", disk.path],
            [readError ? "上次读取版本" : "当前版本", <DocumentVersion file={disk} hideMissing />]]} />
          {!confirmation && <div className="button-row document-actions">
            <span role="status">{busy ? "正在保存…" : result?.kind === "saved" ? result.message : ""}</span>
            {pending ? <Button type="button" variant="primary" onClick={() => save("retry")}>重试原请求</Button> :
              conflict ? <>
                <Button type="button" variant="secondary" disabled={locked}
                  onClick={() => setConfirmation({ kind: "disk", revision: disk.revision })}>使用磁盘内容</Button>
                <Button type="button" variant="primary" disabled={locked || !draft || tooLarge}
                  onClick={() => setConfirmation({ kind: "merge", revision: disk.revision })}>保存合并结果</Button>
              </> : <Button type="button" variant="primary" disabled={locked || !draft || tooLarge}
                onClick={() => save("edit")}>保存文档</Button>}
          </div>}
        </>}
      </Tabs>
      {!!dirty.length && <span className="document-unsaved">未保存 {dirty.join("、")}</span>}
      {!!waiting.length && <span className="document-unsaved">保存待确认 {waiting.join("、")}</span>}
    </fieldset>
    {confirmation && <div className="template-exit">
      <AlertBanner size="sm" variant="warning" title={warning} />
      <div className="button-row">
        <Button type="button" ref={cancel} variant="secondary" onClick={continueEditing}>继续编辑</Button>
        {!changed && <Button type="button" variant={confirmation.kind === "merge" ? "primary" : "destructive"}
          disabled={confirmation.kind !== "exit" && locked} onClick={confirm}>{actions[confirmation.kind]}</Button>}
      </div>
    </div>}
  </section>;
}
