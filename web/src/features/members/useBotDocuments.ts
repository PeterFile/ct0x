import { useEffect, useLayoutEffect, useReducer, useRef, useState } from "react";
import { readView, viewLink, viewParams } from "../../viewLink";
import { ApiError, errorText } from "../../api/client";
import { documentNames, readDocument, writeDocument, type BotDocument, type DocumentKind, type DocumentWrite } from "../../api/botDocuments";
import { readMemory, sameMemoryItem, writeMemory, type BotMemory, type CandidateQuery, type MemoryAction,
  type MemoryFields, type MemoryItem, type MemoryWrite, type PendingCandidate } from "../../api/botMemory";

type FileState<Disk = BotDocument, Draft = { base: BotDocument; content: string }, Write = DocumentWrite> = {
  disk?: Disk;
  draft?: Draft;
  readError?: string;
  result?: { kind: "saved"; message: string } | { kind: "error"; message: string } |
    { kind: "pending"; message: string; write: Write } | { kind: "stale" };
};

export type MemoryDraft = MemoryFields & { revision: string; invalidDate?: boolean } & (
  { original?: MemoryItem; candidate?: never } | { original?: never; candidate: PendingCandidate }
);
export type MemoryPreview = { base: BotMemory; checked: ReadonlySet<string>; stale?: boolean };
export type MemoryState = FileState<BotMemory, MemoryDraft, MemoryWrite> & { view?: CandidateQuery; preview?: MemoryPreview };

export function changedMemory(draft: MemoryDraft) {
  const original = draft.candidate ?? draft.original;
  return !!draft.invalidDate || draft.content !== (original?.content ?? "") ||
    draft.project_id !== original?.project_id || draft.channel_id !== original?.channel_id ||
    draft.expires_at !== draft.original?.expires_at;
}

const kinds = Object.keys(documentNames) as DocumentKind[];

function editingContent(value: string, base: string) {
  if (!base.includes("\r")) return value;
  const endings = base.match(/\r\n?|\n/g) ?? [];
  let index = 0;
  return value.replaceAll("\n", () => endings[index++] ?? endings.at(-1) ?? "\n");
}

