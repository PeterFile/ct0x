export type ComposerTriggerKind = "slash" | "at" | "hash";

export interface ComposerTrigger {
  kind: ComposerTriggerKind;
  start: number;
  end: number;
  query: string;
}

export type ComposerTokenKind = "skill" | "member" | "task";

export interface ComposerToken {
  id: string;
  kind: ComposerTokenKind;
  start: number;
  end: number;
  text: string;
  entityId: string;
}

export type ComposerTokenInput = Pick<ComposerToken, "kind" | "text" | "entityId">;

export type ComposerSegment =
  | { kind: "text"; start: number; end: number; text: string }
  | { kind: "token"; token: ComposerToken };

export interface SpringState {
  value: number;
  velocity: number;
}

export interface SpringConfig {
  stiffness: number;
  damping: number;
  mass?: number;
  precision?: number;
}

export const defaultSpringConfig: Required<SpringConfig> = {
  stiffness: 920,
  damping: 54,
  mass: 1,
  precision: 0.35,
};

const slashTriggerPattern = /(?:^|\s)\/([^\s/]*)$/u;
const atTriggerPattern = /(?:^|[\s\p{P}])@([^\s@]*)$/u;
const hashTriggerPattern = /(?:^|[\s\p{P}])#([^\s#]*)$/u;
const urlPrefixPattern = /[a-z][a-z0-9+.-]*:\/\/\S*$/i;
const channelPathPattern = /^\/api\/v1\/projects\/([^/]+)\/channels\/([^/]+)$/;

export function extractChannelScope(path: string): { project_id: string; channel_id: string } | undefined {
  const match = channelPathPattern.exec(path);
  if (!match) return undefined;
  try {
    return {
      project_id: decodeURIComponent(match[1]),
      channel_id: decodeURIComponent(match[2]),
    };
  } catch {
    return undefined;
  }
}

export function detectComposerTrigger(value: string, caret: number): ComposerTrigger | null {
  const end = Math.max(0, Math.min(caret, value.length));
  const before = value.slice(0, end);

  const slash = slashTriggerPattern.exec(before);
  if (slash) {
    const start = end - slash[1].length - 1;
    if (!urlPrefixPattern.test(before.slice(0, start))) {
      return { kind: "slash", start, end, query: slash[1] };
    }
  }

  const at = atTriggerPattern.exec(before);
  if (at) {
    const start = end - at[1].length - 1;
    const prev = start > 0 ? before[start - 1] : "";
    if (prev !== "@" && prev !== "/" && !urlPrefixPattern.test(before.slice(0, start))) {
      return { kind: "at", start, end, query: at[1] };
    }
  }

  const hash = hashTriggerPattern.exec(before);
  if (hash) {
    const start = end - hash[1].length - 1;
    const prev = start > 0 ? before[start - 1] : "";
    if (prev !== "#" && prev !== "&" && prev !== "/" && !urlPrefixPattern.test(before.slice(0, start))) {
      return { kind: "hash", start, end, query: hash[1] };
    }
  }

  return null;
}

export function validComposerTokens(value: string, tokens: readonly ComposerToken[]): ComposerToken[] {
  const sorted = [...tokens]
    .filter(token => token.start >= 0 && token.end <= value.length && token.start < token.end &&
      value.slice(token.start, token.end) === token.text)
    .sort((a, b) => a.start - b.start || b.end - a.end);
  const kept: ComposerToken[] = [];
  let cursor = 0;
  for (const token of sorted) {
    if (token.start < cursor) continue;
    kept.push(token);
    cursor = token.end;
  }
  return kept;
}

export function segmentComposerText(value: string, tokens: readonly ComposerToken[]): ComposerSegment[] {
  const valid = validComposerTokens(value, tokens);
  const segments: ComposerSegment[] = [];
  let cursor = 0;
  for (const token of valid) {
    if (token.start > cursor) {
      segments.push({ kind: "text", start: cursor, end: token.start, text: value.slice(cursor, token.start) });
    }
    segments.push({ kind: "token", token });
    cursor = token.end;
  }
  if (cursor < value.length) {
    segments.push({ kind: "text", start: cursor, end: value.length, text: value.slice(cursor) });
  }
  return segments;
}

export function reconcileTokens(prevValue: string, nextValue: string, tokens: readonly ComposerToken[]): ComposerToken[] {
  if (!tokens.length || !nextValue) return [];
  if (prevValue === nextValue) return validComposerTokens(nextValue, tokens);

  let prefix = 0;
  const minLen = Math.min(prevValue.length, nextValue.length);
  while (prefix < minLen && prevValue[prefix] === nextValue[prefix]) prefix++;

  let prevTail = prevValue.length;
  let nextTail = nextValue.length;
  while (prevTail > prefix && nextTail > prefix && prevValue[prevTail - 1] === nextValue[nextTail - 1]) {
    prevTail--;
    nextTail--;
  }

  const delta = nextTail - prevTail;
  const shifted: ComposerToken[] = [];
  for (const token of tokens) {
    if (token.end <= prefix) {
      shifted.push(token);
    } else if (token.start >= prevTail) {
      shifted.push({ ...token, start: token.start + delta, end: token.end + delta });
    }
  }
  return validComposerTokens(nextValue, shifted);
}

