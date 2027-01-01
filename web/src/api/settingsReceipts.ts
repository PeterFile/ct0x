import type { ProviderAccount } from "./accounts";
import type { Write } from "./client";
import type { QuotaReport } from "./quotas";
import type { RoutingPolicy, RoutingReport } from "./routing";

function matchesRouting(input: RoutingPolicy, report: RoutingReport) {
  if (!input?.member_id || !Array.isArray(input.accounts) || !Array.isArray(input.providers) || !Array.isArray(report?.items)) return false;
  const matches = report.items.filter(item => item?.member_id === input.member_id);
  const saved = matches[0];
  return matches.length === 1 && saved.revision === input.revision + 1 && saved.auto_account === input.auto_account &&
    saved.auto_provider === input.auto_provider && Array.isArray(saved.accounts) && saved.accounts.length === input.accounts.length &&
    saved.accounts.every((id, index) => id === input.accounts[index]) &&
    Array.isArray(saved.providers) && saved.providers.length === input.providers.length && saved.providers.every((item, index) => {
      const expected = input.providers[index];
      return item && expected && item.provider_id === expected.provider_id && item.account_id === expected.account_id &&
        item.model === expected.model && item.thinking_level === expected.thinking_level;
    });
}

export function matchesSettingsReceipt({ method, path, body, accountProvider }: Write, value: unknown) {
  if (method === "PUT" && path === "/api/v1/me/routing") return matchesRouting(body as RoutingPolicy, value as RoutingReport);
  if (method === "PUT" && path === "/api/v1/me/quotas") {
    const input = body as QuotaReport;
    const report = value as QuotaReport;
    return typeof input?.monitoring === "boolean" && Number.isInteger(input.threshold) &&
      report?.monitoring === input.monitoring && report.threshold === input.threshold;
  }
  const input = body as Partial<ProviderAccount> & { reauth?: boolean };
  const saved = value as ProviderAccount;
  if (method === "POST" && path === "/api/v1/me/accounts") {
    return !!saved?.id && !!input?.provider_id && saved.provider_id === input.provider_id && saved.label === input.label?.trim();
  }
  if ((method !== "PATCH" && method !== "DELETE") || !/^\/api\/v1\/me\/accounts\/[^/]+$/.test(path)) return true;
  if (!saved?.id || !saved.provider_id || path !== "/api/v1/me/accounts/" + encodeURIComponent(saved.id) ||
      accountProvider && saved.provider_id !== accountProvider || !Number.isSafeInteger(input?.revision)) return false;
  if (method === "DELETE") return saved.revision === input.revision;
  return saved.revision === input.revision! + 1 && (input.label === undefined || saved.label === input.label.trim()) &&
    (input.priority === undefined || saved.priority === input.priority) && (input.paused === undefined || saved.paused === input.paused) &&
    (input.default === undefined || saved.default === input.default) && (!input.reauth || typeof saved.auth_present === "boolean");
}
