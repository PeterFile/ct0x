import { t } from "../../i18n/tasks";
import { useEffect, useId, useRef, useState } from "react";
import { Button } from "../../ui/Button";
import { Icon } from "../../Icon";

export function WorktreePatchActions({ url }: { url: string }) {
  const request = useRef<AbortController>(undefined);
  const trigger = useRef<HTMLButtonElement>(null);
  const group = useRef<HTMLDivElement>(null);
  const controls = useId();
  const [open, setOpen] = useState(false);
  const [copying, setCopying] = useState(false);
  const [status, setStatus] = useState("");

  useEffect(() => () => request.current?.abort(), [url]);
  useEffect(() => {
    if (!open) return;
    group.current?.querySelector("a")?.focus({ preventScroll: true });
    const close = (event: Event) => {
      if (event.target instanceof Node && group.current?.contains(event.target)) return;
      setOpen(false);
    };
    document.addEventListener("pointerdown", close, true);
    return () => document.removeEventListener("pointerdown", close, true);
  }, [open]);

  function dismiss() {
    if (!open) return;
    setOpen(false);
    trigger.current?.focus({ preventScroll: true });
  }

  async function copy() {
    if (copying) return;
    dismiss();
    const controller = new AbortController();
    request.current = controller;
    setCopying(true);
    setStatus("");
    try {
      const response = await fetch(url, { mode: "same-origin", redirect: "error", signal: controller.signal });
      if (!response.ok) throw new Error();
      const bytes = await response.arrayBuffer();
      if (controller.signal.aborted || !group.current?.closest("dialog")?.open) return;
      let patch: string;
      try {
        patch = new TextDecoder("utf-8", { fatal: true }).decode(bytes);
      } catch {
        setStatus(t("补丁含非 UTF-8 内容，请导出原文件。"));
        return;
      }
      await navigator.clipboard.writeText(patch);
      if (!controller.signal.aborted) setStatus(t("补丁已复制。"));
    } catch {
      if (!controller.signal.aborted) setStatus(t("无法复制补丁，请重试或导出文件。"));
    } finally {
      if (request.current === controller) {
        request.current = undefined;
        setCopying(false);
      }
    }
  }

  return <>
    <div ref={group} className="worktree-patch-actions" onBlur={event => {
      if (event.relatedTarget && !event.currentTarget.contains(event.relatedTarget)) setOpen(false);
    }} onKeyDown={event => {
      if (!open || event.key !== "Escape") return;
      event.preventDefault();
      event.stopPropagation();
      dismiss();
    }}>
      <Button type="button" variant="ghost" className="worktree-patch-trigger" ref={trigger} aria-expanded={open}
        aria-controls={controls} onClick={() => setOpen(value => !value)}>{copying ? t("正在复制…") : t("补丁")}<Icon name="down" size={14} /></Button>
      <div id={controls} role="group" aria-label={t("本次审阅版本的补丁")} data-open={open}>
        <a className="worktree-patch-download" href={url} download="worktree.patch" onClick={dismiss}
          aria-description={t("下载本次审阅版本的补丁文件")}>{t("导出 .patch")}</a>
        <Button type="button" variant="ghost" onClick={() => void copy()} disabled={copying}>
          <Icon name="copy" size={15} />{copying ? t("正在复制…") : t("复制补丁")}
        </Button>
      </div>
    </div>
    {status && <p role="status" className="worktree-copy-status">{status}</p>}
  </>;
}
