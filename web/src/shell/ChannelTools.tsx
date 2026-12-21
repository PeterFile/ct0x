import { useCallback, useLayoutEffect, useRef, useState } from "react";
import type { Channel } from "../api/types";
import { Icon } from "../Icon";
import { ContextMenu } from "../ui/ContextMenu";

const projectPages = ["changes", "experiences", "skills"] as const;
type ProjectPage = typeof projectPages[number];

export function useChannelSpace() {
  const [space, setSpace] = useState<"wide" | "compact" | "narrow">("wide");
  const measure = useCallback((header: HTMLElement | null) => {
    if (!header || typeof ResizeObserver === "undefined") return;
    const update = (width: number) => {
      if (width > 0) setSpace(width < 500 ? "narrow" : width < 670 ? "compact" : "wide");
    };
    update(header.getBoundingClientRect().width);
    const observer = new ResizeObserver(() => update(header.getBoundingClientRect().width));
    observer.observe(header);
    return () => observer.disconnect();
  }, []);
  return { measure, space };
}

export function ProjectTools({ compact, labels, current, select }: {
  compact: boolean;
  labels: Record<ProjectPage, string>;
  current?: string;
  select: (page: ProjectPage) => void;
}) {
  const trigger = useRef<HTMLButtonElement>(null);
  const [menu, setMenu] = useState<{ x: number; y: number }>();
  const active = projectPages.find(id => id === current);
  useLayoutEffect(() => {
    if (!compact) setMenu(undefined);
  }, [compact]);
  return <section className="project-tools" aria-label="项目资料">
    {compact ? <button type="button" className="icon-button project-tools-toggle" ref={trigger}
      aria-label="项目资料" aria-haspopup="menu" aria-expanded={!!menu} data-current={!!active || undefined}
      aria-description={active ? "当前为" + labels[active] : undefined} data-tip={active ? "项目资料 · " + labels[active] : "项目资料"}
      onClick={event => {
        const rect = event.currentTarget.getBoundingClientRect();
        setMenu(menu ? undefined : { x: rect.left, y: rect.bottom + 5 });
      }}>
      <Icon name={active ?? "folder"} size={16} />
      <span>{active ? labels[active].slice(2) : "资料"}</span>
      <Icon name="down" size={12} />
    </button> : projectPages.map(id => <button key={id} type="button" className="icon-button"
      aria-label={"查看" + labels[id]} data-tip={labels[id]} aria-controls="channel-context"
      aria-expanded={id === current} onClick={() => select(id)}>
      <Icon name={id} size={16} />
    </button>)}
    {compact && menu && <ContextMenu {...menu} anchor={trigger.current} label="项目资料"
      groups={[projectPages.map(id => ({
        id, label: labels[id], icon: id, current: id === current, hint: id === current ? "当前页" : undefined,
        onSelect: () => select(id),
      }))]}
      onClose={reason => {
        setMenu(undefined);
        if (reason !== "dismiss") trigger.current?.focus({ preventScroll: true });
      }} />}
  </section>;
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
      <p>{project ?? "当前项目"}{archived && " · 已归档，只读"}</p>
      {channel.description && <p>{channel.description}</p>}
    </div>
  </dialog>;
}
