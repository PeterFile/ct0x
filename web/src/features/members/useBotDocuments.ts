import { useEffect, useReducer, useRef, useState } from "react";
import { ApiError, errorText } from "../../api/client";
import { documentNames, readDocument, writeDocument, type BotDocument, type DocumentKind, type DocumentWrite } from "../../api/botDocuments";

type FileState = {
  disk?: BotDocument;
  draft?: { base: BotDocument; content: string };
  readError?: string;
  result?: { kind: "saved"; message: string } | { kind: "error"; message: string } |
    { kind: "pending"; message: string; write: DocumentWrite } | { kind: "stale" };
};

const kinds = Object.keys(documentNames) as DocumentKind[];

function editingContent(value: string, base: string) {
  if (!base.includes("\r")) return value;
  const endings = base.match(/\r\n?|\n/g) ?? [];
  let index = 0;
  return value.replaceAll("\n", () => endings[index++] ?? endings.at(-1) ?? "\n");
}

export function useBotDocuments(bot: string) {
  const [kind, select] = useState<DocumentKind>("user");
  const [files, setFiles] = useState<Partial<Record<DocumentKind, FileState>>>({});
  const [refresh, reload] = useReducer(value => value + 1, 0);
  const [busy, setBusy] = useState(false);
  const reading = useRef<AbortController | null>(null);
  const saving = useRef(false);
  const file = files[kind] ?? {};
  const { disk, draft, result } = file;
  const pending = result?.kind === "pending" ? result.write : undefined;
  const waiting = kinds.filter(key => files[key]?.result?.kind === "pending").map(key => documentNames[key]);
  const dirty = kinds.filter(key => files[key]?.draft && files[key]?.result?.kind !== "pending").map(key => documentNames[key]);
  const warnOnClose = !!(dirty.length || waiting.length || busy);
  const conflict = !!disk && (disk.conflict || result?.kind === "stale" || !!draft && draft.base.revision !== disk.revision);

  function update(change: (current: FileState) => FileState) {
    setFiles(previous => {
      const next = change(previous[kind] ?? {});
      return next === previous[kind] ? previous : { ...previous, [kind]: next };
    });
  }

  useEffect(() => {
    async function check() {
      if (saving.current || reading.current || document.hidden) return;
      const controller = new AbortController();
      reading.current = controller;
      try {
        const latest = await readDocument(bot, kind, controller.signal);
        if (controller.signal.aborted) return;
        update(current => {
          const same = current.disk?.revision === latest.revision && current.disk.path === latest.path &&
            current.disk.invalid_backup === latest.invalid_backup && !!current.disk.conflict === !!latest.conflict;
          if (same && !current.readError) return current;
          return { ...current, disk: latest, readError: undefined,
            result: !same && current.result?.kind === "saved" ? undefined : current.result };
        });
      } catch (error) {
        if (!controller.signal.aborted) update(current => ({ ...current, readError: errorText(error) }));
      } finally {
        if (reading.current === controller) reading.current = null;
      }
    }
    void check();
    const timer = window.setInterval(check, 1500);
    window.addEventListener("focus", check);
    document.addEventListener("visibilitychange", check);
    return () => {
      window.clearInterval(timer);
      window.removeEventListener("focus", check);
      document.removeEventListener("visibilitychange", check);
      reading.current?.abort();
      reading.current = null;
    };
  }, [bot, kind, refresh]);

  useEffect(() => {
    if (!warnOnClose) return;
    const warn = (event: BeforeUnloadEvent) => event.preventDefault();
    window.addEventListener("beforeunload", warn);
    return () => window.removeEventListener("beforeunload", warn);
  }, [warnOnClose]);

  function edit(value: string) {
    if (!disk || pending || busy) return;
    const base = draft?.base ?? disk;
    const content = editingContent(value, base.content);
    update(current => ({ ...current, draft: content === base.content && !conflict ? undefined : { base, content },
      result: result?.kind === "stale" ? result : undefined }));
  }

  async function save(action: "edit" | "disk" | "retry" | BotDocument) {
    if (!disk || saving.current || (action !== "retry" && (pending || file.readError))) return;
    const restore = typeof action === "object" ? action : action === "disk" && disk.missing ? disk : undefined;
    if (action === "disk" && !disk.conflict) {
      update(() => ({ disk }));
      return;
    }
    const content = action === "disk" ? disk.content : draft?.content ?? disk.content;
    const write: DocumentWrite | undefined = action === "retry" ? pending : {
      key: crypto.randomUUID(),
      body: { base_revision: disk.revision, ...(conflict && { resolve_conflict: true }),
        ...(restore ? { restore_revision: restore.revision } : { content }) },
      expected: restore ?? { path: disk.path, content },
    };
    if (!write) return;
    saving.current = true;
    reading.current?.abort();
    reading.current = null;
    setBusy(true);
    try {
      const saved = await writeDocument(bot, kind, write);
      const message = "restore_revision" in write.body ? "已恢复历史版本" : "文档已保存";
      update(() => ({ disk: saved, result: { kind: "saved", message } }));
      if (action === "retry") reload();
    } catch (error) {
      const status = error instanceof ApiError ? error.status : 0;
      const message = errorText(error);
      if (status === 409 || status === 412) {
        update(current => ({ ...current, result: { kind: "stale" }, readError: "正在核对最新磁盘版本…" }));
        reload();
      } else {
        update(current => ({ ...current, result: status >= 400 && status < 500 ?
          { kind: "error", message } : { kind: "pending", message, write } }));
      }
    } finally {
      saving.current = false;
      setBusy(false);
    }
  }

  return { kind, select, file, busy, dirty, waiting, pending, conflict, edit, save, reload };
}
