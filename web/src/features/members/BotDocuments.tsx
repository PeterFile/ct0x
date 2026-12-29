import { t } from "../../i18n/members";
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

const actions = { exit: "放弃修改", merge: "确认合并", disk: "确认使用磁盘内容", restore: "确认恢复" } as const;
const titles = { user: "用户偏好", soul: "角色设定", memory: "记忆" } as const;

const purposes = {
  user: "用户偏好由工作区内所有 Bot 共享。",
  soul: "角色与行为偏好仅用于此 Bot，跨频道共享。",
  memory: "普通段落供此 Bot 跨频道参考。可单独设置每条记忆的范围和期限。",
} as const;

function DocumentLocation({ path, name }: { path: string; name: string }) {
  const [notice, setNotice] = useState("");
  async function copy() {
    try {
      await navigator.clipboard.writeText(path);
      setNotice(t("已复制路径"));
    } catch {
      setNotice(t("复制失败，请在文件详情中选择路径。"));
    }
  }
  return <div className="document-location">
    <Button type="button" variant="icon" data-tip={t("复制")} aria-description={name} aria-label={t("复制路径")} onClick={copy}><Icon name="copy" size={15} /></Button>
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
  const documents = (Object.keys(documentNames) as DocumentKind[]).map(value => ({ value, label: t(titles[value]) }));
  const content = draft?.content ?? disk?.content ?? "";
  const modified = [...dirty, ...waiting].join(t("、"));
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
    t("离开会放弃 {0} 的草稿。", modified) + (waiting.length ? t("部分写入尚未确认，离开后无法重试原请求。") : "") :
    changed ? t("磁盘内容又有变化，请重新核对。") :
    confirmation?.kind === "restore" ? t(confirmation.target.missing ? "将删除磁盘文件 {0}，恢复到版本 {1}。" : "将替换磁盘文件 {0}，恢复到版本 {1}。",
      name, confirmation.target.revision) + (draft ? t("当前草稿也会丢失。") : "") :
    confirmation?.kind === "disk" ? t(disk?.missing ? "将放弃 {0} 的草稿，保留删除状态。" : "将放弃 {0} 的草稿，保留磁盘内容。", name) :
    t("将用编辑框中的内容替换磁盘上的 {0}。请确认已合并所需修改。", name);

  return <section className="bot-documents ws-stack" aria-label={t("Bot 文档")} onKeyDown={event => {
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
        <Button type="button" variant="icon" autoFocus aria-label={t("返回 Bot 列表")} data-tip={t("返回")}
          onClick={() => leave(close)}><Icon name="back" size={16} /></Button>
        <h2>{t("{0}的文档", bot.name)}</h2>
        {!memory && disk && <>
          <DocumentLocation key={disk.path} path={disk.path} name={name} />
          <Button type="button" ref={historyButton} variant="icon" aria-expanded={history} aria-label={t("版本历史")} data-tip={t("历史")}
            onClick={() => setHistory(value => !value)}><Icon name="journal" size={16} /></Button>
        </>}
        {kind === "memory" && <Button type="button" variant="secondary" size="sm" ref={memoryButton}
          disabled={!!draft || !!pending || !!memory?.draft || !!memory?.preview || memory?.result?.kind === "pending" || !!conflict}
          onClick={() => {
            if (promotionExit.current) return promotionExit.current();
            setHistory(false);
            manage(!memory);
          }}>{memory ? t("编辑原文") : t("管理记忆")}</Button>}
      </div>
      <Tabs label={t("文档")} items={documents} value={kind} className="document-tabs" panelClassName="ws-stack" size="sm"
        activationMode="manual" focusPanel={false} onValueChange={next => {
          if (promotionExit.current) return promotionExit.current();
          select(next);
          setHistory(false);
        }}>
        {readError && <AlertBanner size="sm" variant="danger" title={readError}
          action={{ label: t("重新读取文档"), onClick: reload }} />}
        {memory ? <MemoryEntries state={memory} browse={browseMemory} edit={editMemory} save={saveMemory} busy={busy}
          preview={previewMemory}
          promotionExit={promotionExit}
          reload={reload} refresh={revision + refresh} exiting={!!confirmation} editor={editor} /> :
          !disk ? !readError && <Data data={undefined} label={t("文档")} skeleton="detail" /> : <>
          {kind === "memory" && (draft || pending || conflict) && <p className="document-purpose">{t("请先完成原文编辑，再管理记忆。")}</p>}
          {disk.invalid_backup && <p className="document-conflict" role="alert">
            {t("有一份旧文件副本超出大小限制或格式不符，尚未写入历史。请先备份，再将副本修正为 64 KiB 以内的 UTF-8 文本。")}
            <code>{disk.invalid_backup}</code>
          </p>}
          {disk.missing && !conflict && <p className="document-purpose">{t("文件已删除")}</p>}
          {history && <DocumentHistory key={disk.revision} bot={bot.id} disk={disk} disabled={locked}
            restore={target => setConfirmation({ kind: "restore", target, revision: disk.revision })} />}
          {showComparison && <AlertBanner size="sm" variant="warning" title={<>
            {disk.missing ? t("磁盘文件已删除。") : t("磁盘内容已变更。")}
            {draft ? t("草稿已保留。请在编辑框中合并修改，或使用磁盘内容。") : t("请核对磁盘内容。")}
            {disk.conflict && t("可在版本历史中查看冲突副本。")}
          </>} />}
          <div className="document-editors">
            {showComparison && <Textarea label={t("磁盘内容")} rows={10} autoGrow={false} readOnly value={disk.content}
              placeholder={disk.missing ? t("文件已删除") : t("空文件")} />}
            <Textarea ref={editor} aria-label={t("{0} 内容", name)} rows={10} autoGrow={false} spellCheck={false} autoComplete="off"
              value={content.replace(/\r\n?/g, "\n")} placeholder={t("在此编辑 Markdown 原文")} readOnly={!!pending}
              error={tooLarge && t("文档不能超过 64 KiB，请缩短内容。")} onValueChange={edit} />
          </div>
          {!busy && (result?.kind === "error" || result?.kind === "pending") &&
            <AlertBanner size="sm" variant="danger" title={<>{result.message}{pending && t(" 原请求仅在本次编辑期间保留。")}</>} />}
          <p className="document-purpose">{t(purposes[kind])}{t("适用内容会发送到执行主机和所选模型，请勿填写密钥。")}</p>
          <TechnicalFacts label={t("文件详情")} rows={[[t("文件路径"), disk.path],
            [readError ? t("上次读取版本") : t("当前版本"), <DocumentVersion file={disk} hideMissing />]]} />
          {!confirmation && <div className="button-row document-actions">
            <span role="status">{busy ? t("正在保存…") : result?.kind === "saved" ? result.message : ""}</span>
            {pending ? <Button type="button" variant="primary" onClick={() => save("retry")}>{t("重试原请求")}</Button> :
              conflict ? <>
                <Button type="button" variant="secondary" disabled={locked}
                  onClick={() => setConfirmation({ kind: "disk", revision: disk.revision })}>{t("使用磁盘内容")}</Button>
                <Button type="button" variant="primary" disabled={locked || !draft || tooLarge}
                  onClick={() => setConfirmation({ kind: "merge", revision: disk.revision })}>{t("保存合并结果")}</Button>
              </> : <Button type="button" variant="primary" disabled={locked || !draft || tooLarge}
                onClick={() => save("edit")}>{t("保存文档")}</Button>}
          </div>}
        </>}
      </Tabs>
      {!!dirty.length && <span className="document-unsaved">{t("未保存 {0}", dirty.join(t("、")))}</span>}
      {!!waiting.length && <span className="document-unsaved">{t("保存待确认 {0}", waiting.join(t("、")))}</span>}
    </fieldset>
    {confirmation && <div className="template-exit">
      <AlertBanner size="sm" variant="warning" title={warning} />
      <div className="button-row">
        <Button type="button" ref={cancel} variant="secondary" onClick={continueEditing}>{t("继续编辑")}</Button>
        {!changed && <Button type="button" variant={confirmation.kind === "merge" ? "primary" : "destructive"}
          disabled={confirmation.kind !== "exit" && locked} onClick={confirm}>{t(actions[confirmation.kind])}</Button>}
      </div>
    </div>}
  </section>;
}
