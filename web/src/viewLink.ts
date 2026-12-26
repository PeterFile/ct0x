import type { InboxTab } from "./features/inbox/inboxData";

const pages = ["bots", "profiles", "journal", "usage", "runs", "skills", "providers", "accounts", "reconcile"] as const;
const panels = ["tasks", "sessions", "members", "decisions", "changes", "skills", "experiences", "history"] as const;
const tabs = ["pending", "unread", "mentions", "answered"] as const satisfies readonly InboxTab[];

export function viewParams() {
  return new URLSearchParams(location.hash.startsWith("#aw?") ? location.hash.slice(4) : "");
}

export function objectId(value: string | null | undefined) {
  return value && /^[a-f0-9]{32}$/.test(value) ? value : undefined;
}

export function readView(params = viewParams()) {
  const page = pages.find(key => key === params.get("page"));
  const panel = !page ? panels.find(key => key === params.get("panel")) : undefined;
  const project = panel && objectId(params.get("project"));
  const channel = panel && objectId(params.get("channel"));
  const scope = project && channel ? { project, channel } : undefined;
  const inbox = !page ? tabs.find(key => key === params.get("inbox")) : undefined;
  const direct = panel ? undefined : objectId(page === "usage" ? history.state?.awDirect : params.get("direct"));
  return { page, panel, scope, inbox, direct };
}

export function viewLink(params: URLSearchParams) {
  return location.pathname + location.search + (params.size ? "#aw?" + params : "");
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
    history.pushState({ awDepth: depth, awDirect }, "", url);
  }
}
