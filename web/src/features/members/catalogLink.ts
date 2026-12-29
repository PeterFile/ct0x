import { useEffect, useState } from "react";
import { readView, viewLink, viewParams } from "../../viewLink";
import type { AgentProfile, Bot, ProviderStatus } from "../../api/types";
import type { CandidateQuery } from "../../api/botMemory";

export function matching<T extends AgentProfile | Bot>(items: T[] | undefined, providers: ProviderStatus[], query: string) {
  const term = query.trim().toLowerCase();
  return items?.filter(item => [item.name, item.role, item.provider_id, item.model,
    providers.find(agent => agent.id === item.provider_id)?.display_name].join(" ").toLowerCase().includes(term)) ?? [];
}

type Catalog = "bots" | "profiles";
const detailKeys = ["doc", "view", "before", "memoryPage"];

export function updateCatalog(page: Catalog, fields: Record<string, string | undefined>) {
  if (readView().page !== page) return;
  const params = viewParams();
  for (const [key, value] of Object.entries(fields)) {
    if (value) params.set(key, value);
    else params.delete(key);
  }
  history.replaceState(history.state, "", viewLink(params));
}

export function useCatalogLink(page: Catalog) {
  const [params] = useState(() => readView().page === page ? viewParams() : new URLSearchParams());
  const [query, setQuery] = useState(params.get("q") ?? "");
  const key = page === "bots" ? "bot" : "profile";
  const [target, setTarget] = useState(params.get(key));
  useEffect(() => updateCatalog(page, { q: query }), [page, query]);
  function open(id?: string) {
    setTarget(null);
    const reset = Object.fromEntries(detailKeys.map(key => [key, undefined]));
    updateCatalog(page, { ...reset, [key]: id });
  }
  return { query, setQuery, target, open };
}

export function documentLink(id: string) {
  const params = viewParams();
  if (readView(params).page !== "bots" || params.get("bot") !== id) return;
  const kind = params.get("doc");
  if (kind !== "memory" && kind !== "user" && kind !== "soul") return;
  const status = params.get("view");
  const before = params.get("before");
  const view: CandidateQuery | undefined = status === "approved" || status === "pending" || status === "rejected"
    ? { status, before: before || undefined } : undefined;
  return { kind, manage: kind === "memory" && (!!view || status === "entries"), view } as const;
}
