import { t } from "../../i18n/tasks";
import { useLayoutEffect, useRef, useState } from "react";
import { Button } from "../../ui/Button";
import "./collaboration-record.css";

export function RecordText({ text }: { text: string }) {
  const ref = useRef<HTMLParagraphElement>(null);
  const [clipped, setClipped] = useState(false);
  const [open, setOpen] = useState(false);
  useLayoutEffect(() => {
    const el = ref.current;
    if (!el || open) return;
    const check = () => setClipped(el.scrollHeight > el.clientHeight + 1);
    check();
    if (typeof ResizeObserver === "undefined") return;
    const observer = new ResizeObserver(check);
    observer.observe(el);
    return () => observer.disconnect();
  }, [text, open]);
  return <div>
    <p ref={ref} className="ops-prose task-collab-text" data-clamped={!open}>{text}</p>
    {clipped && <Button type="button" variant="link" aria-expanded={open} onClick={() => setOpen(!open)}>
      {open ? t("收起全文") : t("展开全文")}
    </Button>}
  </div>;
}
