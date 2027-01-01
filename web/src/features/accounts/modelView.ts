import { pushView, readView, viewLink, viewParams } from "../../viewLink";

export type ModelView =
  | { kind: "home"; account?: string }
  | { kind: "service"; provider?: string; q: string }
  | { kind: "routing"; owner?: string; subscriptions?: boolean };

export function readModelView(): ModelView {
  const params = viewParams();
  if (!["models", "accounts", "providers"].includes(params.get("page") ?? "")) return { kind: "home" };
  if (params.get("tab") === "routing") return { kind: "routing", owner: params.get("owner") || undefined, subscriptions: params.get("scope") === "subscriptions" };
  if (params.has("provider") || params.has("q") || params.get("add") === "service") {
    return { kind: "service", provider: params.get("provider") || undefined, q: params.get("q") ?? "" };
  }
  return { kind: "home", account: params.get("account") || params.get("account_id") || undefined };
}

export function linkModelView(target: ModelView, replace = false) {
  const params = new URLSearchParams({ page: "models" });
  if (target.kind === "routing") {
    params.set("tab", "routing");
    if (target.subscriptions) params.set("scope", "subscriptions");
    if (target.owner) params.set("owner", target.owner);
  } else if (target.kind === "service") {
    if (target.provider) params.set("provider", target.provider);
    else params.set("add", "service");
    if (target.q.trim()) params.set("q", target.q);
  } else if (target.account) params.set("account", target.account);
  const direct = readView().direct;
  if (direct) params.set("direct", direct);
  if (replace) window.history.replaceState(window.history.state, "", viewLink(params));
  else pushView(params);
}