export function findAtomicTokenAtCaret(
  value: string,
  tokens: readonly ComposerToken[],
  caret: number,
): ComposerToken | undefined {
  return validComposerTokens(value, tokens).find(token => token.end === caret);
}

export function findTokenReopenTrigger(
  value: string,
  tokens: readonly ComposerToken[],
  caret: number,
): { token: ComposerToken; trigger: ComposerTrigger } | undefined {
  const token = findAtomicTokenAtCaret(value, tokens, caret);
  if (!token) return undefined;
  const prefix = token.text[0];
  const kind: ComposerTriggerKind | undefined =
    prefix === "/" ? "slash" : prefix === "@" ? "at" : prefix === "#" ? "hash" : undefined;
  if (!kind) return undefined;
  return {
    token,
    trigger: { kind, start: token.start, end: token.end, query: token.text.slice(1) },
  };
}

export function computeInsertedCharRange(prevValue: string, nextValue: string): { start: number; end: number } | null {
  if (nextValue.length <= prevValue.length) return null;
  let prefix = 0;
  while (prefix < prevValue.length && prevValue[prefix] === nextValue[prefix]) prefix++;
  let prevTail = prevValue.length;
  let nextTail = nextValue.length;
  while (prevTail > prefix && nextTail > prefix && prevValue[prevTail - 1] === nextValue[nextTail - 1]) {
    prevTail--;
    nextTail--;
  }
  return nextTail > prefix ? { start: prefix, end: nextTail } : null;
}

export function replaceTextRange(
  value: string,
  start: number,
  end: number,
  replacement: string,
): { value: string; caret: number } {
  const next = value.slice(0, start) + replacement + value.slice(end);
  return { value: next, caret: start + replacement.length };
}

export function insertComposerTokens(
  value: string,
  tokens: readonly ComposerToken[],
  range: Pick<ComposerTrigger, "start" | "end"> | number,
  items: ComposerTokenInput[],
) {
  const start = typeof range === "number"
    ? tokens.find(token => token.start < range && token.end > range)?.end ?? range
    : range.start;
  let end = typeof range === "number" ? start : range.end;
  let replacement = items.length && start > 0 && !/[\s\p{P}]/u.test(value[start - 1]) ? " " : "";
  const added = items.map(item => {
    const offset = start + replacement.length;
    replacement += item.text + " ";
    return { ...item, id: crypto.randomUUID(), start: offset, end: offset + item.text.length };
  });
  if (items.length && value[end] === " ") end++;
  const edit = replaceTextRange(value, start, end, replacement);
  const delta = edit.caret - end;
  const before = tokens.filter(token => token.end <= start);
  const after = tokens.filter(token => token.start >= end)
    .map(token => ({ ...token, start: token.start + delta, end: token.end + delta }));
  return { ...edit, tokens: [...before, ...added, ...after], added };
}

export function removeTokenRange(
  value: string,
  tokens: readonly ComposerToken[],
  target: ComposerToken,
): { value: string; caret: number; tokens: ComposerToken[] } {
  const end = value[target.end] === " " ? target.end + 1 : target.end;
  const delta = end - target.start;
  const nextValue = value.slice(0, target.start) + value.slice(end);
  const shifted = tokens
    .filter(token => token.id !== target.id)
    .map(token => token.start >= target.end
      ? { ...token, start: token.start - delta, end: token.end - delta }
      : token);
  return {
    value: nextValue,
    caret: target.start,
    tokens: validComposerTokens(nextValue, shifted),
  };
}

export function stepSpring(
  state: SpringState,
  target: number,
  dtSeconds: number,
  config: SpringConfig = defaultSpringConfig,
): SpringState & { settled: boolean } {
  const mass = config.mass ?? defaultSpringConfig.mass;
  const precision = config.precision ?? defaultSpringConfig.precision;
  const velocityPrecision = precision * 12;
  const clamped = Math.max(0, Math.min(dtSeconds, 0.1));
  if (clamped === 0) {
    const settled = Math.abs(target - state.value) <= precision && Math.abs(state.velocity) <= velocityPrecision;
    return settled ? { value: target, velocity: 0, settled: true } : { ...state, settled: false };
  }
  const steps = Math.max(1, Math.ceil(clamped / (1 / 120)));
  const h = clamped / steps;
  let value = state.value;
  let velocity = state.velocity;
  for (let i = 0; i < steps; i++) {
    const force = -config.stiffness * (value - target) - config.damping * velocity;
    velocity += (force / mass) * h;
    value += velocity * h;
  }
  const settled = Math.abs(target - value) <= precision && Math.abs(velocity) <= velocityPrecision;
  if (settled) return { value: target, velocity: 0, settled: true };
  return { value, velocity, settled: false };
}