function documentLink(id: string) {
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

export function useBotDocuments(bot: string, initialMemory = false) {
  const [initial] = useState(() => documentLink(bot));
  const [kind, select] = useState<DocumentKind>(initialMemory ? "memory" : initial?.kind ?? "user");
  const [files, setFiles] = useState<Partial<Record<DocumentKind, FileState>>>({});
  const [memory, setMemory] = useState<MemoryState | undefined>(() =>
    initialMemory ? {} : initial?.manage ? { view: initial.view } : undefined);
  const managing = kind === "memory" && !!memory;
  const view = managing ? memory.view?.status ?? "entries" : kind === "memory" ? "raw" : undefined;
  const before = managing ? memory.view?.before : undefined;
  useEffect(() => {
    const params = viewParams();
    if (readView(params).page !== "bots" || params.get("bot") !== bot) return;
    params.set("doc", kind);
    if (view) params.set("view", view);
    else params.delete("view");
    if (before) params.set("before", before);
    else params.delete("before");
    history.replaceState(history.state, "", viewLink(params));
  }, [bot, kind, view, before]);
  const [refresh, reload] = useReducer(value => value + 1, 0);
  const [busy, setBusy] = useState(false);
  const reading = useRef<AbortController | null>(null);
  const saving = useRef(false);
  const file = files[kind] ?? {};
  const { disk, draft, result } = file;
  const pending = result?.kind === "pending" ? result.write : undefined;
  const waiting = kinds.filter(key => files[key]?.result?.kind === "pending").map(key => documentNames[key]);
  const dirty = kinds.filter(key => files[key]?.draft && files[key]?.result?.kind !== "pending").map(key => documentNames[key]);
  if (memory?.result?.kind === "pending") waiting.push("记忆条目");
  else if (memory?.draft && changedMemory(memory.draft)) dirty.push("记忆条目");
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
        if (managing) {
          const latest = await readMemory(bot, controller.signal);
          if (controller.signal.aborted) return;
          setMemory(current => {
            if (!current) return current;
            const previous = current.disk;
            const same = previous?.revision === latest.revision && previous.conflict === latest.conflict &&
              previous.can_undo === latest.can_undo && previous.items.length === latest.items.length &&
              JSON.stringify(previous.organization) === JSON.stringify(latest.organization) &&
              previous.items.every((item, index) => item.issue === latest.items[index].issue && sameMemoryItem(item, latest.items[index]));
            if (same && !current.readError) return current;
            return { ...current, disk: latest, readError: undefined,
              preview: !same && current.preview ? { ...current.preview, stale: true } : current.preview,
              result: !same && current.result?.kind === "saved" ? undefined : current.result };
          });
          return;
        }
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
        if (controller.signal.aborted) return;
        if (managing) setMemory(current => current && { ...current, readError: "记忆读取失败，" + errorText(error) });
        else update(current => ({ ...current, readError: errorText(error) }));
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
  }, [bot, kind, refresh, managing]);

  useLayoutEffect(() => {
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

  async function writing(send: () => Promise<void>) {
    saving.current = true;
    reading.current?.abort();
    reading.current = null;
    setBusy(true);
    try {
      await send();
    } finally {
      saving.current = false;
      setBusy(false);
    }
  }

  function save(action: "edit" | "disk" | "retry" | BotDocument) {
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
    return writing(async () => {
      const saved = await writeDocument(bot, kind, write);
      const message = "restore_revision" in write.body ? "已恢复历史版本" : "文档已保存";
      update(() => ({ disk: saved, result: { kind: "saved", message } }));
      if (action === "retry") reload();
    }).catch(error => {
      const status = error instanceof ApiError ? error.status : 0;
      const message = errorText(error);
      if (status === 409 || status === 412) {
        update(current => ({ ...current, result: { kind: "stale" }, readError: "正在核对最新磁盘版本…" }));
        reload();
      } else {
        update(current => ({ ...current, result: status >= 400 && status < 500 ?
          { kind: "error", message } : { kind: "pending", message, write } }));
      }
    });
  }

  function manage(open: boolean) {
    if (kind !== "memory" || saving.current || pending || draft || memory?.draft || memory?.preview || memory?.result?.kind === "pending") return;
    update(() => ({}));
    setMemory(open ? {} : undefined);
  }

  function editMemory(next?: MemoryDraft) {
    if (saving.current || memory?.preview || memory?.result?.kind === "pending") return;
    setMemory(current => current && { ...current, draft: next, result: undefined });
  }

  function browseMemory(view?: CandidateQuery) {
    if (saving.current || memory?.draft || memory?.preview || memory?.result?.kind === "pending") return;
    setMemory(current => current && { ...current, view, result: undefined });
  }

  function previewMemory(preview?: MemoryPreview) {
    if (saving.current || memory?.draft || memory?.view || memory?.result?.kind === "pending") return;
    setMemory(current => !current || preview && (current.preview?.stale || current.disk !== memory?.disk) ? current :
      { ...current, preview, result: undefined });
  }

  function saveMemory(action: MemoryAction | "retry") {
    if (!managing || saving.current) return;
    const retry = memory.result?.kind === "pending" ? memory.result.write : undefined;
    if (action !== "retry" && (retry || memory.readError || memory.disk?.revision !== action.base_revision ||
        memory.disk.conflict && action.action !== "reject")) return;
    if (action !== "retry" && memory.preview && (action.action !== "organize" || memory.preview.stale)) return;
    const write: MemoryWrite | undefined = action === "retry" ? retry : { key: crypto.randomUUID(), body: action };
    if (!write) return;
    if (action !== "retry" && action.action === "organize") {
      const preview = memory.preview;
      if (!preview || !action.selections.length) return;
      write.expected = preview.base.items.filter(item => !preview.checked.has(item.id));
    }
    return writing(async () => {
      const saved = await writeMemory(bot, write);
      const body = write.body;
      const removed = body.action === "remove" && memory.disk?.items.find(item => item.id === body.id);
      const messages = { approve: "已批准为参考", reject: "已拒绝建议", save: "记忆已保存", resolve: "记忆已核对",
        organize: body.action === "organize" ? "已整理 " + body.selections.length + " 条记忆，可撤销上次操作。" : "",
        remove: removed && removed.source && !removed.revoked ? "已撤销批准" : "记忆已删除", undo: "已撤销上次操作" };
      setMemory({ disk: saved, result: { kind: "saved", message: messages[write.body.action] } });
      if (action === "retry") reload();
    }).catch(error => {
      const status = error instanceof ApiError ? error.status : 0;
      const message = errorText(error);
      const stale = status === 409 || status === 412;
      setMemory(current => current && { ...current, readError: stale ? "正在核对最新磁盘版本…" : current.readError,
        preview: stale && current.preview ? { ...current.preview, stale: true } : current.preview,
        result: status >= 400 && status < 500 ? { kind: "error", message } : { kind: "pending", message, write } });
      if (stale) reload();
    });
  }

  return { kind, select, file, busy, dirty, waiting, pending, conflict, edit, save, reload, refresh,
    memory: managing ? memory : undefined, manage, browseMemory, editMemory, previewMemory, saveMemory };
}
