import { notifyDesktop } from "../../preferences";
import { t } from "../../i18n/schedules";
import { useEffect, useLayoutEffect, useMemo, useRef, useState, type ReactNode } from "react";
import { Avatar, MemberName } from "../../Avatar";
import { Icon } from "../../Icon";
import { Disclosure } from "../../ui/Accordion";
import { AlertBanner } from "../../ui/Alert";
import { Button } from "../../ui/Button";
import { DialogSurface } from "../../ui/Dialog";
import { EmptyState } from "../../ui/EmptyState";
import { InboxTriage } from "../../ui/InboxTriage";
import { Tabs } from "../../ui/Tabs";
import { Textarea } from "../../ui/Textarea";
import { formatDateTime, formatShortDateTime } from "../../ui/format";
import { canRetryAnswer, OriginalAnswer } from "./OriginalAnswer";
import { answerSummary } from "./answerSummary";
import { ApiError, api, channelPath, errorText, getAnswerPath, pendingWrites, readLocal, removeLocal, request, streamKey, writeLocal, type ApiRequest, type Write } from "../../api/client";
import { useCatalog, useQuery } from "../../api/queries";
import type { AnswerInput, Decision, DirectChat, InboxChannel, Member, Project, Scope, Task } from "../../api/types";
import { directChatsPath, directPath } from "../../api/directChats";
import { BotPortrait } from "../members/Bots";
import { HandoverChoices, handoverContext, validHandover } from "./Handover";
import { choiceLabel, OwnerChoices, ownerPrompt, RequestedWork, validOwnerChoice } from "./OwnerChoices";
import { confirmedAnswer, sameAnswerSource, sameDirectOrigin } from "../../api/answers";
import { answerDraftKey, clearSentAnswer } from "../chat/answers";
import { Data } from "../../ui/ReadState";
import { TechnicalFacts } from "../../ui/RecordDisplay";
import { query, usePage, useWrite } from "../operations/shared";
import { projectMarks } from "../workspace/ProjectTree";
import { groupInbox, inboxReadBody, inlineDecisionKind, questionTitle, type InboxRow, type InboxSummary, type InboxTab } from "./inboxData";
import { InboxMessages } from "./InboxMessages";
import { QuestionCard, restoreQuestionDraft, type QuestionDraft } from "./QuestionCard";
import { useAnswerPlace, type AnswerPlace } from "./AnswerWorkspace";
import "./inbox.css";

const labels = { decision: "业务决定", unblock: "解除阻塞", clarification: "澄清", handover: "任务交接" } as const;
const effects: Record<string, string> = {
  get dismiss() { return t("继续讨论"); },
  get cancel() { return t("取消任务"); },
  get handover() { return t("任务交接"); },
  get continue_work() { return t("继续工作"); },
};
const initial = { text: "", option: "", member: "", permanent: false, question: undefined as QuestionDraft | undefined };
function readDraft(key: string, decision: Decision) {
  const draft = readLocal(key, initial);
  return inlineDecisionKind(decision) === "question" ? { ...initial, question: restoreQuestionDraft(decision.question, draft?.question) } : draft;
}

export function hasDecisionDraft(decision: Decision) {
  const draft = readDraft(answerDraftKey(decision), decision);
  if (!draft) return false;
  const part = draft.question;
  if (part) return !!(part.text.trim() || part.answers.some(item => item.option_ids?.length || item.text?.trim()));
  return !!((typeof draft.text === "string" && draft.text.trim()) || draft.member ||
    (draft.option && decision.question.options?.[Number(draft.option)] && !decision.unavailable_option_indices?.includes(Number(draft.option))));
}

export function useDecisionExpiry(deadline: number) {
  const [now, setNow] = useState(Date.now);
  useEffect(() => {
    if (!Number.isFinite(deadline) || deadline <= now) return;
    const timer = setTimeout(() => setNow(Date.now()), Math.min(deadline - Date.now(), 2147483647));
    return () => clearTimeout(timer);
  }, [deadline, now]);
  return !(deadline > now);
}

function DecisionTime({ value }: { value: string }) {
  const [expanded, setExpanded] = useState(false);
  return <Button type="button" variant="link" className="decision-time" aria-expanded={expanded}
    aria-label={t("创建于 {0}", formatDateTime(value))} onClick={() => setExpanded(!expanded)}>
    <time dateTime={value}>{expanded ? formatDateTime(value) : formatShortDateTime(value)}</time>
  </Button>;
}

export function pendingDecisionAnswer(decision: Decision, writes: Write[]) {
  const path = getAnswerPath(decision.id);
  return writes.find(write => {
    const input = write.body as AnswerInput | undefined;
    return write.method === "POST" && write.path === path && input?.version === decision.version && sameAnswerSource(decision, input) &&
      (!write.answerOrigin || sameDirectOrigin(decision, write.answerOrigin));
  });
}

function receiptSummary(decision: Decision) {
  const index = decision.answer_option_index ?? -1;
  const outcome = choiceLabel(decision.question, index);
  let note = decision.answers?.length ? decision.question.text : decision.answer_text;
  if (decision.kind === "decision" && !decision.question.action && outcome && note?.startsWith(outcome + "，")) {
    note = note.slice(outcome.length + 1);
  }
  const stages = { saved: t("答复已保存"), received: t("答复已接收"), resumed: t("工作已恢复") };
  return [stages[decision.answer_progress ?? "saved"], outcome,
    note === decision.question.options?.[index]?.label ? undefined : note].filter(Boolean).join(" ");
}

type Props = {
  decision: Decision;
  direct?: DirectChat;
  unavailable?: boolean;
  task?: Task;
  members?: Member[];
  inline?: boolean;
  waiting?: boolean;
  collapsed?: boolean;
  areaName?: string;
  reminder?: boolean;
  onChoose?: () => void;
  place?: AnswerPlace;
  focused?: boolean;
  onOrigin?: (target: Decision) => void;
  onOriginal?: () => void;
  onAnswer: (receipt?: Decision, issue?: string) => void;
  request?: ApiRequest;
};

