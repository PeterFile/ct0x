import { StatusMark, TaskMark } from "../operations/StatusMark";
import { Fragment, useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from "react";
import type { FormEvent, KeyboardEvent, MouseEvent, ReactNode } from "react";
import { createPortal } from "react-dom";
import { ApiError, channelPath, errorText, getAnswerPath, pendingWrites, readJournal, readLocal, request, streamKey, writeLocal } from "../../api/client";
import { useCatalog, useQuery } from "../../api/queries";
import type { LiveRunActivity } from "../../api/liveActivity";
import type { AnswerInput, Decision, InboxChannel, Member, Message, MessageInput, MessageResult, Policy, RerouteMessageInput, RunChanges, Task } from "../../api/types";
import { Avatar, MemberName, MessageRail } from "../../Avatar";
import { Icon } from "../../Icon";
import { ContextMenu, type ContextMenuGroup } from "../../ui/ContextMenu";
import { DecisionCard, pendingDecisionAnswer, useDecisionExpiry } from "../inbox/Inbox";
import { useAnswerPlace } from "../inbox/AnswerWorkspace";
import { canRetryAnswer } from "../inbox/OriginalAnswer";
import { inlineDecisionKind, questionPreview, questionSummary } from "../inbox/inboxData";
import { MemberAvatar } from "../members/MemberAvatar";
import { ExperienceSelection } from "./CollectExperience";
import { ExperienceNotice, verifiedShare, type ExperiencePage, type ExperienceShare } from "./ExperienceNotice";
import { ConstraintNotice, useConstraintNotices } from "./ConstraintNotice";
import { messageNotice } from "./messageNotices";
import { writeReceipt } from "./WriteReceipt";
import { decisionAction, routeText } from "./routeLabels";
import { useFeed, useScrollReveal, useTimeline } from "./history";
import { useMessageRecovery } from "./MessageRecovery";
import { ChangeSummary } from "../changes/ChangeSummary";
import { useReplyChanges, type ChangeScope } from "../changes/useReplyChanges";
import { LiveActivity, RunControls, ReplyProgress, useRunStops } from "./LiveActivity";
import { useReplies } from "./replies";
import { recipientNames, type RecipientNames } from "./mentions";
import { FilePreview, MessageContent, plainMessageExcerpt } from "./MessageContent";
import type { PreviewReference } from "./MessageContent";
import { answerDraftKey, answerQuote, canReply, clearSentAnswer, confirmedAnswer, hasMention, matchAnswer, pendingChatWrite, plainReply } from "./answers";
import { DraftFiles } from "./DraftFiles";
import { clearSentDraft, draftAttachmentIDs, draftChanged, draftContent, draftPresenceChanged, draftStorageKey, emptyDraft, hasChatDraft } from "./draft";
import type { Draft, Quote, TaskReference } from "./draft";
import type { ChatUpload } from "./uploads";
import { MessageReferences, ReferenceDialog, ReferenceList, SyncMessage } from "./References";
import { taskStatusLabel } from "../operations/task-status";
import "./chat.css";

const maxReferences = 16;
const mentionPattern = /(?:^|[\s\p{P}])@([^\s@\p{P}]*)$/u;
const taskTriggerPattern = /(?:^|[\s\p{P}])#([^\s#]*)$/u;
const urlPrefixPattern = /[a-z][a-z0-9+.-]*:\/\/\S*$/i;
type TriggerToken = { start: number; end: number; filter: string };
type Picker =
  | { kind: "member"; mention?: TriggerToken; selected?: string }
  | { kind: "task"; token: TriggerToken; selected?: string };

const sourceLabels: Record<Message["source_kind"], string> = {
  local_user_chat: "你", local_user_policy: "你", member: "成员", platform: "平台", unknown: "来源未知",
};

const dayFormat = new Intl.DateTimeFormat("zh-CN", { dateStyle: "long" });
const timeFormat = new Intl.DateTimeFormat("zh-CN", { hour: "2-digit", minute: "2-digit", hour12: false });

function avatarKind(source: Message["source_kind"]) {
  if (source === "member") return "member";
  return source === "local_user_chat" || source === "local_user_policy" ? "user" : "system";
}

type RowMetaContext = {
  readOnly: boolean;
  subareaId?: string;
  hasExperience: boolean;
  experienceShares?: ReadonlyMap<string, ExperienceShare>;
  answersByMessage?: ReadonlyMap<string, Decision>;
  decisionsByMessage?: ReadonlyMap<string, Decision>;
  hasAnswer: boolean;
  constraints: ReturnType<typeof useConstraintNotices>;
  tasksById?: ReadonlyMap<string, Task>;
  changesByMessage: ReadonlyMap<string, RunChanges[]>;
};

function resolveRowMeta(message: Message, ctx: RowMetaContext) {
  const share = !ctx.readOnly && !ctx.subareaId && ctx.hasExperience
    ? verifiedShare(message, ctx.experienceShares?.get(message.id))
    : undefined;
  const files = ctx.changesByMessage.get(message.id);
  const answered = ctx.answersByMessage?.get(message.id);
  const decision = answered ?? ctx.decisionsByMessage?.get(message.id);
  const cardKind = answered ? "question" : decision && inlineDecisionKind(decision);
  const hasQuestionCard = Boolean(!ctx.readOnly && decision && cardKind && ctx.hasAnswer);
  const linkedTask = message.task_id ? ctx.tasksById?.get(message.task_id) : undefined;
  const notice = !decision ? messageNotice(message, linkedTask) : undefined;
  const constraint = !decision ? ctx.constraints.get(message.id) : undefined;
  const receipt = !decision && !notice && !constraint && !share ? writeReceipt(message, files) : undefined;
  const outgoing = avatarKind(message.source_kind) === "user" && !hasQuestionCard && !constraint &&
    !share && !(notice?.area && linkedTask) && !receipt;
  return { share, files, decision, hasQuestionCard, linkedTask, notice, constraint, receipt, outgoing };
}

function groupMessages(items: Message[], unread: string | undefined, ctx: RowMetaContext) {
  const messages = new Map(items.map(message => [message.id, message]));
  let day = "";
  let previousTime = 0;
  let previousOutgoing = false;
  return items.map((message, index) => {
    const previous = items[index - 1];
    const date = new Date(message.created_at);
    const nextDay = dayFormat.format(date);
    const divider = nextDay !== day ? nextDay : "";
    const meta = resolveRowMeta(message, ctx);
    const grouped = !divider && unread !== message.id && !message.reply_to_message_id &&
      (message.source_kind === "member" || message.source_kind === "local_user_chat") &&
      previous?.sender_id === message.sender_id && previous.source_kind === message.source_kind &&
      previousOutgoing === meta.outgoing &&
      date.getTime() >= previousTime && date.getTime() - previousTime < 7 * 60_000;
    day = nextDay;
    previousTime = date.getTime();
    previousOutgoing = meta.outgoing;
    const quoted = message.reply_to_message_id ? messages.get(message.reply_to_message_id) : undefined;
    const sameSource = message.subarea_id && message.subarea_id === message.task_id &&
      message.source_kind === "local_user_chat" && message.quoted_source_kind === "local_user_chat" &&
      message.quote_excerpt && message.quote_excerpt === message.content && !quoted;
    return {
      message, divider, grouped, ...meta, at: date.getTime(), time: timeFormat.format(date), stamp: date.toLocaleString("zh-CN"),
      excerpt: sameSource ? "查看来源消息" : (message.quote_excerpt && plainMessageExcerpt(message.quote_excerpt)) || "查看原消息",
      quoted,
    };
  });
}

function MemberNoticeText({ content, created, creator }: {
  content: string; created?: Member; creator?: Member;
}) {
  const prefix = "创建了临时成员「";
  const parts: ReactNode[] = [];
  let cursor = 0;
  const memberName = (member: Member, text: string, key: string) =>
    <MemberName key={key} id={member.id}>{text}</MemberName>;
  const administrator = content.match(/^已创建管理员 Bot「(.+)」，已加入频道(。Agent 尚未就绪，请在工作区设置中检查后再接话)?$/u);
  if (administrator) return <>
    新建的管理员「{created?.name === administrator[1] ? memberName(created, created.name, "created") : administrator[1]}」已加入频道
    {administrator[2] && <span className="member-unavailable">。Agent 尚未就绪，暂不能接话。请检查工作区设置。</span>}
  </>;
  if (created?.name && content === created.name + " 已加入频道") return <>{memberName(created, created.name, "created")}已加入频道</>;
  if (creator?.name && content.startsWith(creator.name + prefix)) {
    parts.push(memberName(creator, creator.name, "creator"));
    cursor = creator.name.length;
  }
  if (created?.name) {
    const marker = `${prefix}${created.name}」`;
    const markerIdx = content.indexOf(marker, cursor);
    if (markerIdx >= 0) {
      const nameStart = markerIdx + prefix.length;
      parts.push(content.slice(cursor, nameStart), memberName(created, created.name, "created"));
      cursor = nameStart + created.name.length;
    }
  }
  if (cursor === 0) return <>{content}</>;
  const suffix = content.slice(cursor);
  const role = created?.role && `」（角色：${created.role}）`;
  const joined = "，已加入频道";
  if (role && created.role && (suffix === role || suffix === role + joined)) {
    if (created.role.length > 36 || created.role.includes("\n")) {
      return <>{parts}」{suffix === role + joined && joined}
        <details className="notice-details"><summary>完整角色</summary><p>{created.role}</p></details>
      </>;
    }
    return <>{parts}」<span className="member-notice-role">
      <span className="sr-only">（角色：</span>{created.role}<span className="sr-only">）</span>
    </span>{suffix === role + joined && joined}</>;
  }
  if (cursor < content.length) parts.push(content.slice(cursor));
  return <>{parts}</>;
}

export type ComposerPosition = Pick<HTMLTextAreaElement, "selectionStart" | "selectionEnd" | "selectionDirection" | "scrollTop">;

type Props = {
  channelName?: string;
  experienceShares?: ReadonlyMap<string, ExperienceShare>;
  onOpenExperience?: (page: ExperiencePage) => void;
  administratorId?: string;
  path: string;
  subareaId?: string;
  onLocate?: (message: Message) => void;
  tasksById?: ReadonlyMap<string, Task>;
  renderSubarea?: (id: string) => ReactNode;
  members: Member[];
  messageRevision: number;
  receiptRevision?: number;
  changes?: ChangeScope;
  policyRevision?: number;
  visible: boolean;
  composerOnly?: boolean;
  positions?: Map<string, ComposerPosition>;
  composerHost?: HTMLElement | null;
  layoutSignal?: string;
  inbox?: InboxChannel;
  onRead?: (channel: InboxChannel) => void;
  readOnly?: boolean;
  jump?: { id: string; ticket: number; focusNotice?: boolean };
  mention?: { id: string; ticket: number };
  decisionsByMessage?: ReadonlyMap<string, Decision>;
  answersByMessage?: ReadonlyMap<string, Decision>;
  onAnswerHistory?: (path: string) => void;
  onSubareaHistory?: (path: string) => void;
  activity?: ReadonlyMap<string, LiveRunActivity>;
  activityFresh?: boolean;
  uploads: readonly ChatUpload[];
  onUpload: (files: FileList) => void;
  onRetryUpload: (entry: ChatUpload) => void;
  onRemoveUpload: (key: string) => void;
  onDecision: (decision: Decision) => void;
  onAnswer?: (receipt?: Decision, issue?: string) => void;
  taskReference?: { ticket: number; task: TaskReference };
  onTaskReferenced?: (ticket: number) => void;
  onOpenTask: (id: string) => void;
  onOpenSubarea?: (id: string, origin?: string, notice?: string) => void;
  onSent: (result: MessageResult) => void;
};

export function Chat({
  channelName, administratorId, path, subareaId, onLocate, renderSubarea, members, messageRevision,
  experienceShares, onOpenExperience,
  changes,
  receiptRevision = 0, policyRevision = 0, visible, composerOnly, composerHost, positions, layoutSignal, inbox, onRead, readOnly = false,
  jump, mention, decisionsByMessage, answersByMessage, onAnswerHistory, onSubareaHistory, activity, activityFresh = false,
  uploads, onUpload, onRetryUpload, onRemoveUpload,
  onDecision, onAnswer,
  taskReference, onTaskReferenced, onOpenTask, onOpenSubarea, onSent, tasksById,
}: Props) {
  const draftKey = draftStorageKey(streamKey(path, subareaId));
  const messagesPath = `${path}/messages`;
  const [draft, setDraft] = useState(() => readLocal(draftKey, emptyDraft));
  const [failure, setFailure] = useState("");
  const [fileMenuOpen, setFileMenuOpen] = useState(false);
  const [referenceOpen, setReferenceOpen] = useState(false);
  const [sync, setSync] = useState<{ path: string; message: Message }>();
  const [preview, setPreview] = useState<PreviewReference>();
  const [messageMenu, setMessageMenu] = useState<{
    id: string; x: number; y: number; anchor: HTMLButtonElement; avoid: HTMLElement; groups: ContextMenuGroup[];
  } | null>(null);
  const [collectMessage, setCollectMessage] = useState<Message>();
  const [copyFeedback, setCopyFeedback] = useState<{ id: string; text: string }>();
  const [sentMessage, setSentMessage] = useState<Message>();
  const [writing, setWriting] = useState(false);
  const [dragging, setDragging] = useState(false);
  const [picker, setPicker] = useState<Picker | null>(null);
  const [policyAttempt, setPolicyAttempt] = useState(draft.recipients.length ? 1 : 0);
  const policy = useQuery<Policy>(policyAttempt ? path + "/policy" : "", policyRevision + policyAttempt);
  const feed = useFeed(path, messageRevision, activityFresh, subareaId);
  const constraints = useConstraintNotices(path, composerOnly ? undefined : subareaId, feed.items);
  const timeline = useTimeline(path, visible, feed, jump, subareaId, onLocate, layoutSignal);
  const noticeButton = useRef<HTMLButtonElement>(null);
  const focusedNotice = useRef<number | undefined>(undefined);
  useLayoutEffect(() => {
    if (!jump?.focusNotice || !visible || timeline.located !== jump.id || focusedNotice.current === jump.ticket) return;
    const control = noticeButton.current;
    if (!control) return;
    focusedNotice.current = jump.ticket;
    if (document.activeElement?.matches("textarea, input, [contenteditable=true]")) return;
    control.focus({ preventScroll: true });
    control.scrollIntoView?.({ block: "nearest" });
  }, [jump, timeline.located, visible, feed.items, tasksById]);
  const scrollReveal = useScrollReveal(timeline.list, visible, streamKey(path, subareaId), timeline.rememberScroll);
  const locationFailure = timeline.failure;
  const hasAnswers = feed.items.some(item => item.source_kind === "local_user_policy" && item.reply_to_message_id);
  const hasEntries = !subareaId && feed.items.some(item => item.subarea_entry || item.task_id);
  useEffect(() => {
    setMessageMenu(null);
  }, [path, subareaId, readOnly]);
  useEffect(() => {
    if (!copyFeedback) return;
    const timer = window.setTimeout(() => setCopyFeedback(undefined), 2000);
    return () => window.clearTimeout(timer);
  }, [copyFeedback]);
  const copyMessage = useCallback(async (id: string, content: string) => {
    try {
      await navigator.clipboard.writeText(content);
      if (alive.current) setCopyFeedback({ id, text: "消息已复制" });
    } catch {
      if (alive.current) setCopyFeedback({ id, text: "复制失败，重试" });
    }
  }, []);
  useEffect(() => {
    if (hasEntries) onSubareaHistory?.(path);
  }, [hasEntries, onSubareaHistory, path]);
  useEffect(() => {
    if (hasAnswers && !readOnly) onAnswerHistory?.(path);
  }, [hasAnswers, readOnly, onAnswerHistory, path]);
  const changed = useReplyChanges(changes, feed.items, receiptRevision, activityFresh);
  const latestTaskMessages = useMemo(() => {
    const latest = new Map<string, string>();
    for (const message of feed.items) {
      if (message.task_id) latest.set(message.task_id, message.id);
    }
    return latest;
  }, [feed.items]);
  const { add } = feed;
  const replies = useReplies(path, activity, feed.items, add, activityFresh, readOnly ? undefined : decisionsByMessage,
    subareaId ? tasksById?.get(subareaId) : undefined);
  const control = useRunStops(path, replies.controls);
  const hasExperience = Boolean(onOpenExperience);
  const hasAnswer = Boolean(onAnswer);
  const rows = useMemo(() => groupMessages(replies.items, timeline.unread, {
    readOnly, subareaId, hasExperience, experienceShares, answersByMessage, decisionsByMessage,
    hasAnswer, constraints, tasksById, changesByMessage: changed.byMessage,
  }), [
    replies.items, timeline.unread, readOnly, subareaId, hasExperience, experienceShares,
    answersByMessage, decisionsByMessage, hasAnswer, constraints, tasksById, changed.byMessage,
  ]);
  const seen = timeline.reading && inbox && rows.some(row => row.message.id === inbox.through_message_id);
  useEffect(() => {
    if (seen && inbox) onRead?.(inbox);
  }, [seen, inbox?.through_message_id, onRead]);
  const textarea = useRef<HTMLTextAreaElement>(null);
  const returnFromReference = useRef(false);
  useLayoutEffect(() => {
    if (referenceOpen || !returnFromReference.current) return;
    returnFromReference.current = false;
    textarea.current?.focus({ preventScroll: true });
  }, [referenceOpen]);
  useLayoutEffect(() => {
    const input = textarea.current;
    if (!positions || !input || readOnly) return;
    const saved = positions.get(draftKey);
    if (saved && input.value) {
      input.setSelectionRange(saved.selectionStart, saved.selectionEnd, saved.selectionDirection);
      input.scrollTop = saved.scrollTop;
    }
    return () => {
      if (!input.value) positions.delete(draftKey);
      else {
        const { selectionStart, selectionEnd, selectionDirection, scrollTop } = input;
        positions.set(draftKey, { selectionStart, selectionEnd, selectionDirection, scrollTop });
      }
    };
  }, [draftKey, positions, composerHost, readOnly]);
  const fileInput = useRef<HTMLInputElement>(null);
  const fileMenuWrap = useRef<HTMLDivElement>(null);
  const fileButton = useRef<HTMLButtonElement>(null);
  const pickerList = useRef<HTMLDivElement>(null);
  const handledMention = useRef(0);
  const handledTaskReference = useRef(0);
  const composing = useRef<string | null>(null);
  const sending = useRef(false);
  const alive = useRef(true);
  const [pending, setPending] = useState(() => pendingChatWrite(path, subareaId));
  const retryAnswer = pending && pending.path !== messagesPath ? pending.body as AnswerInput : undefined;
  const original = retryAnswer ? undefined : pending?.body as MessageInput | undefined;
  const originalQuote = original?.reply_to_message_id && feed.items.find(item => item.id === original.reply_to_message_id);
  const target = plainReply(draft) && !pending ? draft.quote?.answer : undefined;
  const questionId = retryAnswer?.chat_source?.message_id ?? draft.quote?.id;
  const question = questionId ? decisionsByMessage?.get(questionId) : undefined;
  const answering = !!target || !!retryAnswer;
  const answerPath = retryAnswer ? pending?.path : target && getAnswerPath(target.id);
  const answerVersion = retryAnswer?.version ?? target?.version;
  const sameQuestion = question && question.subarea_id === subareaId && question.version === answerVersion &&
    getAnswerPath(question.id) === answerPath ? question : undefined;
  const quoteContent = target && sameQuestion?.question.action === "native_reply" && sameQuestion.question.items?.length
    ? questionSummary(sameQuestion.question) : draft.quote?.content;
  const replyPreview = useMemo(() => {
    const text = quoteContent && plainMessageExcerpt(quoteContent);
    return text && text.length > 160 ? text.slice(0, 159).replace(/[\uD800-\uDBFF]$/, "") + "…" : text;
  }, [quoteContent]);
  const answerKey = sameQuestion && answerDraftKey(sameQuestion);
  const [savedAnswer, setSavedAnswer] = useState<string>();
  useLayoutEffect(() => {
    if (!answerKey) return;
    const saved = (event: Event) => {
      if (event instanceof CustomEvent && event.detail?.status === "answered" && answerDraftKey(event.detail) === answerKey) setSavedAnswer(answerKey);
    };
    window.addEventListener(answerKey, saved);
    return () => window.removeEventListener(answerKey, saved);
  }, [answerKey]);
  const knownAnswer = questionId ? answersByMessage?.get(questionId) : undefined;
  const answeredHere = !!answerKey && (savedAnswer === answerKey || !!knownAnswer && answerDraftKey(knownAnswer) === answerKey);
  const deadline = sameQuestion?.expires_at ? Date.parse(sameQuestion.expires_at) : Infinity;
  const expired = useDecisionExpiry(deadline);
  const waitingForCard = target && sameQuestion && pendingDecisionAnswer(sameQuestion, pendingWrites());
  const questionChanged = !!target && (!draft.quote || !canReply(path, draft.quote, sameQuestion) ||
    target.automatic && (decisionsByMessage?.size !== 1 || feed.items.at(-1)?.id !== draft.quote.id));
  const retryBlocked = !!retryAnswer && !!question && (!sameQuestion || !canRetryAnswer(sameQuestion, retryAnswer));
  const claim = !!sameQuestion && !readOnly && !expired && !waitingForCard && !questionChanged && !retryBlocked && !answeredHere;
  const editor = useAnswerPlace(sameQuestion, "composer", textarea, claim, claim, false, composerHost);
  const elsewhere = claim && !editor.active;
  const stale = expired || waitingForCard || questionChanged || retryBlocked || elsewhere || editor.saving || answeredHere;
  const uploadBlocked = uploads.length > 0 && !pending;
  const memberById = useMemo(() => new Map(members.map(member => [member.id, member])), [members]);
  const activeMembers = useMemo(() => members.filter(member => member.status === "active"), [members]);
  const names = useMemo(() => recipientNames(members), [members]);
  const recovery = useMessageRecovery(path, feed.items, names, messageRevision, activityFresh && !readOnly);
  const eligible = useMemo(() => {
    const allowed = policy.data?.allowed_worker_ids;
    return activeMembers.filter(member => !member.task_id &&
      (!allowed?.length || allowed.includes(member.id)));
  }, [activeMembers, policy.data]);
  const invalid = draft.recipients.filter(id => !eligible.some(member => member.id === id));
  const recipientName = (id: string) => names.get(id)?.recipient ?? `成员 · ${id}`;
  const [taskCatalogState, setTaskCatalogState] = useState({ path: "", attempt: 0 });
  const taskAttempt = taskCatalogState.path === path ? taskCatalogState.attempt : 0;
  const taskCatalog = useCatalog<Task>(taskAttempt ? path + "/tasks" : "", receiptRevision + taskAttempt);
  const memberPicker = picker?.kind === "member" ? picker : null;
  const taskPicker = picker?.kind === "task" ? picker : null;
  const options = (mention?: TriggerToken) => eligible.filter(member => !draft.recipients.includes(member.id) &&
    (!mention?.filter || member.name?.toLowerCase().includes(mention.filter)));
  const choices = memberPicker ? options(memberPicker.mention) : [];
  const referencesFull = (draft.references?.length ?? 0) >= maxReferences;
  const referencedTaskIds = useMemo(
    () => new Set((draft.references ?? []).flatMap(item => item.kind === "task" ? [item.task_id] : [])),
    [draft.references],
  );
  const filterTasks = useCallback((filter: string) => (taskCatalog.data ?? [])
    .filter(task => !referencedTaskIds.has(task.id) &&
      (!filter || task.title.toLowerCase().includes(filter) || task.id.toLowerCase().includes(filter)))
    .sort((a, b) => (Date.parse(b.preview?.created_at ?? b.created_at) || 0) - (Date.parse(a.preview?.created_at ?? a.created_at) || 0)),
  [referencedTaskIds, taskCatalog.data]);
  const taskChoices = useMemo(
    () => taskPicker && !referencesFull ? filterTasks(taskPicker.token.filter) : [],
    [filterTasks, referencesFull, taskPicker],
  );
  const activeChoices = memberPicker ? choices : taskChoices;
  const pickerEmpty = !!memberPicker && !choices.length || !!taskPicker && !referencesFull && !!taskCatalog.data && !taskChoices.length;
  const selectedIndex = activeChoices.findIndex(item => item.id === picker?.selected);
  const selected = taskPicker && !referencesFull && selectedIndex < 0 && taskChoices.length ? 0 : selectedIndex;
  const plainMention = !memberPicker && !draft.recipients.length && hasMention(draft.content);
  const checkingRecipients = !!draft.recipients.length && (!policyAttempt || !("revision" in policy) || policy.revision !== policyRevision + policyAttempt);
  const checkFailed = !!draft.recipients.length && !checkingRecipients && !!policy.error;
  const pickerBlocked = !!memberPicker?.mention || !!taskPicker;
  const recipientBlocked = !!invalid.length || checkingRecipients || checkFailed || pickerBlocked;
  const label = (message: Quote) => {
    if (message.source_kind === "member") return names.get(message.sender_id)?.recipient ?? sourceLabels.member;
    if (message.source_kind === "local_user_policy" && message.quoted_source_kind === "member") return "你";
    return sourceLabels[message.source_kind];
  };

  const drafted = hasChatDraft(draft);
  const storeDraft = useCallback((next: Draft) => {
    writeLocal(draftKey, next);
    setDraft(next);
    if (drafted !== hasChatDraft(next)) window.dispatchEvent(new Event(draftPresenceChanged));
  }, [draftKey, drafted]);

  useEffect(() => {
    setPicker(null);
    setFileMenuOpen(false);
    setReferenceOpen(false);
  }, [path, subareaId]);

  useEffect(() => {
    if (!fileMenuOpen) return;
    fileMenuWrap.current?.querySelector<HTMLButtonElement>('[role="menuitem"]')?.focus();
    function onPointerDown(event: PointerEvent) {
      if (event.target instanceof Node && fileMenuWrap.current?.contains(event.target)) return;
      setFileMenuOpen(false);
    }
    function onKeyDown(event: globalThis.KeyboardEvent) {
      if (event.key !== "Escape") return;
      event.preventDefault();
      event.stopPropagation();
      setFileMenuOpen(false);
      fileButton.current?.focus();
    }
    document.addEventListener("pointerdown", onPointerDown, true);
    document.addEventListener("keydown", onKeyDown, true);
    return () => {
      document.removeEventListener("pointerdown", onPointerDown, true);
      document.removeEventListener("keydown", onKeyDown, true);
    };
  }, [fileMenuOpen]);

  useEffect(() => {
    if (!policyAttempt && (picker?.kind === "member" || draft.recipients.length)) setPolicyAttempt(1);
  }, [policyAttempt, picker, draft.recipients.length]);

  useEffect(() => {
    alive.current = true;
    const refresh = () => setDraft(readLocal(draftKey, emptyDraft));
    const refreshPending = () => setPending(pendingChatWrite(path, subareaId));
    window.addEventListener(draftChanged, refresh);
    window.addEventListener("aw:writes", refreshPending);
    window.addEventListener("storage", refreshPending);
    return () => {
      alive.current = false;
      window.removeEventListener(draftChanged, refresh);
      window.removeEventListener("aw:writes", refreshPending);
      window.removeEventListener("storage", refreshPending);
    };
  }, [draftKey, path, subareaId]);
  useEffect(() => {
    if (!readOnly && mention && mention.ticket !== handledMention.current) {
      handledMention.current = mention.ticket;
      setPicker(null);
      if (!draft.recipients.includes(mention.id)) storeDraft({ ...draft, recipients: [...draft.recipients, mention.id] });
      textarea.current?.focus();
    }
  }, [mention, readOnly, draft, storeDraft]);

  useEffect(() => {
    if (readOnly || !taskReference || taskReference.ticket === handledTaskReference.current) return;
    handledTaskReference.current = taskReference.ticket;
    const { id, title } = taskReference.task;
    if (!draft.references?.some(item => item.kind === "task" && item.task_id === id)) {
      storeDraft({ ...draft, references: [...(draft.references ?? []), { kind: "task", task_id: id, title }] });
    }
    onTaskReferenced?.(taskReference.ticket);
    textarea.current?.focus();
  }, [draft, onTaskReferenced, readOnly, storeDraft, taskReference]);

  function ensureTaskCatalog(retryOnError = false) {
    setTaskCatalogState(current => {
      if (current.path === path && current.attempt > 0 && !(retryOnError && taskCatalog.error)) return current;
      return { path, attempt: current.path === path ? current.attempt + 1 : 1 };
    });
  }

  function openPicker(mention?: TriggerToken) {
    const matches = options(mention);
    const exact = mention?.filter && members.find(member => member.name?.toLowerCase() === mention.filter);
    const first = exact || matches[0];
    setPicker({ kind: "member", mention, selected: first && !names.get(first.id)?.shared ? first.id : undefined });
  }

  function openTaskPicker(token: TriggerToken) {
    const first = referencesFull ? undefined : filterTasks(token.filter)[0];
    setPicker({ kind: "task", token, selected: first?.id });
    if (!referencesFull) ensureTaskCatalog(!taskPicker);
  }

  function findTrigger(input: HTMLTextAreaElement) {
    const end = input.selectionStart;
    const before = input.value.slice(0, end);
    const mention = mentionPattern.exec(before);
    if (mention) {
      openPicker({ start: end - mention[1].length - 1, end, filter: mention[1].toLowerCase() });
      return;
    }
    const taskMatch = taskTriggerPattern.exec(before);
    if (taskMatch) {
      const start = end - taskMatch[1].length - 1;
      const prev = start > 0 ? before[start - 1] : "";
      if (prev !== "#" && prev !== "&" && prev !== "/" && !urlPrefixPattern.test(before.slice(0, start))) {
        openTaskPicker({ start, end, filter: taskMatch[1].toLowerCase() });
        return;
      }
    }
    setPicker(null);
  }

  function choose(member: Member, token?: TriggerToken) {
    if (composing.current !== null) return;
    const input = textarea.current;
    if (input && token) input.setRangeText("@" + (member.name || "成员"), token.start, token.end, "end");
    if (!draft.recipients.includes(member.id)) {
      storeDraft({ ...draft, recipients: [...draft.recipients, member.id], content: input?.value ?? draft.content });
    }
    setPicker(null);
    input?.focus();
  }

  function chooseTask(task: Task, token: TriggerToken) {
    if (composing.current !== null || referencesFull) return;
    const input = textarea.current;
    if (input) input.setRangeText("#" + task.title, token.start, token.end, "end");
    const exists = draft.references?.some(item => item.kind === "task" && item.task_id === task.id);
    const references = exists
      ? draft.references
      : [...(draft.references ?? []), { kind: "task" as const, task_id: task.id, title: task.title, revision: task.revision }];
    storeDraft({
      ...draft,
      content: input?.value ?? draft.content,
      references,
      quote: draft.quote?.answer?.automatic ? undefined : draft.quote,
    });
    setPicker(null);
    input?.focus();
  }

  function removeRecipient(id: string) {
    storeDraft({ ...draft, recipients: draft.recipients.filter(item => item !== id) });
    setPicker(null);
    textarea.current?.focus();
  }

  function closePicker() {
    setPicker(null);
    textarea.current?.focus();
  }

  function handleKey(event: KeyboardEvent<HTMLTextAreaElement>) {
    if (composing.current !== null || event.nativeEvent.isComposing || event.nativeEvent.keyCode === 229) return;
    if (picker && activeChoices.length && (event.key === "ArrowUp" || event.key === "ArrowDown")) {
      event.preventDefault();
      const index = event.key === "ArrowUp" ? (selected <= 0 ? activeChoices.length - 1 : selected - 1) : (selected + 1) % activeChoices.length;
      setPicker({ ...picker, selected: activeChoices[index].id });
      pickerList.current?.querySelectorAll("button")[index]?.scrollIntoView?.({ block: "nearest" });
      return;
    }
    if (event.key !== "Enter" || event.shiftKey || event.altKey) return;
    const modifier = event.metaKey || event.ctrlKey;
    if (picker && !modifier) {
      event.preventDefault();
      if (selected >= 0 && !event.repeat) {
        if (picker.kind === "member") choose(choices[selected], picker.mention);
        else chooseTask(taskChoices[selected], picker.token);
      }
      return;
    }
    event.preventDefault();
    if (!event.repeat) event.currentTarget.form?.requestSubmit();
  }

  async function send(steer_turn_id?: string) {
    if (readOnly || stale || sending.current || composing.current !== null || uploadBlocked || (!pending && recipientBlocked) ||
      (steer_turn_id && (pending || answering))) return;
    sending.current = true;
    if (claim) editor.setSaving(true);
    setWriting(true);
    setFailure("");
    try {
      if (answering) {
        const body = retryAnswer ?? (question && target && {
          version: target.version, text: draft.content.trim(),
          chat_source: { project_id: question.project_id, channel_id: question.channel_id, subarea_id: subareaId, message_id: question.source_message_id },
        });
        if (!answerPath || !body?.text || !(deadline > Date.now())) return;
        const receipt = await request<Decision>(answerPath, { method: "POST", body, key: pending?.key });
        if (!confirmedAnswer(answerPath, body, receipt)) {
          setFailure("服务尚未确认作答。");
          return;
        }
        if (clearSentAnswer(answerPath, body) && alive.current) setDraft(emptyDraft);
        window.dispatchEvent(new CustomEvent(answerDraftKey(receipt), { detail: receipt }));
        onAnswer?.(receipt);
        return;
      }
      const body: MessageInput = original ?? {
        content: draftContent(draft),
        subarea_id: subareaId,
        attachment_ids: draftAttachmentIDs(draft),
        reply_to_message_id: draft.quote?.id,
        recipient_member_ids: draft.recipients.length ? draft.recipients : undefined,
        references: draft.references?.length ? draft.references : undefined,
        steer_turn_id,
      };
      if (!body.content) return;
      const result = await request<MessageResult>(messagesPath, { method: "POST", body, key: pending?.key });
      if (clearSentDraft(messagesPath, body) && alive.current) setDraft(emptyDraft);
      if (alive.current) {
        if (composerOnly) setSentMessage(result.message);
        add([result.message]);
        setPicker(null);
      }
      onSent(result);
    } catch (error) {
      const rejected = error instanceof ApiError && error.status >= 400 && error.status < 500;
      const action = answering ? "答复" : original?.steer_turn_id || steer_turn_id ? "本轮补充" : "消息";
      if (rejected) setFailure(action + "未获接受：" + errorText(error));
      else if (!(error instanceof ApiError && !error.status && error.message === "写入结果未知。可使用原请求重试。" &&
          pendingChatWrite(path, subareaId))) {
        setFailure(errorText(error));
      }
      if (answering && error instanceof ApiError && [403, 404, 409, 412].includes(error.status)) onAnswer?.();
    } finally {
      sending.current = false;
      if (claim) editor.setSaving(false);
      if (alive.current) setWriting(false);
    }
  }

  function locateQuote(id: string) {
    if (composerOnly && subareaId && onOpenSubarea) onOpenSubarea(subareaId, id);
    else timeline.locate(id);
  }

  const steerMember = draft.recipients[0] ?? (draft.quote?.source_kind === "member" ? draft.quote.sender_id : undefined);
  const canSteer = !readOnly && !answering && !pending && !draft.references?.length && draft.recipients.length <= 1;
  const canSend = !writing && !stale && !uploadBlocked && Boolean(pending || (!recipientBlocked && draftContent(draft)));

  function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    void send();
  }

  const arranging = feed.items.some(message => message.route?.status === "pending" && !message.route.steer_state);
  const actionLabel = pending && !writing ? (retryAnswer ? "重试原答复" : "重试原消息")
    : writing ? "发送中…" : answering ? "发送答复" : "发送";
  const destination = subareaId ? channelName || inbox?.subarea_name || "当前子区" : channelName ? `#${channelName}` : "当前频道";
  const recipientTarget = channelName || inbox?.subarea_name || (subareaId ? "当前子区" : "当前频道");
  const address = `发到 ${destination}`;
  const placeholder = subareaId ? `给「${destination}」负责人发消息` : `给 ${destination} 发消息`;
  const hasContext = draft.quote || draft.references?.length || plainMention || draft.recipients.length || draft.attachments?.length ||
    uploads.length || (retryAnswer && !writing) || (failure && !original);

  const renderComposer = (node: ReactNode) => composerHost ? createPortal(node, composerHost) : node;
  function focusMessageAction(id: string) {
    const row = Array.from(timeline.list.current?.querySelectorAll<HTMLElement>("[data-message]") ?? [])
      .find(node => node.dataset.message === id);
    (row?.querySelector<HTMLButtonElement>(".message-menu-trigger") ?? timeline.list.current)?.focus({ preventScroll: true });
  }
  const historyFailure = feed.failure && <div className="history-state" role="alert">
    <div className="button-row">
      <strong>{feed.ready && rows.length ? "消息更新失败，显示上次结果" : "消息读取失败"}</strong>
      <button type="button" className="button-link" disabled={feed.retrying} onClick={feed.retry}>{feed.retrying ? "正在读取…" : "重新读取"}</button>
    </div>
    <details><summary>错误详情</summary>{feed.failure}</details>
  </div>;
  return <div className={composerOnly ? "task-composer" : "discussion-feed"}>
    {!composerOnly && !!rows.length && historyFailure}
    {!composerOnly && <div className="message-history" ref={timeline.list} onScroll={scrollReveal.onScroll} onPointerDown={scrollReveal.onPointerDown} role="region" aria-label="消息时间线" tabIndex={0}>
      <div className="message-stream" ref={timeline.stream}>
        {!feed.ready && !feed.failure && <p className="history-state" role="status">正在读取历史消息…</p>}
        {feed.ready && !feed.failure && !rows.length && !feed.gaps.has(feed.items[0]?.sequence) &&
          <p className="channel-welcome">{subareaId ? "本子区暂无历史消息" : "暂无历史消息"}</p>}
        {!rows.length && historyFailure}
        <LiveActivity history={rows} activity={replies.visible} stops={control.stops} path={path} names={memberById} fresh={activityFresh} administratorId={administratorId} onPreview={setPreview}>
          {({ message, divider, grouped: consecutive, share, files, decision, hasQuestionCard, linkedTask, notice, constraint, receipt, outgoing, time, stamp, quoted, excerpt }, interrupted) => {
            const entry = message.subarea_entry && message.task_id && renderSubarea?.(message.task_id);
            const gap = feed.gaps.get(message.sequence);
            const separators = <>
              {gap && feed.paging !== gap && feed.gapFailures.has(gap) && <p role="alert" className="history-gap-error">
                {gap.after_sequence ? "中间消息" : "更早的消息"}读取失败：{feed.gapFailures.get(gap)}
              </p>}
              {gap && <button type="button" className="older-messages" disabled={!!feed.paging} onClick={() => { timeline.rememberScroll(); void feed.loadPage(gap); }}>
                {feed.paging === gap ? "正在加载…" : gap.after_sequence ? "加载中间消息" : "加载更早的消息"}
              </button>}
              {divider && <div className="message-date" role="separator" aria-label={divider}>{divider}</div>}
              {timeline.unread === message.id && <div className="message-date unread" role="separator" aria-label="以下为新消息"><span>以下为新消息</span></div>}
            </>;
            if (entry) return <Fragment key={message.id}>
              {separators}
              <div className="message-subarea" data-message={message.id} data-located={timeline.located === message.id}
                aria-current={timeline.located === message.id ? "location" : undefined}>{entry}</div>
            </Fragment>;
            const grouped = !share && consecutive && !gap && !interrupted;
            const steps = replies.attached.get(message.id) ?? message.reply_steps;
            const sender = message.source_kind === "member" ? memberById.get(message.sender_id) : undefined;
            const waiting = steps && replies.waitingFor(message, steps);
            const waitingHere = !!decision && decision.status === "open" && waiting?.single?.id === decision.id &&
              waiting.single.version === decision.version && steps?.question_message_id === message.id;
            const questionCard = hasQuestionCard && decision && onAnswer && <DecisionCard inline key={`${decision.id}:${decision.version}`}
              decision={decision} waiting={waitingHere} members={members} onAnswer={onAnswer} place={subareaId ? "subarea" : "channel"} />;
            const timestamp = <time dateTime={message.created_at}>
              <button type="button" className="message-time" aria-label={`发送于 ${stamp}`} data-tip={stamp} data-tip-on-click>{time}</button>
              {draft.quote?.id === message.id && <span className="reply-marker">
                <Icon name="reply" size={14} /><span className="sr-only">正在回复此消息</span>
              </span>}
            </time>;
            const replyAction = readOnly ? undefined : () => {
              if (elsewhere && sameQuestion?.source_message_id === message.id) editor.edit();
              storeDraft({ ...draft, ordinary: undefined, quote: canReply(path, message, decision) ? answerQuote(message, decision) : message });
              textarea.current?.focus();
            };
            const syncAction = !readOnly && !subareaId && !message.subarea_id && message.source_kind === "local_user_chat"
              ? () => setSync({ path, message }) : undefined;
            const taskId = message.task_id && latestTaskMessages.get(message.task_id) === message.id ? message.task_id : undefined;
            const references = <MessageReferences message={message} latest={taskId} task={linkedTask}
              subareaId={subareaId} names={names} onOpenTask={onOpenTask} />;
            const combined = notice && notice.result && taskId && linkedTask && !linkedTask.pause_state && !message.references?.length;
            const content = receipt || <MessageContent content={notice ? notice.text : message.content} path={path} onPreview={setPreview}
              recipients={message.recipient_member_ids} names={names}
              discussion={message.source_kind === "member" && !message.task_id && !decision} />;
            const canDecision = Boolean(!readOnly && decision && !questionCard);
            const action = canDecision && decision ? decisionAction(message.route, decision) : undefined;
            const openMessageMenu = (event: MouseEvent<HTMLElement> | KeyboardEvent<HTMLElement>) => {
              if (event.defaultPrevented || "key" in event && event.nativeEvent.isComposing || event.target instanceof Element &&
                  event.target.closest('input, textarea, select, [contenteditable="true"], .member-avatar-menu')) return;
              const row = event.currentTarget.closest<HTMLElement>("article.message");
              const anchor = row?.querySelector<HTMLButtonElement>(".message-menu-trigger");
              if (!row || !anchor) return;
              event.preventDefault();
              event.stopPropagation();
              if (messageMenu?.id === message.id && event.type === "click") {
                setMessageMenu(null);
                anchor.focus({ preventScroll: true });
                return;
              }
              const groups: ContextMenuGroup[] = [
                [
                  ...(replyAction ? [{ id: "reply", label: "回复", icon: "reply" as const, onSelect: replyAction }] : []),
                  ...(syncAction ? [{ id: "sync", label: "同步到子区", icon: "reconcile" as const, onSelect: syncAction }] : []),
                ],
                [
                  { id: "copy", label: "复制消息", icon: "copy" as const, onSelect: () => void copyMessage(message.id, message.content) },
                  ...(!readOnly ? [{ id: "collect", label: "收录项目经验", icon: "experiences" as const, onSelect: () => setCollectMessage(message) }] : []),
                ],
                [
                  ...(taskId ? [{ id: "task", label: "查看关联任务", icon: "tasks" as const, onSelect: () => onOpenTask(taskId) }] : []),
                  ...(canDecision && decision ? [{ id: "decision", label: "查看待决事项", icon: "decisions" as const, onSelect: () => onDecision(decision) }] : []),
                ],
              ];
              const rect = anchor.getBoundingClientRect();
              const pointer = event.type === "contextmenu" && "clientX" in event && (event.clientX || event.clientY);
              const x = pointer && "clientX" in event ? event.clientX : rect.left;
              const y = pointer && "clientY" in event ? event.clientY : rect.bottom + 4;
              const avoid = row.querySelector<HTMLElement>(".change-summary, .message-recovery, .decision-card, .message-reroute")
                ?? row.querySelector<HTMLElement>(".message-body") ?? row;
              setMessageMenu({ id: message.id, x, y, anchor, avoid, groups });
            };
            const menuKey = (event: KeyboardEvent<HTMLElement>) => {
              if (event.key === "ContextMenu" || event.shiftKey && event.key === "F10") openMessageMenu(event);
            };
            const actions = <MessageActions
              feedback={copyFeedback?.id === message.id ? copyFeedback.text : ""}
              onCopy={() => void copyMessage(message.id, message.content)}
              expanded={messageMenu?.id === message.id}
              onMenu={openMessageMenu}
              onReply={replyAction} />;
            if (message.source_kind === "platform" && message.sender_id !== "platform" && !decision) {
              return <Fragment key={message.id}>
                {separators}
                <article className="message member-notice" data-message={message.id} data-located={timeline.located === message.id}
                  aria-current={timeline.located === message.id ? "location" : undefined}
                  data-grouped={false} data-replying={draft.quote?.id === message.id}
                  data-menu-open={messageMenu?.id === message.id || undefined} onContextMenu={openMessageMenu} onKeyDown={menuKey}>
                  <span className="member-notice-mark" aria-hidden="true" />
                  <div className="message-body">
                    <MemberNoticeText
                      content={message.content}
                      created={memberById.get(message.sender_id)}
                      creator={memberById.get(message.sender_id)?.creator_id ? memberById.get(memberById.get(message.sender_id)!.creator_id!) : undefined}
                    />{" "}
                    {timestamp}
                  </div>
                  <div className="message-actions">{actions}</div>
                </article>
              </Fragment>;
            }
            return <Fragment key={message.id}>
              {separators}
              <article className="message" data-message={message.id} data-located={timeline.located === message.id}
                aria-current={timeline.located === message.id ? "location" : undefined}
                data-grouped={grouped} data-outgoing={outgoing} data-replying={draft.quote?.id === message.id}
                data-menu-open={messageMenu?.id === message.id || undefined} onContextMenu={openMessageMenu} onKeyDown={menuKey}>
                {message.reply_to_message_id && <MessageQuote id={message.reply_to_message_id} path={path} excerpt={excerpt}
                  source={message.quoted_source_kind} quoted={quoted} locate={timeline.locate} label={label} />}
                {!outgoing && <MessageRail id={message.sender_id} kind={avatarKind(message.source_kind)} />}
                {grouped || outgoing ? timestamp : sender ? <MemberAvatar member={sender} size={36} recipientTarget={recipientTarget} onRecipient={() => choose(sender)} /> :
                  <Avatar id={message.sender_id} size={36} kind={avatarKind(message.source_kind)} />}
                <div className="message-body">
                  {grouped || outgoing ? <span className="sr-only">{label(message)}</span> : <header>
                    {sender && names.get(sender.id)?.shared ? <span className="shared-sender">
                      {sender.name && (sender.role?.length ?? 0) > 36 ?
                        <MemberName id={sender.id} distinguish>{sender.name}</MemberName> :
                        <MemberName id={sender.id}>{label(message)}</MemberName>}
                    </span> : <MemberName id={sender?.id}>{label(message)}</MemberName>}
                    {message.source_kind === "member" && sender && sender.id === administratorId && <span className="app-badge" data-role="admin">管理员</span>}
                    {timestamp}
                  </header>}
                  {questionCard || (constraint ? <ConstraintNotice match={constraint} message={message} /> :
                    share && onOpenExperience ? <ExperienceNotice item={share} open={onOpenExperience} /> :
                    notice && notice.area && linkedTask ? <div className="message-brief">
                      {combined ? references : notice.result ? <span className="brief-result">
                        <StatusMark state={notice.result} />{notice.text}
                      </span> : content}
                      {notice.result && !taskId && <button type="button" className="button-link"
                        onClick={() => onOpenTask(linkedTask.id)}>查看任务</button>}
                      {onOpenSubarea ? <button type="button" className="button-link"
                        ref={jump?.focusNotice && jump.id === message.id ? noticeButton : undefined}
                        onClick={() => onOpenSubarea(linkedTask.id, undefined, message.id)}>{notice.area}</button> :
                        <span className="muted">{notice.area === "查看子区全文" ? "完整报告见子区" : "请在子区查看详情"}</span>}
                    </div> : content)}
                  {questionCard && timeline.located === message.id && questionPreview(message, decision) &&
                    <details className="notice-details question-original">
                      <summary>查看问题原文</summary>{content}
                    </details>}
                  {notice && notice.counts && <details className="notice-details">
                    <summary>{notice.limit}</summary><p>{notice.counts}</p>
                  </details>}
                  {!combined && references}
                  {files?.map(run =>
                    <ChangeSummary key={run.run_id} run={run} onLocate={timeline.locate} placement="chat" />)}
                  {(message.route?.status !== "clarification" || !decisionsByMessage || decision) &&
                    <MessageRouting recovery={recovery.get(message.id)} hasDecision={!!questionCard || canDecision} action={action}
                      message={message} members={activeMembers} memberNames={names} path={messagesPath} readOnly={readOnly}
                      onRerouted={result => { add([result.message]); onSent(result); }} />}
                  {canDecision && decision && <button type="button" className="message-decision" onClick={() => onDecision(decision)}
                    aria-description={action && "到侧栏查看待决事项"}>
                    <Icon name="decisions" size={16} /><span>{action || "到侧栏查看待决事项"}</span>
                  </button>}
                </div>
                {message.source_kind === "member" && steps && steps.count > 0 ?
                  <ReplyProgress key={steps.turn_id} steps={steps} message={message} memberLabel={label(message)}
                    changes={files?.find(run => run.run_id === steps.turn_id)}
                    waitingUntil={waiting?.deadline ?? 0} onQuestion={waitingHere && !!questionCard}>{actions}</ReplyProgress> :
                  <div className="message-actions">{actions}</div>}
              </article>
            </Fragment>;
          }}
        </LiveActivity>
        {changed.error && <div className="button-row history-state" role="alert">
          <span>本页消息的文件变更读取失败</span>
          <button type="button" className="button-link" disabled={changed.retrying} onClick={changed.retry}>
            {changed.retrying ? "正在读取变更…" : "重试读取变更"}
          </button>
        </div>}
      </div>
    </div>}
    {renderComposer(<div className="discussion-composer">
      {composerOnly && sentMessage && <button type="button" className="button-link" onClick={() => onLocate?.(sentMessage)}>已发送 · 查看子区消息</button>}
      {!composerOnly && !timeline.following && !locationFailure && <button type="button" className="message-latest" onClick={timeline.latest}>
        回到最新消息<Icon name="down" size={16} />
      </button>}
      {!readOnly && arranging && <div className="composer-arranging" role="status">安排中</div>}
      {!readOnly && <RunControls activity={replies.controls} fresh={activityFresh} {...control} names={memberById}
        onSteer={canSteer ? run => void send(run.turn_id) : undefined} steerMember={steerMember} steerEnabled={canSend} />}
      {replies.failure && <div className="composer-notice">
        <div className="button-row">
          <p role="alert">暂时无法核对正式回复，已保留可见片段。</p>
          <button type="button" onClick={replies.retry}>重新核对回复</button>
        </div>
        {[...replies.unverified].map(([id, fragment], index) => <details key={id}>
          <summary>{recipientName(fragment.member)} · 待核对片段{replies.unverified.size > 1 && ` ${index + 1}`}</summary>
          <MessageContent content={fragment.text} path={path} onPreview={setPreview} />
          <small>轮次 {id}</small>
        </details>)}
      </div>}
      {locationFailure && <div className="location-error button-row">
        <span role="alert">{locationFailure.reason}</span>
        <button type="button" className="button-link" onClick={() => {
          timeline.list.current?.focus({ preventScroll: true });
          timeline.locate(locationFailure.id);
        }}>重新定位</button>
        <button type="button" className="button-link" onClick={() => {
          timeline.list.current?.focus({ preventScroll: true });
          timeline.latest();
        }}>回到最新消息</button>
      </div>}
      {readOnly ? <p className="channel-read-only" role="status">{subareaId ? "此子区" : "此频道"}只读，恢复归档后可继续协作。</p> :
        <form className="message-composer" aria-label={address} data-dragging={dragging || undefined} onSubmit={submit} onDragOver={event => {
          if (!event.dataTransfer.types.includes("Files")) return;
          event.preventDefault();
          event.dataTransfer.dropEffect = "copy";
          if (!dragging) setDragging(true);
        }} onDragLeave={event => {
          if (!event.currentTarget.contains(event.relatedTarget as Node | null)) setDragging(false);
        }} onDrop={event => {
          setDragging(false);
          if (!event.dataTransfer.files.length) return;
          event.preventDefault();
          onUpload(event.dataTransfer.files);
        }} onBlur={event => {
          if (!event.currentTarget.contains(event.relatedTarget)) setPicker(null);
        }} onKeyDown={event => {
          if (event.key !== "Escape" || !picker || composing.current !== null || event.nativeEvent.isComposing || event.nativeEvent.keyCode === 229) return;
          event.preventDefault();
          event.stopPropagation();
          closePicker();
        }}>
          {pickerEmpty ? <div className="recipient-picker" role="group" aria-label={memberPicker ? "选择要提及的成员" : "选择要引用的任务"}>
            <header className="picker-empty" id={memberPicker ? "mention-choices" : "task-reference-choices"}>
              <span role="status">{memberPicker ? "没有其他匹配的成员" : "没有匹配的可引用任务"}</span>
              <button type="button" className="button-link" aria-description={memberPicker ? "关闭成员选择" : "关闭任务选择"}
                onClick={closePicker}>关闭并保留文字</button>
            </header>
          </div> : memberPicker ? <div className="recipient-picker" role="group" aria-label="选择要提及的成员">
            <header>
              <span>选择收件人</span>
              {selected < 0 && <span className="picker-hint">↑↓ 选择，回车确认</span>}
              <button type="button" className="icon-button" aria-label="关闭成员选择" onClick={closePicker}>
                <Icon name="close" size={16} />
              </button>
            </header>
            <div ref={pickerList} id="mention-choices">
              {choices.map((member, index) => {
                const entry = names.get(member.id);
                return <button key={member.id} id={`mention-${index}`} type="button" aria-label={entry?.label}
                  data-selected={index === selected} onClick={() => choose(member, memberPicker.mention)}>
                  <Avatar id={member.id} size={24} />
                  <span>{entry?.name}<small>{entry?.label.slice(entry.name.length)}</small></span>
                </button>;
              })}
            </div>
          </div> : taskPicker && <div className="recipient-picker" role="group" aria-label="选择要引用的任务">
            <header>
              <span>引用任务</span>
              <button type="button" className="icon-button" aria-label="关闭任务选择" onClick={closePicker}>
                <Icon name="close" size={16} />
              </button>
            </header>
            <div ref={pickerList} id="task-reference-choices">
              {referencesFull ? <span className="muted" role="status">文件和任务合计最多 16 项，请先移除已有引用。</span> :
                taskCatalog.error && !taskCatalog.data ? <span className="muted" role="alert">任务读取失败：{taskCatalog.error}　关闭后重新输入 # 可重试。</span> :
                !taskCatalog.data ? <span className="muted" role="status">正在读取任务…</span> :
                taskChoices.map((task, index) => {
                  const assignee = task.assignee_member_id ? names.get(task.assignee_member_id)?.recipient : undefined;
                  return <button key={task.id} id={`task-ref-${index}`} type="button"
                    data-selected={index === selected} onClick={() => chooseTask(task, taskPicker.token)}>
                    <span className="task-picker-title">{task.title}</span>
                    <small className="task-picker-meta"><TaskMark task={task} />{assignee ? `${assignee} · ` : ""}{taskStatusLabel(task)}</small>
                  </button>;
                })}
            </div>
          </div>}
          {!!hasContext && <div className="composer-context">
            {draft.quote && <div className="composer-quote" data-answer={!!target || undefined}>
              <button type="button" onClick={() => locateQuote(draft.quote!.id)} aria-description={composerOnly ? "到子区查看原消息" : "定位原消息"}>
                <Icon name="reply" size={16} />
                <span>{target ? <strong>{stale ? "答复" : "将答复"}</strong> : "回复"} {label(draft.quote)} · {replyPreview || "查看原消息"}</span>
              </button>
              {target && <button type="button" className="button-link" onClick={() => {
                storeDraft({ ...draft, ordinary: true, quote: target.automatic ? undefined : { ...draft.quote!, answer: undefined } });
                textarea.current?.focus();
              }}>作为普通消息</button>}
              <button type="button" className="icon-button" aria-label="取消引用" aria-description="取消回复对象，保留草稿正文和其他来源"
                onClick={() => {
                  storeDraft({ ...draft, ordinary: !!draft.quote?.answer, quote: undefined });
                  textarea.current?.focus();
                }}>
                <Icon name="close" size={16} />
              </button>
            </div>}
            {target && (waitingForCard || questionChanged || expired || answeredHere) && <div className="mention-hint" role="status">
              {answeredHere ? "原题已答复，草稿已保留。" : waitingForCard ? "原答复尚未确认，请在问题卡核对。" :
                expired ? "目标已到期，请重新选择。" : "问题已变化或暂时无法核对，请重新选择。"}
              {waitingForCard && sameQuestion && <button type="button" onClick={() => locateQuote(sameQuestion.source_message_id)}>定位原题</button>}
            </div>}
            <ReferenceList items={draft.references} onOpenTask={onOpenTask}
              onRemove={item => storeDraft({ ...draft, references: draft.references?.filter(ref => ref !== item) })} />
            {plainMention && <div className="mention-hint">未指定收件人，正文中的 @ 仅作文字。
              <button type="button" onClick={() => { openPicker(); textarea.current?.focus(); }}>选择收件人</button>
            </div>}
            {!!draft.recipients.length && <div className="composer-recipients" role="group" aria-label="指定成员">
              收件人{draft.recipients.map(id =>
                <button type="button" key={id} aria-label={`移除收件人 ${recipientName(id)}`} data-invalid={invalid.includes(id)}
                  onClick={() => removeRecipient(id)}>
                  @{recipientName(id)}{invalid.includes(id) && !checkFailed && " · 无法指定"}<Icon name="close" size={14} />
                </button>)}
              {checkingRecipients && <span role="status">正在核对收件人…</span>}
            </div>}
            {checkFailed && !pending && <div className="button-row">
              <p role="alert">暂时无法核对收件人，消息尚未发送。</p>
              <button type="button" onClick={() => setPolicyAttempt(n => n + 1)}>重新核对收件人</button>
            </div>}
            {!checkFailed && !!invalid.length && <p role="alert"><span className="sr-only">收件人{invalid.map(recipientName).join("、")}当前无法指定。</span>请移除或重新选择不可用的收件人。</p>}
            <DraftFiles draft={draft} path={path} uploads={uploads} retryAnswer={!!retryAnswer} onPreview={setPreview}
              onRemove={index => {
                storeDraft({ ...draft, attachments: draft.attachments?.filter((_, at) => index !== at) });
                textarea.current?.focus();
              }}
              onRetryUpload={onRetryUpload}
              onRemoveUpload={key => { onRemoveUpload(key); textarea.current?.focus(); }} />
            {retryAnswer && !writing && <div className="pending-message" role="status">
              <strong>待确认的原答复</strong>
              {sameQuestion && <button type="button" className="button-link" onClick={() => locateQuote(sameQuestion.source_message_id)}>
                {questionSummary(sameQuestion.question)}
              </button>}
              <p>{retryAnswer.text}</p>
              <span>{answeredHere ? "原题已有答复，请到收件箱核对。" : expired ? "原题已过期，不能重试。" :
                retryBlocked ? "原题已变化，请到收件箱核对。" : "重试仅提交原答复，保留新草稿。"}</span>
            </div>}
            {failure && !original && <p role="alert">{failure}</p>}
          </div>}
          {original && !writing && <section className="original-message" aria-label="待确认的原消息">
            <header role="alert"><strong>{original.steer_turn_id ? "原补充" : "原消息"} · 发送结果未知</strong>
              <span>原请求只读，重试不含新草稿</span>
            </header>
            <div className="original-content" tabIndex={0}>
              {original.steer_turn_id && <p>原运行 · {original.steer_turn_id}</p>}
              {!!original.recipient_member_ids?.length && <p>原收件人 · {original.recipient_member_ids.map(recipientName).join("、")}</p>}
              {original.reply_to_message_id && <p className="original-reply">
                原回复对象 · {originalQuote ? label(originalQuote) + " · " + plainMessageExcerpt(originalQuote.content) : original.reply_to_message_id}
              </p>}
              {!!original.references?.length && <div role="group" aria-label="原引用，只读">
                <ReferenceList items={original.references} />
              </div>}
              <MessageContent content={original.content} path={path} onPreview={setPreview} />
            </div>
            {failure && <p role="alert">{failure}</p>}
          </section>}
          {(drafted || hasContext || writing || original) && <div className="composer-destination">{address}</div>}
          <div className="composer-line">
            <div className="composer-file-wrap" ref={fileMenuWrap} onBlur={event => {
              if (event.relatedTarget && !event.currentTarget.contains(event.relatedTarget)) setFileMenuOpen(false);
            }}>
              <button ref={fileButton} type="button" className="icon-button" aria-label="添加附件或引用文件、任务"
                data-tip="附件" aria-haspopup="menu" aria-expanded={fileMenuOpen}
                onKeyDown={event => {
                  if (event.key === "ArrowDown") { event.preventDefault(); setFileMenuOpen(true); }
                }} onClick={() => setFileMenuOpen(open => !open)}>
                <Icon name="paperclip" size={16} />
              </button>
              {fileMenuOpen && <div className="composer-file-popover" role="menu" aria-label="文件操作" onKeyDown={event => {
                if (!["ArrowUp", "ArrowDown", "Home", "End"].includes(event.key)) return;
                event.preventDefault();
                const items = [...event.currentTarget.querySelectorAll<HTMLButtonElement>("button:enabled")];
                const at = items.indexOf(document.activeElement as HTMLButtonElement);
                const next = event.key === "Home" ? 0 : event.key === "End" ? items.length - 1 : at + (event.key === "ArrowDown" ? 1 : -1);
                items[(next + items.length) % items.length]?.focus();
              }}>
                <button type="button" role="menuitem" onClick={() => {
                  setFileMenuOpen(false);
                  textarea.current?.focus();
                  fileInput.current?.click();
                }}>
                  <Icon name="plus" size={15} /><span>添加附件</span>
                </button>
                <button type="button" role="menuitem" disabled={referencesFull} onClick={() => {
                  setFileMenuOpen(false);
                  setReferenceOpen(true);
                }}>
                  <Icon name="file" size={15} /><span>引用文件或任务</span>
                </button>
                {referencesFull && <small role="status">文件和任务合计最多 {maxReferences} 项，请先移除一个来源。</small>}
              </div>}
            </div>
            <input ref={fileInput} type="file" multiple hidden aria-label="选择附件文件" onChange={event => {
              const input = event.currentTarget;
              if (input.files?.length) onUpload(input.files);
              input.value = "";
            }} />
            <textarea ref={textarea} aria-label={composerOnly ? "子区消息" : "消息"} aria-description={address}
              value={draft.content} placeholder={!draft.content && (hasContext || writing) ? "写消息" : placeholder} rows={1} onKeyDown={handleKey}
              aria-controls={memberPicker ? "mention-choices" : taskPicker ? "task-reference-choices" : undefined}
              aria-activedescendant={selected >= 0 ? `${memberPicker ? "mention" : "task-ref"}-${selected}` : undefined}
              onPaste={event => {
                if (!event.clipboardData.files.length) return;
                if (!event.clipboardData.getData("text/plain") && !event.clipboardData.getData("text/html")) event.preventDefault();
                onUpload(event.clipboardData.files);
              }}
              onCompositionStart={event => { composing.current = event.currentTarget.value; setPicker(null); }}
              onCompositionEnd={event => {
                if (event.currentTarget.value !== composing.current) findTrigger(event.currentTarget);
                composing.current = null;
              }}
              onChange={event => {
                if (composing.current === null) findTrigger(event.currentTarget);
                const content = event.currentTarget.value;
                const next = { ...draft, content, ordinary: content ? draft.ordinary : undefined };
                storeDraft({ ...next, quote: matchAnswer(path, next, feed.items.at(-1), decisionsByMessage) });
              }} />
            {elsewhere ? <button type="button" key="resume" className="button-link composer-resume" disabled={editor.saving} onClick={editor.edit}>
              {retryAnswer ? "在此核对" : "在此作答"}
            </button> : <button type="submit" key="submit" className="icon-button composer-send" disabled={!canSend} aria-label={actionLabel}
              aria-description={`${address}。Enter 提交，Shift+Enter 换行`} data-tip={pending || writing || answering ? undefined : "发送"}>
              {pending || writing || answering ? actionLabel : <>
                <span className="send-new-label" aria-hidden="true">发新消息</span>
                <Icon name="up" size={16} />
              </>}
            </button>}
          </div>
        </form>}
    </div>)}
    {referenceOpen && <ReferenceDialog path={path} subareaId={subareaId} selected={draft.references}
      onClose={() => { returnFromReference.current = true; setReferenceOpen(false); }}
      onSelect={item => {
        storeDraft({ ...draft, references: [...(draft.references ?? []), item],
          quote: draft.quote?.answer?.automatic ? undefined : draft.quote });
      }} />}
    {sync?.path === path && !readOnly && !subareaId && <SyncMessage names={names} path={path} message={sync.message} close={() => {
      setSync(undefined);
      focusMessageAction(sync.message.id);
    }} />}
    {preview && <FilePreview reference={preview} onClose={() => setPreview(undefined)} />}
    {messageMenu && <ContextMenu key={messageMenu.id} x={messageMenu.x} y={messageMenu.y} label="消息操作" groups={messageMenu.groups}
      anchor={messageMenu.anchor} avoid={messageMenu.avoid} onClose={reason => {
        setMessageMenu(null);
        if (reason !== "dismiss") focusMessageAction(messageMenu.id);
      }} />}
    {collectMessage && !readOnly && createPortal(<ExperienceSelection message={collectMessage} items={feed.items} label={label} close={() => {
      setCollectMessage(undefined);
      focusMessageAction(collectMessage.id);
    }} />, document.body)}
  </div>;
}

