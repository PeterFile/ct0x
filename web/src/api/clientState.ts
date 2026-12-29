const endpoint = "/_client/state";
export const isClient = typeof document !== "undefined" && !!document.querySelector('meta[name="ct0x-client"][content="1"]');
let values: Map<string, string> | undefined;
let saved = Promise.resolve();

function persistent(key: string) {
  return key === "aw:v1:writes" || key === "aw:v1:event-cursor" ||
    key.startsWith("aw:v1:draft:") || key.startsWith("aw:v1:answer:") || key.startsWith("aw:v1:create:");
}

export async function restoreClientState() {
  if (!isClient || values) return;
  const response = await fetch(endpoint, { mode: "same-origin", redirect: "error", cache: "no-store" });
  if (!response.ok) throw new Error("无法读取本设备的记录。");
  const snapshot: unknown = await response.json();
  if (!snapshot || typeof snapshot !== "object" || Array.isArray(snapshot)) throw new Error("设备记录格式有误。");
  const restored = new Map<string, string>();
  for (const [key, value] of Object.entries(snapshot)) {
    if (!persistent(key) || typeof value !== "string") throw new Error("设备记录格式有误。");
    JSON.parse(value);
    restored.set(key, value);
  }
  values = restored;
}

export async function flushClientState() {
  let pending;
  do {
    pending = saved;
    await pending;
  } while (pending !== saved);
}

export function readStored(key: string) {
  return isClient ? values?.get(key) ?? null : localStorage.getItem(key);
}

function store(key: string, value: string | null) {
  if (!isClient) {
    if (value === null) localStorage.removeItem(key);
    else localStorage.setItem(key, value);
    return;
  }
  if (!values) throw new Error("尚未恢复本设备的记录。");
  if (value === null) values.delete(key);
  else values.set(key, value);
  if (!persistent(key)) return;
  saved = saved.then(async () => {
    const response = await fetch(endpoint, {
      method: "PUT", mode: "same-origin", redirect: "error",
      headers: { "Content-Type": "application/json" }, body: JSON.stringify({ key, value }),
    });
    if (response.status !== 204) throw new Error("无法保存本设备的记录。");
  });
  saved.catch(() => window.dispatchEvent(new Event("aw:storage-error")));
  return saved;
}

export function writeLocal(key: string, value: unknown) {
  return store(key, JSON.stringify(value));
}

export function removeLocal(key: string) {
  return store(key, null);
}
