import { useSendKey } from "../../preferences";
import { BrowserShare } from "../browser/BrowserDevice";
import { byLocale, getLocale, useLocale } from "../../i18n";
import { t } from "../../i18n/chat";
import { useOpenArtifacts } from "../artifacts/ArtifactNavigation";
import { StatusMark, TaskMark } from "../operations/StatusMark";
import { Fragment, useCallback, useEffect, useId, useLayoutEffect, useMemo, useRef, useState } from "react";
import type { FormEvent, KeyboardEvent, MouseEvent, ReactNode } from "react";
import { createPortal } from "react-dom";
import { Disclosure } from "../../ui/Accordion";
import { AlertBanner } from "../../ui/Alert";
import { EmptyState } from "../../ui/EmptyState";
import { Button } from "../../ui/Button";
import { ScrollRail, type ScrollMark } from "../../ui/ScrollRail";
import { Select } from "../../ui/Select";
import { useDialogEntry } from "../../ui/Dialog";
import { DropdownMenu } from "../../ui/DropdownMenu";
import { api, ApiError, checkRemoteWrite, errorText, getAnswerPath, pendingWrites, query, readJournal, readLocal, request, streamKey, writeLocal } from "../../api/client";
import { directMemoryCandidate, previewDirectMemory } from "../../api/directMemory";
import { DirectMemoryCard, type MemoryNotice } from "./DirectMemory";
import { confirmedAnswer } from "../../api/answers";
import type { BotConversation, BranchSource, DirectChat } from "../../api/types";
import { NewDirectChat, type DirectList } from "../workspace/DirectChats";
import { useCatalog, useQuery } from "../../api/queries";
import type { LiveRunActivity } from "../../api/liveActivity";
import type { AnswerInput, Decision, FileChange, InboxChannel, Member, Message, MessageInput, MessageReference, MessageResult, Policy, RerouteMessageInput, RunChanges, SkillSnapshot, Task } from "../../api/types";
import { AdminMark, Avatar, MemberName, useIdentity } from "../../Avatar";
import { Icon } from "../../Icon";
import { ContextMenu, type ContextMenuGroup } from "../../ui/ContextMenu";
import { HoverCardGroup } from "../../ui/HoverCard";
import { DecisionCard, pendingDecisionAnswer, useDecisionExpiry } from "../inbox/Inbox";
import { useAnswerPlace } from "../inbox/AnswerWorkspace";
import { canRetryAnswer } from "../inbox/OriginalAnswer";
import { inlineDecisionKind, matchesQuestionMessage, questionPreview, questionSummary } from "../inbox/inboxData";
import { MemberAvatar } from "../members/MemberAvatar";
import { BotLink, BotLinks, BotMatcher, BotText, DirectNoticeNames } from "./BotLink";
import { ExperienceSelection } from "./CollectExperience";
import { ExperienceNotice, verifiedShare, type ExperiencePage, type ExperienceShare } from "./ExperienceNotice";
import { ConstraintNotice, useConstraintNotices } from "./ConstraintNotice";
import { messageNotice } from "./messageNotices";
import { writeReceipt } from "./WriteReceipt";
import { decisionAction, routeDelivery, routeText } from "./routeLabels";
import { inChat, messageLookup, useFeed, useScrollReveal, useTimeline, type MessageJump } from "./history";
import { DirectActivity, DirectRead } from "./DirectActivity";
import { DirectRoutineCard, RoutineNotice } from "./DirectRoutineCard";
import { localZone } from "../schedules/RuleFields";
import { DirectTeamCard } from "./DirectTeamCard";
import { DirectLookup } from "./DirectLookup";
import { BotRelay, type RelayAccess } from "./BotRelay";
import { useMessageRecovery } from "./MessageRecovery";
import { ChatChanges } from "../changes/ChatChanges";
import { useReplyChanges, type ChangeScope } from "../changes/useReplyChanges";
import { LiveActivity, RunControls, ReplyProgress, useRunStops } from "./LiveActivity";
import { DeliveryOutcomes } from "./DeliveryOutcomes";
import { RunDestination, runDestination, type RunTargets } from "./RunDestination";
import { useReplies } from "./replies";
import type { RecipientNames } from "./mentions";
import { chatNames } from "./authorNames";
import { SelectionToolbar } from "./SelectionToolbar";
import { FilePreview, MessageContent, plainMessageExcerpt } from "./MessageContent";
import type { PreviewReference } from "./MessageContent";
import { answerDraftKey, answerQuote, canReply, clearSentAnswer, hasMention, matchAnswer, pendingChatWrite, plainReply } from "./answers";
import { ComposerFileTray } from "./ComposerFileTray";
import { ComposerFailure } from "./ComposerFailure";
import { FileTypeIcon, fileBaseName } from "./FileTypeIcon";
import { ComposerPopover, type ComposerPopoverGroup, type ComposerPopoverItem } from "./ComposerPopover";
import { ComposerRichInput, type ComposerCompletionAnimation } from "./ComposerRichInput";
import {
  detectComposerTrigger,
  extractChannelScope,
  findAtomicTokenAtCaret,
  findTokenReopenTrigger,
  insertComposerTokens,
  reconcileTokens,
  removeTokenRange,
  replaceTextRange,
  type ComposerToken,
  type ComposerTokenInput,
  type ComposerTrigger,
} from "./composerTokens";
import { attachmentText, clearSentDraft, draftAttachmentIDs, draftChanged, draftContent, draftPresenceChanged, draftStorageKey, emptyDraft, hasChatDraft } from "./draft";
import type { Draft, Quote, TaskReference } from "./draft";
import type { ChatUpload } from "./uploads";
import { MessageReferences, ReferenceDialog, ReferenceList, SyncMessage } from "./References";
import { skillSource } from "../operations/SkillRecord";
import { taskStatusLabel } from "../operations/task-status";
import "./chat.css";
import "./direct-feed.css";

const maxReferences = 16;
type FileRef = Extract<MessageReference, { kind: "file" }>;
type Picker =
  | { kind: "slash"; trigger: ComposerTrigger; selected?: string; reopenTokenId?: string }
  | { kind: "at"; trigger?: ComposerTrigger; selected?: string; reopenTokenId?: string }
  | { kind: "hash"; trigger: ComposerTrigger; selected?: string; reopenTokenId?: string };

function applyComposerEdit(input: HTMLTextAreaElement | null, edit: { value: string; caret: number }) {
  if (!input) return;
  input.value = edit.value;
  input.setSelectionRange(edit.caret, edit.caret);
}

function fileDirectoryLabel(item: FileRef): string {
  const slash = item.path.lastIndexOf("/");
  if (slash <= 0) return item.copy_name;
  return `${item.copy_name} · ${item.path.slice(0, slash)}`;
}

function memberDescription(member: Member, sharedLabel: string): string {
  const parts = [member.role, member.model || member.provider_id].filter(Boolean);
  if (parts.length) return parts.join(" · ");
  if (sharedLabel) return sharedLabel;
  return t("频道成员");
}

const sourceLabels = {
  local_user_chat: "你", local_user_policy: "你", member: "成员", platform: "平台", unknown: "来源未知",
} as const satisfies Record<Message["source_kind"], string>;

const dayFormat = byLocale(locale => new Intl.DateTimeFormat(locale, { dateStyle: "long" }));
const timeFormat = byLocale(locale => new Intl.DateTimeFormat(locale, { hour: "2-digit", minute: "2-digit", hour12: false }));

function avatarKind(source: Message["source_kind"]) {
  if (source === "member") return "member";
  return source === "local_user_chat" || source === "local_user_policy" ? "user" : "system";
}

type RowMetaContext = {
  readOnly: boolean;
  timeDividers: boolean;
  retiredChatId?: string;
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
  if (message.inherited_author) return { outgoing: false, hasQuestionCard: false };
  const share = !ctx.readOnly && !ctx.subareaId && ctx.hasExperience
    ? verifiedShare(message, ctx.experienceShares?.get(message.id))
    : undefined;
  const files = ctx.changesByMessage.get(message.id);
  const answered = ctx.answersByMessage?.get(message.id);
  const candidate = answered ?? ctx.decisionsByMessage?.get(message.id);
  const decision = candidate && matchesQuestionMessage(message, candidate, ctx.retiredChatId) ? candidate : undefined;
  const cardKind = answered ? "question" : decision && inlineDecisionKind(decision);
  const hasQuestionCard = Boolean(decision && cardKind && ctx.hasAnswer &&
    (!ctx.readOnly || decision.relay === "direct_chat" && decision.status !== "open"));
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
  const today = dayFormat().format(new Date());
  let day = "";
  let previousTime = 0;
  let previousOutgoing = false;
  return items.map((message, index) => {
    const previous = items[index - 1];
    const date = new Date(message.created_at);
    const nextDay = dayFormat().format(date);
    const samePeriod = nextDay === day && date.getTime() >= previousTime && date.getTime() - previousTime < 7 * 60_000;
    const time = timeFormat().format(date);
    const divider = ctx.timeDividers
      ? samePeriod ? "" : `${nextDay === today ? t("今天") : nextDay} ${time}`
      : nextDay !== day ? nextDay : "";
    const meta = resolveRowMeta(message, ctx);
    const grouped = samePeriod && unread !== message.id && !message.reply_to_message_id &&
      (message.source_kind === "member" || message.source_kind === "local_user_chat") &&
      previous?.sender_id === message.sender_id && previous.source_kind === message.source_kind && previous.inherited_author === message.inherited_author &&
      previousOutgoing === meta.outgoing;
    day = nextDay;
    previousTime = date.getTime();
    previousOutgoing = meta.outgoing;
    const quoted = message.reply_to_message_id ? messages.get(message.reply_to_message_id) : undefined;
    const sameSource = message.subarea_id && message.subarea_id === message.task_id &&
      message.source_kind === "local_user_chat" && message.quoted_source_kind === "local_user_chat" &&
      message.quote_excerpt && message.quote_excerpt === message.content && !quoted;
    return {
      message, divider, grouped, ...meta, at: date.getTime(), time, stamp: date.toLocaleString(getLocale()),
      excerpt: sameSource ? t("查看来源消息") : (message.quote_excerpt && plainMessageExcerpt(message.quote_excerpt)) || t("查看原消息"),
      quoted,
    };
  });
}

function questionMarks(list: HTMLElement, messages: Message[], locate: (id: string) => void) {
  const targets = new Map(Array.from(list.querySelectorAll<HTMLElement>("[data-message]"), node => [node.dataset.message, node]));
  const replies = new Map<string, string>();
  const marks: ScrollMark[] = [];
  let question: Message | undefined;
  for (const message of messages) {
    if (message.source_kind === "local_user_chat") {
      question = message;
      const target = targets.get(message.id);
      if (!target) continue;
      marks.push({
        id: message.id, target, jump: () => locate(message.id),
        preview: () => {
          const answer = replies.get(message.id);
          const prompt = plainMessageExcerpt(message.content).slice(0, 60) || t("附件");
          return answer ? t("问　{0}\n答　{1}", prompt, plainMessageExcerpt(answer).slice(0, 60)) : t("问　{0}", prompt);
        },
      });
    } else if (message.source_kind === "member") {
      const id = message.reply_to_message_id ?? (question && message.sequence === question.sequence + 1 ? question.id : undefined);
      if (id && !replies.has(id)) replies.set(id, message.content);
    }
  }
  return marks;
}

function MemberNoticeText({ content, created, creator }: {
  content: string; created?: Member; creator?: Member;
}) {
  const administrator = content.match(/^已创建管理员 Bot「(.+)」，已加入频道(。Agent 尚未就绪，请在工作区设置中检查后再接话)?$/u);
  if (administrator) return <>
    {t("新建的管理员「")}<BotLink member={created} hoverCard>{administrator[1]}</BotLink>{t("」已加入频道")}
    {administrator[2] && <span className="member-unavailable">{t("。Agent 尚未就绪，暂不能接话。请检查工作区设置。")}</span>}
  </>;
  for (const event of [" 已加入频道", " 加入了群聊", " 退出了群聊"] as const) {
    if (content.length <= event.length || !content.endsWith(event)) continue;
    const name = content.slice(0, -event.length);
    return <><BotLink member={created} hoverCard>{name}</BotLink>{event === " 已加入频道" ? t("已加入频道") : t(event)}</>;
  }
  const temporary = content.match(/^(.+?)创建了临时成员「(.+?)」(.*)$/su);
  if (!temporary) return <BotText text={content} hoverCard />;
  const [, author, name, suffix] = temporary;
  const joined = "，已加入频道";
  const details = suffix.endsWith(joined) ? suffix.slice(0, -joined.length) : suffix;
  const role = created?.role && `（角色：${created.role}）`;
  return <>
    <BotLink member={creator} hoverCard>{author}</BotLink>{t("创建了临时成员「")}<BotLink member={created} hoverCard>{name}</BotLink>{t("」")}
    {details && details !== role ? suffix : suffix.endsWith(joined) && t(joined)}
  </>;
}

export type ComposerPosition = Pick<HTMLTextAreaElement, "selectionStart" | "selectionEnd" | "selectionDirection" | "scrollTop">;

