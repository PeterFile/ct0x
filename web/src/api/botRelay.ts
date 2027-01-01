import { ApiError, readStored, removeLocal, request, writeLocal } from "./client";
import { isClient } from "./clientState";
import { directPath, validId } from "./directChats";
import type { BotConversation } from "./types";

export type RelayTarget = { workspace: string; chat: string; message: string };
export type RelayPeer = Pick<BotConversation, "id" | "name" | "avatar" | "primary" | "team_host_id" | "public_role">;
export type RelayDecision = "confirm" | "dismiss";
export type RelayReceipt = { id: string; state: "running" | "stopping" | "dismissed" };
type PendingRelay = { key: string; action: RelayDecision; stored: string };
export type RelayStep = {
  recipient_id: string;
  recipient_name: string;
  public_role: string;
  content: string;
  input?: string;
  output?: string;
  state: "waiting" | "running" | "succeeded" | "failed" | "unknown";
};
export type Relay = {
  id: string;
  chat_id: string;
  state: "pending" | "running" | "stopping" | "succeeded" | "dismissed" | "failed" | "unknown";
  blocked?: boolean;
  reason?: string;
  steps?: RelayStep[];
  delivery_chat_id?: string;
};

function relayPath({ workspace, chat, message }: RelayTarget) {
  if (isClient || !validId(workspace) || !validId(chat) || !validId(message)) throw new Error();
  return directPath(chat) + "/relays/" + message;
}

function decisionSlot(target: RelayTarget) {
  return "aw:v1:relay:" + target.workspace + ":" + relayPath(target);
}

export function pendingRelay(target: RelayTarget): PendingRelay | "unavailable" | undefined {
  try {
    const stored = readStored(decisionSlot(target));
    if (stored === null) return;
    const record = JSON.parse(stored);
    if (!record || Object.keys(record).length !== 2 || typeof record.key !== "string" ||
        !/^[A-Za-z0-9_-]{1,128}$/.test(record.key) ||
        record.action !== "confirm" && record.action !== "dismiss") return "unavailable";
    return { key: record.key, action: record.action, stored };
  } catch {
    return "unavailable";
  }
}

export async function readRelay(target: RelayTarget, signal?: AbortSignal) {
  const data = await request<Relay>(relayPath(target), { signal });
  if (!data || data.id !== target.message || data.chat_id !== target.chat ||
      !["pending", "running", "stopping", "succeeded", "dismissed", "failed", "unknown"].includes(data.state) ||
      data.steps !== undefined && !Array.isArray(data.steps) ||
      data.blocked !== undefined && typeof data.blocked !== "boolean") throw new Error();
  return data;
}

export function relaySteps(data: Relay, bots: RelayPeer[], owner: string) {
  const steps = data.steps;
  if (data.blocked || !Array.isArray(steps) || !steps.length || steps.length > 4) return;
  const ids = new Set<string>([owner]);
  const files = new Set<string>();
  for (const [index, step] of steps.entries()) {
    if (!step || !validId(step.recipient_id) || ids.has(step.recipient_id) ||
        typeof step.recipient_name !== "string" || !step.recipient_name.trim() ||
        typeof step.content !== "string" || !step.content.trim() ||
        typeof step.public_role !== "string" ||
        step.input !== undefined && typeof step.input !== "string" ||
        step.output !== undefined && typeof step.output !== "string" ||
        !["waiting", "running", "succeeded", "failed", "unknown"].includes(step.state) ||
        data.state === "pending" && step.state !== "waiting" ||
        data.state === "succeeded" && step.state !== "succeeded") return;
    const peers = bots.filter(bot => bot.id === step.recipient_id);
    if (peers.length !== 1 || peers[0].team_host_id || peers[0].name !== step.recipient_name ||
        peers[0].public_role !== undefined && peers[0].public_role !== step.public_role) return;
    ids.add(step.recipient_id);
    if ((step.input ?? "") !== (steps[index - 1]?.output ?? "")) return;
    if (steps.length === 1 && !step.output) continue;
    if (typeof step.output !== "string" || !/^[a-zA-Z0-9_-]+\.(md|txt|csv)$/.test(step.output) || files.has(step.output)) return;
    files.add(step.output);
  }
  return steps;
}

