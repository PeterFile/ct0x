import type { Write } from "./client";
import { sameModel, validModel } from "./executorSwitch";
import type {
  BotModel, BranchInput, BranchSource, BranchWorktree, BranchWorktreeInput, DirectChat, DirectChatInput,
  DirectReconciliation, Message, MessageInput, MessageResult,
} from "./types";

export const directChatsPath = "/api/v1/direct-chats";
export const branchesPath = directChatsPath + "/branches";
export const directPath = (id: string) => directChatsPath + "/" + encodeURIComponent(id);

export function validId(value: unknown): value is string {
  return typeof value === "string" && /^[a-zA-Z0-9_-]{1,160}$/.test(value);
}

export function validBranchSource(value: unknown): value is BranchSource {
  const source = value as BranchSource | undefined;
  if (typeof source?.message_id !== "string" || !/^[a-zA-Z0-9_:-]{1,160}$/.test(source.message_id)) return false;
  if (source.direct_chat_id !== undefined) return validId(source.direct_chat_id) && Object.keys(source).length === 2;
  return validId(source.project_id) && validId(source.channel_id) && (source.subarea_id === undefined || validId(source.subarea_id)) &&
    Object.keys(source).every(field => ["project_id", "channel_id", "subarea_id", "message_id"].includes(field));
}

function branchModel(model: BotModel) {
  return validModel(model) && Object.keys(model).every(field => ["provider_id", "model", "thinking_level"].includes(field));
}

function validPin(value: unknown): value is BranchWorktreeInput {
  return !!value && typeof value === "object" && "repository_id" in value && validId(value.repository_id) &&
    "base_commit" in value && typeof value.base_commit === "string" && /^(?:[a-f0-9]{40}|[a-f0-9]{64})$/.test(value.base_commit) &&
    "source_revision" in value && typeof value.source_revision === "string" && /^[a-f0-9]{64}$/.test(value.source_revision);
}

export function validRepositoryName(value: unknown): value is string {
  return typeof value === "string" && !!value.trim() && !/[/\\\p{Cc}]/u.test(value);
}

export function validBranchWorktree(value: unknown): value is BranchWorktree {
  return validPin(value) && "repository_name" in value && validRepositoryName(value.repository_name) && Object.keys(value).length === 4;
}

export function branchPin({ repository_id, base_commit, source_revision }: BranchWorktree): BranchWorktreeInput {
  return { repository_id, base_commit, source_revision };
}

export function validDirectWrite({ method, path, body, branchProject }: Pick<Write, "method" | "path" | "body" | "branchProject">) {
  if (method !== "POST" || !body || typeof body !== "object") return false;
  const only = (...fields: string[]) => Object.keys(body).every(key => fields.includes(key));
  if (path === directChatsPath) {
    const { bot_id, title, project_id } = body as DirectChatInput;
    return only("bot_id", "title", "project_id") && validId(bot_id) && typeof title === "string" &&
      (project_id === undefined || validId(project_id));
  }
  if (path === branchesPath) {
    const { bot_id, title, source, model, worktree, team_host_id } = body as BranchInput;
    return only("bot_id", "title", "source", "model", "worktree", "team_host_id") &&
      (team_host_id === undefined || validId(team_host_id)) && validId(bot_id) && validBranchSource(source) &&
      (branchProject === undefined || !!source.direct_chat_id && (branchProject === "" || validId(branchProject))) &&
      (worktree === undefined || !!(source.project_id || branchProject) && validPin(worktree) && Object.keys(worktree).length === 3) &&
      (title === undefined || typeof title === "string") && (model === undefined || branchModel(model));
  }
  const match = path.match(/^\/api\/v1\/direct-chats\/([a-zA-Z0-9_-]+)\/(messages|read|reconcile)$/);
  if (!match) return false;
  if (match[2] === "reconcile") return only("turn_id") && validId((body as DirectReconciliation).turn_id);
  if (match[2] === "read") return only("through_message_id") && validId((body as DirectChat).through_message_id);
  const { content, reply_to_message_id, attachment_ids, timezone } = body as MessageInput & { timezone?: string };
  return only("content", "reply_to_message_id", "attachment_ids", "timezone") &&
    (timezone === undefined || typeof timezone === "string" && /^[a-zA-Z0-9_/+-]{1,100}$/.test(timezone)) && typeof content === "string" && !!content.trim() &&
    (reply_to_message_id === undefined || validId(reply_to_message_id)) &&
    (attachment_ids === undefined || Array.isArray(attachment_ids) && attachment_ids.every(id =>
      validId(id) && content.includes(directPath(match[1]) + "/attachments/" + id + "/content")));
}

