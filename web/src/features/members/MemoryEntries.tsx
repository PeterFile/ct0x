import { approvalAction, t } from "../../i18n/members";
import { useId, useLayoutEffect, useMemo, useRef, useState, type RefObject } from "react";
import { memoryContent, type CandidateQuery, type MemoryAction, type MemoryCandidate,
  type MemoryFields, type MemoryItem, type PendingCandidate } from "../../api/botMemory";
import { activeMemory, type PromotionSource } from "../../api/memoryPromotion";
import { AlertBanner } from "../../ui/Alert";
import { EmptyState } from "../../ui/EmptyState";
import { Button } from "../../ui/Button";
import { Data } from "../../ui/ReadState";
import { TechnicalFacts } from "../../ui/RecordDisplay";
import { formatDateTime, timestamp } from "../../ui/format";
import { Switch } from "../../ui/Switch";
import { Input } from "../../ui/Input";
import { MemoryList } from "../../ui/MemoryList";
import { Textarea } from "../../ui/Textarea";
import { DocumentDiff, documentSources } from "./DocumentHistory";
import { CandidateStatus, MemoryCandidates, SourceDetails, useCandidates } from "./MemoryCandidates";
import { MemoryOrganization, useMemoryPage } from "./MemoryOrganization";
import { MemoryPromotion } from "./MemoryPromotion";
import { ScopeFields, useMemoryScopes, type Scopes } from "./MemoryScopes";
import { changedMemory, type MemoryDraft, type MemoryPreview, type MemoryState } from "./useBotDocuments";
import "./memory-entries.css";

function localTime(iso?: string) {
  if (!iso) return "";
  const date = new Date(iso);
  return new Date(date.getTime() - date.getTimezoneOffset() * 60000).toISOString().slice(0, 16);
}

function expiry(iso?: string) {
  return iso ? t("{0} 到期", formatDateTime(iso)) : t("长期有效");
}

function scopePurpose({ channel_id, project_id, private: privateOnly }: MemoryFields) {
  if (privateOnly) return project_id ? t("仅在此项目关联的私聊中参考。") : t("只在此 Bot 的私聊中参考。");
  return channel_id ? t("仅在此频道和子区中参考。") : project_id ? t("仅在此项目的全部频道和子区中参考。") :
    t("此 Bot 在所有项目和私聊中都能参考。");
}

function memoryDetails(item: MemoryItem, scopes: Scopes, duplicate?: boolean) {
  return {
    context: <div className="document-version">
      {item.revoked ? <strong className="document-conflict">{duplicate ? t("重复副本不生效") : t("已撤销，副本不生效")}</strong> :
        item.issue && <strong className="document-conflict">{item.issue === "expired" ? t("已过期") : t("待核对")}</strong>}
      <strong>{scopes.label(item)}</strong>
      {item.expires_at && <span>{expiry(item.expires_at)}</span>}
    </div>,
    source: <>
      <span>{documentSources[item.origin]}</span>
      <TechnicalFacts label={t("版本详情")} rows={[[t("来源版本"), item.source_revision], [t("更新时间"), timestamp(item.updated_at)]]} />
      {item.source && <SourceDetails source={item.source} scopes={scopes} />}
    </>,
  };
}

function MemoryInfo({ item, scopes, retained }: { item: MemoryItem; scopes: Scopes; retained?: boolean }) {
  const { context, source } = memoryDetails(item, scopes);
  return <>
    {context}
    {!retained && <p className="memory-text">{item.content}</p>}
    {source}
  </>;
}

type EntryAction = Exclude<MemoryAction, { action: "organize" }>;

function actionFor(draft: MemoryDraft): EntryAction {
  const { candidate, original, content, revision, project_id, channel_id, expires_at } = draft;
  const base = { base_revision: revision, content: memoryContent(content), expires_at };
  if (candidate) return { ...base, action: "approve", candidate_id: candidate.candidate_id,
    ...(project_id ? { project_id, channel_id } : { confirm_global: true }) };
  const fields = { ...base, project_id, channel_id,
    ...(draft.private || original?.private ? { private: !!draft.private } : {}) };
  return original?.issue === "conflict" ? { ...fields, action: "resolve", id: original.id } :
    { ...fields, action: "save", id: original?.id };
}