async function verifiedRelay(target: RelayTarget, action: RelayDecision, receipt: RelayReceipt, signal?: AbortSignal) {
  if (receipt?.id !== target.message || Object.keys(receipt).length !== 2 ||
      (action === "confirm" ? receipt.state !== "running" : !["stopping", "dismissed"].includes(receipt.state))) throw new Error();
  const current = await readRelay(target, signal);
  if (current.state === "pending" || receipt.state === "dismissed" && current.state !== "dismissed" ||
      receipt.state === "stopping" && !["stopping", "dismissed", "failed", "unknown"].includes(current.state)) throw new Error();
  return current;
}

export async function checkRelayReceipt(target: RelayTarget, pending: PendingRelay, signal: AbortSignal) {
  const slot = decisionSlot(target);
  const { key, action, stored } = pending;
  const original = pendingRelay(target);
  if (signal.aborted || typeof original !== "object" || original.stored !== stored ||
      original.key !== key || original.action !== action) throw new Error();
  const receipt = await request<RelayReceipt>(relayPath(target) + "/receipt", { method: "POST", body: { action }, key, signal });
  if (signal.aborted || readStored(slot) !== stored) throw new Error();
  const current = await verifiedRelay(target, action, receipt, signal);
  if (signal.aborted || readStored(slot) !== stored) throw new Error();
  removeLocal(slot);
  return current;
}

export async function decideRelay(target: RelayTarget, action: RelayDecision) {
  const slot = decisionSlot(target);
  if (readStored(slot) !== null) throw new Error();
  const key = crypto.randomUUID();
  const record = { key, action };
  writeLocal(slot, record);
  const stored = JSON.stringify(record);
  if (readStored(slot) !== stored) throw new Error();
  const clear = () => {
    if (readStored(slot) === stored) removeLocal(slot);
  };
  let receipt: RelayReceipt;
  try {
    receipt = await request<RelayReceipt>(relayPath(target), { method: "POST", body: { action }, key });
  } catch (error) {
    if (error instanceof ApiError && error.status === 412 && error.problem.code === "precondition_failed") {
      clear();
      return "rejected";
    }
    throw error;
  }
  await verifiedRelay(target, action, receipt);
  clear();
  return "accepted";
}

const maxFileSize = 1024 * 1024;

async function relayBytes(response: Response, filename: string) {
  const length = response.headers.get("Content-Length");
  const type = response.headers.get("Content-Type") ?? "";
  const disposition = response.headers.get("Content-Disposition") ?? "";
  const cache = response.headers.get("Cache-Control") ?? "";
  const header = /^attachment(?:\s*;\s*filename=(?:"([^"]+)"|([^;\s"]+)))?$/i.exec(disposition);
  if (!response.body || !/^text\/plain\s*;\s*charset=(?:utf-8|"utf-8")$/i.test(type) || !header ||
      (header[1] ?? header[2] ?? filename) !== filename || !cache.split(",").some(value => value.trim().toLowerCase() === "no-store") ||
      length !== null && (!/^[1-9]\d*$/.test(length) || Number(length) > maxFileSize)) throw new Error();
  const reader = response.body.getReader();
  const bytes = new Uint8Array(length === null ? maxFileSize : Number(length));
  let size = 0;
  try {
    for (;;) {
      const { done, value } = await reader.read();
      if (done) break;
      if (size + value.length > bytes.length) throw new Error();
      bytes.set(value, size);
      size += value.length;
    }
  } finally {
    await reader.cancel();
  }
  if (!size || length !== null && size !== Number(length)) throw new Error();
  return bytes.subarray(0, size);
}

export async function relayFile(target: RelayTarget, steps: RelayStep[], index: number, signal: AbortSignal) {
  const name = steps[index]?.output;
  if (!name || !Number.isInteger(index) || index < 0 || index >= 4) throw new Error();
  const path = relayPath(target) + "/files/" + (index + 1);
  const result = await fetch(path, { mode: "same-origin", redirect: "error", signal, cache: "no-store" });
  if (result.status !== 200 || result.redirected || result.url !== new URL(path, location.origin).href) throw new Error();
  const bytes = await relayBytes(result, name);
  const text = new TextDecoder("utf-8", { fatal: true }).decode(bytes);
  if (signal.aborted || text.includes("\0")) throw new Error();
  const current = await readRelay(target, signal);
  if (signal.aborted || current.blocked || current.state !== "succeeded" || !Array.isArray(current.steps) ||
      current.steps.length !== steps.length || !steps.every((expected, i) => {
        const step = current.steps?.[i];
        return step?.state === "succeeded" && step.recipient_id === expected.recipient_id &&
          step.recipient_name === expected.recipient_name && step.public_role === expected.public_role &&
          step.content === expected.content && step.input === expected.input && step.output === expected.output;
      })) throw new Error();
  return { name, text, bytes };
}
