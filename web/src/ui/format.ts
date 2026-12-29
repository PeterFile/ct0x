import { byLocale } from "../i18n";
import { t } from "../i18n/ui";
import { createElement, type ReactNode } from "react";

export type StatusTone = "neutral" | "brand" | "success" | "warning" | "danger";

const dateTimeFormatter = byLocale(locale => new Intl.DateTimeFormat(locale, {
  year: "numeric",
  month: "2-digit",
  day: "2-digit",
  hour: "2-digit",
  minute: "2-digit",
  second: "2-digit",
  hour12: false,
}));

const shortTimeFormatter = byLocale(locale => new Intl.DateTimeFormat(locale, {
  hour: "2-digit",
  minute: "2-digit",
  hour12: false,
}));

const shortDateTimeFormatter = byLocale(locale => new Intl.DateTimeFormat(locale, {
  month: "2-digit",
  day: "2-digit",
  hour: "2-digit",
  minute: "2-digit",
  hour12: false,
}));

function parseDate(value?: string | null): Date | undefined {
  if (!value) return undefined;
  const parsed = Date.parse(value);
  if (Number.isNaN(parsed)) return undefined;
  return new Date(parsed);
}

export function formatDateTime(value?: string | null, fallback = t("未知")): string {
  const date = parseDate(value);
  if (!date) return value ? value : fallback;
  return dateTimeFormatter().format(date);
}

export function formatShortTime(value?: string | null): string {
  const date = parseDate(value);
  if (!date) return "";
  return shortTimeFormatter().format(date);
}

export function formatShortDateTime(value?: string | null, fallback = ""): string {
  const date = parseDate(value);
  if (!date) return value ? value : fallback;
  return shortDateTimeFormatter().format(date);
}

export function timestamp(iso?: string | null, empty = t("未检测")): ReactNode | undefined {
  if (!iso) return undefined;
  const parsed = Date.parse(iso);
  if (Number.isFinite(parsed) && new Date(parsed).getUTCFullYear() <= 1) {
    return createElement("span", { className: "muted" }, empty);
  }
  return createElement("time", { dateTime: iso }, formatDateTime(iso, empty));
}

const tones: Readonly<Record<string, StatusTone>> = {
  installed: "success",
  logged_in: "success",
  connected: "success",
  ready: "success",
  ok: "success",
  active: "success",
  completed: "success",
  done: "success",
  succeeded: "success",
  answered: "success",
  approved: "success",
  applied: "success",
  available: "success",
  passed: "success",
  reported: "success",
  live: "success",
  running: "brand",
  starting: "brand",
  queued: "brand",
  pending: "brand",
  in_progress: "brand",
  thinking: "brand",
  working: "brand",
  responding: "brand",
  open: "brand",
  draft: "brand",
  waiting: "warning",
  waiting_answer: "warning",
  partial: "warning",
  awaiting_review: "warning",
  requested: "warning",
  pause_requested: "warning",
  paused: "warning",
  cancel_requested: "warning",
  limited: "warning",
  logged_out: "warning",
  unchecked: "warning",
  unverified: "warning",
  truncated: "warning",
  unknown: "warning",
  uncertain: "warning",
  offline: "warning",
  stale: "warning",
  conflict: "warning",
  failed: "danger",
  dependency_failed: "danger",
  failed_reconciled: "danger",
  aborted: "danger",
  aborted_after_crash: "danger",
  incompatible: "danger",
  error: "danger",
  blocked: "danger",
  rejected: "danger",
  denied: "danger",
  missing: "danger",
  unavailable: "danger",
  disconnected: "danger",
  expired: "danger",
  cancelled: "neutral",
  canceled: "neutral",
  stopped: "neutral",
  exited: "neutral",
  idle: "neutral",
  replaced: "neutral",
  archived: "neutral",
  closed: "neutral",
  not_started: "neutral",
  not_required: "neutral",
  skipped: "neutral",
  left: "neutral",
};

export function statusTone(state?: string | null): StatusTone {
  return state && Object.hasOwn(tones, state) ? tones[state] : "neutral";
}
