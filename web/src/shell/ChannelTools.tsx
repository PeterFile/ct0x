import { useCallback, useLayoutEffect, useRef, useState } from "react";
import type { Channel } from "../api/types";
import { Icon } from "../Icon";

export function useChannelSpace() {
  const [space, setSpace] = useState<"wide" | "narrow">("wide");
  const measure = useCallback((header: HTMLElement | null) => {
    if (!header || typeof ResizeObserver === "undefined") return;
    const update = (width: number) => {
      if (width > 0) setSpace(width < 500 ? "narrow" : "wide");
    };
    update(header.getBoundingClientRect().width);
    const observer = new ResizeObserver(() => update(header.getBoundingClientRect().width));
    observer.observe(header);
    return () => observer.disconnect();
  }, []);
  return { measure, space };
}

export function ChannelInfo({ channel, project, archived, source, onClose }: {
  channel: Channel;
  project?: string;
  archived: boolean;
  source: HTMLElement;
  onClose: () => void;
}) {
  const dialog = useRef<HTMLDialogElement>(null);
  useLayoutEffect(() => {
    const node = dialog.current!;
    const position = () => {
      const rect = source.getBoundingClientRect();
      node.style.setProperty("--trigger-x", rect.left + "px");
      node.style.setProperty("--trigger-y", rect.bottom + 8 + "px");
    };
    position();
    node.showModal();
    window.addEventListener("resize", position);
    return () => window.removeEventListener("resize", position);
  }, [source]);
  return <dialog className="ui-dialog channel-info" aria-label="频道资料" ref={dialog}
    onClose={() => { onClose(); source.focus({ preventScroll: true }); }}
    onClick={event => { if (event.currentTarget === event.target) event.currentTarget.close(); }}>
    <header className="ui-dialog-header">
      <h2>{channel.name}</h2>
      <button type="button" className="icon-button" aria-label="关闭频道资料" onClick={() => dialog.current?.close()}>
        <Icon name="close" size={16} />
      </button>
    </header>
    <div className="ui-dialog-body">
      <p>{project ?? "当前项目"}{archived && " 已归档，只读"}</p>
      {channel.description && <p>{channel.description}</p>}
    </div>
  </dialog>;
}