export function DecisionCard({ decision, direct, unavailable: readFailed, task, members, inline, waiting, collapsed, areaName, focused, reminder, onChoose, place = "list", onOrigin, onOriginal, onAnswer, request: send = request }: Props) {
  const localKey = answerDraftKey(decision);
  const [draft, setDraft] = useState(() => readDraft(localKey, decision));
  const card = useRef<HTMLElement>(null);
  useLayoutEffect(() => {
    const synchronize = (event: Event) => {
      if (event instanceof CustomEvent && event.detail?.status === "answered" && event.detail.id === decision.id &&
          event.detail.version === decision.version) setSaved(event.detail);
      if (event.target !== card.current) setDraft(readDraft(localKey, decision));
    };
    window.addEventListener(localKey, synchronize);
    return () => window.removeEventListener(localKey, synchronize);
  }, [localKey, decision]);
  const [sending, setSending] = useState(false);
  const [failureReason, setFailure] = useState("");
  const [lookup, setLookup] = useState(0);
  const [saved, setSaved] = useState<Decision>();
  const [detailsOpen, setDetailsOpen] = useState(false);
  const [invalid, setInvalid] = useState(false);
  const cardKind = inlineDecisionKind(decision);
  const deadline = decision.status === "open" && decision.expires_at ? Date.parse(decision.expires_at) : Infinity;
  const expired = useDecisionExpiry(deadline);
  const path = getAnswerPath(decision.id);
  const pending = pendingDecisionAnswer(decision, pendingWrites());
  const pendingAnswer = pending?.body as AnswerInput | undefined;
  const receipt = decision.status === "open" && saved?.id === decision.id && saved.version === decision.version ? saved : decision;
  const question = decision.question;
  const owner = question.action === "choose_owner";
  const reselect = owner && failureReason === "原成员暂时无法接单，请重新选择负责人";
  const failure = reselect ? t("原成员暂时无法接单，请重新选择负责人") : failureReason;
  const prompt = question.action === "native_reply" ? questionTitle(question, draft.question?.index) : ownerPrompt(question);
  const handover = decision.kind === "handover";
  const unavailable = new Set(decision.unavailable_option_indices);
  const optionIndex = draft.option === "" ? -1 : Number(draft.option);
  const selectedOption = unavailable.has(optionIndex) ? undefined : question.options?.[optionIndex];
  const chosenMember = handover ? draft.member || selectedOption?.member_id : undefined;
  const text = draft.text.trim();
  const answered = receipt.status === "answered";
  const editor = useAnswerPlace(decision, place, card, focused, receipt.status === "open" && !expired && !invalid, collapsed);
  const presented = useRef(false);
  useEffect(() => {
    if (!focused) {
      presented.current = false;
      return;
    }
    const node = card.current;
    if (!node || presented.current) return;
    if (place !== "inbox") {
      node.focus();
    } else {
      if (!editor.active && !expired && !invalid) return;
      const heading = node.querySelector<HTMLElement>("h3") ?? node;
      heading.focus({ preventScroll: true });
      const scroll = node.closest(".inbox-scroll");
      node.scrollIntoView?.({ block: scroll && node.offsetHeight > scroll.clientHeight - 90 ? "start" : "nearest" });
    }
    presented.current = true;
  }, [focused, place, editor.active, expired, invalid]);
  const checking = handover && decision.channel_id && receipt.status === "open" && !expired && !invalid && editor.active;
  const original = useQuery<Task>(checking && !task && decision.task_id && place === "inbox"
    ? `${channelPath(decision)}/tasks/${encodeURIComponent(decision.task_id)}` : "", decision.version);
  const load = !!(checking && !members &&
    (lookup || decision.author_member_id === "user" || chosenMember || pendingAnswer?.member_id));
  const choices = useCatalog<Member>(load ? channelPath(decision) + "/members" : "", decision.version + lookup, send);
  const roster = members ?? choices.data;
  const transfer = handover ? handoverContext(decision, task ?? original.data, roster) : undefined;
  const permanent = !!(draft.permanent && chosenMember &&
    roster?.some(item => item.id === chosenMember && item.lifecycle === "temporary"));
  const handoverBody: AnswerInput = {
    version: decision.version,
    ...(draft.option !== "" && { option_index: optionIndex }),
    ...(chosenMember && { member_id: chosenMember, permanent }),
    ...(text && { text }),
  };
  const canAnswer = transfer ? !transfer.stale && validHandover(decision, handoverBody, roster) :
    owner ? validOwnerChoice(decision, handoverBody, roster) : !!(text || selectedOption);
  const target = chosenMember && transfer?.names.get(chosenMember)?.recipient;
  const consequence = transfer && canAnswer && (selectedOption?.effect === "cancel" ? t("确认取消后，任务将终止。") :
    selectedOption?.effect === "dismiss" ? t("答复后保留当前负责人。") :
      target ? permanent ? t("交给{0}接手并转为固定成员，答复时将核验接手资格。", target) :
        t("交给{0}接手，答复时将核验接手资格。", target) : t("答复时将核验接手资格。"));
  const busy = sending || editor.saving;
  const waitingLabel = waiting && !busy && !pending && !expired && !invalid && receipt.status === "open" ? t("等待回答") : undefined;
  const privateChat = decision.relay === "direct_chat";
  const authorId = privateChat ? decision.bot_id : decision.author_member_id;
  const kind = privateChat ? "member" : authorId === "user" ? "user" : !authorId || authorId === "platform" ? "system" : "member";
  const author = privateChat ? decision.author_name || direct?.bot_name || "Bot" : kind === "system" ? t("平台") : kind === "user" ? t("你") :
    members?.find(member => member.id === authorId)?.name || decision.author_name || t("频道成员");
  const origin = privateChat ? [t("私聊 {0}", direct?.title || decision.direct_chat_title), direct?.project_name || decision.project_name].filter(Boolean).join(" / ") :
    [receipt.project_name ?? decision.project_name, receipt.channel_name ?? decision.channel_name].filter(Boolean).join(" / ");

  function update(next: typeof draft) {
    editor.retain();
    setDraft(next);
    writeLocal(localKey, next);
    card.current?.dispatchEvent(new Event(localKey, { bubbles: true }));
  }

  async function answer() {
    if (busy || receipt.status !== "open" || !(deadline > Date.now())) return;
    if (!canAnswer || pending) return;
    if (transfer) return sendAnswer(handoverBody);
    const body: AnswerInput = { version: decision.version };
    if (text) body.text = text;
    if (selectedOption) body.option_index = optionIndex;
    await sendAnswer(body);
  }

  async function sendAnswer(input: AnswerInput) {
    if (!editor.active || busy || receipt.status !== "open" || invalid || readFailed || direct?.read_only || !(deadline > Date.now())) return;
    const body = privateChat && !pending ? {
      ...input, direct_source: { direct_chat_id: decision.direct_chat_id, message_id: decision.source_message_id },
    } : input;
    if (transfer?.stale || ((pending || privateChat) && !canRetryAnswer(decision, body, roster))) return;
    setSending(true);
    editor.setSaving(true);
    setFailure("");
    try {
      const confirmReceipt = privateChat ? (value: unknown) => confirmedAnswer(path, body, value, decision) : owner ? (value: unknown) => {
        const index = body.option_index;
        if (!confirmedAnswer(path, body, value) || !value.answer_id || value.source_message_id !== decision.source_message_id ||
            value.project_id !== decision.project_id || value.channel_id !== decision.channel_id || value.subarea_id !== decision.subarea_id ||
            value.question?.action !== "choose_owner" || index === undefined || value.answer_option_index !== index) return false;
        const selected = value.question.options?.[index];
        const expected = question.options?.[index];
        return !!selected && selected.effect === expected?.effect && selected.member_id === expected?.member_id;
      } : undefined;
      const result = await send<Decision>(path, { method: "POST", key: pending?.key, body, confirmReceipt,
        ...(privateChat && { answerOrigin: { bot_id: decision.bot_id, project_id: decision.project_id, author_turn_id: decision.author_turn_id } }),
      });
      if (!confirmedAnswer(path, body, result, decision) || (owner && !confirmReceipt?.(result))) {
        setFailure(t("服务尚未确认作答。"));
        return;
      }
      if (body.chat_source) clearSentAnswer(path, body);
      removeLocal(localKey);
      setSaved(result);
      window.dispatchEvent(new CustomEvent(localKey, { detail: result }));
      onAnswer(result);
    } catch (error) {
      if (owner && error instanceof ApiError && error.status === 412 && error.message === "原成员暂时无法接单，请重新选择负责人") {
        setFailure(error.message);
        update({ ...draft, option: "" });
        onAnswer();
        return;
      }
      setFailure(error instanceof ApiError && !error.status && pendingDecisionAnswer(decision, pendingWrites()) ? "" : errorText(error));
      if (error instanceof ApiError && [403, 404, 409, 412].includes(error.status)) {
        setInvalid(true);
        onAnswer(undefined, t("本次答复未生效，请核对最新事项和已答回执。{0}", errorText(error)));
      }
    } finally {
      setSending(false);
      editor.setSaving(false);
    }
  }

  const inbox = place === "inbox";
  const list = place === "list" && collapsed;
  const location = decision.subarea_id ? areaName ? t("子区 {0}", areaName) : t("来自子区") : t("主频道");
  const answerLink = pending || invalid || expired || readFailed ?
    (privateChat ? t("到私聊核对") : t("到频道核对")) : (privateChat ? t("到私聊作答") : t("到频道作答"));
  const receiptLink = !receipt.answer_message_id ? t("查看原提问") : privateChat ? t("查看私聊答复") : t("查看原频道答复");
  function edit() {
    onChoose?.();
    editor.edit();
  }
  const source = (origin || onOrigin || onOriginal) && <header className="decision-origin">
    {reminder && <strong className="inbox-reminder">{t("本次提醒")}</strong>}
    {privateChat ? <span>{origin}</span> : list ? <span>{location}</span> :
      inbox && decision.channel_id ? <span aria-description={origin}>{decision.subarea_id ? areaName || t("来自子区") : t("主频道")}</span> :
      origin && <span><Icon name={decision.channel_id ? "hash" : "folder"} size={16} />{origin}</span>}
    {onOriginal && <Button type="button" variant="link" onClick={onOriginal}>{t("查看原提问")}</Button>}
    {onOrigin && (!onOriginal || !answered || receipt.answer_message_id && receipt.answer_message_id !== decision.source_message_id) &&
      <Button type="button" variant="link" onClick={() => onOrigin(receipt)}>
      {answered ? receiptLink : answerLink}
    </Button>}
  </header>;
  const Card = inline ? "section" : "article";
  if (!editor.active && receipt.status === "open" && !expired && !invalid) {
    const part = draft.question;
    const choices = part?.answers.flatMap((answer, index) => answer.option_ids?.map(id =>
      question.items?.[index]?.options.find(option => option.id === id)?.label).filter(Boolean) ?? []);
    const selection = (selectedOption && choiceLabel(question, optionIndex)) || choices?.join(t("、")) || target;
    const unsent = selection || chosenMember || text || part?.text.trim() || part?.answers.some(answer => answer.text?.trim());
    const state = busy ? t("正在发送答复…") : pending ? t("答复待确认") : unsent ? [selection, t("未发送")].filter(Boolean).join(" ") : waitingLabel ?? t("待答");
    const chooseTitle = !pending && (inbox || list && !editor.duplicate);
    const locate = editor.locate && !onOriginal && (place === "task" || place === "list" || place === "summary");
    return <Card ref={card} tabIndex={-1} className="decision-card decision-compact" aria-label={inbox || list ? origin : undefined}>
      {!inline && !list && source}
      <div className="decision-compact-row">
        {place !== "channel" && place !== "subarea" && <span className="decision-compact-author">{author}</span>}
        {list && <span className="decision-location">{location}</span>}
        {(question.permission || handover) && <span className="decision-risk">{question.permission ? t("单次操作确认") : t("任务交接")}</span>}
        {chooseTitle ? <button type="button" className="decision-title" aria-description={list ? t("展开并在侧栏作答") : t("展开并在收件箱作答")}
          disabled={busy} onClick={edit}>{prompt}<Icon name="down" size={14} /></button> :
          <strong>{prompt}</strong>}
        <span className="decision-compact-state">{state}</span>
      </div>
      {(!chooseTitle || locate) && <div className="decision-compact-actions">
        {locate && <Button type="button" variant="link" onClick={editor.locate}>{t("定位原题")}</Button>}
        {!chooseTitle && <Button type="button" variant="link" disabled={busy} onClick={edit}>
          {pending ? t("核对原答复") : editor.duplicate ? t("在此作答") : t("作答")}
        </Button>}
      </div>}
      {failure && <p role="alert">{failure}</p>}
    </Card>;
  }
  const versionNeeded = !!pending || invalid || handover;
  const metadata = <div className="decision-metadata">
    {versionNeeded && <span>{t("事项版本 {0}", decision.version)}</span>}
    {versionNeeded && decision.task_revision !== undefined && <span>{t("任务版本 {0}", decision.task_revision)}</span>}
    <TechnicalFacts rows={[
      [t("私聊 ID"), privateChat ? decision.direct_chat_id : undefined],
      [t("事项 ID"), decision.id], [t("项目 ID"), decision.project_id], [t("频道 ID"), decision.channel_id], [t("任务 ID"), decision.task_id],
      [t("事项版本"), versionNeeded ? undefined : decision.version], [t("任务版本"), versionNeeded ? undefined : decision.task_revision],
    ]} />
  </div>;
  const identity = <div className="decision-author">
    {(!inline || answered) && <>
      {direct ? <BotPortrait bot={{ id: direct.bot_id, avatar: direct.bot_avatar }} size={20} /> :
        <Avatar id={authorId || decision.id} kind={kind} size={20} />}
      <MemberName id={kind === "member" ? authorId : undefined} distinguish>{author}</MemberName>
    </>}
    <span className="decision-kind" data-permission={question.permission || undefined}>{question.permission ? t("CLI 操作确认") : privateChat ? t("私聊提问") : t(labels[decision.kind])}</span>
    {(!inline || answered) && decision.created_at && <DecisionTime value={decision.created_at} />}
    {(!inline || versionNeeded) && (!answered || detailsOpen) && metadata}
  </div>;
  if (cardKind === "question" && !answered) return <Card className="decision-card question-card" ref={card} tabIndex={-1}
    aria-label={inbox || list ? origin : undefined} onFocusCapture={editor.retain}>
    {!inline && source}
    {(!inline || versionNeeded) && identity}
    <QuestionCard decision={receipt} inline={inline} waitingLabel={waitingLabel} draft={draft.question} update={question => update({ ...draft, question })}
      busy={busy} pending={pendingAnswer} invalid={invalid} unavailable={readFailed || direct?.read_only} expired={expired} submit={body => void sendAnswer(body)} />
    {failure && <p role="alert">{failure}</p>}
  </Card>;

  const body = (
    <div className="decision-body">
      {identity}
      {owner && <RequestedWork question={question} />}
      {waitingLabel ? <div className="question-heading">
        <h3>{prompt}</h3><span>{waitingLabel}</span>
      </div> : <h3 tabIndex={inbox ? -1 : undefined}>{transfer?.question ?? prompt}</h3>}
      {transfer?.scope && !answered && <p className="handover-scope">{transfer.scope}</p>}
      {transfer?.stale && !answered && <p role="alert">{t("任务版本或状态已变化，请核对最新任务和交接事项。")}</p>}
      {original.error && !answered && <p role="alert">{t("任务读取失败　{0}", original.error)}</p>}
      {!owner && question.facts && (!question.permission || !answered) && <p className="decision-facts">{question.facts}</p>}
      {receipt.answers?.length ? <p className="question-answers">{receipt.answer_text}</p> : null}
      {(expired || invalid) && !answered && <div>
        <p role="status">{expired ? t("问题已过期，无法作答。") : t("问题已失效，请核对最新事项。")}</p>
        {pendingAnswer ? <OriginalAnswer decision={decision} input={pendingAnswer} members={members} /> :
          (draft.text || selectedOption) && <p className="decision-facts">{t("未发送　{0}", [selectedOption?.label, draft.text].filter(Boolean).join(" "))}</p>}
      </div>}
      {receipt.status === "open" && !expired && !invalid && (busy ? <>
        {owner ? <>
          <OwnerChoices decision={decision} selected={pendingAnswer?.option_index ?? optionIndex} members={roster} />
          {(pendingAnswer?.text || draft.text) && <p>{pendingAnswer?.text || draft.text}</p>}
        </> : <p>{pendingAnswer ? answerSummary(pendingAnswer, question) : [selectedOption?.label || target, draft.text].filter(Boolean).join(" ")}</p>}
        {consequence && <p>{consequence}</p>}
        <p role="status">{t("正在发送答复…")}</p>
      </> : pendingAnswer ?
        <OriginalAnswer decision={decision} members={roster} input={pendingAnswer} inChat={inline}
          onRetry={transfer?.stale ? undefined : () => void sendAnswer(pendingAnswer)} /> :
        <form className="ws-form decision-form" onFocusCapture={editor.retain} onSubmit={event => { event.preventDefault(); void answer(); }}>
        {owner && <OwnerChoices decision={decision} members={roster} selected={optionIndex} failure={reselect ? failure : undefined}
          onSelect={index => { setFailure(""); update({ ...draft, option: String(index), member: "" }); }} />}
        {!handover && !owner && !!question.options?.length && <fieldset aria-label={question.text}><legend className="sr-only">{t("选项")}</legend>
          {question.options.map((option, index) => unavailable.has(index) ? null : <label key={index} className="decision-option">
            <input type="radio" name="option" checked={optionIndex === index} onChange={() => update({ ...draft, option: String(index), member: "" })} />
            <span>{option.label}{question.recommended === index && <strong>{t("（建议）")}</strong>}
              {option.effect && (effects[option.effect] ?? option.effect) !== option.label && question.action !== "handover_task" &&
                <small>{effects[option.effect] ?? option.effect}</small>}</span>
          </label>)}
        </fieldset>}
        {transfer && <HandoverChoices decision={decision} info={transfer} draft={draft} members={roster}
          loading={load && choices.revision !== decision.version + lookup} error={choices.error}
          load={() => setLookup(previous => previous + 1)} update={values => update({ ...draft, ...values })} />}
        <Textarea className="answer-note" aria-label={t("答复")} autoGrow={false} rows={question.options?.length ? 1 : 3}
          label={owner ? t("补充说明（选填）") : handover ? t("交接补充（选填）") : question.options?.length ? draft.text && t("补充或另答") : t("答复")}
          placeholder={owner ? undefined : handover ? t("补充交接说明") : question.options?.length ? t("补充或另答") : t("写下你的答复")}
          value={draft.text} onValueChange={text => update({ ...draft, text })} />
        {consequence && selectedOption?.effect !== "cancel" && <p className="handover-consequence">{consequence}</p>}
        {handover && (draft.option !== "" || draft.member) && !canAnswer && !transfer?.stale &&
          <p role="alert">{t("请重新核对接手人和当前选项。")}</p>}
        <div className="button-row">
          {(selectedOption || (owner && draft.option !== "") || (handover && (draft.member || draft.option !== ""))) && <Button type="button" variant="link" className="decision-clear"
            onClick={() => update({ ...draft, member: "", option: "", permanent: false })}>{t("清除选择")}</Button>}
          {selectedOption?.effect === "cancel" && handover
            ? <Button type="submit" variant="destructive" disabled={!canAnswer}>{t("确认取消任务")}</Button>
            : <Button type="submit" variant="primary" disabled={!canAnswer}>{t("确认答复")}</Button>}
        </div>
      </form>)}
      {receipt.status === "withdrawn" && <p className="muted">{t("事项已撤回")}</p>}
      {failure && !reselect && <p role="alert">{failure}</p>}
    </div>
  );
  const receiptFirst = answered && (inbox || list);
  return <Card className="decision-card" ref={card} tabIndex={-1} aria-label={inbox || list ? origin : undefined}>
    {!inline && !receiptFirst && source}
    {answered ? <Disclosure variant="plain" className="decision-receipt" onToggle={event => setDetailsOpen(event.currentTarget.open)}
      chevron={false} label={<>
        <Icon name="check" size={14} />
        <span role="status">{receiptSummary(receipt)}</span>
        {receipt.answered_at && <time dateTime={receipt.answered_at}>{t("答复于 {0}", detailsOpen ?
          formatDateTime(receipt.answered_at) : formatShortDateTime(receipt.answered_at))}</time>}
        <Icon name="down" size={14} />
      </>}>
      {body}
    </Disclosure> : body}
    {receiptFirst && source}
  </Card>;
}

