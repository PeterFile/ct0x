import { errorMessage, t } from "../i18n/remote";
import { matchesSettingsReceipt } from "./settingsReceipts";
import { recordDiagnostic } from "./diagnostics";
import { isClient, readStored, writeLocal } from "./clientState";
import { confirmedTeamGroup, teamGroupCommand, teamWriteMatchesHost } from "./teamGroups";
import { sameCheckin, type CheckinKey } from "./botCheckins";
import { isPublicationAction } from "./publication";
import { confirmedScheduleAction, schedulesPath } from "./schedules";
import { matchesImport, matchesSkillImport } from "./skills";
import { branchesPath, confirmedDirectWrite, directChatsPath, directPath, validDirectWrite, validId } from "./directChats";
import { confirmedSuggestionWrite, type InspectionTarget } from "./suggestions";
import { matchesExecutorSwitch } from "./executorSwitch";
import { matchesOwner, matchesSyncReceipt, releasedWorktree, validSyncRequest, worktreeCopies, type WorktreeOwner } from "./worktrees";
import { confirmedAnswer, sameDirectOrigin, validDirectAnswer, type DirectAnswerOrigin } from "./answers";
import type {
  AgentProfile, AnswerInput, Attachment, Attempt, AttemptInput, Channel, QuickChannelInput, DeadLetterInput, DeadLetterResult, DelegationInput, ErrorResponse, HandbackInput, Member, MessageInput, MessageResult,
  ConnectionModel, ExperienceInput, ProjectExperience, ProviderBinary, Project, ProjectInput, ReconcileInput, ReconcileResult, RetireExperienceInput, Scope,
  SkillAccessInput, SkillDraftJob, SkillDraftRequest, SkillImportInput, SkillImportResult, SkillLocalWatchInput, SkillRollbackInput,
  TerminalProof, TerminalRun, ScopeDeleteReceipt, Session, ShareExperienceInput, SkillInput, SkillSnapshot, SubareaInput, Task, TaskInput, TaskWorkInput, WorkDelegation, WorkInput, WorkReport,
  Bot, BotCreation, BotMemberInput, DirectChat, ExecutorSwitchInput, ExecutorSwitchReceipt, Page, WorktreeApplyInput, WorktreeApplyResult,
} from "./types";

export { readStored, removeLocal, writeLocal } from "./clientState";

export type RequestOptions = {
  terminal?: TerminalProof;
  method?: "GET" | "POST" | "PUT" | "PATCH" | "DELETE";
  body?: unknown;
  key?: string;
  signal?: AbortSignal;
  accountProvider?: string;
  skillChecksum?: string;
  skillCommit?: string;
  experienceChannel?: string;
  worktreeBranch?: string;
  worktreeOwner?: WorktreeOwner;
  syncRepositoryName?: string;
  answerOrigin?: DirectAnswerOrigin;
  channelOrigin?: AnswerInput["chat_source"];
  branchProject?: string;
  inspectionTarget?: InspectionTarget;
  confirmReceipt?: (value: unknown) => boolean;
};
export type ApiRequest = <T>(path: string, options?: RequestOptions) => Promise<T>;
export type Write = {
  path: string; method: Exclude<NonNullable<RequestOptions["method"]>, "GET">; key: string; body?: unknown;
  answerOrigin?: DirectAnswerOrigin;
  channelOrigin?: AnswerInput["chat_source"];
  branchProject?: string;
  inspectionTarget?: InspectionTarget;
  accountProvider?: string;
  skillChecksum?: string; skillCommit?: string; experienceChannel?: string; worktreeBranch?: string;
  worktreeOwner?: WorktreeOwner;
  syncRepositoryName?: string;
};

export function readLocal<T>(key: string, fallback: T): T {
  try {
    const value = readStored(key);
    return value === null ? fallback : JSON.parse(value) as T;
  } catch {
    return fallback;
  }
}

export class ApiError extends Error {
  constructor(public status: number, public problem: ErrorResponse["error"]) {
    super(problem.message);
  }
}

export function errorText(error: unknown) {
  return error instanceof ApiError ? errorMessage(error.message) : t("无法完成请求，请重试。");
}

export const api = "/api/v1";
export const quickChannelsPath = api + "/quick-channels";
export { getAnswerPath } from "./answers";
export const projectPath = (id: string) => `${api}/projects/${encodeURIComponent(id)}`;
export const channelPath = (scope: Scope) => `${projectPath(scope.project_id)}/channels/${encodeURIComponent(scope.channel_id ?? "")}`;
export const streamKey = (path: string, subareaId?: string) => subareaId ? path + "/subareas/" + encodeURIComponent(subareaId) : path;
export function query(path: string, values: object) {
  const params = new URLSearchParams();
  for (const [key, value] of Object.entries(values)) {
    if (value !== undefined && value !== "") params.set(key, String(value));
  }
  const string = params.toString();
  return string ? `${path}${path.includes("?") ? "&" : "?"}${string}` : path;
}

export async function readPages<T>(path: string, signal?: AbortSignal, load: ApiRequest = request): Promise<T[]> {
  const items: T[] = [];
  let before = "";
  do {
    const page = await load<Page<T>>(query(path, { limit: 100, before }), { signal });
    items.push(...(page.items ?? []));
    if (before === page.next_cursor) break;
    before = page.next_cursor;
  } while (before && !signal?.aborted);
  return items;
}

const localRelayPath = /^\/api\/v1\/direct-chats\/[a-zA-Z0-9_-]{1,160}\/relays\/[a-zA-Z0-9_-]{1,160}$/;

function isRelayReceipt(path: string) {
  return !isClient && path.endsWith("/receipt") && localRelayPath.test(path.slice(0, -"/receipt".length));
}

function isPrivateWrite(path: string, method?: string) {
  if (!isClient && method === "POST" && localRelayPath.test(path)) return true;
  if (method === "PUT" && path === api + "/me/bot-messaging") return true;
  if (method === "POST" && /^\/api\/v1\/direct-chats\/[^/]+\/handoffs\/[^/]+$/.test(path)) return true;
  if (method === "POST" && (path === api + "/me/browser-device" || /^\/api\/v1\/direct-chats\/[^/]+\/browser-messages$/.test(path))) return true;
  if (method === "POST" && /^\/api\/v1\/direct-chats\/[^/]+\/(?:team-plans|routines)\/[^/]+$/.test(path)) return true;
  if (method === "POST" && path === schedulesPath) return true;
  if (method === "PUT" && /^\/api\/v1\/schedules\/[^/]+$/.test(path)) return true;
  if (method === "POST" && /^\/api\/v1\/direct-chats\/[^/]+\/memory\/actions$/.test(path)) return true;
  if (method === "PUT" && /^\/api\/v1\/projects\/[^/]+\/repositories\/[^/]+\/setup\/trust$/.test(path)) return true;
  return method === "PUT" && /^\/api\/v1\/bots\/[^/]+\/documents\/(user|soul|memory)$/.test(path) ||
    method === "POST" && /^\/api\/v1\/bots\/[^/]+\/memory\/(actions|promotions)$/.test(path);
}

const journalKey = "aw:v1:writes";
const localImports = new Map<string, { summary: string; original: string }>();
const inFlight = new Map<string, Promise<unknown>>();
function isReadOnlyPost(path: string, method?: string) {
  if (method === "POST" && isRelayReceipt(path)) return true;
  return method === "POST" && (/^\/api\/v1\/direct-chats\/[^/]+\/memory\/preview$/.test(path) ||
    path === schedulesPath + "/preview" || path === `${api}/me/quotas/refresh` || path === `${api}/skill-imports/preview` ||
    /^\/api\/v1\/bots\/[^/]+\/memory\/promotions\/preview$/.test(path));
}
function storedJournal(): Write[] | undefined {
  try {
    const raw = readStored(journalKey);
    if (raw === null) return [];
    const entries: unknown = JSON.parse(raw);
    if (Array.isArray(entries) && entries.every(entry => entry && typeof entry.path === "string" &&
      entry.path.startsWith(api + "/") && typeof entry.key === "string" && entry.key &&
      ["POST", "PUT", "PATCH", "DELETE"].includes(entry.method))) {
      return entries.filter(entry => !isReadOnlyPost(entry.path, entry.method) && !isPrivateWrite(entry.path, entry.method));
    }
  } catch {
    return undefined;
  }
}

