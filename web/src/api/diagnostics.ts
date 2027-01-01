const key = "aw:v1:diagnostics";
const limit = 100;
const lifetime = 24 * 60 * 60 * 1000;
const events = [
  "write.pending", "write.confirmed", "write.failed", "write.unreadable",
  "execution.unknown", "execution.confirmed", "execution.failed", "files.changed",
  "stream.offline", "stream.restored",
] as const;

type Diagnostic = { event: typeof events[number]; at: number };

function restore(): Diagnostic[] {
  try {
    const saved: unknown = JSON.parse(sessionStorage.getItem(key) ?? "[]");
    if (Array.isArray(saved)) {
      return saved.slice(-limit).flatMap(item => {
        const event = events.find(name => name === item?.event);
        return event && Number.isSafeInteger(item.at) ? [{ event, at: item.at }] : [];
      });
    }
  } catch {}
  return [];
}

let entries = restore();
let expiry: ReturnType<typeof setTimeout> | undefined;

function rotate() {
  const now = Date.now();
  entries = entries.filter(({ at }) => at > now - lifetime && at <= now).slice(-limit);
  clearTimeout(expiry);
  if (entries.length) {
    const oldest = Math.min(...entries.map(({ at }) => at));
    expiry = setTimeout(rotate, oldest + lifetime - now);
  }
  try {
    if (entries.length) sessionStorage.setItem(key, JSON.stringify(entries));
    else sessionStorage.removeItem(key);
  } catch {}
}

if (entries.length) rotate();

export function recordDiagnostic(event: Diagnostic["event"]) {
  if (!events.includes(event)) return;
  entries.push({ event, at: Date.now() });
  rotate();
}

export function diagnosticReport() {
  rotate();
  return JSON.stringify(entries, null, 2);
}