export function ChannelReceipts({ scope, revision, members, onOrigin, onOriginal, onAnswer }: {
  scope: Scope; revision: number; members?: Member[]; onOrigin: (decision: Decision) => void;
  onOriginal: (decision: Decision) => void; onAnswer: Props["onAnswer"];
}) {
  const [open, setOpen] = useState(false);
  const heading = useRef<HTMLElement>(null);
  const receipts = usePage<Decision>({ members: [], request, revision }, open ? query(`${api}/me/pending-decisions`, {
    project_id: scope.project_id, channel_id: scope.channel_id, status: "answered",
  }) : "", undefined, false, t("下一页回执"), t("回到回执首页"));
  const page = useRef(receipts.before);
  useLayoutEffect(() => {
    if (page.current === receipts.before) return;
    page.current = receipts.before;
    if (!open) return;
    heading.current?.focus({ preventScroll: true });
    heading.current?.scrollIntoView?.({ block: "start" });
  }, [open, receipts.before]);
  const items = receipts.data?.items.filter(item => item.relay !== "direct_chat" && item.project_id === scope.project_id && item.channel_id === scope.channel_id &&
    item.status === "answered" && item.id);
  const mismatch = items?.length !== receipts.data?.items.length;
  return <Disclosure variant="plain" className="channel-receipts" onToggle={event => setOpen(event.currentTarget.open)}
    chevron={false} summaryProps={{ ref: heading }} label={<><Icon name="down" size={14} />{t("本频道已答回执")}</>}>
    {open && <>
      <Data {...receipts} label={t("频道答复回执")}>
        {mismatch && <AlertBanner size="sm" variant="warning" title={t("有回执与当前频道或答复状态不符，已隐藏。")}
          action={{ label: t("重新读取频道答复回执"), disabled: receipts.loading, onClick: receipts.retry }} />}
        {!mismatch && !items?.length && <EmptyState compact announce={false} variant="no-results"
          title={receipts.before || receipts.data?.next_cursor ? t("本页没有已答回执") : t("暂无已答回执")} />}
        {items?.map(item => <DecisionCard key={item.id + ":" + item.version} decision={item} members={members} collapsed
          onOriginal={item.source_message_id ? () => onOriginal(item) : undefined}
          onOrigin={item.answer_message_id ? onOrigin : undefined} onAnswer={onAnswer} />)}
      </Data>
      {receipts.controls}
    </>}
  </Disclosure>;
}