type Confirmation = { action: "discard" } | EntryAction;

function Impact({ choice, original, candidate, scopes }: {
  choice: Confirmation; original?: MemoryItem; candidate?: MemoryCandidate; scopes: Scopes;
}) {
  if (choice.action === "discard") return <>{t("将放弃这条记忆尚未保存的修改。")}</>;
  if (choice.action === "reject") return <>{t("将拒绝这条建议，不写入 MEMORY.md。拒绝后可查看记录，不能再次批准。")}
    <bdi className="memory-text">{candidate?.content}</bdi></>;
  if (choice.action === "approve") return <div className="ws-stack">
    <p>{t("将写入 MEMORY.md，仅供此 Bot 参考，不会更改行为规则或权限。 适用于 {0}，{1}。", scopes.label(choice), expiry(choice.expires_at))}{scopePurpose(choice)}</p>
    {candidate && candidate.content !== choice.content && <div>
      <h4>{t("原文与修改稿的差异")}</h4>
      <DocumentDiff before={candidate.content} after={choice.content} label={t("建议差异")} unchanged={t("与建议原文相同")} />
    </div>}
    <div>{t("批准后的内容")}<bdi className="memory-text">{choice.content}</bdi></div>
  </div>;
  if (choice.action === "undo") return <>{t("将撤销版本 ")}<code>{choice.base_revision}</code>{t(" 的上次记忆操作， 恢复当时的原文、适用范围、期限和来源。之前移除的记忆可能重新生效。")}</>;
  if (choice.action === "remove" && original?.source && !original.revoked) return <>
    {t("将撤销批准并从 MEMORY.md 移除这条参考资料。{0}将不再引用它。 系统会保留审核记录，恢复旧文件也不会重新启用。", scopes.label(original))}
    <bdi className="memory-text">{original.content}</bdi></>;
  if (choice.action === "remove") return <>{t("将从 MEMORY.md 删除这条记忆，{0}将不再引用它。", original ? scopes.label(original) : "")}
    <span className="memory-text">{original?.content}</span></>;
  return <>{t("将替换原记忆。原范围为 {0}，{1}。 保存后适用于 {2}，{3}。",
      original ? scopes.label(original) : "", expiry(original?.expires_at), scopes.label(choice), expiry(choice.expires_at))}
    {choice.private ? t("保密记忆不会在频道中使用。") :
      original?.private ? t("解除保密后，此 Bot 在所选范围内的频道中也能参考。") : !choice.project_id && t("此 Bot 在其他项目和私聊中也能参考。")}
    <span className="memory-text">{choice.content}</span></>;
}

const actions = { approve: "确认批准", reject: "确认拒绝", save: "确认保存", resolve: "确认保存",
  remove: "确认删除", undo: "确认撤销", discard: "放弃草稿" } as const;

type Props = {
  state: MemoryState;
  browse: (view?: CandidateQuery) => void;
  edit: (draft?: MemoryDraft) => void;
  preview: (next?: MemoryPreview) => void;
  save: (action: MemoryAction | "retry") => void;
  busy: boolean;
  exiting: boolean;
  refresh: number;
  reload: () => void;
  editor: RefObject<HTMLTextAreaElement | null>;
  promotionExit: RefObject<(() => void) | null>;
};

