import type { InboxTab } from "./features/inbox/inboxData";
import { validBranchSource } from "./api/directChats";
import type { BranchSource } from "./api/types";

const pages = ["general", "schedules", "bots", "profiles", "journal", "usage", "runs", "skills", "providers", "accounts", "remote", "reconcile"] as const;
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

export function readView(params = viewParams()) {
  const route = params.get("page");
  const requested = route === "models" ? "providers" : route === "devices" ? "remote" :
    route === "automation" ? "schedules" : pages.find(key => key === route);
  const page = requested === "bots" && params.get("tab") === "profiles" ? "profiles" : requested;
  const panel = !page ? panels.find(key => key === params.get("panel")) : undefined;
  const source = !page && !panel ? readMessage(params) : undefined;
  const project = source?.project_id ?? (panel && objectId(params.get("project")));
  const channel = source?.channel_id ?? (panel && objectId(params.get("channel")));
  const scope = project && channel ? { project, channel } : undefined;
  const inbox = !page ? tabs.find(key => key === params.get("inbox")) : undefined;
  const direct = panel ? undefined : source?.direct_chat_id ?? objectId(page === "usage" ? history.state?.awDirect : params.get("direct"));
  return { page, panel, scope, inbox, direct, source };
}

export function viewLink(params: URLSearchParams) {
  if (params.get("page") === "schedules") {
    params = new URLSearchParams(params);
    params.set("page", "automation");
  }
  if (params.get("page") === "profiles") {
    params = new URLSearchParams(params);
    params.set("page", "bots");
    params.set("tab", "profiles");
  }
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