const tabs = { unread: "未读消息", mentions: "提及", pending: "待我处理", answered: "已答回执" } as const;
const empty = { unread: "暂无未读消息", mentions: "暂无未读提及", pending: "暂无待决事项", answered: "暂无已答回执" } as const;

type InboxProps = {
  activeTab?: InboxTab;
  onTab?: (tab: InboxTab) => void;
  items?: Decision[];
  count: number;
  waiting: ReadonlySet<string>;
  error?: string;
  revision: number;
  receiptRevision?: number;
  messageRevision: number;
  summary: InboxSummary;
  projects?: Project[];
  loading: boolean;
  messageError?: string;
  focused?: Pick<Decision, "id" | "version">;
  onOrigin: (decision: Decision) => void;
  onJump: (scope: Scope, message: string) => void;
  onDirect?: (id: string, message: string) => void;
  directError?: string;
  directChecking?: boolean;
  onRefresh?: () => void;
  onAnswer: Props["onAnswer"];
  feedback?: ReactNode;
  onRead: () => void;
  onClose: () => void;
};

function InboxDecisions({ row, target, reminder, onChoose, summary, onAnswer, onJump, onOrigin, onDirect, directChecking }: Pick<InboxProps, "onAnswer" | "onJump" | "onOrigin" | "summary" | "onDirect" | "directChecking"> & {
  row: InboxRow; target?: string; reminder: boolean; onChoose: () => void;
}) {
  return row.decisions.map(decision => <DecisionCard key={`${decision.id}:${decision.version}`} decision={decision}
    direct={row.direct} unavailable={!!row.direct && directChecking}
    place="inbox" collapsed={row.decisions.length > 1 || !!target} focused={target === answerDraftKey(decision)}
    reminder={reminder && target === answerDraftKey(decision)} onChoose={onChoose} onAnswer={onAnswer}
    areaName={decision.subarea_id ? summary.byPath.get(streamKey(channelPath(decision), decision.subarea_id))?.subarea_name : undefined}
    onOriginal={decision.relay === "direct_chat" ? () => onDirect?.(decision.direct_chat_id, decision.source_message_id) :
      decision.channel_id ? () => onJump(decision, decision.source_message_id) : undefined}
    onOrigin={decision.relay === "direct_chat" ? receipt => onDirect?.(decision.direct_chat_id, receipt.answer_message_id ?? decision.source_message_id) :
      decision.channel_id ? onOrigin : undefined} />);
}