function MessageQuote({ id, path, source, excerpt, quoted, label, locate }: {
  id: string;
  path: string;
  source?: Message["source_kind"];
  excerpt: string;
  quoted?: Message;
  label: (message: Quote) => string;
  locate: (id: string) => void;
}) {
  const { data } = useQuery<{ items: Message[] }>(!quoted && source === "member" ? path + "/history?message_id=" + encodeURIComponent(id) : "", 0);
  const original = quoted ?? data?.items?.find(item => item.id === id && item.source_kind === source && channelPath(item) === path);
  return <button className="message-quote" aria-label={excerpt} aria-description={original ? `跳转到${label(original)}的原消息` : "跳转到原消息"}
    onClick={() => locate(id)}>
    {original ? <>
      <Avatar id={original.sender_id} kind={avatarKind(original.source_kind)} size={16} />
      <MemberName id={original.source_kind === "member" ? original.sender_id : undefined}>@{label(original)}</MemberName>
    </> : source && <strong>{sourceLabels[source]}</strong>}
    <span>{excerpt}</span>
  </button>;
}

function MessageActions({ feedback, onCopy, onReply, onMenu, expanded }: {
  feedback: string; onCopy: () => void; onReply?: () => void; expanded: boolean;
  onMenu: (event: MouseEvent<HTMLElement> | KeyboardEvent<HTMLElement>) => void;
}) {
  return <>
    {feedback && <span role="status">{feedback}</span>}
    {onReply && <button type="button" className="icon-button" onClick={onReply} aria-label="回复" data-tip="回复">
      <Icon name="reply" size={16} />
    </button>}
    <button type="button" className="icon-button" onClick={onCopy} aria-label="复制消息" data-tip="复制">
      <Icon name={feedback === "消息已复制" ? "check" : "copy"} size={16} />
    </button>
    <button type="button" className="icon-button message-menu-trigger" onClick={onMenu} aria-label="消息操作" data-tip="更多"
      aria-haspopup="menu" aria-expanded={expanded} onKeyDown={event => { if (event.key === "ArrowDown") onMenu(event); }}>
      <Icon name="more" size={16} />
    </button>
  </>;
}

