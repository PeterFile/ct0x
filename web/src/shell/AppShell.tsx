import { useLayoutEffect, useRef, useState } from "react";
import { Icon } from "../Icon";
import { Avatar } from "../Avatar";
import type { AppShellProps, ShellNavigation } from "./types";
import { PaneDivider } from "./PaneDivider";
import "./shell.css";

const connection = { connecting: "正在连接", live: "在线", offline: "正在重连" };

export function AppShell({
  inbox,
  projects, header, chat, subarea, context, page, pane, pageId, contextId, contextLabel, title, status, navigation, notice, layout,
  onNavigate, onList, onChat, onCloseSubarea,
  projectTools,
}: AppShellProps) {
  const shell = useRef<HTMLDivElement>(null);
  const settings = useRef<HTMLDialogElement>(null);
  const narrow = layout === "single";
  const listOnly = narrow && pane === "list";
  const projectsVisible = (layout === "full" || listOnly);
  const contextVisible = !pageId && !listOnly && !!contextId;
  const subareaVisible = !pageId && !narrow && !listOnly && !!subarea;
  const headerVisible = !listOnly && !!header && !(narrow && contextVisible);
  const chatVisible = !listOnly && !(narrow && contextVisible);
  const sectionId = pageId ? "workspace-page" : contextVisible ? "channel-context" : pane === "list" ? "project-list" : "channel-chat";
  const destination = `${sectionId}:${pageId ?? contextId ?? ""}:${chatVisible}`;
  const previous = useRef(destination);
  const origin = useRef<HTMLElement | null>(null);
  const returnRoute = useRef<string | undefined>(undefined);
  const [filter, setFilter] = useState("");
  const entries = navigation.filter(item => item.label.toLowerCase().includes(filter.trim().toLowerCase()));
  const workspace = entries.filter(item => ["inbox", "profiles", "usage", "skills", "providers"].includes(item.id));
  const recovery = entries.filter(item => ["runs", "reconcile", "journal"].includes(item.id));
  const workspaceLabel = navigation.find(item => item.id === pageId)?.label ?? "工作区";

  useLayoutEffect(() => {
    setFilter("");
    settings.current?.querySelector<HTMLElement>('[aria-current="page"]')?.scrollIntoView?.({ block: "nearest", inline: "nearest" });
  }, [pageId]);

  function captureOrigin(target: EventTarget | null) {
    if (target instanceof Element) {
      origin.current = target.closest(".channel-more")?.querySelector("summary") ?? target.closest("button, summary");
    }
  }

  function returnToChat() {
    returnRoute.current = pageId;
    onChat();
  }

  useLayoutEffect(() => {
    const viewport = window.visualViewport;
    const node = shell.current;
    if (!viewport || !node) return;
    const resize = () => {
      if (viewport.scale === 1 && viewport.height < window.innerHeight) {
        node.style.setProperty("--viewport-height", `${viewport.height}px`);
      } else {
        node.style.removeProperty("--viewport-height");
      }
    };
    resize();
    viewport.addEventListener("resize", resize);
    return () => viewport.removeEventListener("resize", resize);
  }, []);

  useLayoutEffect(() => {
    if (pageId && !settings.current?.open) settings.current?.showModal();
    if (previous.current === destination) return;
    previous.current = destination;
    if (!pageId && chatVisible && document.activeElement?.matches(".composer-line textarea")) return;
    if (!pageId && headerVisible && (contextId === "history" || sectionId === "channel-chat") && document.activeElement?.matches(".channel-search-input")) return;
    if (returnRoute.current) {
      const trigger = shell.current?.querySelector<HTMLElement>(`[data-route="${returnRoute.current}"]`)
        ?? shell.current?.querySelector<HTMLElement>('[data-route="providers"]');
      returnRoute.current = undefined;
      if (trigger && !trigger.closest("[hidden]")) {
        trigger.focus({ preventScroll: true });
        return;
      }
    }
    const section = shell.current?.querySelector<HTMLElement>(`#${sectionId}`);
    if (sectionId === "channel-chat" && origin.current && origin.current.getClientRects().length &&
      (section?.contains(origin.current) || origin.current.closest(".project-tools") || origin.current.closest(".im-header-slot"))) {
      origin.current.focus({ preventScroll: true });
      origin.current = null;
    } else if (section && !section.contains(document.activeElement)) {
      section.focus({ preventScroll: true });
    }
  }, [pageId, destination, sectionId, chatVisible, headerVisible, contextId]);

  function navButton(item: ShellNavigation, compact = false) {
    if (compact && item.id === "journal" && !item.reminder) return null;
    const detail = item.id === "inbox" ? "工作区内需要你答复的事项" : item.id === "journal" ? "等待系统回执的写入" : undefined;
    return <div key={item.id} className="workspace-link">
      <button type="button" aria-label={item.label} title={detail ?? item.label}
        aria-description={detail && (item.reminder ? `${detail}，${item.reminder} 项` : detail)}
        data-route={item.id} className={compact ? detail ? "notification-button" : "icon-button" : undefined}
        aria-current={pageId === item.id ? "page" : undefined} aria-controls="workspace-page" onClick={() => { setFilter(""); onNavigate(item.id); }}>
        <Icon name={item.id} size={16} />
        {(!compact || detail) && item.label}
        {item.reminder && <span className="notification-count" role="status" aria-live="off" aria-label={`${item.label}：${item.reminder}`}>{item.reminder}</span>}
      </button>
    </div>;
  }

  return <div ref={shell} className="ws-shell" data-layout={layout} data-workspace={!!pageId} data-context={contextVisible ? contextId : undefined}
    data-subarea-split={subareaVisible || undefined}
    onClickCapture={event => {
      if (event.target instanceof Element && event.target.closest(".project-tools")) {
        origin.current = event.target.closest("button");
      }
    }}
    onMouseDownCapture={event => {
      if (!narrow && event.target instanceof Element && document.activeElement?.matches(".composer-line textarea") &&
        event.target.closest(".channel-nav > button:not(.channel-search), .channel-tabs > button, .im-context-header > button, .history-header > button, .ops-title > button, .im-subarea-split-header > .subarea-split-actions > button")) event.preventDefault();
    }}
    onKeyDown={event => {
      if (event.nativeEvent.isComposing || event.nativeEvent.keyCode === 229) return;
      if (event.defaultPrevented || event.key !== "Escape") return;
      if (event.target instanceof Element && event.target.closest('dialog, [role="menu"], [role="listbox"], details[open] > summary, select')) return;
      if (pageId || contextVisible) {
        returnToChat();
      } else if (subareaVisible && onCloseSubarea) {
        const insideSubarea = event.target instanceof Element && !!event.target.closest("#subarea-split");
        onCloseSubarea();
        if (insideSubarea) shell.current?.querySelector<HTMLElement>("#channel-chat")?.focus({ preventScroll: true });
      }
    }}>
    <a className="skip-link" href={`#${sectionId}`}>跳到当前内容</a>
    <header className="ws-titlebar" aria-hidden={!!pageId}>
      <div className="ws-title"><Icon name={"folder"} size={15} /><span>{title}</span></div>
      {projectTools}
      <nav aria-label="工作区通知">
        {!pageId && navigation.filter(item => item.id === "journal").map(item => navButton(item, true))}
        {inbox}
      </nav>
    </header>
    <aside id="project-list" className="ws-sidebar" aria-hidden={!!pageId} aria-label="项目列表" tabIndex={-1} hidden={!projectsVisible}>
      {projects}
      <div className="ws-account">
        <div className="account-face" data-status={status}><Avatar kind="user" id="me" size={34} /></div>
        <div className="account-name"><strong>本地用户</strong><small>{connection[status]}</small></div>
        {navigation.filter(item => item.id === "profiles" || item.id === "runs" || item.id === "usage").map(item => navButton(item, true))}
        <button type="button" className="icon-button" data-route="providers" aria-label="工作区设置" title="工作区设置" onClick={() => onNavigate("providers")}><Icon name="settings" size={16} /></button>
      </div>
    </aside>
    {pageId && <dialog className="ui-dialog ws-settings" aria-label="工作区设置" ref={settings}
      onCancel={event => { event.preventDefault(); returnToChat(); }}>
      <header>
        <strong aria-hidden="true">{workspaceLabel}</strong>
        <button type="button" className="icon-button" aria-label="聊天" title="返回聊天" onClick={returnToChat}><Icon name="close" size={18} /></button>
      </header>
      <nav className="ws-settings-nav" aria-label="工作区导航">
        <div className="settings-identity">
          <Avatar kind="user" id="me" size={42} />
          <div><strong>本地用户</strong><small>{connection[status]}</small></div>
        </div>
        <div className="settings-search">
          <Icon name="search" size={16} />
          <input type="search" aria-label="搜索设置" placeholder="搜索设置" value={filter}
            onChange={event => setFilter(event.currentTarget.value)}
            onKeyDown={event => {
              if (event.nativeEvent.isComposing) return;
              if (event.key === "Escape" && filter) {
                event.preventDefault();
                setFilter("");
              } else if (event.key === "Enter" && filter.trim() && workspace.length + recovery.length === 1) {
                setFilter("");
                onNavigate((workspace[0] ?? recovery[0]).id);
              }
            }} />
        </div>
        {workspace.length > 0 && <h2>工作区</h2>}
        {workspace.map(item => navButton(item))}
        {recovery.length > 0 && <h2>运行与恢复</h2>}
        {recovery.map(item => navButton(item))}
        {!workspace.length && !recovery.length && <small role="status">没有匹配的设置</small>}
        <button type="button" className="back-to-list" aria-label="项目" onClick={onList}><Icon name="back" size={16} />返回项目</button>
      </nav>
      <section id="workspace-page" className="ws-global" key={pageId} aria-label={workspaceLabel} tabIndex={-1}>{page}</section>
    </dialog>}
    <main className="ws-main" aria-hidden={!!pageId} hidden={listOnly}>
      <div className="im-header-slot" hidden={!headerVisible} onClickCapture={event => captureOrigin(event.target)}>{header}</div>
      <section id="channel-chat" className="im-chat" aria-label="频道聊天" tabIndex={-1} hidden={!chatVisible}
        onClickCapture={event => captureOrigin(event.target)}>{chat}</section>
      {subareaVisible && <PaneDivider pane="subarea" />}
      {subareaVisible && subarea}
      {contextVisible && !narrow && <PaneDivider pane="context" />}
      <aside id="channel-context" className="im-context" aria-label="频道详情" tabIndex={-1} hidden={!contextVisible}>
        {contextLabel ? <section aria-label={contextLabel} key={contextId}>{context}</section> : context}
      </aside>
    </main>
    {notice}
  </div>;
}