export function InboxTrigger({ count, summary, open, onOpen, unreadError, decisionError }: {
  count: number; summary: InboxSummary; open: boolean; onOpen: () => void; unreadError?: string; decisionError?: string;
}) {
  const label = [unreadError ? t("未读消息读取失败") : t("未读消息 {0} 条", summary.unread), decisionError ? t("待答读取失败") : t("待我处理 {0} 项", count)].join(t("，"));
  return <button type="button" className="notification-button inbox-trigger" aria-label={t("收件箱")}
    aria-description={label} data-route="inbox" aria-haspopup="dialog" aria-expanded={open}
    onMouseDown={event => event.preventDefault()} onClick={onOpen}>
    <Icon name="inbox" size={16} />
    <span className="inbox-trigger-label">{t("收件箱")}</span>
    {unreadError ? <span className="inbox-unread">{t("未读未知")}</span> : summary.unread > 0 &&
      <span className="inbox-unread" role="status" aria-live="off" aria-label={t("未读消息：{0}", summary.unread)}>{t("未读 {0}", summary.unread)}</span>}
    {decisionError ? <span className="notification-count">{t("待答未知")}</span> : count > 0 &&
      <span className="notification-count" role="status" aria-live="off" aria-label={t("待我处理：{0}", count)}>{t("待答 {0}", count)}</span>}
  </button>;
}