export function MemoryEntries({ state, browse, edit, preview, save, busy, exiting, refresh, reload, editor, promotionExit }: Props) {
  const { disk, draft, result, readError, view } = state;
  const [query, setQuery] = useState("");
  const matches = useMemo(() => {
    const term = query.trim().toLowerCase();
    return (disk?.items ?? []).flatMap((item, index) =>
      !term || item.content.toLowerCase().includes(term) ? [{ item, number: index + 1 }] : []);
  }, [disk?.items, query]);
  const page = useMemoryPage(matches, true);
  const candidates = useCandidates(refresh, disk?.bot_id, view);
  const scopes = useMemoryScopes(disk?.items, draft, view && candidates.page?.items);
  const [choice, setChoice] = useState<Confirmation>();
  const [selected, setSelected] = useState<string>();
  const [promotion, setPromotion] = useState<PromotionSource & { button: HTMLButtonElement }>();
  const returnPromotion = useRef<HTMLButtonElement>(null);
  const cancel = useRef<HTMLButtonElement>(null);
  const add = useRef<HTMLButtonElement>(null);
  const organize = useRef<HTMLButtonElement>(null);
  const undo = useRef<HTMLButtonElement>(null);
  const wasOrganizing = useRef(false);
  const organizing = !!state.preview;
  const conflictNotice = useRef<HTMLParagraphElement>(null);
  const conflictReason = useId();
  const expiryInput = useRef<HTMLInputElement>(null);
  const retry = useRef<HTMLButtonElement>(null);
  const trigger = useRef<HTMLButtonElement>(null);
  const active = useRef<HTMLButtonElement>(null);
  const returning = useRef(false);
  const pending = result?.kind === "pending";
  const stale = !!draft && draft.revision !== disk?.revision;
  const locked = !!readError || !!disk?.conflict || pending;
  const invalidScope = !scopes.loading && !scopes.error && !!draft && (
    !!draft.project_id && !scopes.projects.has(draft.project_id) || !!draft.channel_id && !scopes.channels?.has(draft.channel_id));
  const original = choice && "id" in choice ? disk?.items.find(item => item.id === choice.id) : undefined;
  const currentSources = useMemo(() => new Set(disk?.items.flatMap(item =>
    item.source && !item.revoked ? [item.source.candidate_id] : [])), [disk?.items]);
  const revoking = choice?.action === "remove" && original?.source && !original.revoked;
  const reviewID = choice?.action === "reject" ? choice.candidate_id : draft?.candidate?.candidate_id;
  const candidate = candidates.page?.items.find(item => item.candidate_id === reviewID);
  const queueLocked = candidates.loading || !!candidates.error || !!reviewID && !candidate;
  const target = stale ? disk?.items.find(item => item.id === draft.original?.id && !item.revoked) : undefined;
  const changed = choice && choice.action !== "discard" && choice.base_revision !== disk?.revision;
  const unavailable = scopes.loading || !!scopes.error || invalidScope || scopes.missingSource || !!draft?.candidate && queueLocked;
  const tooLarge = draft && new TextEncoder().encode(draft.content).length > 65536;
  const invalid = !draft?.content.trim() || draft.invalidDate || tooLarge;

  useLayoutEffect(() => {
    if (busy) return;
    if (!promotion && returnPromotion.current) {
      (returnPromotion.current.isConnected ? returnPromotion.current : add.current)?.focus({ preventScroll: true });
      returnPromotion.current = null;
    }
    if (exiting) {
      returning.current = true;
      setChoice(undefined);
      return;
    }
    if (organizing) {
      wasOrganizing.current = true;
      (retry.current ?? cancel.current)?.focus();
    } else if (wasOrganizing.current) {
      wasOrganizing.current = false;
      returning.current = false;
      ((result?.kind === "saved" ? undo.current : organize.current) ?? add.current)?.focus();
    } else if (choice) cancel.current?.focus();
    else if (returning.current) {
      returning.current = false;
      const previous = trigger.current?.isConnected && !trigger.current.disabled ? trigger.current : undefined;
      (retry.current ?? editor.current ?? previous ?? active.current ?? add.current)?.focus();
    }
  }, [choice, busy, exiting, draft, editor, result, organizing, promotion]);

  function start(item?: MemoryItem) {
    if (!disk || locked) return;
    const { content = "", project_id, channel_id, expires_at } = item ?? {};
    setSelected(item?.id);
    trigger.current = null;
    returning.current = true;
    edit({ original: item, revision: disk.revision, content, project_id, channel_id, expires_at, private: item?.private });
  }

  function review(item: PendingCandidate) {
    if (!disk || locked || queueLocked) return;
    setSelected(item.candidate_id);
    trigger.current = null;
    returning.current = true;
    edit({ candidate: item, revision: disk.revision, content: item.content, project_id: item.project_id, channel_id: item.channel_id });
  }

  function dismiss() {
    returning.current = true;
    setChoice(undefined);
  }

  function stop() {
    if (draft && changedMemory(draft)) setChoice({ action: "discard" });
    else {
      returning.current = true;
      edit();
    }
  }

  function confirm() {
    if (!choice || changed) return;
    dismiss();
    if (choice.action === "discard") edit();
    else save(choice);
  }

  function submit(action: MemoryAction | "retry") {
    returning.current = true;
    save(action);
  }

  function changeExpiry(value: string, valid: boolean) {
    if (!draft) return;
    const date = value ? new Date(value) : undefined;
    const iso = date && Number.isFinite(date.getTime()) ? date.toISOString() : undefined;
    edit({ ...draft, expires_at: iso, invalidDate: !valid || localTime(iso) !== value });
  }

  const controls = disk && <div className="button-row">
    {!!disk.organization?.length && <Button type="button" variant="secondary" ref={organize}
      disabled={locked || unavailable} onClick={() => preview({ base: disk,
        checked: new Set(disk.organization?.filter(item => item.reason === "duplicate").map(item => item.id)) })}>
      {t("整理记忆")}</Button>}
    {disk.can_undo && <Button type="button" variant="secondary" ref={undo} disabled={locked}
      onClick={event => { trigger.current = event.currentTarget; setChoice({ action: "undo", base_revision: disk.revision }); }}>
      {t("撤销上次操作")}</Button>}
    <Button type="button" variant={choice || exiting ? "secondary" : "primary"} ref={add} disabled={locked} onClick={() => start()}>{t("新增记忆")}</Button>
  </div>;

  return <section aria-label={t("记忆条目")} className="memory-entries ws-stack" onKeyDown={event => {
    if (event.key === "Escape" && event.target instanceof HTMLSelectElement) {
      event.stopPropagation();
      return;
    }
    if (event.key !== "Escape" || event.nativeEvent.isComposing || event.nativeEvent.keyCode === 229 ||
        (!choice && (!draft || pending))) return;
    event.preventDefault();
    event.stopPropagation();
    if (choice) dismiss();
    else stop();
  }}>
    {readError && <AlertBanner size="sm" variant="danger" title={readError}
      action={{ label: t("重新读取记忆"), onClick: reload }} />}
    {!disk && !readError && <Data data={undefined} label={t("记忆")} skeleton="rows" />}
    {disk && <>
      {disk.conflict && <p role="alert" className="document-conflict">
        {t("MEMORY.md 有冲突，已暂停使用。")}{draft && !pending && t("请先复制草稿并取消编辑。")}
        {t("请返回「编辑原文」核对磁盘内容和成对的条目标记。")}
      </p>}
      {scopes.loading && <p role="status">{t("正在读取项目和频道…")}</p>}
      {scopes.error && <AlertBanner size="sm" variant="danger" title={t("项目或频道读取失败，{0}", scopes.error)}
        action={{ label: t("重新读取范围"), onClick: scopes.retry }} />}
      {choice && <div className="template-exit">
        <div role="alert" className={!changed && choice.action === "approve" ? "memory-approval" : undefined}>
          {changed ? t("文档已变更，请重新核对。") :
          <Impact choice={choice} original={original} candidate={candidate} scopes={scopes} />}</div>
        <div className="button-row">
          <Button type="button" variant="secondary" ref={cancel} onClick={dismiss}>{draft ? t("继续编辑") : t("取消")}</Button>
          {!changed && <Button type="button"
            variant={choice.action === "save" || choice.action === "resolve" || choice.action === "approve" ? "primary" : "destructive"}
            disabled={choice.action === "reject" ? queueLocked || !!readError : choice.action !== "discard" && (locked || !!draft && unavailable)}
            onClick={confirm}>{revoking ? approvalAction("确认撤销") : t(actions[choice.action])}</Button>}
        </div>
      </div>}
      {!busy && (pending || result?.kind === "error") && <div role="alert">{result.message}
        {pending && <>{t("原请求仅在本次编辑期间保留。")}
          <Button type="button" variant="link" ref={retry} onClick={() => submit("retry")}>{t("重试原请求")}</Button></>}
      </div>}
      {busy ? <p role="status">{t("正在保存…")}</p> : result?.kind === "saved" && <p role="status">{result.message}</p>}
      {state.preview ? <MemoryOrganization preview={state.preview}
        update={preview} cancel={cancel} save={save} pending={pending} disabled={locked || unavailable}
        info={(item, retained) => <MemoryInfo item={item} scopes={scopes} retained={retained} />} /> :
      <fieldset className="ws-stack" hidden={!!promotion} disabled={!!choice || pending || !!promotion}>
        {!draft && <MemoryCandidates disk={disk} scopes={scopes} candidates={candidates} view={view} browse={browse} active={active}
          actions={item => <div className="button-row">
            <Button type="button" variant="ghost" className="danger-ghost" disabled={!!readError || queueLocked}
              onClick={event => {
                trigger.current = event.currentTarget;
                setChoice({ action: "reject", candidate_id: item.candidate_id, base_revision: disk.revision });
              }}>{t("拒绝")}</Button>
            <Button type="button" variant="secondary" disabled={locked || queueLocked}
              ref={item.candidate_id === selected ? trigger : undefined} onClick={() => review(item)}>{t("审核记忆")}</Button>
          </div>} />}
        {draft ? <div className="ws-form">
          {stale && !pending && <div className="ws-stack">
            <p role="alert" className="document-conflict" tabIndex={-1} ref={conflictNotice}>
              {t("文档已变更，草稿已保留。请核对最新内容后再保存。")}
            </p>
            {target ? <div className="memory-item"><h4>{t("最新记忆")}</h4><MemoryInfo item={target} scopes={scopes} /></div> :
              draft.original && <p>{t("找不到原条目。请先复制草稿，再取消编辑并核对列表。")}</p>}
            {(!draft.original || target) && <div className="button-row">
              <Button type="button" variant="secondary" disabled={locked} onClick={() => {
                returning.current = true;
                edit(draft.candidate ? { ...draft, revision: disk.revision } : { ...draft, revision: disk.revision, original: target });
              }}>
                {t("保留草稿并按最新版本编辑")}</Button>
            </div>}
          </div>}
          {draft.original && <div className="memory-item">
            <h4>{draft.original.issue === "conflict" ? t("待核对的记忆暂不生效，请确认内容、范围和期限。") : t("原记忆")}</h4>
            <MemoryInfo item={draft.original} scopes={scopes} />
          </div>}
          {draft.candidate && <div className="memory-item">
            <h4>{t("建议原文 ")}{pending ? t("正在确认是否保存") : t("未生效")}</h4>
            <bdi className="memory-text">{draft.candidate.content}</bdi>
            <SourceDetails source={draft.candidate} scopes={scopes} />
            <CandidateStatus candidates={candidates} />
            {!pending && !candidates.loading && !candidates.error && !candidate && <p role="alert">
              {t("本页已找不到这条待审核建议。草稿已保留，请先复制草稿，再取消编辑并核对审核记录。")}
            </p>}
          </div>}
          <Textarea label={t("记忆内容")} rows={5} autoGrow={false} ref={editor} spellCheck={false} autoComplete="off"
            value={draft.content} onValueChange={content => edit({ ...draft, content })} />
          <ScopeFields draft={draft} edit={edit} scopes={scopes} />
          {!draft.candidate && <Switch size="sm" checked={!!draft.private} label={t("保密，仅供此 Bot 私聊参考")}
            disabled={!!draft.channel_id} onCheckedChange={checked => edit({ ...draft, private: checked })} />}
          {scopes.missingSource ? <AlertBanner size="sm" variant="warning" title={t("来源项目或频道不可用，无法批准。可取消编辑后拒绝这条建议。")} /> :
            invalidScope && <AlertBanner size="sm" variant="warning" title={t("原项目或频道不可用，请重新选择范围。")} />}
          <div className="memory-expiry">
            <Input type="datetime-local" label={t("到期时间")} ref={expiryInput} value={localTime(draft.expires_at)}
              validation={draft.invalidDate ? "error" : "none"}
              onChange={event => changeExpiry(event.currentTarget.value, event.currentTarget.validity.valid)} />
            {(draft.expires_at || draft.invalidDate) && <Button type="button" variant="link"
              onClick={() => { changeExpiry("", true); expiryInput.current?.focus(); }}>{t("清除期限")}</Button>}
          </div>
          <p className="document-purpose">{t("使用本地时间，留空长期有效。")}
            {draft.expires_at && Date.parse(draft.expires_at) <= Date.now() && t("保存后这条记忆将标为已过期。")}
            {scopePurpose(draft)}</p>
          {draft.invalidDate && <AlertBanner size="sm" variant="danger" title={t("请填写有效的本地日期和时间。")} />}
          {tooLarge && <AlertBanner size="sm" variant="danger" title={t("文档不能超过 64 KiB，请缩短内容。")} />}
          {stale && !pending && <div className="document-conflict">
            <span id={conflictReason}>{t("文档已变更，请先核对。")}</span>
            <Button type="button" variant="link" onClick={() => {
              conflictNotice.current?.focus();
              conflictNotice.current?.scrollIntoView?.({ block: "center" });
            }}>{t("查看最新内容")}</Button>
          </div>}
          <div className="button-row">
            <Button type="button" variant="secondary" onClick={stop}>{t("取消编辑")}</Button>
            <Button type="button" variant={choice || exiting ? "secondary" : "primary"} disabled={locked || stale || invalid || unavailable}
              aria-describedby={stale && !pending ? conflictReason : undefined}
              onClick={() => draft.original || draft.candidate ? setChoice(actionFor(draft)) : submit(actionFor(draft))}>
              {draft.candidate ? t("批准为参考") : t("保存记忆")}</Button>
          </div>
        </div> : !view && <>
          {!disk.items.length && controls}
          {!disk.items.length && !disk.conflict && <EmptyState compact announce={false}
            title={t("暂无记忆")} description={t("在私聊里说“记住并保密，周报周五归档”，或问“这次用了哪些记忆？”")} />}
          {!!disk.items.length && <MemoryList title={t("记忆列表")} first={page.first} actions={controls}
            count={query.trim() ? t("匹配 {0} 条，共 {1} 条", matches.length, disk.items.length) : undefined}
            search={{ value: query, onChange: value => { setQuery(value); page.reset(); } }}
            pagination={page.controls && <div className="memory-organization-actions">{page.controls}</div>}
            items={page.visible.map(({ item, number }) => ({
              id: item.id, label: t("记忆 {0}", number), text: item.content,
              ...memoryDetails(item, scopes, item.revoked && !!item.source && currentSources.has(item.source.candidate_id)),
              actions: <div className="button-row">
                {!locked && activeMemory(item) && scopes.available(item) && <Button type="button" variant="link"
                  onClick={event => setPromotion({ bot: disk.bot_id, revision: disk.revision, item, button: event.currentTarget })}>
                  {t("提升为项目经验")}</Button>}
                {!item.revoked && <Button type="button" variant="link" disabled={locked}
                  ref={item.id === selected || selected && item.source?.candidate_id === selected ? trigger : undefined} onClick={() => start(item)}>
                  {item.issue === "conflict" ? t("核对记忆") : t("编辑记忆")}</Button>}
                <Button type="button" variant="ghost" className="danger-ghost" disabled={locked}
                  onClick={event => { trigger.current = event.currentTarget;
                    setChoice({ action: "remove", base_revision: disk.revision, id: item.id }); }}>
                  {item.revoked ? t("移除副本") : item.source ? t("撤销批准") : t("删除记忆")}</Button>
              </div>,
            }))} />}
        </>}
      </fieldset>}
      {promotion && <MemoryPromotion initial={promotion} disk={disk} readError={readError} reload={reload}
        exit={promotionExit} close={() => {
          returnPromotion.current = promotion.button;
          setPromotion(undefined);
        }} />}
    </>}
  </section>;
}
