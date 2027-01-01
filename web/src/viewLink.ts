import { settingsPages } from "./shell/settings";
import type { InboxTab } from "./features/inbox/inboxData";
import { validBranchSource } from "./api/directChats";
import type { BranchSource } from "./api/types";

const pages = [...settingsPages.map(item => item.id), "schedules", "bots", "profiles"] as const;
const panels = ["tasks", "sessions", "members", "decisions", "changes", "skills", "experiences", "history"] as const;
const tabs = ["pending", "unread", "mentions", "answered"] as const satisfies readonly InboxTab[];

export function viewParams() {
  return new URLSearchParams(location.hash.startsWith("#aw?") ? location.hash.slice(4) : "");
}

export function objectId(value: string | null | undefined) {
  return value && /^[a-f0-9]{32}$/.test(value) ? value : undefined;
}

export function messageParams(source: BranchSource) {
  const params = new URLSearchParams();
  if (source.direct_chat_id !== undefined) params.set("direct", source.direct_chat_id);
  else {
    params.set("project", source.project_id);
    params.set("channel", source.channel_id);
    if (source.subarea_id) params.set("subarea", source.subarea_id);
  }
  params.set("message", source.message_id);
  return params;
}

function readMessage(params: URLSearchParams) {
  if (!params.has("message")) return;
  const source = {
    ...(params.has("direct") && { direct_chat_id: params.get("direct") }),
    ...(params.has("project") && { project_id: params.get("project") }),
    ...(params.has("channel") && { channel_id: params.get("channel") }),
    ...(params.has("subarea") && { subarea_id: params.get("subarea") }),
    message_id: params.get("message"),
  };
  if (!validBranchSource(source) || params.size !== Object.keys(source).length) return;
  return source;
}

function canonicalParams(params: URLSearchParams) {
  const route = params.get("page");
  if (route === "journal" || route === "runs" || route === "reconcile") {
    const inbox = new URLSearchParams({ inbox: "pending" });
    const direct = objectId(params.get("direct"));
    if (direct) inbox.set("direct", direct);
    const member = objectId(params.get("member"));
    if (route === "runs") inbox.set("work", member ?? "history");
    return inbox;
  }
  const page = currentPage(route);
  if (page === route && page !== "profiles") return params;
  const next = new URLSearchParams(params);
  if (page === "profiles") {
    next.set("page", "bots");
    next.set("tab", "profiles");
  } else if (page) next.set("page", page);
  return next;
}

function currentPage(route: string | null) {
  if (route === "providers" || route === "accounts") return "models";
  if (route === "remote") return "devices";
  if (route === "schedules") return "automation";
  return route;
}

export function normalizeView() {
  const params = viewParams();
  const next = canonicalParams(params);
  if (next !== params) history.replaceState(history.state, "", viewLink(next));
}

export function readView(input = viewParams()) {
  const params = canonicalParams(input);
  const route = params.get("page");
  const requested = route === "automation" ? "schedules" : pages.find(key => key === route);
  const page = requested === "bots" && params.get("tab") === "profiles" ? "profiles" : requested;
  const panel = !page ? panels.find(key => key === params.get("panel")) : undefined;
  const source = !page && !panel ? readMessage(params) : undefined;
  const project = source?.project_id ?? (panel && objectId(params.get("project")));
  const channel = source?.channel_id ?? (panel && objectId(params.get("channel")));
  const scope = project && channel ? { project, channel } : undefined;
  const inbox = !page ? tabs.find(key => key === params.get("inbox")) : undefined;
  const direct = panel ? undefined : source?.direct_chat_id ?? objectId(page === "usage" ? history.state?.awDirect : params.get("direct"));
  const work = inbox === "pending" && params.has("work") ? objectId(params.get("work")) ?? "history" : undefined;
  return { page, panel, scope, inbox, direct, source, work };
}

export function viewLink(input: URLSearchParams) {
  const params = canonicalParams(input);
  return location.pathname + location.search + (params.size ? "#aw?" + params : "");
}

export function viewIndex() {
  return history.state?.awIndex ?? 0;
}

export function pushView(params: URLSearchParams, depth = 0) {
  const usage = params.get("page") === "usage";
  const awDirect = usage ? objectId(params.get("direct")) ?? readView().direct : undefined;
  if (usage && params.has("direct")) {
    params = new URLSearchParams(params);
    params.delete("direct");
  }
  const url = viewLink(params);
  if (url !== location.pathname + location.search + location.hash) {
    history.pushState({ awIndex: viewIndex() + 1, awDepth: depth, awDirect }, "", url);
  }
}