function ChannelRow({ row, tab, expanded, busy, onMark, children }: {
  row: InboxRow; tab: InboxTab; expanded: boolean; busy: boolean;
  onMark?: () => void; children: ReactNode;
}) {
  const [open, setOpen] = useState(expanded);
  const container = useRef<HTMLDivElement>(null);
  const reveal = useRef(false);
  useLayoutEffect(() => {
    const node = container.current;
    if (!open || !reveal.current || !node || typeof ResizeObserver === "undefined") return;
    const observer = new ResizeObserver(() => {
      if (!node.querySelector("article, [role=alert]")) return;
      observer.disconnect();
      node.scrollIntoView({ block: "nearest" });
    });
    observer.observe(node);
    return () => observer.disconnect();
  }, [open]);
  const { project_name: project, channel_name: name, subarea_name: area } = row.origin;
  const label = row.direct ? t("私聊 {0}", row.direct.title) : [project, name, area].filter(Boolean).join(" / ");
  const count = row.count ? (tab === "answered" ? t("本页 {0}", row.count) : row.count) : t("写入待确认");
  const detail = !row.count ? t("写入待确认") : tab === "answered" ? t("本页 {0} 项", row.count) :
    row.waiting ? t("{0} 项可答，{1} 项待确认", row.count, row.waiting) : t("{0} 项", row.count);
  return <div className="inbox-channel" ref={container}>
    <div className="inbox-row">
      <button type="button" className="inbox-expand" aria-label={label} aria-expanded={open}
        aria-description={detail} onClick={() => { reveal.current = !open; setOpen(!open); }}>
        <Icon name="down" size={14} />
        {row.direct ? <>
          <BotPortrait bot={{ id: row.direct.bot_id, avatar: row.direct.bot_avatar }} size={20} />
          <strong>{[row.direct.title, row.direct.bot_name, row.direct.project_name].filter(Boolean).join(" · ")}</strong>
        </> : <strong>{!name && <Icon name="folder" size={14} />}{name || project || t("未命名项目")}{area && " " + area}</strong>}
        <span className="inbox-count" data-waiting={!!row.waiting || undefined}>{count}
          {row.count > 0 && row.waiting > 0 && t(" 可答 {0} 待确认", row.waiting)}</span>
      </button>
      {onMark && <Button type="button" variant="ghost" size="xs" className="inbox-mark" disabled={busy} aria-label={t("标为已读 {0}", label)} onClick={onMark}>
        <Icon name="check" size={14} />{t("标为已读")}
      </Button>}
    </div>
    {open && <div className="inbox-detail">{children}</div>}
  </div>;
}