function MessageRouting({ message, recovery, hasDecision, action, members, memberNames, path, readOnly, onRerouted }: {
  hasDecision: boolean;
  action?: string;
  recovery?: ReactNode;
  message: Message;
  members: Member[];
  memberNames: RecipientNames;
  path: string;
  readOnly: boolean;
  onRerouted: (result: MessageResult) => void;
}) {
  const route = message.route;
  if (!route) return null;

  const names = route.recipient_member_ids?.map(id => memberNames.get(id)?.recipient || "成员").join("、");
  const { text, explanation } = routeText(route, names, hasDecision, !!recovery, action);
  const canReroute = !readOnly && route.status === "unavailable" &&
    !(route.steer_state && ["pending", "sending", "unknown"].includes(route.steer_state));
  if (!text && !recovery && !canReroute) return null;
  const endpoint = `${path}/${encodeURIComponent(message.id)}/reroute`;
  return <>
    {text && <div className="message-route" aria-label="消息路由状态" data-status={route.status} data-queue={route.queue_state}>
      <span>{text}</span>
      {explanation && <details key={explanation}><summary>安排详情</summary><p>{explanation}</p></details>}
    </div>}
    {recovery}
    {canReroute && <RerouteMessage key={endpoint} endpoint={endpoint} memberNames={memberNames} onRerouted={onRerouted}
      members={members.filter(member => !member.task_id || member.task_id === message.task_id)} />}
  </>;
}