export function inDirectChat(message: Message, path: string) {
  return !!message.direct_chat_id && directPath(message.direct_chat_id) === path &&
    !message.channel_id && !message.subarea_id && !message.task_id && !message.recipient_member_ids?.length && !message.references?.length;
}

function confirmedBranch(chat: DirectChat, input: BranchInput, project?: string) {
  const branch = chat.branch;
  const source = branch?.source;
  return chat.team_host_id === input.team_host_id && !!branch && validBranchSource(source) && source.direct_chat_id === input.source.direct_chat_id &&
    source.project_id === input.source.project_id && source.channel_id === input.source.channel_id &&
    source.subarea_id === input.source.subarea_id && source.message_id === input.source.message_id &&
    chat.id !== source.direct_chat_id && chat.project_id === (source.project_id || project || undefined) &&
    chat.bot_id === input.bot_id && typeof chat.title === "string" && !!chat.title.trim() && (!input.title || chat.title === input.title) &&
    typeof branch.source_title === "string" && !!branch.source_title.trim() && Number.isSafeInteger(branch.message_count) && branch.message_count > 0 &&
    validId(branch.anchor_message_id) && branch.anchor_message_id !== source.message_id && branch.anchor_message_id === chat.last_message_id &&
    branch.anchor_message_id === chat.through_message_id && chat.unread === 0 && !chat.first_unread_message_id && !chat.read_only &&
    (input.worktree ? validBranchWorktree(branch.worktree) && branch.worktree.repository_id === input.worktree.repository_id &&
      branch.worktree.base_commit === input.worktree.base_commit && branch.worktree.source_revision === input.worktree.source_revision
      : branch.worktree === undefined) &&
    (input.model ? !!branch.model && branchModel(branch.model) && sameModel(input.model, branch.model) : branch.model === undefined);
}

export function confirmedDirectWrite({ path, body, branchProject }: Write, result: unknown) {
  if (path.endsWith("/reconcile")) {
    const receipt = result as DirectReconciliation | undefined;
    return receipt?.state === "failed" && receipt.turn_id === (body as DirectReconciliation).turn_id &&
      validId(receipt.direct_chat_id) && directPath(receipt.direct_chat_id) + "/reconcile" === path;
  }
  if (path.endsWith("/messages")) {
    const message = (result as MessageResult | undefined)?.message;
    const input = body as MessageInput;
    return !!message && !message.inherited_author && validId(message.id) && inDirectChat(message, path.slice(0, -"/messages".length)) &&
      message.source_kind === "local_user_chat" && message.sender_id === "user" && Number.isSafeInteger(message.sequence) && message.sequence > 0 &&
      message.reply_to_message_id === input.reply_to_message_id && typeof message.content === "string" && message.content.trim() === input.content.trim();
  }
  const chat = result as DirectChat | undefined;
  if (!chat || !validId(chat.id)) return false;
  if (path === branchesPath) return confirmedBranch(chat, body as BranchInput, branchProject);
  if (path.endsWith("/read")) return directPath(chat.id) + "/read" === path && validId(chat.through_message_id);
  const input = body as DirectChatInput;
  return !chat.branch && chat.bot_id === input.bot_id && chat.project_id === input.project_id && !!chat.title && (!input.title || chat.title === input.title);
}