type Props = {
  channelName?: string;
  botGroup?: boolean;
  botLinks?: { bots?: BotConversation[]; boundChat?: string; onOpen: (id: string) => void };
  branchList?: DirectList;
  direct?: DirectChat;
  directCheck?: "checking" | "unavailable";
  browserSharing?: boolean;
  questionChecking?: boolean;
  questionError?: string;
  onRefreshQuestions?: () => void;
  onDirectChange?: () => void;
  checkin?: ReactNode;
  relayAccess?: RelayAccess;
  experienceShares?: ReadonlyMap<string, ExperienceShare>;
  onOpenExperience?: (page: ExperiencePage) => void;
  administratorId?: string;
  path: string;
  subareaId?: string;
  onLocate?: (message: Message) => void;
  onDeadLetters?: (trigger: HTMLButtonElement, messageId: string) => void;
  tasksById?: ReadonlyMap<string, Task>;
  renderSubarea?: (id: string) => ReactNode;
  members: Member[];
  messageRevision: number;
  resetRevision?: number;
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
  jump?: MessageJump;
  mention?: { id: string; ticket: number };
  decisionsByMessage?: ReadonlyMap<string, Decision>;
  answersByMessage?: ReadonlyMap<string, Decision>;
  onAnswerHistory?: (path: string) => void;
  onSubareaHistory?: (path: string) => void;
  runTargets?: RunTargets;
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
  onOpenChangeFile?: (run: RunChanges, file: FileChange) => void;
  onSent: (result: MessageResult) => void;
};