function RerouteMessage({ endpoint, members, memberNames, onRerouted }: {
  endpoint: string;
  members: Member[];
  memberNames: RecipientNames;
  onRerouted: (result: MessageResult) => void;
}) {
  const previous = () => readJournal()?.find(item => item.path === endpoint && item.method === "POST");
  const pending = previous();
  const [open, setOpen] = useState(!!pending);
  const [busy, setBusy] = useState(false);
  const [failure, setFailure] = useState("");
  const [recipient, setRecipient] = useState("");
  const restore = useRef(false);
  const trigger = useRef<HTMLButtonElement>(null);
  const choice = useRef<HTMLSelectElement>(null);
  const confirm = useRef<HTMLButtonElement>(null);
  const retryBody = pending?.body as RerouteMessageInput | undefined;
  const original = retryBody?.recipient_member_ids;
  const valid = !pending || !!retryBody && typeof retryBody === "object" && !Array.isArray(retryBody) &&
    Object.keys(retryBody).every(key => key === "recipient_member_ids") &&
    (original === undefined || Array.isArray(original) && original.every(id => typeof id === "string" && !!id));
  const missing = !!recipient && !members.some(member => member.id === recipient);
  const name = (id: string) => memberNames.get(id)?.recipient ?? "成员 · " + id;
  useLayoutEffect(() => {
    if (!restore.current || busy) return;
    restore.current = false;
    (open ? choice.current ?? confirm.current : trigger.current)?.focus();
  }, [open, busy, pending?.key]);

  async function reroute(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (busy || !valid || !pending && missing) return;
    if (!readJournal() || previous()?.key !== pending?.key) {
      setFailure("原安排记录已变化，请先到「写入待确认」核对。");
      return;
    }
    const body = retryBody ?? (recipient ? { recipient_member_ids: [recipient] } : {});
    setBusy(true);
    setFailure("");
    try {
      const result = await request<MessageResult>(endpoint, { method: "POST", body, key: pending?.key });
      onRerouted(result);
      setOpen(false);
    } catch (error) {
      restore.current = true;
      setFailure(errorText(error));
    } finally {
      setBusy(false);
    }
  }

  if (!open) return <button ref={trigger} type="button" className="message-decision" aria-expanded={false}
    onClick={() => { restore.current = true; setOpen(true); }}>
    {pending ? "核对原安排" : "重新安排"}
  </button>;
  return <form className="ws-form message-reroute" aria-label="重新安排" onSubmit={reroute}>
    {busy ? <p role="status">正在提交安排…</p> : pending ? valid ? <div>
      <strong>安排结果待确认</strong>
      <p>{original?.length ? "原请求收件人 " + original.map(name).join("、") : "原请求沿用上次安排"}</p>
    </div> : <p role="alert">无法识别原请求，请到「写入待确认」核对。</p> : <>
      <label>重新安排给<select ref={choice} name="recipient" value={recipient} onChange={event => setRecipient(event.target.value)}>
        <option value="">沿用上次安排</option>
        {missing && <option value={recipient} disabled>{name(recipient)}（不可用）</option>}
        {members.map(member => <option key={member.id} value={member.id}>{name(member.id)}</option>)}
      </select></label>
      <p className="muted">{missing ? "所选成员已不可用，请重新选择。" : recipient ?
        `将这条消息改派给${name(recipient)}。` : "使用最近一次失败的安排重试这条消息。"}</p>
    </>}
    {failure && <p role="alert">{failure}</p>}
    <div className="button-row">
      <button type="button" className="button-secondary" disabled={busy} onClick={() => {
        restore.current = true;
        setRecipient("");
        setOpen(false);
        setFailure("");
      }}>取消</button>
      {!busy && valid && <button ref={confirm} disabled={!pending && missing}>{pending ? "重试原安排" : "确认安排"}</button>}
    </div>
  </form>;
}