export function Inbox({ items, count, waiting, error, revision, receiptRevision = revision, messageRevision, summary, projects, loading, messageError,
  focused, onOrigin, onJump, onDirect, directError, directChecking, onRefresh, onAnswer, onRead, onClose, feedback, activeTab, onTab }: InboxProps) {
  const [target, setTarget] = useState(focused && answerDraftKey(focused));
  const [reminder, setReminder] = useState(!!focused);
  useEffect(() => {
    if (!reminder) return;
    const timer = window.setTimeout(() => setReminder(false), 4500);
    return () => window.clearTimeout(timer);
  }, [reminder]);
  const [localTab, setLocalTab] = useState<InboxTab>(() => focused || items?.length || !summary.unread ? "pending" : "unread");
  const tab = activeTab ?? localTab;
  const setTab = onTab ?? setLocalTab;
  const dialog = useRef<HTMLDialogElement>(null);
  const receipts = usePage<Decision>({ members: [], request, revision: receiptRevision }, tab === "answered" ? `${api}/me/pending-decisions?status=answered` : "");
  const decisions = tab === "answered" ? receipts.data?.items : items;
  const messages = tab === "unread" || tab === "mentions";
  const direct = tab === "unread" ? summary.direct : [];
  const failure = messages ? messageError : tab === "answered" ? receipts.error : error;
  const missing = !failure && tab === "pending" && target && items && !items.some(item => answerDraftKey(item) === target);
  function clearTarget() {
    setTarget(undefined);
    setReminder(false);
  }
  const sections = groupInbox(tab, summary, decisions ?? [], waiting);
  const marks = useMemo(() => projectMarks(projects ?? []), [projects]);
  const write = useWrite(request, onRead);
  const [mark, setMark] = useState("");
  const [result, setResult] = useState<"saved" | "unknown" | "failed">();
  useEffect(() => {
    if (result !== "saved") return;
    const timer = window.setTimeout(() => setResult(undefined), 3200);
    return () => window.clearTimeout(timer);
  }, [result]);
  const totals = { unread: summary.unread, mentions: summary.mentions, pending: count, answered: 0 };
  const categories = (Object.keys(tabs) as InboxTab[]).map(value => ({
    value, label: t(tabs[value]), count: totals[value] || undefined,
  }));

  const [prior] = useState(() => document.activeElement instanceof HTMLElement && document.activeElement !== document.body
    ? document.activeElement : document.querySelector<HTMLElement>('[data-route="inbox"]'));
  useLayoutEffect(() => {
    const node = dialog.current!;
    node.querySelector<HTMLElement>('[role="tab"][aria-selected="true"]')?.focus();
    return () => {
      if (prior?.isConnected) return;
      if (node.open) node.close();
      document.querySelector<HTMLElement>('[data-route="inbox"]')?.focus({ preventScroll: true });
    };
  }, [prior]);

  async function markRead(source?: InboxChannel | DirectChat) {
    if (write.busy) return;
    const channels = source ? "channel_id" in source ? [source] : [] : summary.channels;
    const chats = source ? "bot_id" in source ? [source] : [] : direct;
    const targets = [
      ...(channels.length ? [{ path: `${api}/me/inbox/read`, body: inboxReadBody(channels) }] : []),
      ...chats.map(chat => ({ path: directPath(chat.id) + "/read", body: { through_message_id: chat.last_message_id } })),
    ];
    const label = !source ? t("全部未读消息") : "bot_id" in source ? t("私聊 {0}", source.title) :
      [source.project_name, source.channel_name, source.subarea_name].filter(Boolean).join(" / ");
    setMark(label);
    setResult(undefined);
    for (const { path, body } of targets) {
      const saved = await write.send(path, "POST", body, source ? t("{0} 已标为已读", label) : t("已标为已读"), error => {
        setResult(error instanceof ApiError && (!error.status || error.status >= 500) ? "unknown" : "failed");
        if (error instanceof ApiError && [403, 404, 409].includes(error.status)) onRead();
      });
      if (saved === undefined) return;
    }
    setResult("saved");
  }

  const [source, setSource] = useState("all");
  const sources = tab === "unread" && !loading && !failure && !directError
    ? Array.from(sections, ([project, section]) => ({ id: "project-" + project, label: section.name, count: section.count }))
    : [];
  if (sources.length && direct.length) {
    sources.unshift({ id: "direct", label: t("私聊"), count: direct.reduce((sum, chat) => sum + chat.unread, 0) });
  }
  const selectedSource = sources.length > 1 && sources.some(group => group.id === source) ? source : "all";
  if (source !== selectedSource) setSource(selectedSource);
  const visibleSections = Array.from(sections).filter(([project]) => selectedSource === "all" || selectedSource === "project-" + project);
  const content = <>
    {messages && (write.busy ? <p role="status">{t("正在标为已读　{0}", mark)}</p> : result && <>
      {write.feedback}
      {result === "unknown" && <p>{t("可到工作区设置的「写入待确认」核对原已读范围。")}</p>}
    </>)}
    {tab === "unread" && directError && <AlertBanner size="sm" variant="danger" title={t("私聊未读消息读取失败，{0}", directError)} />}
    {direct.length > 0 && (selectedSource === "all" || selectedSource === "direct") && <section className="inbox-project" aria-label={t("私聊")}>
      <h2><strong>{t("私聊")}</strong></h2>
      {direct.map(chat => <div className="inbox-row" key={chat.id}>
        <button type="button" className="inbox-expand" aria-label={t("私聊 {0}", chat.title)}
          aria-description={t("{0}，{1} 条未读", chat.bot_name, chat.unread)}
          onClick={() => onDirect?.(chat.id, chat.first_unread_message_id ?? chat.last_message_id!)}>
          <BotPortrait bot={{ id: chat.bot_id, avatar: chat.bot_avatar }} size={20} />
          <strong>{chat.title}</strong>
          <span className="inbox-count">{chat.unread}</span>
        </button>
        <Button type="button" variant="ghost" size="xs" className="inbox-mark" disabled={write.busy} aria-label={t("标为已读 私聊 {0}", chat.title)}
          onClick={() => void markRead(chat)}><Icon name="check" size={14} />{t("标为已读")}</Button>
      </div>)}
    </section>}
    {!messages && directError && <AlertBanner size="sm" variant="danger" title={t("私聊读取失败，暂时无法核对私聊问题。")}
      action={onRefresh ? { label: t("重新读取私聊"), onClick: onRefresh } : undefined} />}
    <Data data={messages ? !loading || undefined : decisions} error={failure} label={t(tabs[tab])}
      retry={tab === "answered" ? receipts.retry : tab === "pending" ? onRefresh : undefined} loading={receipts.loading}>
      {missing && <p className="inbox-missing" role="status">{t("未找到原版本的问题。请查待答或已答回执。")}</p>}
      {!failure && !missing && sections.size === 0 && !direct.length && !(tab !== "mentions" && directError) &&
        <EmptyState compact announce={false} variant="no-results" align="center" className="inbox-empty"
          title={tab === "answered" && receipts.before ? t("本页没有已答回执") : t(empty[tab])} />}
      {!failure && visibleSections.map(([project, section]) => <section key={project} className="inbox-project" aria-label={section.name}>
        <h2>
          <span className="inbox-avatar" aria-hidden="true" style={{ backgroundColor: marks.get(project)?.color }}>
            {project === directChatsPath ? <Icon name="thread" size={15} /> : marks.get(project)?.text ?? section.name.slice(0, 2)}
          </span>
          <strong tabIndex={0}>{section.name}</strong>
          {section.waiting > 0 ? <span>{t("可答 {0} 答复待确认 {1}", section.count, section.waiting)}</span> :
            sections.size > 1 && section.rows.size > 1 && <span>{tab === "answered" ? t("本页 {0}", section.count) : section.count}</span>}
        </h2>
        {Array.from(section.rows, ([path, row]) => {
          const channel = summary.byPath.get(path);
          const selected = row.decisions.some(item => answerDraftKey(item) === target);
          return <ChannelRow key={path} row={row} tab={tab} busy={write.busy}
            expanded={selected || (!messages && (decisions?.length ?? 0) <= 2) || (sections.size === 1 && section.rows.size === 1)}
            onMark={tab === "unread" && channel ? () => void markRead(channel) : undefined}>
            {messages ? <InboxMessages scope={row.origin} mentions={tab === "mentions"} revision={messageRevision} onJump={onJump}
              decisions={items} onDecision={decision => { setTarget(answerDraftKey(decision)); setTab("pending"); }} /> :
              <InboxDecisions row={row} summary={summary} target={target} reminder={reminder} onChoose={clearTarget}
                onAnswer={(receipt, issue) => {
                  if (receipt?.status === "answered" && answerDraftKey(receipt) === target) clearTarget();
                  onAnswer(receipt, issue);
                }} onJump={onJump} onOrigin={onOrigin} onDirect={onDirect} directChecking={directChecking || !!directError} />}
          </ChannelRow>;
        })}
      </section>)}
      {tab === "answered" && receipts.controls}
    </Data>
  </>;

  return <DialogSurface open ref={dialog} trigger={prior} className="inbox-popover" aria-label={t("收件箱")} onDismiss={onClose}>
    <div className="inbox-panel">
      <header>
        <h1>{t("收件箱")}</h1>
        {tab === "unread" && selectedSource === "all" && summary.unread > 0 && !failure && !directError && <Button type="button" variant="ghost" size="xs" className="inbox-all" disabled={write.busy}
          onClick={() => void markRead()}><Icon name="check" size={14} />{t("全部标为已读")}</Button>}
        <Button type="button" variant="icon" aria-label={t("关闭收件箱")} onClick={onClose}><Icon name="close" size={18} /></Button>
      </header>
      <Tabs label={t("收件箱分类")} items={categories} value={tab} feedback={feedback} size="sm" layout="stretch" activationMode="manual"
        className="inbox-tabs" panelClassName="inbox-scroll" onValueChange={value => {
          if (value !== tab) clearTarget();
          setTab(value);
        }}>
        {tab === "unread" ?
          <InboxTriage title={t("未读来源")} groups={sources} activeCategory={selectedSource} onCategoryChange={setSource}
            className="inbox-sources">{content}</InboxTriage> : content}
      </Tabs>
    </div>
  </DialogSurface>;
}