export function Chat({
  channelName, botGroup, botLinks, direct, branchList, onDirectChange, administratorId, path, subareaId, onLocate, onDeadLetters, renderSubarea, members, messageRevision, resetRevision,
  experienceShares, onOpenExperience, directCheck, browserSharing, questionChecking, questionError, onRefreshQuestions,
  changes,
  receiptRevision = 0, policyRevision = 0, visible, composerOnly, composerHost, positions, layoutSignal, inbox, onRead, readOnly: archived,
  jump, mention, decisionsByMessage, answersByMessage, onAnswerHistory, onSubareaHistory, runTargets, activity, activityFresh = false,
  uploads, onUpload, onRetryUpload, onRemoveUpload,
  onDecision, onAnswer, checkin, relayAccess,
  taskReference, onTaskReferenced, onOpenTask, onOpenSubarea, onOpenChangeFile, onSent, tasksById,
}: Props) {
  const readOnly = Boolean(archived || direct?.read_only || direct?.handoff || directCheck);
  const identity = useIdentity(direct?.bot_id ?? "");
  const filesUnavailable = Boolean(direct && readOnly);
  const draftKey = draftStorageKey(streamKey(path, subareaId));
  const messagesPath = `${path}/messages`;
  const [draft, setDraft] = useState(() => readLocal(draftKey, emptyDraft));
  const [failure, setFailure] = useState("");
  const openingBot = useRef(false);
  const [botError, setBotError] = useState("");
  const openArtifacts = useOpenArtifacts();
  const fileMenuTrigger = useRef<HTMLButtonElement>(null);
  const fileMenuScope = `${path}\0${subareaId ?? ""}`;
  const [fileMenuOpen, setFileMenuOpen] = useState(false);
  const [prevFileMenuScope, setPrevFileMenuScope] = useState(fileMenuScope);
  if (prevFileMenuScope !== fileMenuScope) {
    setPrevFileMenuScope(fileMenuScope);
    if (fileMenuOpen) setFileMenuOpen(false);
  }
  if ((direct || readOnly) && fileMenuOpen) {
    setFileMenuOpen(false);
  }
  const [referenceOpen, setReferenceOpen, referenceKey] = useDialogEntry<true>();
  const [sync, setSync, syncKey] = useDialogEntry<{ path: string; message: Message }>();
  const [preview, setPreview, previewKey] = useDialogEntry<PreviewReference>();
  const [messageMenu, setMessageMenu] = useState<{
    id: string; x: number; y: number; anchor: HTMLButtonElement; avoid: HTMLElement; heading?: string; groups: ContextMenuGroup[];
  } | null>(null);
  const [collectMessage, setCollectMessage, collectKey] = useDialogEntry<Message>();
  const [branch, setBranch, branchKey] = useDialogEntry<BranchSource>();
  const [copyFeedback, setCopyFeedback] = useState<{ key: string; id?: string; copied: boolean }>();
  const [sentMessage, setSentMessage] = useState<Message>();
  const [writing, setWriting] = useState(false);
  const [memory, setMemory] = useState<MemoryNotice>();
  const reviewingMemory = memory && memory.chat_id === direct?.id && "original" in memory;
  const [dragging, setDragging] = useState(false);
  const [picker, setPicker] = useState<Picker | null>(null);
  const tokens = useMemo(() => draft.tokens ?? [], [draft.tokens]);
  const [completion, setCompletion] = useState<ComposerCompletionAnimation | null>(null);
  const [popoverAnchorLeft, setPopoverAnchorLeft] = useState(0);
  const [policyAttempt, setPolicyAttempt] = useState(draft.recipients.length ? 1 : 0);
  const policy = useQuery<Policy>(policyAttempt ? path + "/policy" : "", policyRevision + policyAttempt);
  const feed = useFeed(path, messageRevision, activityFresh, subareaId, jump?.source && (direct?.project_id ?? jump.source.project_id ?? ""), resetRevision);
  const constraints = useConstraintNotices(path, composerOnly ? undefined : subareaId, feed.items);
  const timeline = useTimeline(path, visible, feed, jump, subareaId, onLocate, layoutSignal, direct?.first_unread_message_id);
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
  useLayoutEffect(() => {
    setMessageMenu(null);
    if (readOnly) setBranch(undefined);
    if (readOnly) setMemory(undefined);
    if (filesUnavailable) setPreview(undefined);
  }, [path, subareaId, readOnly, filesUnavailable]);
  useEffect(() => {
    if (!copyFeedback) return;
    const timer = window.setTimeout(() => setCopyFeedback(undefined), 2000);
    return () => window.clearTimeout(timer);
  }, [copyFeedback]);
  const copyMessage = useCallback(async (id: string | undefined, content: string) => {
    try {
      await navigator.clipboard.writeText(content);
      if (alive.current) setCopyFeedback({ key: draftKey, id, copied: true });
    } catch {
      if (alive.current) setCopyFeedback({ key: draftKey, id, copied: false });
    }
  }, [draftKey]);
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
  const replies = useReplies(path, activity, feed.items, add, activityFresh, readOnly || direct ? undefined : decisionsByMessage,
    subareaId ? tasksById?.get(subareaId) : undefined);
  const control = useRunStops(path, replies.controls);
  const hasExperience = Boolean(onOpenExperience);
  const hasAnswer = Boolean(onAnswer);
  const retiredChatId = direct?.read_only ? direct.id : undefined;
  const timeDividers = !!direct || !subareaId;
  const locale = useLocale();
  const requireCtrl = useSendKey() === "ctrl";
  const rows = useMemo(() => groupMessages(replies.items, timeline.unread, {
    readOnly, timeDividers, retiredChatId, subareaId, hasExperience, experienceShares, answersByMessage, decisionsByMessage,
    hasAnswer, constraints, tasksById, changesByMessage: changed.byMessage,
  }), [
    locale, replies.items, timeline.unread, readOnly, timeDividers, retiredChatId, subareaId, hasExperience, experienceShares,
    answersByMessage, decisionsByMessage, hasAnswer, constraints, tasksById, changed.byMessage,
  ]);
  const turnMarks = useCallback((list: HTMLElement) => questionMarks(list, replies.items, timeline.locate), [replies.items, timeline.locate]);
  const seen = timeline.reading && inbox && rows.some(row => row.message.id === inbox.through_message_id);
  useEffect(() => {
    if (seen && inbox) onRead?.(inbox);
  }, [seen, inbox?.through_message_id, onRead]);
  const textarea = useRef<HTMLTextAreaElement>(null);
  const resumeDraft = useRef(false);
  useLayoutEffect(() => {
    if (!direct || !visible) return;
    if (readOnly && document.activeElement === document.body) {
      resumeDraft.current = !!directCheck;
      timeline.list.current?.focus({ preventScroll: true });
    } else if (!readOnly && resumeDraft.current) {
      resumeDraft.current = false;
      if (document.activeElement === timeline.list.current || document.activeElement === document.body) {
        textarea.current?.focus({ preventScroll: true });
      }
    }
  }, [direct, directCheck, readOnly, visible, timeline.list]);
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
  const pickerId = useId();
  const referenceLimitId = useId();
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
  }, [quoteContent, locale]);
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
  const { recipients: names, authors } = useMemo(() => chatNames(members), [members, locale]);
  const recovery = useMessageRecovery(path, feed.items, names, messageRevision, activityFresh && !readOnly);
  const eligible = useMemo(() => {
    const allowed = policy.data?.allowed_worker_ids;
    return activeMembers.filter(member => !member.task_id &&
      (!allowed?.length || allowed.includes(member.id)));
  }, [activeMembers, policy.data]);
  const invalid = draft.recipients.filter(id => !eligible.some(member => member.id === id));
  const recipientName = (id: string) => names.get(id)?.recipient ?? t("成员 {0}", id);
  const channelScope = useMemo(() => extractChannelScope(path), [path]);
  const [taskCatalogState, setTaskCatalogState] = useState({ path: "", attempt: 0 });
  const taskAttempt = taskCatalogState.path === path ? taskCatalogState.attempt : 0;
  const taskCatalog = useCatalog<Task>(taskAttempt ? path + "/tasks" : "", receiptRevision + taskAttempt);
  const [skillCatalogState, setSkillCatalogState] = useState({ path: "", attempt: 0 });
  const skillAttempt = skillCatalogState.path === path ? skillCatalogState.attempt : 0;
  const skillCatalog = useCatalog<SkillSnapshot>(
    skillAttempt ? query("/api/v1/skills", channelScope ?? {}) : "",
    skillAttempt,
  );

  const slashPicker = picker?.kind === "slash" ? picker : null;
  const atPicker = picker?.kind === "at" ? picker : null;
  const hashPicker = picker?.kind === "hash" ? picker : null;
  const reopenedToken = useMemo(
    () => (picker?.reopenTokenId ? tokens.find(token => token.id === picker.reopenTokenId) : undefined),
    [picker?.reopenTokenId, tokens],
  );

  const atPickerOpen = Boolean(atPicker);
  const atFileQueryRaw = atPicker?.trigger?.query.trim() ?? "";
  const [atFileTerm, setAtFileTerm] = useState("");
  useEffect(() => {
    if (!atPickerOpen || !atFileQueryRaw) {
      setAtFileTerm("");
      return;
    }
    const timer = window.setTimeout(() => setAtFileTerm(atFileQueryRaw), 120);
    return () => window.clearTimeout(timer);
  }, [atPickerOpen, atFileQueryRaw]);

  const referencesFull = (draft.references?.length ?? 0) >= maxReferences;
  const fileSearchPath = atPicker && atFileTerm && !referencesFull
    ? query(path + "/references", { q: atFileTerm, task_id: subareaId })
    : "";
  const fileSearch = useQuery<{ items: MessageReference[]; partial?: boolean }>(fileSearchPath, 0);

  const filterSkills = useCallback((rawFilter: string) => {
    const q = rawFilter.trim().toLowerCase();
    const list = (skillCatalog.data ?? []).filter(skill =>
      !q || skill.name.toLowerCase().includes(q) || skill.description.toLowerCase().includes(q),
    );
    return list.sort((a, b) => {
      const aPrefix = q && a.name.toLowerCase().startsWith(q) ? 0 : 1;
      const bPrefix = q && b.name.toLowerCase().startsWith(q) ? 0 : 1;
      return aPrefix - bPrefix || a.name.localeCompare(b.name, locale);
    });
  }, [skillCatalog.data, locale]);

  const filterMembers = useCallback((rawFilter?: string, keepMemberId?: string) => {
    const q = (rawFilter ?? "").trim().toLowerCase();
    return eligible.filter(member =>
      (member.id === keepMemberId || !draft.recipients.includes(member.id)) &&
      (!q || member.name?.toLowerCase().includes(q) || member.role?.toLowerCase().includes(q) ||
        member.model?.toLowerCase().includes(q)),
    );
  }, [draft.recipients, eligible]);

  const referencedTaskIds = useMemo(
    () => new Set((draft.references ?? []).flatMap(item => item.kind === "task" ? [item.task_id] : [])),
    [draft.references],
  );
  const referencedFileKeys = useMemo(
    () => new Set((draft.references ?? []).flatMap(item => item.kind === "file" ? [`${item.copy_id}:${item.path}`] : [])),
    [draft.references],
  );
  const mergedTasks = useMemo(() => {
    const byId = new Map<string, Task>();
    if (tasksById) {
      for (const task of tasksById.values()) byId.set(task.id, task);
    }
    for (const task of taskCatalog.data ?? []) byId.set(task.id, task);
    return Array.from(byId.values());
  }, [tasksById, taskCatalog.data]);

  const filterTasks = useCallback((rawFilter: string, keepTaskId?: string) => {
    const q = rawFilter.trim().toLowerCase();
    return mergedTasks
      .filter(task => (task.id === keepTaskId || !referencedTaskIds.has(task.id)) &&
        (!q || task.title.toLowerCase().includes(q) || task.id.toLowerCase().includes(q)))
      .sort((a, b) => (Date.parse(b.preview?.created_at ?? b.created_at) || 0) - (Date.parse(a.preview?.created_at ?? a.created_at) || 0));
  }, [mergedTasks, referencedTaskIds]);

  const skillChoices = useMemo(
    () => slashPicker ? filterSkills(slashPicker.trigger.query) : [],
    [filterSkills, slashPicker],
  );
  const memberChoices = useMemo(
    () => atPicker
      ? filterMembers(atPicker.trigger?.query, reopenedToken?.kind === "member" ? reopenedToken.entityId : undefined)
      : [],
    [atPicker, filterMembers, reopenedToken],
  );
  const atTaskChoices = useMemo(
    () => atPicker?.trigger && !referencesFull
      ? filterTasks(atPicker.trigger.query, reopenedToken?.kind === "task" ? reopenedToken.entityId : undefined)
      : [],
    [atPicker, filterTasks, referencesFull, reopenedToken],
  );
  const atFileChoices = useMemo(() => {
    if (!atPicker?.trigger || !atFileTerm || atFileTerm !== atFileQueryRaw || referencesFull) return [];
    return (fileSearch.data?.items ?? []).filter(
      (item): item is FileRef => item.kind === "file" && !referencedFileKeys.has(`${item.copy_id}:${item.path}`),
    );
  }, [atPicker, atFileTerm, atFileQueryRaw, fileSearch.data, referencedFileKeys, referencesFull]);
  const hashTaskChoices = useMemo(
    () => hashPicker && !referencesFull
      ? filterTasks(hashPicker.trigger.query, reopenedToken?.kind === "task" ? reopenedToken.entityId : undefined)
      : [],
    [filterTasks, hashPicker, referencesFull, reopenedToken],
  );

  const fileReferences = useMemo(
    () => (draft.references ?? []).filter((item): item is FileRef => item.kind === "file"),
    [draft.references],
  );
  const inlineMemberIds = useMemo(
    () => new Set(tokens.filter(token => token.kind === "member").map(token => token.entityId)),
    [tokens],
  );
  const inlineTaskIds = useMemo(
    () => new Set(tokens.filter(token => token.kind === "task").map(token => token.entityId)),
    [tokens],
  );
  const barTaskReferences = useMemo(
    () => (draft.references ?? []).filter(item => item.kind === "task" && !inlineTaskIds.has(item.task_id)),
    [draft.references, inlineTaskIds],
  );

  const plainMentionText = useMemo(() => {
    const atTokens = tokens.filter(token => token.text.startsWith("@"));
    if (!atTokens.length) return draft.content;
    const sorted = [...atTokens].sort((a, b) => a.start - b.start);
    let result = "";
    let cursor = 0;
    for (const token of sorted) {
      if (token.start > cursor) result += draft.content.slice(cursor, token.start);
      result += " ";
      cursor = Math.max(cursor, token.end);
    }
    if (cursor < draft.content.length) result += draft.content.slice(cursor);
    return result;
  }, [draft.content, tokens]);
  const groupText = botGroup ? draft.content.trimStart() : "";
  const taskAddress = groupText.startsWith("@") && draft.references?.some(item =>
    item.kind === "task" && groupText.startsWith("@" + item.title) && /^(?:$|[\s,，:：、。!！?？；;])/.test(groupText.slice(item.title.length + 1)));
  const groupAddress = !taskAddress && groupText.startsWith("@");
  const broadcast = groupAddress && /^@everyone(?:$|[\s,，:：、。!！?？；;])/i.test(groupText);
  const plainMention = !direct && !atPicker && !taskAddress && !draft.recipients.length && (groupAddress || hasMention(plainMentionText));
  const checkingRecipients = !!draft.recipients.length && (!policyAttempt || !("revision" in policy) || policy.revision !== policyRevision + policyAttempt);
  const checkFailed = !!draft.recipients.length && !checkingRecipients && !!policy.error;
  const visibleRecipients = draft.recipients.filter(id => invalid.includes(id) || !inlineMemberIds.has(id));
  const pickerBlocked = Boolean(slashPicker || atPicker?.trigger || hashPicker);
  const recipientBlocked = !!invalid.length || checkingRecipients || checkFailed || pickerBlocked;
  const label = (message: Quote) => {
    if (message.inherited_author) return message.inherited_author;
    if (direct && message.source_kind === "member") {
      if (message.sender_id === direct.bot_id) return direct.bot_name;
      const peer = branchList?.chats?.find(chat => chat.bot_id === message.sender_id);
      if (peer) return peer.bot_name;
    }
    if (message.source_kind === "member") return authors.get(message.sender_id)?.name ?? names.get(message.sender_id)?.recipient ?? t(sourceLabels.member);
    if (message.source_kind === "local_user_policy" && message.quoted_source_kind === "member") return t("你");
    return t(sourceLabels[message.source_kind]);
  };

  const drafted = hasChatDraft(draft);
  const storeDraft = useCallback((next: Draft) => {
    if (draft.recipients.length !== next.recipients.length || draft.recipients[0] !== next.recipients[0]) {
      next = { ...next, runTarget: undefined };
    }
    writeLocal(draftKey, next);
    setDraft(next);
    if (drafted !== hasChatDraft(next)) window.dispatchEvent(new Event(draftPresenceChanged));
  }, [draftKey, drafted, draft.recipients]);

  useEffect(() => {
    setPicker(null);
    setCompletion(null);
    setReferenceOpen(undefined);
  }, [path, subareaId]);

  useEffect(() => {
    if (!policyAttempt && (picker?.kind === "at" || draft.recipients.length)) setPolicyAttempt(1);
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
    if (!mention || readOnly || mention.ticket === handledMention.current) return;
    const member = memberById.get(mention.id);
    if (!member) return;
    handledMention.current = mention.ticket;
    mentionFromMessage(member);
  }, [mention, readOnly, memberById]);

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

  function ensureSkillCatalog(retryOnError = false) {
    setSkillCatalogState(current => {
      if (current.path === path && current.attempt > 0 && !(retryOnError && skillCatalog.error)) return current;
      return { path, attempt: current.path === path ? current.attempt + 1 : 1 };
    });
  }

  function openAtPicker(trigger?: ComposerTrigger, reopenTokenId?: string, preselect?: string) {
    const queryLower = trigger?.query.trim().toLowerCase() ?? "";
    const keepMemberId = reopenTokenId
      ? tokens.find(token => token.id === reopenTokenId && token.kind === "member")?.entityId
      : undefined;
    const matches = filterMembers(trigger?.query, keepMemberId);
    const exact = queryLower && members.find(member => member.name?.toLowerCase() === queryLower);
    const firstMember = exact || matches[0];
    let selected: string | undefined = preselect;
    if (!selected) {
      if (firstMember) {
        selected = !names.get(firstMember.id)?.shared ? `member:${firstMember.id}` : undefined;
      } else if (trigger && !referencesFull) {
        const firstTask = filterTasks(trigger.query)[0];
        if (firstTask) selected = `task:${firstTask.id}`;
      }
    }
    setPicker({ kind: "at", trigger, selected, reopenTokenId });
  }

  function openSlashPicker(trigger: ComposerTrigger, reopenTokenId?: string, preselect?: string) {
    const first = filterSkills(trigger.query)[0];
    setPicker({ kind: "slash", trigger, selected: preselect ?? (first ? `skill:${first.id}` : undefined), reopenTokenId });
    ensureSkillCatalog(!slashPicker);
  }

  function openHashPicker(trigger: ComposerTrigger, reopenTokenId?: string, preselect?: string) {
    const first = referencesFull ? undefined : filterTasks(trigger.query)[0];
    setPicker({ kind: "hash", trigger, selected: preselect ?? (first ? `task:${first.id}` : undefined), reopenTokenId });
    if (!referencesFull) ensureTaskCatalog(!hashPicker);
  }

  function findTrigger(input: HTMLTextAreaElement, currentTokens: readonly ComposerToken[], deleted: boolean) {
    if (direct) return;
    const caret = input.selectionStart;
    if (deleted) {
      const reopened = findTokenReopenTrigger(input.value, currentTokens, caret);
      if (reopened) {
        const preselect = reopened.token.kind === "skill"
          ? `skill:${reopened.token.entityId}`
          : reopened.token.kind === "member"
            ? `member:${reopened.token.entityId}`
            : `task:${reopened.token.entityId}`;
        if (reopened.trigger.kind === "slash") openSlashPicker(reopened.trigger, reopened.token.id, preselect);
        else if (reopened.trigger.kind === "at") openAtPicker(reopened.trigger, reopened.token.id, preselect);
        else openHashPicker(reopened.trigger, reopened.token.id, preselect);
        return;
      }
    }
    const trigger = detectComposerTrigger(input.value, caret);
    if (!trigger) {
      setPicker(null);
      return;
    }
    if (trigger.kind === "slash") openSlashPicker(trigger);
    else if (trigger.kind === "at") openAtPicker(trigger);
    else openHashPicker(trigger);
  }

  function commitInlineTokens(items: ComposerTokenInput[], trigger?: ComposerTrigger) {
    const input = textarea.current;
    const edit = insertComposerTokens(draft.content, tokens, trigger ?? input?.selectionStart ?? draft.content.length, items);
    applyComposerEdit(input, edit);
    const prefixLength = trigger ? trigger.end - trigger.start : 0;
    setCompletion(edit.added.length === 1 ? { tokenId: edit.added[0].id, prefixLength, startedAt: performance.now() } : null);
    return { content: edit.value, tokens: edit.tokens };
  }

  function unbindReplacedToken(
    baseDraft: Draft,
    reopenTokenId?: string,
    keepKind?: ComposerToken["kind"],
    keepEntityId?: string,
  ): { recipients: string[]; references?: MessageReference[] } {
    if (!reopenTokenId) return { recipients: baseDraft.recipients, references: baseDraft.references };
    const replaced = tokens.find(item => item.id === reopenTokenId);
    if (!replaced) return { recipients: baseDraft.recipients, references: baseDraft.references };
    const keepingSame = replaced.kind === keepKind && replaced.entityId === keepEntityId;
    const stillReferenced = tokens.some(
      item => item.id !== replaced.id && item.kind === replaced.kind && item.entityId === replaced.entityId,
    );
    if (keepingSame || stillReferenced) {
      return { recipients: baseDraft.recipients, references: baseDraft.references };
    }
    if (replaced.kind === "member") {
      return {
        recipients: baseDraft.recipients.filter(id => id !== replaced.entityId),
        references: baseDraft.references,
      };
    }
    if (replaced.kind === "task") {
      return {
        recipients: baseDraft.recipients,
        references: baseDraft.references?.filter(item => !(item.kind === "task" && item.task_id === replaced.entityId)),
      };
    }
    return { recipients: baseDraft.recipients, references: baseDraft.references };
  }

  function chooseSkill(skill: SkillSnapshot, trigger: ComposerTrigger, reopenTokenId?: string) {
    if (composing.current !== null) return;
    const edit = commitInlineTokens([{ kind: "skill", entityId: skill.id, text: "/" + skill.name }], trigger);
    const unbound = unbindReplacedToken(draft, reopenTokenId, "skill", skill.id);
    storeDraft({ ...draft, ...unbound, ...edit });
    closePicker();
  }

  function memberToken(member: Member): ComposerTokenInput {
    return { kind: "member", entityId: member.id, text: "@" + (member.name || t("成员")) };
  }

  function chooseMember(member: Member, trigger?: ComposerTrigger, reopenTokenId?: string) {
    if (composing.current !== null) return;
    const item = memberToken(member);
    if (!trigger && atPicker) {
      const { text } = item;
      const start = draft.content.indexOf(text);
      const end = start + text.length;
      if (start >= 0 && (!start || /[\s\p{P}]/u.test(draft.content[start - 1])) &&
          (end === draft.content.length || /\s/.test(draft.content[end])) &&
          !tokens.some(token => token.start < end && token.end > start)) {
        trigger = { kind: "at", start, end, query: text.slice(1) };
      }
    }
    const edit = commitInlineTokens([item], trigger);
    const unbound = unbindReplacedToken(draft, reopenTokenId, "member", member.id);
    const recipients = unbound.recipients.includes(member.id) ? unbound.recipients : [...unbound.recipients, member.id];
    storeDraft({ ...draft, ...edit, recipients, references: unbound.references });
    closePicker();
  }

  function mentionFromMessage(member: Member) {
    if (!textarea.current || readOnly || pending || sending.current || composing.current !== null) return;
    if (!eligible.some(item => item.id === member.id)) return;
    if (inlineMemberIds.has(member.id)) return closePicker();
    const trigger = detectComposerTrigger(draft.content, textarea.current.selectionStart);
    const incomplete = trigger?.kind === "at" && member.name?.startsWith(trigger.query) &&
      !tokens.some(token => token.start < trigger.end && token.end > trigger.start);
    chooseMember(member, atPicker?.trigger ?? (incomplete ? trigger : undefined), atPicker?.reopenTokenId);
  }

  async function messageBot(bot: BotConversation) {
    if (!branchList || openingBot.current || bot.primary_unavailable || readOnly) return;
    setBotError("");
    if (bot.primary_chat_id) return branchList.open(bot.primary_chat_id);
    openingBot.current = true;
    try {
      const chat = await request<DirectChat>(api + "/bots/" + encodeURIComponent(bot.id) + "/primary-chat", { method: "POST", body: {} });
      if (!alive.current) return;
      branchList.refresh();
      branchList.open(chat.id);
    } catch (err) {
      if (alive.current) setBotError(t("打开私聊失败：{0}", errorText(err)));
    } finally {
      openingBot.current = false;
    }
  }

  function chooseTask(task: Task, trigger: ComposerTrigger, prefix: "@" | "#", reopenTokenId?: string) {
    if (composing.current !== null) return;
    const unbound = unbindReplacedToken(draft, reopenTokenId, "task", task.id);
    const baseRefs = unbound.references ?? [];
    const exists = baseRefs.some(item => item.kind === "task" && item.task_id === task.id);
    if (!exists && baseRefs.length >= maxReferences) return;
    const edit = commitInlineTokens([{ kind: "task", entityId: task.id, text: prefix + task.title }], trigger);
    const references = exists
      ? baseRefs
      : [...baseRefs, { kind: "task" as const, task_id: task.id, title: task.title, revision: task.revision }];
    storeDraft({
      ...draft,
      ...edit,
      recipients: unbound.recipients,
      references,
      quote: draft.quote?.answer?.automatic ? undefined : draft.quote,
    });
    setPicker(null);
    textarea.current?.focus();
  }

  function chooseFile(file: FileRef, trigger: ComposerTrigger, reopenTokenId?: string) {
    if (composing.current !== null) return;
    const unbound = unbindReplacedToken(draft, reopenTokenId);
    const baseRefs = unbound.references ?? [];
    const exists = baseRefs.some(
      item => item.kind === "file" && item.copy_id === file.copy_id && item.path === file.path,
    );
    if (!exists && baseRefs.length >= maxReferences) return;
    const input = textarea.current;
    const prevContent = input?.value ?? draft.content;
    const replaced = replaceTextRange(prevContent, trigger.start, trigger.end, "");
    applyComposerEdit(input, replaced);
    const remaining = tokens.filter(item => item.id !== reopenTokenId);
    const references = exists ? baseRefs : [...baseRefs, file];
    storeDraft({
      ...draft,
      content: replaced.value,
      tokens: reconcileTokens(prevContent, replaced.value, remaining),
      recipients: unbound.recipients,
      references,
      quote: draft.quote?.answer?.automatic ? undefined : draft.quote,
    });
    setPicker(null);
    input?.focus();
  }

  function chooseEveryone(trigger?: ComposerTrigger) {
    if (composing.current !== null) return;
    const items = activeMembers.filter(member => !inlineMemberIds.has(member.id)).map(memberToken);
    const recipients = [...new Set([...draft.recipients, ...activeMembers.map(member => member.id)])];
    storeDraft({ ...draft, ...commitInlineTokens(items, trigger), recipients });
    closePicker();
  }

  const selectHandlersRef = useRef({ chooseSkill, chooseMember, chooseTask, chooseFile, chooseEveryone });
  selectHandlersRef.current = { chooseSkill, chooseMember, chooseTask, chooseFile, chooseEveryone };
  const handleTriggerAnchor = useCallback((anchor: { left: number }) => {
    setPopoverAnchorLeft(anchor.left);
  }, []);

  function removeRecipient(id: string) {
    storeDraft({ ...draft, recipients: draft.recipients.filter(item => item !== id),
      tokens: tokens.filter(token => !(token.kind === "member" && token.entityId === id)) });
    setPicker(null);
    textarea.current?.focus();
  }

  function removeReferenceItem(target: MessageReference) {
    storeDraft({ ...draft, references: draft.references?.filter(ref => ref !== target),
      tokens: target.kind === "task" ? tokens.filter(token => !(token.kind === "task" && token.entityId === target.task_id)) : draft.tokens });
    textarea.current?.focus();
  }

  function closePicker() {
    setPicker(null);
    textarea.current?.focus();
  }

  const popoverGroups = useMemo<ComposerPopoverGroup[]>(() => {
    if (slashPicker) {
      return [{
        id: "skills",
        label: t("技能"),
        items: skillChoices.map<ComposerPopoverItem>(skill => ({
          id: `skill:${skill.id}`,
          title: `/${skill.name}`,
          description: skill.description || skillSource(skill),
          ariaLabel: `/${skill.name}`,
          icon: <Icon name="skills" size={18} />,
          onSelect: () => selectHandlersRef.current.chooseSkill(skill, slashPicker.trigger, slashPicker.reopenTokenId),
        })),
      }];
    }
    if (atPicker) {
      const groups: ComposerPopoverGroup[] = [];
      if (memberChoices.length) {
        groups.push({
          id: "bots",
          label: t("本频道 Bot"),
          items: memberChoices.map<ComposerPopoverItem>(member => {
            const entry = names.get(member.id);
            const suffix = entry ? entry.label.slice(entry.name.length).trim() : "";
            return {
              id: `member:${member.id}`,
              title: entry?.name ?? member.name ?? t("成员"),
              description: memberDescription(member, suffix),
              ariaLabel: entry?.label,
              icon: <Avatar id={member.id} size={24} />,
              onSelect: () => selectHandlersRef.current.chooseMember(member, atPicker.trigger, atPicker.reopenTokenId),
            };
          }),
        });
      }
      if (botGroup && !atPicker.reopenTokenId && activeMembers.length &&
          "everyone".startsWith(atPicker.trigger?.query.toLowerCase() ?? "")) {
        groups.push({
          id: "broadcast",
          label: t("群发"),
          items: [{
            id: "everyone",
            title: "@everyone",
            description: t("全体成员"),
            icon: <Icon name="members" size={18} />,
            onSelect: () => selectHandlersRef.current.chooseEveryone(atPicker.trigger),
          }],
        });
      }
      if (atTaskChoices.length) {
        groups.push({
          id: "tasks",
          label: t("任务"),
          items: atTaskChoices.map<ComposerPopoverItem>(task => {
            const assignee = task.assignee_member_id ? names.get(task.assignee_member_id)?.recipient : undefined;
            return {
              id: `task:${task.id}`,
              title: task.title,
              description: [taskStatusLabel(task), assignee].filter(Boolean).join(" · "),
              icon: <TaskMark task={task} />,
              onSelect: () => selectHandlersRef.current.chooseTask(task, atPicker.trigger!, botGroup ? "#" : "@", atPicker.reopenTokenId),
            };
          }),
        });
      }
      if (atFileChoices.length) {
        groups.push({
          id: "files",
          label: t("文件"),
          items: atFileChoices.map<ComposerPopoverItem>(file => {
            const base = fileBaseName(file.path);
            return {
              id: `file:${file.copy_id}:${file.path}`,
              title: base,
              description: fileDirectoryLabel(file),
              ariaLabel: `${file.copy_name} ${file.path}`,
              icon: <FileTypeIcon name={base} size={18} />,
              onSelect: () => selectHandlersRef.current.chooseFile(file, atPicker.trigger!, atPicker.reopenTokenId),
            };
          }),
        });
      }
      return groups;
    }
    if (hashPicker) {
      return [{
        id: "tasks",
        label: t("任务"),
        items: hashTaskChoices.map<ComposerPopoverItem>(task => {
          const assignee = task.assignee_member_id ? names.get(task.assignee_member_id)?.recipient : undefined;
          return {
            id: `task:${task.id}`,
            title: task.title,
            description: [taskStatusLabel(task), assignee].filter(Boolean).join(" · "),
            icon: <TaskMark task={task} />,
            onSelect: () => selectHandlersRef.current.chooseTask(task, hashPicker.trigger, "#", hashPicker.reopenTokenId),
          };
        }),
      }];
    }
    return [];
  }, [locale, slashPicker, atPicker, hashPicker, skillChoices, memberChoices, atTaskChoices, atFileChoices, hashTaskChoices, names, botGroup, activeMembers]);

  const activeItems = useMemo(() => popoverGroups.flatMap(group => group.items), [popoverGroups]);
  const selectedIndex = activeItems.findIndex(item => item.id === picker?.selected);
  const autoSelectFirst = Boolean(
    (slashPicker || hashPicker || (atPicker?.trigger && !memberChoices.some(m => names.get(m.id)?.shared))) &&
    selectedIndex < 0 &&
    activeItems.length,
  );
  const selected = autoSelectFirst ? 0 : selectedIndex;
  const selectedItem = selected >= 0 ? activeItems[selected] : undefined;

  const pickerAriaLabel = slashPicker ? t("选择技能") : atPicker ? t("选择要提及的成员") : t("选择要引用的任务");
  const popoverLoading = Boolean(
    (slashPicker && !skillCatalog.data && !skillCatalog.error) ||
    (hashPicker && !referencesFull && !taskCatalog.data && !taskCatalog.error) ||
    (atPicker && !referencesFull && atFileQueryRaw && !activeItems.length && (atFileTerm !== atFileQueryRaw || (!fileSearch.data && !fileSearch.error))),
  );
  const popoverError = slashPicker && skillCatalog.error && !skillCatalog.data
    ? t("技能读取失败：{0}", skillCatalog.error)
    : hashPicker && !referencesFull && taskCatalog.error && !taskCatalog.data
      ? t("任务读取失败：{0}　关闭后重新输入 # 可重试。", taskCatalog.error)
      : undefined;
  const popoverStatus = hashPicker && referencesFull
    ? t("文件和任务合计最多 16 项，请先移除已有引用。")
    : popoverLoading
      ? slashPicker ? t("正在读取技能…") : atPicker ? t("正在查找…") : t("正在读取任务…")
      : undefined;
  const popoverEmpty = !activeItems.length && !popoverError && !popoverStatus
    ? slashPicker
      ? t("没有匹配的技能")
      : atPicker
        ? t("没有其他匹配的成员")
        : t("没有匹配的可引用任务")
    : undefined;
  const popoverCloseDescription = slashPicker ? t("关闭技能选择") : atPicker ? t("关闭成员选择") : t("关闭任务选择");
  const popoverFooterHint = atPicker && selected < 0 && activeItems.length
    ? t("↑↓ 选择，回车确认")
    : t("↑↓ 移动 · ↵ 选择 · esc 关闭");

  const activeTrigger = slashPicker?.trigger ?? atPicker?.trigger ?? hashPicker?.trigger ?? null;

  function handleKey(event: KeyboardEvent<HTMLTextAreaElement>) {
    if (composing.current !== null || event.nativeEvent.isComposing || event.nativeEvent.keyCode === 229) return;
    if (event.key === "Backspace" && !event.metaKey && !event.ctrlKey && !event.altKey) {
      const input = event.currentTarget;
      if (input.selectionStart === input.selectionEnd) {
        const atomic = findAtomicTokenAtCaret(input.value, tokens, input.selectionStart);
        if (atomic) {
          event.preventDefault();
          const removed = removeTokenRange(input.value, tokens, atomic);
          applyComposerEdit(input, removed);
          setCompletion(null);
          const nextRecipients = atomic.kind === "member" &&
            !removed.tokens.some(item => item.kind === "member" && item.entityId === atomic.entityId)
            ? draft.recipients.filter(id => id !== atomic.entityId)
            : draft.recipients;
          const nextReferences = atomic.kind === "task" &&
            !removed.tokens.some(item => item.kind === "task" && item.entityId === atomic.entityId)
            ? draft.references?.filter(ref => !(ref.kind === "task" && ref.task_id === atomic.entityId))
            : draft.references;
          const nextDraft = {
            ...draft,
            content: removed.value,
            tokens: removed.tokens,
            recipients: nextRecipients,
            references: nextReferences,
            ordinary: removed.value ? draft.ordinary : undefined,
          };
          storeDraft({ ...nextDraft, quote: matchAnswer(path, nextDraft, feed.items.at(-1), decisionsByMessage) });
          setPicker(null);
          return;
        }
      }
    }
    if (picker && activeItems.length && (event.key === "ArrowUp" || event.key === "ArrowDown")) {
      event.preventDefault();
      const index = event.key === "ArrowUp" ? (selected <= 0 ? activeItems.length - 1 : selected - 1) : (selected + 1) % activeItems.length;
      setPicker({ ...picker, selected: activeItems[index].id });
      return;
    }
    if (event.key !== "Enter" || event.shiftKey || event.altKey) return;
    const modifier = event.metaKey || event.ctrlKey;
    if (picker && !modifier) {
      event.preventDefault();
      if (selectedItem && !event.repeat) selectedItem.onSelect();
      return;
    }
    if (requireCtrl && !event.ctrlKey) return;
    event.preventDefault();
    if (!event.repeat) event.currentTarget.form?.requestSubmit();
  }

  async function send(steer_turn_id?: string, checkOnly = false) {
    if (checkOnly && (!pending || pending.path !== messagesPath || answering)) return;
    if (readOnly || reviewingMemory || stale || taskReply.blocked || sending.current || composing.current !== null || uploadBlocked || (!pending && recipientBlocked) ||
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
          setFailure(t("服务尚未确认作答。"));
          return;
        }
        if (clearSentAnswer(answerPath, body) && alive.current) {
          setDraft(emptyDraft);
          setCompletion(null);
        }
        window.dispatchEvent(new CustomEvent(answerDraftKey(receipt), { detail: receipt }));
        onAnswer?.(receipt);
        return;
      }
      const body: MessageInput = original ?? {
        content: draftContent(draft),
        attachment_ids: draftAttachmentIDs(draft),
        reply_to_message_id: draft.quote?.id,
        ...(!direct && {
          subarea_id: subareaId,
          recipient_member_ids: draft.recipients.length ? draft.recipients : undefined,
          references: draft.references?.length ? draft.references : undefined,
          ...(steer_turn_id ? { steer_turn_id } : { queue_turn_id: queueTurn }),
        }),
      };
      if (!body.content) return;
      if (!pending && direct && directMemoryCandidate(body)) {
        const preview = await previewDirectMemory(direct, body);
        if (!alive.current) return;
        if (preview) {
          setMemory(preview);
          if (preview.action === "references") clearSentDraft(messagesPath, body);
          setPicker(null);
          return;
        }
      }
      setMemory(undefined);
      const submission = direct && !pending && !direct.branch && !body.reply_to_message_id && !body.attachment_ids?.length ?
        { ...body, timezone: localZone } : body;
      const result = checkOnly ? pending && await checkRemoteWrite(pending, new AbortController().signal) as MessageResult | undefined :
        await request<MessageResult>(messagesPath, { method: "POST", body: submission, key: pending?.key });
      if (!result) {
        setFailure(t("暂时无法确认，原消息与草稿已保留。"));
        return;
      }
      if (clearSentDraft(messagesPath, body) && alive.current) {
        setDraft(emptyDraft);
        setCompletion(null);
      }
      if (alive.current) {
        if (composerOnly) setSentMessage(result.message);
        add([result.message]);
        setPicker(null);
      }
      onSent(result);
    } catch (error) {
      const rejected = error instanceof ApiError && error.status >= 400 && error.status < 500;
      const action = answering ? t("答复") : original?.steer_turn_id || steer_turn_id ? t("本轮补充") : t("消息");
      if (checkOnly) setFailure(t("暂时无法确认，原消息与草稿已保留。"));
      else if (rejected) setFailure(t("{0}未获接受：{1}", action, errorText(error)));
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
  const targets = !readOnly && !answering && !pending && draft.recipients.length <= 1 ? runTargets : undefined;
  const taskMember = draft.recipients[0];
  const taskReply = runDestination({ targets, area: subareaId, member: taskMember, activity, turn: draft.runTarget });
  const queueTurn = taskReply.selected?.turn_id;
  useEffect(() => {
    if (queueTurn && draft.runTarget === undefined) storeDraft({ ...draft, runTarget: queueTurn });
  }, [queueTurn, draft, storeDraft]);
  const plain = !draft.references?.length && !draft.attachments?.length && !draft.quote;
  const canSteer = !readOnly && !answering && !pending && !taskReply.selected && !taskReply.blocked && plain && draft.recipients.length <= 1;
  const canSend = !writing && !reviewingMemory && !stale && !taskReply.blocked && !uploadBlocked && Boolean(pending || (!recipientBlocked && draftContent(draft)));

  function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    void send();
  }

  const arranging = feed.items.some(message => message.route?.status === "pending" && !message.route.steer_state);
  const copyStatus = copyFeedback?.key === draftKey ? copyFeedback.copied : undefined;
  const actionLabel = pending && !writing ? (retryAnswer ? t("重试原答复") : t("重试原消息"))
    : writing ? t("发送中…") : answering ? t("发送答复") : taskReply.selected ? t("排队发送") : t("发送");
  const destination = subareaId ? channelName || inbox?.subarea_name || t("当前子区") : channelName ? `#${channelName}` : t("当前频道");
  const recipientTarget = channelName || inbox?.subarea_name || (subareaId ? t("当前子区") : t("当前频道"));
  const address = direct ? t("发到私聊 {0}", direct.title) : t("发到 {0}", destination);
  const sendHint = requireCtrl ? t("{0}。Ctrl + Enter 发送，Enter 换行", address) : t("{0}。Enter 发送，Shift+Enter 换行", address);
  const placeholder = direct ? t("给 {0} 发消息", direct.bot_name) : subareaId ? t("给「{0}」负责人发消息", destination) : t("描述任务，或 @ 提及 Bot");
  const hasFiles = Boolean(draft.attachments?.length || fileReferences.length || uploads.length);
  const hasContext = Boolean(
    draft.quote || barTaskReferences.length || plainMention || visibleRecipients.length ||
    (checkFailed && !pending) || (!checkFailed && invalid.length) ||
    (retryAnswer && !writing),
  );

  const renderComposer = (node: ReactNode) => composerHost ? createPortal(node, composerHost) : node;
  function focusMessageAction(id: string) {
    const row = Array.from(timeline.list.current?.querySelectorAll<HTMLElement>("[data-message]") ?? [])
      .find(node => node.dataset.message === id);
    (row?.querySelector<HTMLButtonElement>(".message-menu-trigger") ?? timeline.list.current)?.focus({ preventScroll: true });
  }
  const historyFailure = feed.failure && <div className="history-state" role="alert">
    <div className="button-row">
      <strong>{feed.ready && rows.length ? t("消息更新失败，显示上次结果") : t("消息读取失败")}</strong>
      <Button type="button" variant="link" disabled={feed.retrying} onClick={feed.retry}>{feed.retrying ? t("正在读取…") : t("重新读取")}</Button>
    </div>
    <Disclosure variant="plain" label={t("错误详情")}>{feed.failure}</Disclosure>
  </div>;
  const discussion = <div className={composerOnly ? "task-composer" : "discussion-feed"} data-direct={!!direct || undefined}
    data-bubbles={timeDividers || undefined} style={direct ? {
      "--direct-tint": identity.tint.color,
      "--direct-intensity": ["yellow", "cyan", "green"].includes(identity.tint.id) ? "58%" : "75%",
    } as React.CSSProperties : undefined}>
    {visible && !composerOnly && <>
      <SelectionToolbar key={draftKey} list={timeline.list} onCopy={text => copyMessage(undefined, text)} />
      {copyStatus !== undefined && copyFeedback?.id === undefined &&
        <span className="selection-feedback" role="status">{copyStatus ? t("消息已复制") : t("复制失败，重试")}</span>}
    </>}
    {botError && <AlertBanner size="sm" variant="danger" className="history-state" title={botError}
      dismissible onOpenChange={() => setBotError("")} />}
    {direct && questionError && <AlertBanner size="sm" variant="danger" className="history-state"
      title={<>{t("私聊问题读取失败，暂时无法核对答复。")}{questionError}</>} action={{ label: t("重新读取问题"), onClick: onRefreshQuestions }} />}
    {!composerOnly && !!rows.length && historyFailure}
    {!composerOnly && <div className="message-history" ref={timeline.list} onScroll={scrollReveal.onScroll} onPointerDown={scrollReveal.onPointerDown} role="region" aria-label={t("消息时间线")} tabIndex={0}>
      <ScrollRail mode="turn" marks={turnMarks} />
      <HoverCardGroup>
        <div className="message-stream" ref={timeline.stream}>
        {!feed.ready && !feed.failure && <p className="history-state" role="status">{t("正在读取历史消息…")}</p>}
        {!checkin && feed.ready && !feed.failure && !rows.length && !feed.gaps.has(feed.items[0]?.sequence) &&
          <EmptyState compact announce={false} variant="first-use" className="channel-welcome" title={subareaId ? t("本子区暂无历史消息") : t("暂无历史消息")} />}
        {!rows.length && historyFailure}
        <LiveActivity history={rows} reviewing={recovery.reviewing} activity={replies.visible} stops={control.stops} path={path} names={memberById} fresh={activityFresh} administratorId={administratorId} onPreview={setPreview}>
          {({ message, divider, grouped: consecutive, share, files, decision, hasQuestionCard, linkedTask, notice, constraint, receipt, outgoing, time, stamp, quoted, excerpt }, interrupted) => {
            const entry = message.subarea_entry && message.task_id && renderSubarea?.(message.task_id);
            const gap = feed.gaps.get(message.sequence);
            const separators = <>
              {gap && feed.paging !== gap && feed.gapFailures.has(gap) && <p role="alert" className="history-gap-error">
                {gap.after_sequence ? t("中间消息") : t("更早的消息")}{t("读取失败：")}{feed.gapFailures.get(gap)}
              </p>}
              {gap && <Button type="button" variant="outline" size="xs" className="older-messages" disabled={!!feed.paging} onClick={() => { timeline.rememberScroll(); void feed.loadPage(gap); }}>
                {feed.paging === gap ? t("正在加载…") : gap.after_sequence ? t("加载中间消息") : t("加载更早的消息")}
              </Button>}
              {divider && <div data-scroll-group={divider} className="message-date" role="separator" aria-label={divider}>
                {timeDividers ? <time dateTime={message.created_at}>{divider}</time> : divider}
              </div>}
              {timeline.unread === message.id && <div className="message-date unread" role="separator" aria-label={t("以下为新消息")}><span>{t("以下为新消息")}</span></div>}
            </>;
            const grouped = !share && consecutive && !gap && !interrupted;
            const inherited = !!message.inherited_author;
            const fromPeer = direct && message.source_kind === "member" && message.sender_id !== direct.bot_id;
            const focusable = message.source_kind === "local_user_chat" || jump?.source && timeline.located === message.id;
            const steps = inherited ? undefined : replies.attached.get(message.id) ?? message.reply_steps;
            const sender = message.source_kind === "member" ? memberById.get(message.sender_id) : undefined;
            const author = sender && !inherited && !direct ? authors.get(sender.id) : undefined;
            const waiting = steps && replies.waitingFor(message, steps);
            const waitingHere = !!decision && decision.status === "open" && waiting?.single?.id === decision.id &&
              waiting.single.version === decision.version && steps?.question_message_id === message.id;
            const questionCard = hasQuestionCard && decision && onAnswer && <DecisionCard inline key={`${decision.id}:${decision.version}`}
              direct={direct} unavailable={questionChecking || !!questionError}
              focused={!!direct && !jump?.source && decision.status === "open" && timeline.located === message.id}
              decision={decision} waiting={waitingHere} members={members} onAnswer={onAnswer} place={subareaId ? "subarea" : "channel"} />;
            const replying = draft.quote?.id === message.id;
            const metadata = timeDividers ? replying && <span className="sr-only">{t("正在回复此消息")}</span> : <time dateTime={message.created_at}>
              <Button type="button" variant="link" className="message-time" aria-label={t("发送于 {0}", stamp)} data-tip={stamp} data-tip-on-click>{time}</Button>
              {replying && <span className="reply-marker">
                <Icon name="reply" size={14} /><span className="sr-only">{t("正在回复此消息")}</span>
              </span>}
            </time>;
            const replyAction = readOnly ? undefined : () => {
              if (elsewhere && sameQuestion?.source_message_id === message.id) editor.edit();
              const answer = canReply(path, message, decision) ? answerQuote(message, decision) : undefined;
              storeDraft({ ...draft, ordinary: undefined, runTarget: answer ? undefined : draft.runTarget, quote: answer ?? message });
              textarea.current?.focus();
            };
            const syncAction = !direct && !readOnly && !subareaId && !message.subarea_id && message.source_kind === "local_user_chat"
              ? () => setSync({ path, message }) : undefined;
            const taskId = message.task_id && latestTaskMessages.get(message.task_id) === message.id ? message.task_id : undefined;
            const references = <MessageReferences message={message} latest={taskId} task={linkedTask}
              subareaId={subareaId} names={names} onOpenTask={onOpenTask} />;
            const combined = notice && notice.result && taskId && linkedTask && !linkedTask.pause_state && !message.references?.length;
            const directText = direct && (message.direct_bot_parts !== undefined || message.has_team_plan)
              ? { direct, message, fresh: activityFresh && feed.ready && !feed.failure && !filesUnavailable && !inherited && !notice } : undefined;
            const body = <MessageContent content={notice ? notice.text : message.content} path={path} directText={directText}
              staticLinks={inherited || filesUnavailable} onPreview={inherited || filesUnavailable ? undefined : setPreview}
              recipients={message.recipient_member_ids} names={names}
              groupAddress={botGroup && !subareaId && !message.subarea_id && !message.task_id &&
                message.source_kind === "local_user_chat" && message.content.trimStart().startsWith("@")}
              references={message.references} members={memberById} tasks={tasksById}
              hoverPreviews={!inherited && !filesUnavailable}
              discussion={message.source_kind === "member" && !message.task_id && !decision} />;
            const directNotice = direct && message.source_kind === "platform";
            const plainNames = direct && (direct.handoff || message.handoff_request || message.relay_request);
            const content = direct && message.has_bot_lookup ?
              message.source_kind === "platform" && message.sender_id === "platform" && message.direct_chat_id === direct.id &&
              activityFresh && !direct.branch && !inherited && !filesUnavailable ?
                <DirectLookup chat={direct.id} message={message.id} revision={(branchList?.botRevision ?? 0) + (resetRevision ?? 0)} /> :
                <div className="chat-markdown"><p>{message.content}</p></div> :
              receipt || (plainNames ? <BotMatcher value={undefined}>{body}</BotMatcher> :
                directNotice ? <DirectNoticeNames botId={direct.bot_id} name={direct.bot_name} text={message.content}>{body}</DirectNoticeNames> : body);
            const canDecision = Boolean(!readOnly && decision && !questionCard);
            const action = canDecision && decision ? decisionAction(message.route, decision) : undefined;
            const branchAction = !readOnly && branchList && message.subarea_id === subareaId && inChat(message, path) &&
              (direct ? message.project_id === (direct.project_id ?? "") : !message.direct_chat_id && message.channel_id)
              ? { id: "branch", label: t("从此处分支"), icon: "sessions" as const, onSelect: () => setBranch(direct
                ? { direct_chat_id: direct.id, message_id: message.id }
                : { project_id: message.project_id, channel_id: message.channel_id!, subarea_id: subareaId, message_id: message.id }) }
              : undefined;
            const sentAt = timeDividers ? t("发送于 {0}", stamp) : undefined;
            const openMessageMenu = (event: MouseEvent<HTMLElement> | KeyboardEvent<HTMLElement>) => {
              if (event.defaultPrevented || "key" in event && event.nativeEvent.isComposing || event.target instanceof Element &&
                  event.target.closest('input, textarea, select, [contenteditable="true"], .member-avatar-menu')) return;
              const row = event.currentTarget.closest<HTMLElement>("[data-message]");
              const anchor = row?.querySelector<HTMLButtonElement>(".message-menu-trigger");
              if (!row || !anchor) return;
              event.preventDefault();
              event.stopPropagation();
              if (messageMenu?.id === message.id && event.type === "click") {
                setMessageMenu(null);
                anchor.focus({ preventScroll: true });
                return;
              }
              const groups: ContextMenuGroup[] = entry && branchAction ? [[branchAction]] : [
                [
                  ...(replyAction ? [{ id: "reply", label: t("回复"), icon: "reply" as const, onSelect: replyAction }] : []),
                  ...(branchAction ? [branchAction] : []),
                  ...(syncAction ? [{ id: "sync", label: t("同步到子区"), icon: "reconcile" as const, onSelect: syncAction }] : []),
                ],
                [
                  {
                    id: "copy", label: t("复制消息"), icon: "copy", onSelect: () => void copyMessage(message.id, message.content),
                    submenu: { label: t("其他复制方式"), items: [
                      { id: "quote", label: t("复制为引用"), icon: "reply", onSelect: () => void copyMessage(message.id, message.content.replace(/\r\n?/g, "\n").replace(/^/gm, "> ")) },
                      { id: "id", label: t("复制消息编号"), icon: "hash", onSelect: () => void copyMessage(message.id, message.id) },
                    ] },
                  },
                  ...(!direct && !readOnly ? [{ id: "collect", label: t("收录项目经验"), icon: "experiences" as const, onSelect: () => setCollectMessage(message) }] : []),
                ],
                [
                  ...(taskId ? [{ id: "task", label: t("查看关联任务"), icon: "tasks" as const, onSelect: () => onOpenTask(taskId) }] : []),
                  ...(canDecision && decision ? [{ id: "decision", label: t("查看待决事项"), icon: "decisions" as const, onSelect: () => onDecision(decision) }] : []),
                ],
              ];
              const rect = anchor.getBoundingClientRect();
              const pointer = event.type === "contextmenu" && "clientX" in event && (event.clientX || event.clientY);
              const x = pointer && "clientX" in event ? event.clientX : rect.left;
              const y = pointer && "clientY" in event ? event.clientY : rect.bottom + 4;
              const avoid = row.querySelector<HTMLElement>(".chat-changes, .change-summary, .message-recovery, .decision-card, .message-reroute")
                ?? row.querySelector<HTMLElement>(".message-body") ?? row;
              setMessageMenu({ id: message.id, x, y, anchor, avoid, heading: sentAt, groups });
            };
            const menuKey = (event: KeyboardEvent<HTMLElement>) => {
              if (event.key === "ContextMenu" || event.shiftKey && event.key === "F10") openMessageMenu(event);
            };
            const expanded = messageMenu?.id === message.id;
            if (entry) return <Fragment key={message.id}>
              {separators}
              <div className="message-subarea" aria-description={sentAt} data-message={message.id} data-located={timeline.located === message.id} tabIndex={focusable ? -1 : undefined}
                onContextMenu={openMessageMenu} onKeyDown={menuKey} aria-current={timeline.located === message.id ? "location" : undefined}>
                {entry}
                {branchAction && messageMenuTrigger(expanded, openMessageMenu)}
              </div>
            </Fragment>;
            const actions = <MessageActions
              copied={copyFeedback?.id === message.id ? copyStatus : undefined}
              onCopy={() => void copyMessage(message.id, message.content)}
              onReply={replyAction} expanded={expanded} onMenu={openMessageMenu} />;
            if (!direct && !inherited && message.source_kind === "platform" && message.sender_id !== "platform" && !decision) {
              return <Fragment key={message.id}>
                {separators}
                <article className="message member-notice" aria-description={sentAt} data-bot-group={botGroup || undefined} data-message={message.id} data-located={timeline.located === message.id} tabIndex={focusable ? -1 : undefined}
                  aria-current={timeline.located === message.id ? "location" : undefined}
                  data-grouped={false} data-replying={replying}
                  data-menu-open={messageMenu?.id === message.id || undefined} onContextMenu={openMessageMenu} onKeyDown={menuKey}>
                  {!botGroup && <span className="member-notice-mark" aria-hidden="true" />}
                  <div className="message-body">
                    <span className="member-notice-text">
                      <MemberNoticeText
                        content={message.content}
                        created={memberById.get(message.sender_id)}
                        creator={memberById.get(message.sender_id)?.creator_id ? memberById.get(memberById.get(message.sender_id)!.creator_id!) : undefined}
                      />
                    </span>
                    {metadata}
                  </div>
                  <div className="message-actions">{actions}</div>
                </article>
              </Fragment>;
            }
            return <Fragment key={message.id}>
              {separators}
              <article className="message" data-message={message.id} data-located={timeline.located === message.id} tabIndex={focusable ? -1 : undefined}
                data-inherited={inherited || undefined}
                data-bubble={timeDividers && (!!direct || outgoing || message.source_kind === "member" && !notice && !decision) || undefined}
                data-system={direct && message.source_kind === "platform" && !inherited && !decision || undefined}
                aria-description={sentAt}
                aria-current={timeline.located === message.id ? "location" : undefined}
                data-grouped={grouped} data-outgoing={outgoing} data-replying={replying}
                data-menu-open={messageMenu?.id === message.id || undefined} onContextMenu={openMessageMenu} onKeyDown={menuKey}>
                {message.reply_to_message_id && <MessageQuote id={message.reply_to_message_id} path={path} excerpt={excerpt}
                  source={message.quoted_source_kind} quoted={quoted} locate={timeline.locate} label={label} />}
                {(grouped || outgoing) && metadata}
                <div className="message-body">
                  {grouped || outgoing || direct && !inherited && !fromPeer ? <span className="sr-only">{label(message)}{author && " " + author.description}</span> : <header>
                    {fromPeer && !inherited ? <BotLink botId={message.sender_id} plain>
                      <span className="message-heading">
                        <Avatar id={message.sender_id} size={32} kind={avatarKind(message.source_kind)} />
                        <span className="message-author"><MemberName id={message.sender_id} tinted>{label(message)}</MemberName></span>
                      </span>
                    </BotLink> : <span className="message-heading">
                      {inherited ? <Icon name="journal" size={16} /> :
                        sender ? <MemberAvatar member={sender} author={author} size={32} recipientTarget={recipientTarget} onRecipient={() => mentionFromMessage(sender)} /> :
                        <Avatar id={message.sender_id} size={32} kind={avatarKind(message.source_kind)} />}
                      <span className="message-author">
                        {inherited ? <><strong>{label(message)}</strong><small>{t("继承")}</small></> :
                          <BotLink member={sender} author={author} plain>
                            {sender && names.get(sender.id)?.shared ? <span className="shared-sender">
                              {!author && sender.name && (sender.role?.length ?? 0) > 36 ?
                                <MemberName id={sender.id} distinguish tinted>{sender.name}</MemberName> :
                                <MemberName id={sender.id} tinted>{label(message)}</MemberName>}
                            </span> : <MemberName id={sender?.id} tinted>{label(message)}</MemberName>}
                          </BotLink>}
                        {message.source_kind === "member" && sender && sender.id === administratorId && <AdminMark />}
                      </span>
                    </span>}
                    {metadata}
                  </header>}
                  {direct && !inherited && message.source_kind === "platform" && message.routine_notice ? <RoutineNotice content={message.content} chat={readOnly ? undefined : direct} message={message.id} /> :
                    direct && !inherited && message.source_kind === "platform" && message.has_routine && !readOnly ? null :
                    questionCard || (constraint ? <ConstraintNotice match={constraint} message={message} /> :
                    share && onOpenExperience ? <ExperienceNotice item={share} open={onOpenExperience} /> :
                    notice && notice.area && linkedTask ? <div className="message-brief">
                      {combined ? references : notice.result ? <span className="brief-result">
                        <StatusMark state={notice.result} /><BotText text={notice.text} hoverCard={!inherited && !filesUnavailable} />
                      </span> : content}
                      {notice.result && !taskId && <Button type="button" variant="link"
                        onClick={() => onOpenTask(linkedTask.id)}>{t("查看任务")}</Button>}
                      {onOpenSubarea ? <Button type="button" variant="link"
                        ref={jump?.focusNotice && jump.id === message.id ? noticeButton : undefined}
                        onClick={() => onOpenSubarea(linkedTask.id, undefined, message.id)}>{notice.area}</Button> :
                        <span className="muted">{notice.area === t("查看子区全文") ? t("完整报告见子区") : t("请在子区查看详情")}</span>}
                    </div> : content)}
                  {questionCard && timeline.located === message.id && questionPreview(message, decision) &&
                    <Disclosure variant="plain" className="notice-details question-original" label={t("查看问题原文")}>{content}</Disclosure>}
                  {notice && notice.counts && <Disclosure variant="plain" className="notice-details" label={notice.limit}>
                    <p>{notice.counts}</p>
                  </Disclosure>}
                  {direct && message.relay_id && <BotRelay direct={direct} proposal={message} list={branchList}
                    access={relayAccess} visible={visible} revision={messageRevision}
                    active={!inherited && activityFresh && !readOnly && feed.ready && !feed.failure && inChat(message, path)} />}
                  {direct && !inherited && !readOnly && message.has_routine && <DirectRoutineCard key={message.id}
                    chat={direct} message={message.id} revision={messageRevision} refresh={onDirectChange} />}
                  {direct && !inherited && message.has_team_plan && <DirectTeamCard key={message.id}
                    chat={direct.id} message={message.id} revision={messageRevision} fresh={activityFresh} readOnly={readOnly} list={branchList} />}
                  {!combined && references}
                  {files?.map(run =>
                    <ChatChanges key={run.run_id} run={run} onLocate={timeline.locate} onSelectFile={onOpenChangeFile} />)}
                  {!direct && (message.route?.status !== "clarification" || !decisionsByMessage || decision) &&
                    <MessageRouting recovery={recovery.byMessage.get(message.id)} hasDecision={!!questionCard || canDecision} action={action}
                      message={message} members={activeMembers} memberNames={names} path={messagesPath} readOnly={readOnly} onDeadLetters={onDeadLetters}
                      onRerouted={result => { add([result.message]); onSent(result); }} />}
                  {canDecision && decision && <Button type="button" variant="link" className="message-decision" onClick={() => onDecision(decision)}
                    aria-description={action && t("到侧栏查看待决事项")}>
                    <Icon name="decisions" size={16} /><span>{action || t("到侧栏查看待决事项")}</span>
                  </Button>}
                </div>
                {message.source_kind === "member" && steps && steps.count > 0 ?
                  <ReplyProgress key={steps.turn_id} steps={steps} message={message} memberLabel={label(message)}
                    changes={files?.find(run => run.run_id === steps.turn_id)}
                    waitingUntil={waiting?.deadline ?? 0} onQuestion={waitingHere && !!questionCard}>{actions}</ReplyProgress> :
                  <div className="message-actions">{actions}</div>}
              </article>
              {direct?.branch?.anchor_message_id === message.id && inherited &&
                <div className="message-date" role="separator" aria-label={t("从这里开始分支")}>{t("从这里开始分支")}</div>}
            </Fragment>;
          }}
        </LiveActivity>
        {direct && !readOnly && feed.ready && !feed.failure && checkin}
        {direct && onDirectChange && <>
          <DirectRead chat={direct} timeline={timeline} messages={feed.items} refresh={onDirectChange} />
          {!direct.read_only && !directCheck && !archived && <DirectActivity chat={direct} messages={feed.items} questions={questionError ? undefined : decisionsByMessage}
            revision={messageRevision + (branchList?.botRevision ?? 0) + Number(activityFresh)}
            visible={visible} refresh={onDirectChange} onPreview={setPreview} />}
        </>}
        {changed.error && <AlertBanner size="sm" variant="danger" className="history-state" title={t("本页消息的文件变更读取失败")}
          action={{ label: changed.retrying ? t("正在读取变更…") : t("重试读取变更"), onClick: changed.retry, disabled: changed.retrying }} />}
        </div>
      </HoverCardGroup>
    </div>}
    {renderComposer(<div className="discussion-composer">
      {failure && !original && <ComposerFailure message={failure} onDismiss={() => setFailure("")} />}
      {!readOnly && direct && memory?.chat_id === direct.id && memory.bot_id === direct.bot_id &&
        <DirectMemoryCard key={"preview_id" in memory ? memory.preview_id : memory.action} memory={memory} chat={direct}
          visible={visible} botRevision={branchList?.botRevision}
          locate={id => { setMemory(undefined); timeline.locate(id); }}
          stale={"original" in memory && (memory.original !== draft.content.trim() || !plain)}
          dismiss={() => { setMemory(undefined); textarea.current?.focus(); }}
          done={() => {
            if (!("original" in memory)) return;
            clearSentDraft(messagesPath, { content: memory.original });
            onDirectChange?.();
            if (!alive.current) return;
            setMemory({ action: "saved", operation: memory.action, chat_id: direct.id, bot_id: direct.bot_id });
            textarea.current?.focus();
          }} />}
      {composerOnly && sentMessage && <Button type="button" variant="link" onClick={() => onLocate?.(sentMessage)}>{t("查看已发送的子区消息")}</Button>}
      {!composerOnly && !timeline.following && !locationFailure && <Button type="button" variant="ghost" size="xs" className="message-latest" onClick={timeline.latest}>
        {t("回到最新消息")}<Icon name="down" size={16} />
      </Button>}
      {!readOnly && arranging && <div className="composer-arranging" role="status">{t("安排中")}</div>}
      {!readOnly && <RunControls activity={replies.controls} fresh={activityFresh} {...control} names={memberById}
        onSteer={canSteer ? run => void send(run.turn_id) : undefined} steerMember={steerMember} steerEnabled={canSend} />}
      {targets && <RunDestination destination={taskReply} targets={targets} area={subareaId} member={taskMember}
        tasks={tasksById} name={recipientName} onChoose={turn => storeDraft({ ...draft, runTarget: turn })}
        disabled={!canSend} plain={plain} onSteer={turn => void send(turn)} />}
      {replies.failure && <div className="composer-notice">
        <div className="button-row">
          <p role="alert">{t("暂时无法核对正式回复，已保留可见片段。")}</p>
          <Button variant="secondary" type="button" onClick={replies.retry}>{t("重新核对回复")}</Button>
        </div>
        {[...replies.unverified].map(([id, fragment], index) => <Disclosure key={id} variant="plain"
          summaryProps={{ "aria-description": authors.get(fragment.member)?.description }}
          label={<>{authors.get(fragment.member)?.name ?? recipientName(fragment.member)} {t("待核对片段")}{replies.unverified.size > 1 && ` ${index + 1}`}</>}>
          <MessageContent content={fragment.text} path={path} onPreview={setPreview} />
          <small>{t("轮次")} {id}</small>
        </Disclosure>)}
      </div>}
      {locationFailure && <div className="location-error button-row">
        <span role="alert">{locationFailure.reason}</span>
        <Button type="button" variant="link" onClick={() => {
          timeline.list.current?.focus({ preventScroll: true });
          timeline.locate(locationFailure.id);
        }}>{t("重新定位")}</Button>
        <Button type="button" variant="link" onClick={() => {
          timeline.list.current?.focus({ preventScroll: true });
          timeline.latest();
        }}>{t("回到最新消息")}</Button>
      </div>}
      {readOnly && direct ? <div className="composer-notice">
        {direct.read_only ? <p role="status">{t("关联项目已永久删除。此私聊仅保留只读历史，不能再发送消息，也不再使用项目记忆和文件。")}</p> :
          direct.handoff ? <p role="status">{t("此交接会话仅供核对，请在原私聊继续。")}</p> :
          directCheck === "unavailable" ? <AlertBanner size="sm" variant="danger" title={t("暂时无法核对关联项目，不能发送消息或打开附件。")} action={{ label: t("重新核对关联项目"), onClick: onDirectChange }} /> : <p role="status">{t("正在核对关联项目，暂时不能发送消息或打开附件。")}</p>}
        {drafted && <Disclosure variant="plain" label={t("查看未发送的草稿")}>
          {draft.quote && <p>{t("回复")} {plainMessageExcerpt(draft.quote.content)}</p>}
          {draft.content && <p className="scope-confirm-name">{draft.content}</p>}
          {draft.attachments?.map(item => <p key={attachmentText(item)}>{t("附件")} {plainMessageExcerpt(attachmentText(item))}</p>)}
        </Disclosure>}
      </div> : readOnly ? <p className="channel-read-only" role="status">{subareaId ? t("此子区只读，恢复归档后可继续协作。") : t("此频道只读，恢复归档后可继续协作。")}</p> :
        <form className="message-composer" aria-label={address} data-dragging={dragging || undefined} data-has-files={hasFiles || undefined} onSubmit={submit} onDragOver={event => {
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
          <ComposerPopover
            open={Boolean(picker)}
            id={pickerId}
            ariaLabel={pickerAriaLabel}
            groups={popoverGroups}
            selectedId={selectedItem?.id}
            anchorLeft={popoverAnchorLeft}
            placement="above"
            emptyText={popoverEmpty}
            statusText={popoverStatus}
            errorText={popoverError}
            footerHint={popoverFooterHint}
            onHighlight={itemId => setPicker(current => current ? { ...current, selected: itemId } : null)}
            onClose={closePicker}
            closeLabel={popoverCloseDescription}
          />
          <ComposerFileTray
            draft={draft}
            uploads={uploads}
            fileReferences={fileReferences}
            retryAnswer={!!retryAnswer}
            onPreview={setPreview}
            onRemoveAttachment={index => {
              storeDraft({ ...draft, attachments: draft.attachments?.filter((_, at) => index !== at) });
              textarea.current?.focus();
            }}
            onRemoveReference={removeReferenceItem}
            onRetryUpload={onRetryUpload}
            onRemoveUpload={key => { onRemoveUpload(key); textarea.current?.focus(); }}
          />
          <div className="composer-shell">
            {!!hasContext && <div className="composer-context">
              {draft.quote && <div className="composer-quote" data-answer={!!target || undefined}>
                <button type="button" onClick={() => locateQuote(draft.quote!.id)} aria-description={composerOnly ? t("到子区查看原消息") : t("定位原消息")}>
                  <Icon name="reply" size={16} />
                  <span>{target ? <strong>{stale ? t("答复") : t("将答复")}</strong> : t("回复")} {label(draft.quote)} {replyPreview || t("查看原消息")}</span>
                </button>
                {target && <Button type="button" variant="link" onClick={() => {
                  storeDraft({ ...draft, ordinary: true, quote: target.automatic ? undefined : { ...draft.quote!, answer: undefined } });
                  textarea.current?.focus();
                }}>{t("作为普通消息")}</Button>}
                <Button type="button" variant="icon" aria-label={t("取消引用")} aria-description={t("取消回复对象，保留草稿正文和其他来源")}
                  onClick={() => {
                    storeDraft({ ...draft, ordinary: !!draft.quote?.answer, quote: undefined });
                    textarea.current?.focus();
                  }}>
                  <Icon name="close" size={16} />
                </Button>
              </div>}
              {target && (waitingForCard || questionChanged || expired || answeredHere) && <div className="mention-hint" role="status">
                {answeredHere ? t("原题已答复，草稿已保留。") : waitingForCard ? t("原答复尚未确认，请在问题卡核对。") :
                  expired ? t("目标已到期，请重新选择。") : t("问题已变化或暂时无法核对，请重新选择。")}
                {waitingForCard && sameQuestion && <Button type="button" variant="link" onClick={() => locateQuote(sameQuestion.source_message_id)}>{t("定位原题")}</Button>}
              </div>}
              <ReferenceList items={barTaskReferences} onOpenTask={onOpenTask} onRemove={removeReferenceItem} />
              {plainMention && <div className="mention-hint">{broadcast ? t("将发送给群内全部 Bot") : <>
                {groupAddress ? t("将按开头 @ 的群成员名称发送") : t("未指定收件人，正文中的 @ 仅作文字。")}
                <Button type="button" variant="link" onClick={() => { openAtPicker(); textarea.current?.focus(); }}>{t("选择收件人")}</Button>
              </>}</div>}
              {!!visibleRecipients.length && <div className="composer-recipients" role="group" aria-label={t("指定成员")}>
                {t("收件人")}{visibleRecipients.map(id =>
                  <button type="button" key={id} aria-label={t("移除收件人 {0}", recipientName(id))} data-invalid={invalid.includes(id)}
                    onClick={() => removeRecipient(id)}>
                    @{recipientName(id)}{invalid.includes(id) && !checkFailed && t(" 无法指定")}<Icon name="close" size={14} />
                  </button>)}
                {checkingRecipients && <span role="status">{t("正在核对收件人…")}</span>}
              </div>}
              {checkFailed && !pending && <div className="button-row">
                <p role="alert">{t("暂时无法核对收件人，消息尚未发送。")}</p>
                <Button variant="secondary" type="button" onClick={() => setPolicyAttempt(n => n + 1)}>{t("重新核对收件人")}</Button>
              </div>}
              {!checkFailed && !!invalid.length && <p role="alert"><span className="sr-only">{t("收件人{0}当前无法指定。", invalid.map(recipientName).join(t("、")))}</span>{t("请移除或重新选择不可用的收件人。")}</p>}
              {retryAnswer && !writing && <div className="pending-message" role="status">
                <strong>{t("待确认的原答复")}</strong>
                {sameQuestion && <Button type="button" variant="link" onClick={() => locateQuote(sameQuestion.source_message_id)}>
                  {questionSummary(sameQuestion.question)}
                </Button>}
                <p>{retryAnswer.text}</p>
                <span>{answeredHere ? t("原题已有答复，请到收件箱核对。") : expired ? t("原题已过期，不能重试。") :
                  retryBlocked ? t("原题已变化，请到收件箱核对。") : t("重试仅发送原答复，保留新草稿。")}</span>
              </div>}
            </div>}
            {original && !writing && <section className="original-message" aria-label={t("待确认的原消息")}>
              <header role="alert"><strong>{original.steer_turn_id ? t("原补充") : t("原消息")} {t("发送结果未知")}</strong>
                <Button type="button" variant="link" disabled={!canSend} onClick={() => void send(undefined, true)}>{t("查看发送结果")}</Button>
                <span>{t("仅重试原消息，保留新草稿。")}</span>
              </header>
              <div className="original-content" tabIndex={0}>
                {original.queue_turn_id && <p>{t("排队发送")}</p>}
                {original.steer_turn_id && <p>{t("补充本轮")}</p>}
                {!!original.recipient_member_ids?.length && <p>{t("原收件人")} {original.recipient_member_ids.map(id => names.get(id)?.recipient ?? t("成员")).join(t("、"))}</p>}
                {original.reply_to_message_id && <p className="original-reply">
                  {t("原回复对象")} {originalQuote ? label(originalQuote) + " " + plainMessageExcerpt(originalQuote.content) : t("原消息暂不可用")}
                </p>}
                {!!original.references?.length && <div role="group" aria-label={t("原引用，只读")}>
                  <ReferenceList items={original.references} />
                </div>}
                <MessageContent content={original.content} path={path} onPreview={setPreview} />
              </div>
              {failure && <p role="alert">{failure}</p>}
            </section>}
            {(composerHost || composerOnly) && (drafted || hasContext || hasFiles || writing || original) && <div className="composer-destination">{address}</div>}
            <div className="composer-line">
              <ComposerRichInput
                textareaRef={textarea}
                value={draft.content}
                placeholder={requireCtrl ? t("{0} · Ctrl + Enter 发送", placeholder) : !draft.content && (hasContext || hasFiles || writing) ? t("写消息") : placeholder}
                ariaLabel={composerOnly ? t("子区消息") : t("消息")}
                ariaDescription={requireCtrl ? sendHint : address}
                ariaControls={picker ? pickerId : undefined}
                ariaActiveDescendant={selected >= 0 ? `${pickerId}-${selected}` : undefined}
                tokens={tokens}
                activeTrigger={activeTrigger}
                completion={completion}
                onCompletionSettled={tokenId => setCompletion(current => current?.tokenId === tokenId ? null : current)}
                onTriggerAnchor={handleTriggerAnchor}
                onKeyDown={handleKey}
                onPaste={event => {
                  if (!event.clipboardData.files.length) return;
                  if (!event.clipboardData.getData("text/plain") && !event.clipboardData.getData("text/html")) event.preventDefault();
                  onUpload(event.clipboardData.files);
                }}
                onCompositionStart={event => { composing.current = event.currentTarget.value; setPicker(null); }}
                onCompositionEnd={event => {
                  const prev = composing.current ?? "";
                  const nextVal = event.currentTarget.value;
                  const caret = event.currentTarget.selectionStart;
                  const reopenedBySpace = prev.length - nextVal.length === 1 && /\s/.test(prev[caret] ?? "");
                  if (nextVal !== prev) findTrigger(event.currentTarget, tokens, reopenedBySpace);
                  composing.current = null;
                }}
                onChange={event => {
                  const content = event.currentTarget.value;
                  const caret = event.currentTarget.selectionStart;
                  const reopenedBySpace = draft.content.length - content.length === 1 && /\s/.test(draft.content[caret] ?? "");
                  const nextTokens = reconcileTokens(draft.content, content, tokens);
                  if (completion) setCompletion(null);
                  if (composing.current === null) findTrigger(event.currentTarget, nextTokens, reopenedBySpace);
                  const next = { ...draft, content, tokens: nextTokens.length ? nextTokens : undefined, ordinary: content ? draft.ordinary : undefined };
                  storeDraft({ ...next, quote: matchAnswer(path, next, feed.items.at(-1), decisionsByMessage) });
                }}
              />
              <div className="composer-toolbar">
                <div className="composer-file-wrap">
                  {direct && !botGroup && browserSharing && <BrowserShare key={direct.id} chat={direct} disabled={!!(pending || writing || answering || reviewingMemory || stale)}
                    onSent={result => {
                      add([result.message]);
                      onSent(result);
                    }} />}
                  {direct ? <Button type="button" variant="icon" className="composer-add-button" aria-label={t("添加附件")}
                    onClick={() => fileInput.current?.click()}><Icon name="plus" size={18} /></Button> :
                  <DropdownMenu
                    portal
                    placement="top"
                    align="start"
                    width={220}
                    menuLabel={t("文件操作")}
                    open={fileMenuOpen}
                    onOpenChange={setFileMenuOpen}
                    trigger={<Button ref={fileMenuTrigger} type="button" variant="icon" className="composer-add-button" aria-label={t("添加附件或引用文件、任务")} data-tip={t("附件")}>
                      <Icon name="plus" size={18} />
                    </Button>}
                    groups={[{
                      items: [
                        {
                          id: "attach",
                          label: t("添加附件"),
                          icon: <Icon name="plus" size={15} />,
                          onSelect: () => {
                            textarea.current?.focus();
                            fileInput.current?.click();
                          },
                        },
                        {
                          id: "reference",
                          label: t("引用文件或任务"),
                          icon: <Icon name="file" size={15} />,
                          disabled: referencesFull,
                          describedBy: referencesFull ? referenceLimitId : undefined,
                          onSelect: () => setReferenceOpen(true),
                        },
                        ...openArtifacts && changes?.channel_id ? [{
                          id: "artifacts",
                          label: subareaId ? t("任务产物") : t("频道产物"),
                          icon: <Icon name="folder" size={15} />,
                          opensDialog: true,
                          onSelect: () => openArtifacts({
                            project_id: changes.project_id, channel_id: changes.channel_id, task_id: subareaId,
                          }, fileMenuTrigger.current),
                        }] : [],
                      ],
                    }]}
                    footer={referencesFull ? <small id={referenceLimitId} role="status" aria-label={t("引用上限")}>{t("文件和任务合计最多 {0} 项，请先移除一个来源。", maxReferences)}</small> : undefined}
                  />}
                  {direct && !direct.branch && !readOnly && !answering && !pending && !reviewingMemory && plain &&
                    !uploads.length && <Button type="button" variant="icon" className="composer-add-button"
                      aria-label={t("dr eggbot · 规划 Bot 团队")} data-tip={t("组队")} disabled={writing}
                      onClick={() => {
                        if (!/^\s*\/?dr\s+eggbot\b/i.test(draft.content)) {
                          storeDraft({ ...draft, content: t("dr eggbot，帮我规划一组 Bot，目标是") + draft.content });
                        }
                        textarea.current?.focus();
                      }}><Icon name="members" size={17} /></Button>}
                </div>
                <input ref={fileInput} type="file" multiple hidden aria-label={t("选择附件文件")} onChange={event => {
                  const input = event.currentTarget;
                  if (input.files?.length) onUpload(input.files);
                  input.value = "";
                }} />
                {elsewhere ? <Button type="button" key="resume" variant="link" className="composer-resume" disabled={editor.saving} onClick={editor.edit}>
                  {retryAnswer ? t("在此核对") : t("在此作答")}
                </Button> : <Button type="submit" key="submit" variant="icon" className="composer-send" disabled={!canSend} aria-label={actionLabel}
                  aria-description={sendHint} data-tip={pending || writing || answering || taskReply.selected ? undefined : t("发送")}>
                  {pending || writing || answering || taskReply.selected ? actionLabel : <>
                    <span className="send-new-label" aria-hidden="true">{t("发新消息")}</span>
                    <Icon name="up" size={16} />
                  </>}
                </Button>}
              </div>
            </div>
          </div>
        </form>}
    </div>)}
    {referenceOpen && <ReferenceDialog key={referenceKey} path={path} subareaId={subareaId} selected={draft.references}
      trigger={textarea.current} onClose={() => setReferenceOpen(undefined)}
      onSelect={item => {
        storeDraft({ ...draft, references: [...(draft.references ?? []), item],
          quote: draft.quote?.answer?.automatic ? undefined : draft.quote });
      }} />}
    {sync?.path === path && !readOnly && !subareaId && <SyncMessage key={syncKey} names={names} path={path} message={sync.message}
      returnFocus={() => focusMessageAction(sync.message.id)} close={() => setSync(undefined)} />}
    {!filesUnavailable && preview && <FilePreview key={previewKey} reference={preview} onClose={() => setPreview(undefined)} />}
    {branch && branchList && !readOnly && <NewDirectChat key={branchKey} list={branchList}
      branch={{ source: branch, title: direct?.title || channelName || destination, chat: direct }}
      returnFocus={() => focusMessageAction(branch.message_id)} close={() => setBranch(undefined)} />}
    {messageMenu && <ContextMenu key={messageMenu.id} x={messageMenu.x} y={messageMenu.y} label={t("消息操作")} groups={messageMenu.groups}
      heading={messageMenu.heading} anchor={messageMenu.anchor} avoid={messageMenu.avoid} onClose={reason => {
        setMessageMenu(null);
        if (reason !== "dismiss") focusMessageAction(messageMenu.id);
      }} />}
    {collectMessage && !readOnly && createPortal(<ExperienceSelection key={collectKey} message={collectMessage} items={feed.items} label={label}
      returnFocus={() => focusMessageAction(collectMessage.id)} close={() => setCollectMessage(undefined)} />, document.body)}
  </div>;
  return botLinks ? <BotLinks {...botLinks} members={direct ? undefined : members}
    outgoingTint={direct ? identity.tint.id : "blue"}
    onMention={!direct && !readOnly ? mentionFromMessage : undefined}
    onMessage={direct && !readOnly && branchList ? messageBot : undefined}>{discussion}</BotLinks> : discussion;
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
  const { data } = useQuery<{ items: Message[] }>(!quoted && source === "member" ? messageLookup(path) + "?message_id=" + encodeURIComponent(id) : "", 0);
  const original = quoted ?? data?.items?.find(item => item.id === id && item.source_kind === source && inChat(item, path));
  return <button className="message-quote" aria-label={excerpt} aria-description={original ? t("跳转到{0}的原消息", label(original)) : t("跳转到原消息")}
    onClick={() => locate(id)}>
    {original ? <>
      <Avatar id={original.sender_id} kind={avatarKind(original.source_kind)} size={16} />
      <MemberName id={original.source_kind === "member" ? original.sender_id : undefined}>@{label(original)}</MemberName>
    </> : source && <strong>{t(sourceLabels[source])}</strong>}
    <span>{excerpt}</span>
  </button>;
}

type OpenMessageMenu = (event: MouseEvent<HTMLElement> | KeyboardEvent<HTMLElement>) => void;

function messageMenuTrigger(expanded: boolean, open: OpenMessageMenu) {
  return <Button type="button" variant="icon" className="message-menu-trigger" onClick={open} aria-label={t("消息操作")}
    data-tip={t("更多")} aria-haspopup="menu" aria-expanded={expanded}
    onKeyDown={event => { if (event.key === "ArrowDown") open(event); }}>
    <Icon name="more" size={16} />
  </Button>;
}

function MessageActions({ copied, onCopy, onReply, expanded, onMenu }: {
  copied?: boolean; onCopy: () => void; onReply?: () => void; expanded: boolean; onMenu: OpenMessageMenu;
}) {
  const locale = useLocale();
  const handlers = useRef({ onCopy, onReply, onMenu });
  useLayoutEffect(() => { handlers.current = { onCopy, onReply, onMenu }; });
  const canReply = !!onReply;
  return useMemo(() => <>
    {copied !== undefined && <span role="status">{copied ? t("消息已复制") : t("复制失败，重试")}</span>}
    {canReply && <Button type="button" variant="icon" onClick={() => handlers.current.onReply?.()} aria-label={t("回复")} data-tip={t("回复")}>
      <Icon name="reply" size={16} />
    </Button>}
    <Button type="button" variant="icon" onClick={() => handlers.current.onCopy()} aria-label={t("复制消息")} data-tip={t("复制")}>
      <Icon name={copied ? "check" : "copy"} size={16} />
    </Button>
    {messageMenuTrigger(expanded, event => handlers.current.onMenu(event))}
  </>, [locale, copied, canReply, expanded]);
}

function MessageRouting({ message, recovery, hasDecision, action, members, memberNames, path, readOnly, onRerouted, onDeadLetters }: {
  hasDecision: boolean;
  action?: string;
  recovery?: ReactNode;
  message: Message;
  members: Member[];
  memberNames: RecipientNames;
  path: string;
  readOnly: boolean;
  onRerouted: (result: MessageResult) => void;
  onDeadLetters?: Props["onDeadLetters"];
}) {
  const route = message.route;
  if (!route) return null;

  const names = route.recipient_member_ids?.length ? <>{route.recipient_member_ids.map((id, index) =>
    <Fragment key={id}>
      {index > 0 && t("、")}<BotLink memberId={id}>{memberNames.get(id)?.recipient || t("成员")}</BotLink>
    </Fragment>)}</> : undefined;
  const { text, explanation } = routeText(route, names, hasDecision, !!recovery, action);
  const canReroute = !readOnly && route.status === "unavailable" && !route.steer_state && !route.archived;
  const { outcomes, queue } = routeDelivery(route);
  const failed = route.status === "unavailable" || route.steer_state === "unknown" || queue === "suppressed" ||
    outcomes?.some(item => !["delivered", "queued", "steered", "collecting", "awaiting_decision"].includes(item.status));
  const showOutcomes = outcomes && outcomes.length > 0 && ((route.delivery_outcomes?.length ?? 0) > 1 ||
    !!message.recipient_member_ids?.length || outcomes.some(item => item.reason || !["queued", "steered"].includes(item.status)));
  if (!text && !showOutcomes && !recovery && !canReroute && !failed) return null;
  const endpoint = `${path}/${encodeURIComponent(message.id)}/reroute`;
  return <>
    {(text || showOutcomes) && <div className="message-route" aria-label={t("消息路由状态")} data-status={route.status} data-queue={queue}>
      {text && <span>{text}</span>}
      {showOutcomes && <DeliveryOutcomes outcomes={outcomes} names={memberNames} />}
      {explanation && <Disclosure key={explanation} variant="plain" label={t("安排详情")}><p>{explanation}</p></Disclosure>}
    </div>}
    {recovery}
    {canReroute && <RerouteMessage key={route.failure_id ?? endpoint} endpoint={endpoint} failureId={route.failure_id}
      memberNames={memberNames} onRerouted={onRerouted}
      members={members.filter(member => !member.task_id || member.task_id === message.task_id)} />}
    {failed && onDeadLetters && <Button type="button" variant="link" className="message-decision" aria-haspopup="dialog"
      onClick={event => onDeadLetters(event.currentTarget, message.id)}>{t("查看死信")}</Button>}
  </>;
}

function RerouteMessage({ endpoint, failureId, members, memberNames, onRerouted }: {
  endpoint: string;
  failureId?: string;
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
    Object.keys(retryBody).every(key => key === "recipient_member_ids" || key === "failure_id") &&
    (retryBody.failure_id === undefined || typeof retryBody.failure_id === "string" && !!retryBody.failure_id) &&
    (original === undefined || Array.isArray(original) && original.every(id => typeof id === "string" && !!id));
  const missing = !!recipient && !members.some(member => member.id === recipient);
  const name = (id: string) => memberNames.get(id)?.recipient ?? t("成员 {0}", id);
  useLayoutEffect(() => {
    if (!restore.current || busy) return;
    restore.current = false;
    (open ? choice.current ?? confirm.current : trigger.current)?.focus();
  }, [open, busy, pending?.key]);

  async function reroute(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (busy || !valid || !pending && missing) return;
    if (!readJournal() || previous()?.key !== pending?.key) {
      setFailure(t("原安排记录已变化，请先到「收件箱」核对。"));
      return;
    }
    const body = retryBody ?? { failure_id: failureId, recipient_member_ids: recipient ? [recipient] : undefined };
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

  if (!open) return <Button ref={trigger} type="button" variant="link" className="message-decision" aria-expanded={false}
    onClick={() => { restore.current = true; setOpen(true); }}>
    {pending ? t("核对原安排") : t("重新安排")}
  </Button>;
  return <form className="ws-form message-reroute" aria-label={t("重新安排")} onSubmit={reroute}>
    {busy ? <p role="status">{t("正在发送安排…")}</p> : pending ? valid ? <div>
      <strong>{t("安排结果待确认")}</strong>
      <p>{original?.length ? t("原请求收件人 {0}", original.map(name).join(t("、"))) : t("原请求沿用上次安排")}</p>
    </div> : <p role="alert">{t("无法识别原请求，请到「收件箱」核对。")}</p> : <>
      <label>{t("重新安排给")}<Select ref={choice} name="recipient" value={recipient} onChange={event => setRecipient(event.target.value)}>
        <option value="">{t("沿用上次安排")}</option>
        {missing && <option value={recipient} disabled>{name(recipient)}{t("（不可用）")}</option>}
        {members.map(member => <option key={member.id} value={member.id}>{name(member.id)}</option>)}
      </Select></label>
      <p className="muted">{missing ? t("所选成员已不可用，请重新选择。") : recipient ?
        t("将这条消息改派给{0}。", name(recipient)) : t("使用最近一次失败的安排重试这条消息。")}</p>
    </>}
    {failure && <p role="alert">{failure}</p>}
    <div className="button-row">
      <Button type="button" variant="secondary" size="sm" disabled={busy} onClick={() => {
        restore.current = true;
        setRecipient("");
        setOpen(false);
        setFailure("");
      }}>{t("取消")}</Button>
      {!busy && valid && <Button type="submit" variant="primary" size="sm" ref={confirm} disabled={!pending && missing}>{pending ? t("重试原安排") : t("确认安排")}</Button>}
    </div>
  </form>;
}