export function readJournal(): Write[] | undefined {
  return storedJournal()?.map(write => {
    const pending = localImports.get(write.key);
    return pending && pending.summary === JSON.stringify(write) ? JSON.parse(pending.original) : write;
  });
}

export const pendingWrites = () => readJournal() ?? [];

export function subscribeJournal(update: () => void) {
  window.addEventListener("aw:writes", update);
  window.addEventListener("storage", update);
  return () => {
    window.removeEventListener("aw:writes", update);
    window.removeEventListener("storage", update);
  };
}

function journalEntry(write: Write) {
  if (write.method === "POST" && write.path.endsWith("/worktree/publication")) {
    const action = (write.body as { action?: unknown })?.action;
    return { ...write, body: isPublicationAction(action) ? { action } : undefined };
  }
  if (write.method !== "POST" || write.path !== api + "/skill-imports") return write;
  const body = write.body as SkillImportInput | undefined;
  if (!body || !("location" in body) || (body.kind === "git" && /^https:\/\//i.test(body.location))) return write;
  const entry = { ...write, body: {
    kind: body.kind, project_id: body.project_id, commit: body.commit, watch_local: body.watch_local,
    items: body.items.map(({ directory_revision: _, ...item }) => item),
  } };
  localImports.set(write.key, { summary: JSON.stringify(entry), original: JSON.stringify(write) });
  return entry;
}

function updateJournal(key: string, entry?: Write) {
  const journal = storedJournal();
  if (!journal || new Set(journal.map(write => write.key)).size !== journal.length) {
    recordDiagnostic("write.unreadable");
    throw new ApiError(0, { code: "unavailable", message: "无法读取本浏览器的暂存记录，请在收件箱重新读取。" });
  }
  const remaining = journal.filter(item => item.key !== key);
  if (entry) remaining.push(journalEntry(entry));
  const saved = writeLocal(journalKey, remaining);
  if (!entry) localImports.delete(key);
  const notify = () => window.dispatchEvent(new Event("aw:writes"));
  if (entry || saved) queueMicrotask(notify);
  else notify();
  return saved;
}

export function dismissWrite(key: string) {
  return updateJournal(key);
}

async function sendJSON<T>(path: string, options: Omit<RequestOptions, "body"> & { body?: BodyInit; contentType?: string }): Promise<T> {
  const { method = "GET", body, contentType, key, signal } = options;
  const receipt = method === "POST" && path.split("?", 1)[0].endsWith("/receipt") &&
    (isClient || isRelayReceipt(path) || terminalWrite.test(path.slice(0, -"/receipt".length)) || canCheckLocalWrite({ path: path.slice(0, -"/receipt".length), method }));
  const readLike = method === "GET" || receipt || isReadOnlyPost(path, method);
  const terminalAction = options.terminal && terminalWrite.exec(path)?.[2];
  if (terminalAction && signal?.aborted) {
    throw new ApiError(0, { code: "unavailable", message: "已失去终端控制，操作未发送。" });
  }
  const unknown = options.terminal ? "终端操作结果待确认，请回到原终端核对。" :
    !isClient && !directReadPath.test(path) ? "写入结果未知。可使用原请求重试。" : contentType === "application/octet-stream" ?
    "附件上传结果未知，未添加到消息。" : isClient ? "写入结果未知，请查看主机回执。" : "已读位置待确认，请在「收件箱」核对。";
  let response: Response;
  try {
    response = await fetch(path, {
      method, signal: terminalAction ? undefined : signal, mode: "same-origin", redirect: "error",
      ...(method === "GET" && localRelayPath.test(path) || isRelayReceipt(path) ? { cache: "no-store" as const } : {}),
      referrerPolicy: method === "GET" ? undefined : "strict-origin",
      headers: {
        Accept: "application/json",
        ...(options.terminal && {
          "X-CT0X-Terminal-Window": options.terminal.window_id,
          "X-CT0X-Terminal-Stream": options.terminal.stream_id,
          "X-CT0X-Terminal-Generation": String(options.terminal.generation),
        }),
        ...(contentType ? { "Content-Type": contentType } : {}),
        ...(key ? { "Idempotency-Key": key } : {}),
      },
      body,
    });
  } catch {
    throw new ApiError(0, { code: "unavailable", message: readLike ? "无法连接服务。" : unknown });
  }
  if (!response.ok || receipt && response.status !== 200) {
    const envelope = await response.json().catch(() => null) as ErrorResponse | null;
    if (response.status === 400 && /\/subareas(?:\/receipt)?$/.test(path) &&
        envelope?.error?.message === "请求体必须是有效的单个 JSON 对象，且不得含有未知或重复字段") {
      throw new ApiError(400, { code: "invalid", message: "主机无法识别任务请求，请确认主机已更新后重试。" });
    }
    if (isClient && !readLike && response.status >= 500 && !envelope?.error) {
      throw new ApiError(response.status, { code: "unavailable", message: unknown });
    }
    throw new ApiError(response.status, envelope?.error ?? { code: "internal", message: "服务未能完成请求。" });
  }
  if (response.status === 204) return undefined as T;
  if (options.terminal && (path.endsWith("/input") || path.endsWith("/size"))) {
    throw new ApiError(0, { code: "unavailable", message: "未确认终端操作，请核对终端。" });
  }
  try {
    return await response.json() as T;
  } catch {
    throw new ApiError(0, { code: "unavailable", message: readLike ? "服务返回了无法读取的结果。" : unknown });
  }
}

function fetchJSON<T>(path: string, { body, ...options }: RequestOptions): Promise<T> {
  return sendJSON<T>(path, body == null ? options : { ...options, body: JSON.stringify(body), contentType: "application/json" });
}

export async function uploadAttachment(path: string, file: File, key: string) {
  const attachment = await sendJSON<Attachment>(query(path + "/attachments", { name: file.name }), {
    method: "POST", body: file, contentType: "application/octet-stream", key,
  });
  if (isClient && (!validId(attachment?.id) || attachment.name !== file.name || attachment.size !== file.size ||
      !path.startsWith(directChatsPath) && (attachment.direct_chat_id || channelPath(attachment) !== path))) {
    throw new ApiError(0, { code: "unavailable", message: "附件回执与当前会话或文件不符，未添加到消息。" });
  }
  if (path.startsWith(directChatsPath) && (!attachment?.id || !attachment.direct_chat_id || directPath(attachment.direct_chat_id) !== path || attachment.channel_id)) {
    throw new ApiError(0, { code: "unavailable", message: "附件回执与当前私聊不符，请重试上传。" });
  }
  return attachment;
}

export function sendTerminalControl<T = void>(path: string, method: "POST" | "PUT", body: unknown, signal: AbortSignal, terminal?: TerminalProof) {
  return fetchJSON<T>(path, { method, body, signal, terminal });
}

function checkQuickChannelReceipt(write: Write, result: unknown) {
  if (write.method !== "POST" || write.path !== quickChannelsPath) return;
  const input = write.body as QuickChannelInput;
  const channel = result as Channel | undefined;
  const name = input?.bot_group ? input.group_name?.trim() || "新群聊" : "新频道";
  if (!validId(channel?.id) || !validId(channel?.project_id) || channel.name !== name ||
      !input || !!channel.bot_group !== !!input.bot_group || input.project_id && input.project_id !== channel.project_id) {
    throw new ApiError(0, { code: "unavailable", message: "新建会话回执与原请求不符，请在「收件箱」核对。" });
  }
}

function checkSelectionReceipt(write: Write, result: unknown) {
  if (write.method !== "POST" || !/^\/api\/v1\/providers\/[^/]+\/selection$/.test(write.path)) return;
  const choice = write.body as ProviderBinary | undefined;
  const receipt = result as ProviderBinary | undefined;
  if (typeof choice?.path !== "string" || !receipt || receipt.path !== choice.path ||
    (receipt.version ?? "") !== (choice.version ?? "")) {
    throw new ApiError(0, { code: "unavailable", message: "运行器回执与原版本或路径不符，请在「收件箱」核对原请求。" });
  }
}

function checkConfigurationReceipt(write: Write, result: unknown) {
  if (write.method !== "POST" || !/^\/api\/v1\/providers\/[^/]+\/configuration$/.test(write.path)) return;
  const choice = write.body as Partial<ConnectionModel> | undefined;
  const model = result as ConnectionModel | undefined;
  if (!choice || !model || model.provider !== (choice.provider ?? "") || model.model !== (choice.model ?? "")) {
    throw new ApiError(0, { code: "unavailable", message: "连接配置回执与所选的厂商或模型不符，请在「收件箱」核对原请求。" });
  }
}

function checkReprobeReceipt(write: Write, result: unknown) {
  if (write.method !== "POST" || write.path !== api + "/providers/reprobe") return;
  if (!Array.isArray(result) || result.some(item => !item || typeof item.id !== "string" || !item.id.trim() ||
    !["unchecked", "missing", "installed", "incompatible"].includes(item.install) ||
    !["unknown", "logged_in", "logged_out", "not_required"].includes(item.account) ||
    !["unchecked", "available", "unavailable", "limited"].includes(item.connectivity))) {
    throw new ApiError(0, { code: "unavailable", message: "未收到有效的本机检测记录。请在「收件箱」核对原请求。" });
  }
}

export class ReconcileMismatch extends ApiError {
  constructor() {
    super(0, { code: "unavailable", message: "未收到对应执行的结算回执，请在收件箱查看结果。" });
  }
}

export function checkReconcileReceipt(path: string, body: ReconcileInput, result: unknown) {
  const receipt = result as ReconcileResult | undefined;
  const attempt = receipt?.attempt;
  if (!attempt?.id || !attempt.project_id || typeof receipt?.audit_id !== "string" || !receipt.audit_id.trim() ||
      projectPath(attempt.project_id) + "/attempts/" + encodeURIComponent(attempt.id) + "/reconcile" !== path ||
      (attempt.state !== "failed_reconciled" && attempt.state !== "aborted_after_crash") ||
      !body?.mode || body.mode !== receipt.mode) {
    throw new ReconcileMismatch();
  }
}

function checkAttemptReceipt(write: Write, result: unknown) {
  if (write.method !== "POST") return;
  const attempt = result as Attempt | undefined;
  if (/^\/api\/v1\/projects\/[^/]+\/channels\/[^/]+\/tasks\/[^/]+\/attempts$/.test(write.path)) {
    if (!attempt?.id || !attempt.task_id || attempt.state !== "starting" ||
        attempt.id === (write.body as AttemptInput | undefined)?.active_attempt_id ||
        channelPath(attempt) + "/tasks/" + encodeURIComponent(attempt.task_id) + "/attempts" !== write.path) {
      throw new ApiError(0, { code: "unavailable", message: "新一轮执行回执与任务不符，请核对原请求。" });
    }
    return;
  }
  const match = write.path.match(/^(\/api\/v1\/projects\/[^/]+)\/attempts\/([^/]+)\/(worktree\/discard|release-worktree|cancel)$/);
  if (!match) return;
  const [, project, tree, action] = match;
  const matches = !!attempt?.id && !!attempt.project_id && projectPath(attempt.project_id) === project;
  if (action === "cancel") {
    if (!matches || encodeURIComponent(attempt.id) !== tree || (attempt.state !== "cancel_requested" && attempt.state !== "aborted")) {
      throw new ApiError(0, { code: "unavailable", message: "未取得本轮取消回执，请在「收件箱」核对原请求。" });
    }
  } else if (!matches || !releasedWorktree(attempt, decodeURIComponent(tree), write.worktreeOwner)) {
    throw new ApiError(0, { code: "unavailable", message: "尚未收到本轮工作树已释放的回执。" });
  }
}

async function readSyncHistory(owner: WorktreeOwner, signal?: AbortSignal) {
  const path = channelPath(owner) + "/tasks/" + encodeURIComponent(owner.task_id) + "/attempts";
  const attempts = await readPages<Attempt>(path, signal);
  const attempt = attempts.find(item => matchesOwner(item, owner));
  return attempt && worktreeCopies(attempt)?.filter(item => item.sync?.previous_tree_id === owner.sync?.previous_tree_id &&
    item.repository_id === owner.repository_id && item.sync?.target_commit === owner.sync?.target_commit);
}

async function checkSyncReceipt(owner: WorktreeOwner, body: unknown, result: unknown, replay: boolean, signal?: AbortSignal) {
  if (body && typeof body === "object" && "revision" in body && typeof body.revision === "string" &&
      matchesSyncReceipt(result, owner, body.revision)) {
    const history = await readSyncHistory(owner, signal).catch(() => {
      throw new ApiError(0, { code: "unavailable", message: "无法读取同步后的工作树，请到「收件箱」核对原请求。" });
    });
    if (history?.some(item => item.id === result.tree_id && item.sync?.revision === result.revision &&
        (item.copy === "current" || replay && item.copy === "superseded"))) return;
  }
  throw new ApiError(0, { code: "unavailable", message: "同步回执与原工作树不符，请到「收件箱」核对原请求。" });
}

function checkApplyReceipt(write: Write, result: unknown) {
  if (write.method !== "POST" || !/^\/api\/v1\/projects\/[^/]+\/attempts\/[^/]+\/apply-worktree$/.test(write.path)) return;
  const receipt = result as WorktreeApplyResult | undefined;
  const branch = (write.body as WorktreeApplyInput | undefined)?.new_branch || write.worktreeBranch;
  if (receipt?.applied !== true || typeof receipt.branch !== "string" || !receipt.branch.trim() || (branch &&
    receipt.branch.replace(/^refs\/heads\//, "") !== branch.replace(/^refs\/heads\//, ""))) {
    throw new ApiError(0, { code: "unavailable", message: "尚未收到目标分支的最终合回回执。" });
  }
}

function checkConversationReceipt(write: Write, result: unknown) {
  if (write.method === "POST" && /^\/api\/v1\/bots\/[^/]+\/primary-chat$/.test(write.path)) {
    const chat = result as DirectChat | undefined;
    const host = (write.body as { team_host_id?: string } | undefined)?.team_host_id;
    if (!validId(chat?.id) || chat.branch || !chat.bot_id || chat.team_host_id !== host ||
        write.path !== api + "/bots/" + encodeURIComponent(chat.bot_id) + "/primary-chat") {
      throw new ApiError(0, { code: "unavailable", message: "主会话回执与原请求不符，请在「收件箱」核对。" });
    }
  }
  if (write.method === "PUT" && write.path === api + "/conversations/pin") {
    const target = write.body as Record<string, unknown>;
    const pin = result as Record<string, unknown> | undefined;
    if (!pin || !target || typeof pin.pinned !== "boolean" ||
        ["channel_id", "project_id", "direct_chat_id", "pinned"].some(key => pin[key] !== target[key])) {
      throw new ApiError(0, { code: "unavailable", message: "置顶回执与原请求不符，请在「收件箱」核对。" });
    }
  }
}

function checkBotReceipt(write: Write, result: unknown) {
  if (write.method === "PUT" && /^\/api\/v1\/bots\/[^/]+\/check-ins\/dismiss$/.test(write.path) &&
      !sameCheckin(write.body as CheckinKey, result)) {
    throw new ApiError(0, { code: "unavailable", message: "跟进回执与原请求不符，请在「收件箱」核对。" });
  }
  if (write.method === "PUT" && /^\/api\/v1\/bots\/[^/]+\/primary$/.test(write.path)) {
    const bot = result as Bot | undefined;
    if (!bot?.id || !bot.workspace_id || bot.primary !== true || write.path !== api + "/bots/" + encodeURIComponent(bot.id) + "/primary") {
      throw new ApiError(0, { code: "unavailable", message: "主 Bot 回执与原请求不符，请在「收件箱」核对。" });
    }
  }
  if ((write.method === "POST" && write.path === api + "/bots") ||
      (write.method === "PUT" && /^\/api\/v1\/bots\/[^/]+$/.test(write.path))) {
    const input = write.body as Partial<BotCreation> | undefined;
    const bot = result as Bot | undefined;
    if (!bot?.id || !bot.workspace_id || !bot.name || !bot.role || !bot.provider_id || !bot.avatar?.shape || !bot.avatar.tint || !input ||
        (write.method === "PUT" ? write.path !== api + "/bots/" + encodeURIComponent(bot.id) :
          bot.template_profile_id !== input.template_profile_id) ||
        (input.greeting_locale && !validId(bot.primary_chat_id)) ||
        (input.name && bot.name !== input.name) || (input.role && bot.role !== input.role) ||
        (input.public_role !== undefined && (bot.public_role ?? "") !== input.public_role) ||
        (input.provider_id && bot.provider_id !== input.provider_id) ||
        (input.model !== undefined && (bot.model ?? "") !== input.model) ||
        (input.thinking_level !== undefined && (bot.thinking_level ?? "") !== input.thinking_level) ||
        (input.avatar && (bot.avatar.shape !== input.avatar.shape || bot.avatar.tint !== input.avatar.tint)) ||
        (input.skills && JSON.stringify(bot.skills ?? []) !== JSON.stringify(input.skills))) {
      throw new ApiError(0, { code: "unavailable", message: "Bot 回执与原请求不符，请核对工作区的 Bot 资料。" });
    }
  }
  if ((write.method !== "POST" && write.method !== "PATCH") ||
      !/^\/api\/v1\/projects\/[^/]+\/channels\/[^/]+\/members(?:\/[^/]+)?$/.test(write.path)) return;
  const input = write.body as BotMemberInput | undefined;
  if (!input?.bot_id) return;
  const member = result as Member | undefined;
  const expected = input.bot_overrides;
  const actual = member?.bot_overrides;
  if (!member?.id || member.status !== "active" || member.bot_id !== input.bot_id || !actual ||
      channelPath(member) + "/members" + (write.method === "PATCH" ? "/" + encodeURIComponent(member.id) : "") !== write.path ||
      (actual.role ?? "") !== (expected?.role ?? "") || actual.model?.provider_id !== expected?.model?.provider_id ||
      (actual.model?.model ?? "") !== (expected?.model?.model ?? "") ||
      (actual.model?.thinking_level ?? "") !== (expected?.model?.thinking_level ?? "")) {
    throw new ApiError(0, { code: "unavailable", message: "频道配置回执与原请求不符，请核对频道和 Bot。" });
  }
}

function checkDeleteReceipt(write: Write, result: unknown) {
  if (write.method === "DELETE" && /^\/api\/v1\/agent-profiles\/[^/]+$/.test(write.path)) {
    const profile = result as AgentProfile | undefined;
    if (!profile?.id || api + "/agent-profiles/" + encodeURIComponent(profile.id) !== write.path ||
        typeof profile.archived_at !== "string" || !(new Date(profile.archived_at).getUTCFullYear() > 1)) {
      throw new ApiError(0, { code: "unavailable", message: "归档结果未知。请在「收件箱」核对模板。" });
    }
    return;
  }
  if (write.method === "DELETE" && /^\/api\/v1\/projects\/[^/]+\/channels\/[^/]+\/members\/[^/]+$/.test(write.path)) {
    const member = result as Member | undefined;
    if (!member?.id || member.status !== "left" || channelPath(member) + "/members/" + encodeURIComponent(member.id) !== write.path) {
      throw new ApiError(0, { code: "unavailable", message: "移出结果未知。请在「收件箱」核对频道和成员。" });
    }
    return;
  }
  if (write.method !== "DELETE" || !/^\/api\/v1\/projects\/[^/]+(?:\/channels\/[^/]+)?$/.test(write.path)) return;
  const receipt = result as ScopeDeleteReceipt | undefined;
  const scope = receipt?.scope;
  if (!receipt?.audit_id || !scope?.project_id || (scope.channel_id ? channelPath(scope) : projectPath(scope.project_id)) !== write.path) {
    throw new ApiError(0, { code: "unavailable", message: "删除结果未知。请在「收件箱」核对原请求。" });
  }
}

function checkCollaborationReceipt(write: Write, result: unknown) {
  if (write.method !== "POST" || !/^\/api\/v1\/projects\/[^/]+\/channels\/[^/]+\/tasks\/[^/]+\/(delegations|handbacks)$/.test(write.path)) return;
  const item = result as WorkDelegation | WorkReport | undefined;
  const delegate = write.path.endsWith("/delegations");
  const body = write.body as DelegationInput & HandbackInput;
  const endpoint = delegate ? "/delegations" : "/handbacks";
  const matches = item?.task_id && channelPath(item) + "/tasks/" + encodeURIComponent(item.task_id) + endpoint === write.path;
  if (matches && delegate && "status" in item && item.status === "budget_exhausted" && !item.id) {
    dismissWrite(write.key);
    throw new ApiError(201, { code: "conflict", message: t("委派未登记。{0}", item.notice || t("本次讨论预算已用尽。")) });
  }
  if (!matches || !item.id || !item.author_turn_id || !item.assignment_id || !body ||
      (delegate ? !("delegate_member_id" in item) || !body.delegate_member_id || item.delegate_member_id !== body.delegate_member_id ||
        !body.question || item.question !== body.question :
        !("report" in item) || !body.report || item.kind !== "handback" || !item.coordinator_member_id || item.report !== body.report)) {
    throw new ApiError(0, { code: "unavailable", message: "协作回执与原请求不符，请核对任务与登记记录。" });
  }
}

function checkMessageReceipt(write: Write, result: unknown) {
  if (write.method !== "POST" || !/^\/api\/v1\/projects\/[^/]+\/channels\/[^/]+\/messages$/.test(write.path)) return;
  const message = (result as MessageResult | undefined)?.message;
  const body = write.body as MessageInput | undefined;
  if (!message?.id || !message.sender_id || !Number.isSafeInteger(message.sequence) || message.sequence < 1 ||
      channelPath(message) + "/messages" !== write.path || message.subarea_id !== body?.subarea_id ||
      isClient && (message.sender_id !== "user" || message.direct_chat_id || message.reply_to_message_id !== body?.reply_to_message_id) ||
      body?.team_host_id && ((result as { team_host_id?: string }).team_host_id !== body.team_host_id ||
        body.recipient_member_ids && JSON.stringify(message.recipient_member_ids) !== JSON.stringify(body.recipient_member_ids)) ||
      typeof message.content !== "string" || typeof body?.content !== "string" || message.content.trim() !== body.content.trim()) {
    throw new ApiError(0, { code: "unavailable", message: "消息回执与原请求不符，请核对发送位置和原文。" });
  }
}

function checkDeadLetterReceipt(write: Write, result: unknown) {
  if (write.method !== "POST" || !write.path.endsWith("/dead-letters/actions")) return;
  const body = write.body as DeadLetterInput;
  const items = (result as DeadLetterResult | undefined)?.items;
  const expected = new Set(body.items.map(item => item.id));
  const outcome = body.action === "replay" ? "replayed" : "archived";
  if (!Array.isArray(items) || !items.length || items.length !== expected.size ||
    items.some(item => !expected.delete(item?.id) || ![outcome, "unchanged", "skipped"].includes(item.status) ||
      typeof item.detail !== "string" || !item.detail.trim())) {
    throw new ApiError(0, { code: "unavailable", message: "死信处理回执与原请求不符，请在「收件箱」核对原请求。" });
  }
}

function checkWorkInputReceipt(write: Write, result: unknown) {
  if (write.method !== "POST" || !/^\/api\/v1\/projects\/[^/]+\/channels\/[^/]+\/tasks\/[^/]+\/work-inputs$/.test(write.path)) return;
  const input = result as TaskWorkInput | undefined;
  const body = write.body as WorkInput | undefined;
  if (!input?.id || !input.source_message_id || !input.task_id || !Number.isSafeInteger(input.task_revision) ||
      channelPath(input) + "/tasks/" + encodeURIComponent(input.task_id) + "/work-inputs" !== write.path ||
      !body?.content || input.content !== body.content || (input.constraint ?? "") !== (body.constraint ?? "")) {
    throw new ApiError(0, { code: "unavailable", message: "工作输入回执与原请求不符，请核对任务和补充原文。" });
  }
}

function checkTaskStopReceipt(write: Write, result: unknown) {
  if (write.method !== "POST" || !/^\/api\/v1\/projects\/[^/]+\/channels\/[^/]+\/tasks\/[^/]+\/cancel$/.test(write.path)) return;
  const task = result as Task | undefined;
  const reason = (write.body as { reason?: string } | undefined)?.reason;
  if (!task?.id || channelPath(task) + "/tasks/" + encodeURIComponent(task.id) + "/cancel" !== write.path ||
      task.status !== "stopped" || (task.cancel_reason ?? "") !== (reason ?? "")) {
    throw new ApiError(0, { code: "unavailable", message: "停止回执与原请求不符，任务结果待确认。" });
  }
}

export function sameDependencies(a: string[] = [], b: string[] = []) {
  return Array.isArray(a) && Array.isArray(b) && a.length === b.length && new Set(a).size === a.length &&
    a.every(id => b.includes(id));
}

function checkTaskDependencyReceipt(write: Write, result: unknown) {
  const action = write.path.match(/^\/api\/v1\/projects\/[^/]+\/channels\/[^/]+\/tasks\/[^/]+\/(dependencies|restore)$/)?.[1];
  if (!action || write.method !== (action === "restore" ? "POST" : "PUT")) return;
  const task = result as Task | undefined;
  if (!task?.id || channelPath(task) + "/tasks/" + encodeURIComponent(task.id) + "/" + action !== write.path ||
      (action === "restore" ? !task.status || task.status === "failed" || task.status === "stopped" :
        !sameDependencies(task.depends_on, (write.body as TaskInput)?.depends_on))) {
    throw new ApiError(0, { code: "unavailable", message: "任务回执与原请求不符，请在「收件箱」核对。" });
  }
}

function checkSkillReceipt(write: Write, result: unknown) {
  if (write.method === "PUT" && /^\/api\/v1\/skills\/[^/]+\/access$/.test(write.path)) {
    const body = write.body as SkillAccessInput | undefined;
    const skill = result as SkillSnapshot | undefined;
    const access = skill?.access;
    if (!body || !skill?.id || skill.project_id || skill.channel_id || !access || access.version !== body.version + 1 ||
        api + "/skills/" + encodeURIComponent(skill.id) + "/access" !== write.path ||
        !!access.removed !== (body.action === "remove") ||
        (body.action === "limit" && JSON.stringify(access.bot_ids) !== JSON.stringify(body.bot_ids)) ||
        (body.action === "all" && access.bot_ids?.length) ||
        (body.action === "enable" && access.disabled) || (body.action === "disable" && !access.disabled)) {
      throw new ApiError(0, { code: "unavailable", message: "技能范围回执不符，请在收件箱核对。" });
    }
    return;
  }
  if (write.method === "PUT" && /^\/api\/v1\/skills\/[^/]+\/local-watch$/.test(write.path)) {
    const body = write.body as SkillLocalWatchInput | undefined;
    const skill = result as SkillSnapshot;
    if (!body || !matchesImport(skill, body.project_id, "local") || !!skill.local_watch !== body.enabled ||
        (write.skillChecksum && write.skillChecksum !== skill.content_sha256) ||
        api + "/skills/" + encodeURIComponent(skill.id) + "/local-watch" !== write.path) {
      throw new ApiError(0, { code: "unavailable", message: "监听回执与技能或设置不符，请在「收件箱」核对。" });
    }
    return;
  }
  if (write.method !== "POST") return;
  if (write.path === api + "/skill-drafts") {
    const job = result as SkillDraftJob;
    if (!validId(job?.chat_id) || !validId(job.turn_id) || job.bot_id !== (write.body as SkillDraftRequest)?.bot_id) {
      throw new ApiError(0, { code: "unavailable", message: "技能草稿回执不符，请在收件箱核对。" });
    }
    return;
  }
  if (write.path === api + "/skill-imports") {
    if (!matchesSkillImport(write.body as SkillImportInput, result as SkillImportResult)) {
      throw new ApiError(0, { code: "unavailable", message: "导入的技能与预览不符，请在「收件箱」核对。" });
    }
    return;
  }
  if (/^\/api\/v1\/skills\/[^/]+\/rollback$/.test(write.path)) {
    const body = write.body as SkillRollbackInput;
    const skill = result as SkillSnapshot;
    if (!body?.current_id || !matchesImport(skill, body.project_id) || skill.commit !== write.skillCommit ||
        api + "/skills/" + encodeURIComponent(skill.id) + "/rollback" !== write.path) {
      throw new ApiError(0, { code: "unavailable", message: "技能回滚与目标版本不符，请在「收件箱」核对。" });
    }
    return;
  }
  if (write.path !== api + "/skills") return;
  const body = write.body as SkillInput | undefined;
  const snapshot = result as SkillSnapshot | undefined;
  const global = !!body?.promote_from || !body?.project_id;
  if (!body || !snapshot?.id || !snapshot.content_sha256 || !snapshot.source_uri || !snapshot.name ||
      (write.skillChecksum && snapshot.content_sha256 !== write.skillChecksum) ||
      (body.name && snapshot.name !== body.name) || snapshot.id === body.promote_from ||
      snapshot.source !== (global ? "user" : "project_draft") ||
      (snapshot.project_id ?? "") !== (global ? "" : body.project_id) ||
      (snapshot.channel_id ?? "") !== (global ? "" : body.channel_id ?? "")) {
    throw new ApiError(0, { code: "unavailable", message: "技能快照与原请求不符，请在「收件箱」核对。" });
  }
}

function checkExperience(write: Write, result: unknown) {
  if (write.method !== "POST" || !/^\/api\/v1\/projects\/[^/]+\/project-experiences$/.test(write.path)) return;
  const input = write.body as ExperienceInput | undefined;
  const record = result as ProjectExperience | undefined;
  if (!input?.channel_id || !input.original_message_id || !record?.id || !record.project_id ||
    projectPath(record.project_id) + "/project-experiences" !== write.path || record.channel_id !== input.channel_id ||
    record.original_message_id !== input.original_message_id || (record.confirmation_message_id ?? "") !== (input.confirmation_message_id ?? "") ||
    !input.problem || record.problem !== input.problem || !input.decision || record.decision !== input.decision ||
    !input.component || record.component !== input.component || !input.applicable_version || record.applicable_version !== input.applicable_version ||
    (record.conditions ?? "") !== (input.conditions ?? "") || (record.task_id ?? "") !== (input.task_id ?? "") ||
    (record.report_id ?? "") !== (input.report_id ?? "")) {
    throw new ApiError(0, { code: "unavailable", message: "回执与原消息不符或经验内容有变化，请在「收件箱」核对原请求。" });
  }
}

function checkRetirement(write: Write, result: unknown) {
  if (write.method !== "POST" || !/^\/api\/v1\/projects\/[^/]+\/project-experiences\/[^/]+\/retire$/.test(write.path)) return;
  const input = write.body as RetireExperienceInput | undefined;
  const experience = result as ProjectExperience | undefined;
  const receipt = experience?.retirement;
  if (!input?.retirement_message_id || !experience?.id || !experience.project_id || !experience.channel_id ||
    projectPath(experience.project_id) + "/project-experiences/" + encodeURIComponent(experience.id) + "/retire" !== write.path ||
    (write.experienceChannel && write.experienceChannel !== experience.channel_id) ||
    !experience.retired_at || !Number.isFinite(Date.parse(experience.retired_at)) ||
    !receipt || receipt.retirement_message_id !== input.retirement_message_id ||
    (receipt.replacement_version ?? "") !== (input.replacement_version ?? "") ||
    (receipt.task_id ?? "") !== (input.task_id ?? "") || (receipt.report_id ?? "") !== (input.report_id ?? "")) {
    throw new ApiError(0, { code: "unavailable", message: "停用回执与原经验或决定不符，请在「收件箱」核对原请求。" });
  }
}

function checkExperienceDelivery(write: Write, result: unknown) {
  if (write.method !== "POST" || !/^\/api\/v1\/projects\/[^/]+\/project-experiences\/[^/]+\/share$/.test(write.path)) return;
  const body = write.body as ShareExperienceInput | undefined;
  const receipt = result as MessageResult | undefined;
  const message = receipt?.message;
  const delivery = receipt?.deliveries?.length === 1 ? receipt.deliveries[0] : undefined;
  if (!body?.recipient_member_id || !message?.id || !message.channel_id || !message.project_id ||
      !write.path.startsWith(projectPath(message.project_id) + "/project-experiences/") ||
      (body.channel_id && body.channel_id !== message.channel_id) || message.subarea_id ||
      message.sender_id !== "user" || message.source_kind !== "local_user_policy" || !message.content ||
      !delivery?.id || delivery.state !== "queued" || delivery.message_id !== message.id ||
      delivery.project_id !== message.project_id || delivery.channel_id !== message.channel_id ||
      delivery.recipient_member_id !== body.recipient_member_id) {
    throw new ApiError(0, { code: "unavailable", message: "没有匹配的经验投递回执，请在「收件箱」核对原请求。" });
  }
}

function checkCompactionReceipt(write: Write, result: unknown) {
  if (write.method !== "POST" || !/^\/api\/v1\/projects\/[^/]+\/channels\/[^/]+\/sessions\/[^/]+\/(compact|recover-compaction)$/.test(write.path)) return;
  const session = result as Session | undefined;
  const recover = write.path.endsWith("/recover-compaction");
  const states = recover ? ["replaced"] : ["requested", "completed", "failed", "replaced"];
  if (!session?.id || !session.project_id || !session.channel_id || !session.member_id ||
      !states.includes(session.compaction_state) ||
      channelPath(session) + "/sessions/" + encodeURIComponent(session.id) + (recover ? "/recover-compaction" : "/compact") !== write.path) {
    throw new ApiError(0, { code: "unavailable", message: "未取得当前会话的有效回执。请在「收件箱」核对原请求。" });
  }
}

function checkTaskCreationReceipt(write: Write, result: unknown) {
  const target = write.path.match(/^\/api\/v1\/projects\/[^/]+\/channels\/[^/]+\/(subareas|tasks)$/)?.[1];
  if (write.method !== "POST" || !target) return;
  const task = result as Task | undefined;
  const body = write.body as SubareaInput | undefined;
  const ids = body?.repository_ids;
  const received = task?.repository_ids;
  const sameRepositories = ids === undefined ? received === undefined :
    Array.isArray(ids) && ids.length > 0 && new Set(ids).size === ids.length && Array.isArray(received) &&
    ids.length === received.length && ids.every((id, index) => !!id && id === received[index]);
  if (!task?.id || !body?.title || channelPath(task) + "/" + target !== write.path || task.title !== body.title || !sameRepositories ||
      task.initial_budget_usd !== body.initial_budget_usd || !sameDependencies(task.depends_on, body.depends_on) ||
      (body.assignee_member_id && task.assignee_member_id !== body.assignee_member_id)) {
    throw new ApiError(0, { code: "unavailable", message: "创建回执与原请求不符，请核对频道、任务目标、仓库和消费上限。" });
  }
}

const terminalWrite = /^\/api\/v1\/projects\/[\w-]+\/channels\/[\w-]+\/terminal-runs(?:\/([\w-]+)\/(cancel|reconcile))?$/;
const localReceiptPath = /^\/api\/v1\/(projects|projects\/[\w-]+\/(channels\/[\w-]+\/(messages|tasks|subareas)|attempts\/[\w-]+\/apply-worktree)|direct-chats\/[\w-]+\/(messages|read)|me\/decisions\/[\w-]+\/answer|providers\/[\w-]+\/configuration)$/;
const directReadPath = /^\/api\/v1\/direct-chats\/[\w-]+\/read$/;

export function isLocalDirectRead({ method, path }: Pick<Write, "method" | "path">) {
  return !isClient && method === "POST" && directReadPath.test(path);
}

export function canCheckLocalWrite({ method, path }: Pick<Write, "method" | "path">) {
  return !isClient && method === "POST" && localReceiptPath.test(path);
}

function writeSnapshot({ path, method, key, body, ...metadata }: Write) {
  return JSON.stringify([path, method, key, body, metadata]);
}

function matchesStoredWrite(write: Write) {
  const matching = pendingWrites().filter(item => item.key === write.key);
  return matching.length === 1 && writeSnapshot(matching[0]) === writeSnapshot(write);
}

export function isCurrentWrite(write: Write) {
  return !inFlight.has(write.key) && matchesStoredWrite(write);
}

export async function restoreDirectReadReceipts(signal: AbortSignal) {
  const reads = unconfirmedWrites().filter(isLocalDirectRead);
  await Promise.resolve();
  for (const write of reads) {
    if (signal.aborted) return;
    await checkRemoteWrite(write, signal).catch(() => undefined);
  }
}

export function isTerminalWrite({ method, path }: Write) {
  return method === "POST" && terminalWrite.test(path);
}

function checkWorkspaceReceipt(write: Write, value: unknown, previous: boolean) {
  const { path, body, method } = write;
  if (method === "POST" && /^\/api\/v1\/me\/decisions\/[^/]+\/answer$/.test(path) &&
      (isClient || previous || (body as AnswerInput)?.direct_source)) {
    const answer = body as AnswerInput;
    const expected = write.channelOrigin ? { ...answer, chat_source: write.channelOrigin } : answer;
    if (!confirmedAnswer(path, expected, value) || write.answerOrigin && !sameDirectOrigin(value, write.answerOrigin) ||
        isClient && (!value.answer_id || !value.answer_message_id ||
          answer.option_index !== undefined && answer.option_index !== value.answer_option_index ||
          answer.permission && value.question?.options?.[value.answer_option_index ?? -1]?.effect !== answer.permission)) {
      throw new ApiError(0, { code: "unavailable", message: "服务尚未确认作答，请到收件箱核对回执。" });
    }
  }
  if (path.startsWith(directChatsPath) && !confirmedDirectWrite(write, value)) {
    throw new ApiError(0, { code: "unavailable", message: "私聊回执与原请求不符，请在「收件箱」核对。" });
  }
  if (isClient && path === api + "/me/inbox/read") {
    const channels = (body as { channels?: unknown[] })?.channels;
    if (!Array.isArray(channels) || !channels.length || value !== channels.length) {
      throw new ApiError(0, { code: "unavailable", message: "已读回执与原请求不符，请在「收件箱」核对。" });
    }
  }
  if (isClient && /\/tasks\/[^/]+\/(pause|resume)$/.test(path)) {
    const task = value as Task | undefined;
    const paused = path.endsWith("/pause");
    if (!task?.id || !task.status || channelPath(task) + "/tasks/" + encodeURIComponent(task.id) + (paused ? "/pause" : "/resume") !== path ||
        (paused ? task.pause_state !== "requested" && task.pause_state !== "paused" : !!task.pause_state)) {
      throw new ApiError(0, { code: "unavailable", message: "任务状态回执与原请求不符，请在「收件箱」核对。" });
    }
  }
  const terminal = method === "POST" && terminalWrite.exec(path);
  if (terminal) {
    const run = value as TerminalRun | undefined;
    const input = body as { provider_id?: string };
    const action = terminal[2];
    const valid = run && validId(run.id) && validId(run.provider_id) &&
      path === channelPath(run) + "/terminal-runs" + (action ? "/" + run.id + "/" + action : "") &&
      (action === "cancel" ? run.state === "cancel_requested" : action === "reconcile" ?
        run.state === "failed" || run.state === "exited" : run.provider_id === input?.provider_id && run.state === "starting");
    if (!valid) throw new ApiError(0, { code: "unavailable", message: "终端回执与原操作不符，请回到原终端查看当前状态。" });
  }
  if (isClient && method === "POST" && teamGroupCommand(path) && !confirmedTeamGroup(write, value)) {
    throw new ApiError(0, { code: "unavailable", message: "群聊回执与原请求不符，请核对主机、群聊和成员。" });
  }
  if (method === "POST" && path === api + "/projects") {
    const input = body as ProjectInput;
    const created = value as Project;
    if (!validId(created?.id) || !input?.name?.trim() || created.name !== input.name.trim() ||
        input.create_default_channel && !validId(created.default_channel_id)) {
      throw new ApiError(0, { code: "unavailable", message: "创建结果与原项目不符，请在收件箱核对。" });
    }
  }
  checkConversationReceipt(write, value);
  checkMessageReceipt(write, value);
  checkTaskCreationReceipt(write, value);
  checkTaskStopReceipt(write, value);
  checkAttemptReceipt(write, value);
}

export function unconfirmedWrites(writes = pendingWrites()) {
  return writes.filter(write => !inFlight.has(write.key));
}

function remoteCommand({ method, path }: Write) {
  if (method === "PUT") return path === api + "/conversations/pin";
  if (method === "POST" && terminalWrite.test(path)) return !path.endsWith("/reconcile");
  return method === "POST" && (teamGroupCommand(path) || path === branchesPath || path === api + "/me/inbox/read" ||
    /^\/api\/v1\/(bots\/[\w-]+\/primary-chat|me\/decisions\/[\w-]+\/answer|direct-chats\/[\w-]+\/(messages|read))$/.test(path) ||
    /^\/api\/v1\/projects\/[\w-]+\/channels\/[\w-]+\/(messages|tasks|tasks\/[\w-]+\/(attempts|pause|resume|cancel))$/.test(path));
}

export async function checkRemoteWrite(write: Write, signal: AbortSignal, teamHostID?: string) {
  const { body, key } = write;
  const path = write.path.split("?", 1)[0];
  const original = { ...write, path };
  const localRead = isLocalDirectRead(write);
  const supported = isClient ? remoteCommand(original) : isTerminalWrite(write) || canCheckLocalWrite(write);
  if (!key || /[ ,\p{Cc}]/u.test(key) || new TextEncoder().encode(key).length > 128) return;
  if (signal.aborted || !supported || !body || typeof body !== "object" ||
      path.startsWith(directChatsPath) && !validDirectWrite(original)) return;
  if (!teamWriteMatchesHost(original, teamHostID)) return;
  if ((path === branchesPath || path.endsWith("/primary-chat")) &&
      (body as { team_host_id?: string }).team_host_id !== teamHostID) return;
  if (!isCurrentWrite(write)) return;
  const snapshot = writeSnapshot(write);
  const value = await fetchJSON(path + "/receipt" + write.path.slice(path.length), { method: "POST", key, body, signal });
  checkWorkspaceReceipt(original, value, true);
  if (!isClient) {
    if (path.endsWith("/messages")) {
      const message = (value as MessageResult).message;
      if (message.sender_id !== "user" || message.reply_to_message_id !== (body as MessageInput).reply_to_message_id) {
        throw new ApiError(0, { code: "unavailable", message: "消息回执与原请求不符，请核对发送位置和原文。" });
      }
    }
    checkApplyReceipt(write, value);
    checkConfigurationReceipt(write, value);
  }
  if (localRead && ((value as DirectChat).through_message_id !== (body as DirectChat).through_message_id ||
      Object.keys(value as DirectChat).length !== 2)) {
    throw new ApiError(0, { code: "unavailable", message: "私聊回执与原请求不符，请在「收件箱」核对。" });
  }
  if (signal.aborted || snapshot !== writeSnapshot(write) || !isCurrentWrite(write)) return;
  await dismissWrite(key);
  recordDiagnostic("write.confirmed");
  return value;
}

export const request: ApiRequest = async <T>(path: string, options: RequestOptions = {}): Promise<T> => {
  const { method = "GET", body, key, signal } = options;
  if (method === "GET") return fetchJSON<T>(path, options);
  if (isReadOnlyPost(path, method)) {
    if (isRelayReceipt(path) && !key) {
      throw new ApiError(400, { code: "invalid", message: "私聊请求的范围或内容无效，请核对原请求。" });
    }
    const needsKey = path === api + "/skill-imports/preview" || path === schedulesPath + "/preview";
    return fetchJSON<T>(path, needsKey ? { ...options, key: key || crypto.randomUUID() } : options);
  }
  if (isPrivateWrite(path, method)) return fetchJSON<T>(path, { ...options, key: key || crypto.randomUUID() });
  const publication = method === "POST" && path.endsWith("/worktree/publication");
  if (publication && (body as { action?: string })?.action !== "refresh" && pendingWrites().some(item => item.path === path)) {
    throw new ApiError(409, { code: "conflict", message: "已有发布操作待核对，请先刷新 GitHub 状态。" });
  }
  const previous = key ? pendingWrites().find(item => item.key === key)
    : publication ? undefined : pendingWrites().find(item => item.path === path && item.method === method && JSON.stringify(item.body) === JSON.stringify(body));
  if (previous && (previous.path !== path || previous.method !== method || JSON.stringify(previous.body) !== JSON.stringify(body) ||
      path === branchesPath && previous.branchProject !== options.branchProject ||
      previous.answerOrigin && options.answerOrigin && !sameDirectOrigin(previous.answerOrigin, options.answerOrigin) ||
      JSON.stringify(previous.inspectionTarget) !== JSON.stringify(options.inspectionTarget) ||
      previous.experienceChannel && options.experienceChannel && previous.experienceChannel !== options.experienceChannel ||
      previous.worktreeBranch && options.worktreeBranch && previous.worktreeBranch !== options.worktreeBranch ||
      previous.worktreeOwner && options.worktreeOwner && JSON.stringify(previous.worktreeOwner) !== JSON.stringify(options.worktreeOwner) ||
      previous.accountProvider && options.accountProvider && previous.accountProvider !== options.accountProvider ||
      previous.skillCommit && options.skillCommit && previous.skillCommit !== options.skillCommit ||
      previous.skillChecksum && options.skillChecksum && previous.skillChecksum !== options.skillChecksum)) {
    return Promise.reject(new ApiError(409, { code: "conflict", message: "请求与原写入不一致，请重试原请求。" }));
  }
  const write: Write = previous ?? { path, method, key: key || crypto.randomUUID(), body: isClient ? structuredClone(body) : body };
  if (options.inspectionTarget) write.inspectionTarget = options.inspectionTarget;
  if (options.worktreeOwner) write.worktreeOwner = options.worktreeOwner;
  const sync = method === "POST" && path.endsWith("/worktree/sync");
  if (sync && (!validSyncRequest(write.worktreeOwner, body, path) || pendingWrites().some(item => item.path === path && item.key !== write.key))) {
    throw new ApiError(409, { code: "conflict", message: "同步请求与原工作树不符，请先核对原请求。" });
  }
  if (sync && !previous && options.syncRepositoryName) write.syncRepositoryName = options.syncRepositoryName;
  if (path === branchesPath && !previous) write.branchProject = options.branchProject;
  const direct = path.startsWith(directChatsPath);
  const answer = method === "POST" && /^\/api\/v1\/me\/decisions\/[^/]+\/answer$/.test(path) ? write.body as AnswerInput : undefined;
  if (answer?.direct_source !== undefined && !validDirectAnswer(answer)) {
    throw new ApiError(400, { code: "invalid", message: "私聊答复的范围或内容无效，请核对原请求。" });
  }
  if (answer?.direct_source && options.answerOrigin && !previous) {
    const { project_id, bot_id, author_turn_id } = options.answerOrigin;
    write.answerOrigin = { project_id, bot_id, author_turn_id };
  }
  if (isClient && answer && !answer.direct_source && options.channelOrigin && !previous) {
    const { project_id, channel_id, subarea_id, message_id } = options.channelOrigin;
    write.channelOrigin = { project_id, channel_id, subarea_id, message_id };
  }
  if (direct && !validDirectWrite(write)) throw new ApiError(400, { code: "invalid", message: "私聊请求的范围或内容无效，请核对原请求。" });
  if (options.accountProvider && path.startsWith(api + "/me/accounts/")) write.accountProvider = options.accountProvider;
  if (options.skillChecksum && (path === api + "/skills" || path.endsWith("/local-watch"))) write.skillChecksum = options.skillChecksum;
  if (options.skillCommit && path.endsWith("/rollback")) write.skillCommit = options.skillCommit;
  if (options.experienceChannel && path.endsWith("/retire")) write.experienceChannel = options.experienceChannel;
  if (method === "POST" && path.endsWith("/apply-worktree")) {
    if (options.worktreeBranch) write.worktreeBranch = options.worktreeBranch;
    if (!(body as WorktreeApplyInput | undefined)?.new_branch && !write.worktreeBranch?.trim()) {
      throw new ApiError(409, { code: "conflict", message: "缺少原目标分支，请在任务工作树中重新读取变更并核对原合回。" });
    }
  }
  const active = inFlight.get(write.key);
  if (active) return active as Promise<T>;
  const pendingRead = isLocalDirectRead(write) && pendingWrites().some(item => item.path === path && item.method === method &&
    (item.body as DirectChat)?.through_message_id === (body as DirectChat).through_message_id);
  if (pendingRead || previous && (isClient || isTerminalWrite(write))) {
    throw new ApiError(409, { code: "conflict", message: "结果待确认，请先核对原操作。" });
  }
  const saved = updateJournal(write.key, write);
  const send = () => fetchJSON<T>(path, { ...write, signal, terminal: options.terminal });
  const result = (saved ? saved.then(send) : send()).then(async value => {
    checkWorkspaceReceipt(write, value, !!previous);
    checkQuickChannelReceipt(write, value);
    checkSelectionReceipt(write, value);
    checkReprobeReceipt(write, value);
    if (!matchesSettingsReceipt(write, value)) {
      throw new ApiError(0, { code: "unavailable", message: "保存结果与原设置不符，请在收件箱核对。" });
    }
    checkConfigurationReceipt(write, value);
    checkBotReceipt(write, value);
    if (!confirmedScheduleAction(write, value)) {
      throw new ApiError(0, { code: "unavailable", message: "回执与定时工作不符，请在「收件箱」核对。" });
    }
    checkDeleteReceipt(write, value);
    checkApplyReceipt(write, value);
    checkCollaborationReceipt(write, value);
    checkDeadLetterReceipt(write, value);
    if (!confirmedSuggestionWrite(write, value)) {
      throw new ApiError(0, { code: "unavailable", message: "主动建议回执与原请求不符，请在「收件箱」核对。" });
    }
    checkWorkInputReceipt(write, value);
    if (write.method === "POST" && /^\/api\/v1\/projects\/[^/]+\/channels\/[^/]+\/tasks\/[^/]+\/executor-switch$/.test(path) &&
        !matchesExecutorSwitch(write.body as ExecutorSwitchInput, value as ExecutorSwitchReceipt)) {
      throw new ApiError(0, { code: "unavailable", message: "切换回执与原请求不符。" });
    }
    checkTaskDependencyReceipt(write, value);
    checkCompactionReceipt(write, value);
    checkExperienceDelivery(write, value);
    checkExperience(write, value);
    checkRetirement(write, value);
    checkSkillReceipt(write, value);
    if (write.method === "POST" && /^\/api\/v1\/projects\/[^/]+\/attempts\/[^/]+\/reconcile$/.test(path)) {
      checkReconcileReceipt(path, write.body as ReconcileInput, value);
    }
    if (sync && write.worktreeOwner) await checkSyncReceipt(write.worktreeOwner, body, value, !!previous, signal);
    if (options.confirmReceipt && !options.confirmReceipt(value)) {
      throw new ApiError(0, { code: "unavailable", message: "回执与原请求不符，请核对写入结果。" });
    }
    if (previous && !matchesStoredWrite(write)) {
      throw new ApiError(0, { code: "unavailable", message: "原请求已变化，请在收件箱重新核对。" });
    }
    await dismissWrite(write.key);
    if (previous) recordDiagnostic("write.confirmed");
    return value;
  }, async error => {
    if (error instanceof ApiError && error.status >= 400 && error.status < 500) {
      recordDiagnostic("write.failed");
      if (previous && !matchesStoredWrite(write)) throw error;
      if (previous && error.status === 400 && path.endsWith("/subareas") && (body as SubareaInput)?.initial_budget_usd !== undefined) throw error;
      if (sync && write.worktreeOwner) {
        if (error.status === 404) {
          if (error.problem.code === "not_found" && error.problem.message === "该请求的原始结果已随项目或频道永久删除") {
            await dismissWrite(write.key);
          }
          throw error;
        }
        const history = await readSyncHistory(write.worktreeOwner, signal).catch(() => undefined);
        if (!history || history.some(item => item.copy === "pending" && item.worktree?.state === "active")) throw error;
      }
      if (!previous || !answer?.direct_source && path !== branchesPath) await dismissWrite(write.key);
    } else if (publication) throw new ApiError(0, { code: "unavailable", message: "操作结果未知，请在任务工作树中核对 GitHub 状态。" });
    throw error;
  }).finally(() => {
    inFlight.delete(write.key);
    if (pendingWrites().some(item => item.key === write.key)) {
      recordDiagnostic("write.pending");
      window.dispatchEvent(new Event("aw:writes"));
    }
  });
  inFlight.set(write.key, result);
  return result;
};