const reminderKey = "aw:v1:decision-reminders";

export function useDecisionReminders(items: Decision[] | undefined, waiting: ReadonlySet<string>, inboxOpen: boolean, viewedChannel?: string) {
  const seen = useRef<Record<string, number> | undefined>(undefined);
  const [reminders, setReminders] = useState<ReadonlySet<string>>(new Set());
  useEffect(() => {
    if (!items) return;
    const previous = readLocal(reminderKey, seen.current);
    const snapshot = Object.fromEntries(items.map(item => [item.id, item.version]));
    const incoming = previous && items.find(item => !waiting.has(item.id) && !Object.hasOwn(previous, item.id));
    if (incoming) notifyDesktop("decisions", incoming.id);
    seen.current = snapshot;
    try { writeLocal(reminderKey, snapshot); } catch {}
    setReminders(current => new Set(items.filter(item =>
      previous && !waiting.has(item.id) && !inboxOpen && (!viewedChannel || item.relay === "direct_chat" || channelPath(item) !== viewedChannel) &&
      (current.has(item.id) || !Object.hasOwn(previous, item.id)),
    ).map(item => item.id)));
  }, [items, waiting, inboxOpen, viewedChannel]);
  return {
    items: items?.filter(item => reminders.has(item.id)) ?? [],
    dismiss: () => setReminders(new Set()),
  };
}
