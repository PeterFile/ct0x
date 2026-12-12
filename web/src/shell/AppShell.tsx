import { useLayoutEffect, useRef } from "react";
import { Icon } from "../Icon";
import { Avatar } from "../Avatar";
import type { AppShellProps, ShellNavigation } from "./types";
import "./shell.css";

const connection = { connecting: "正在连接", live: "在线", offline: "正在重连" };

export function AppShell({
  projects, chat, context, page, pane, pageId, contextId, contextLabel, title, status, navigation, notice, narrow,
  onNavigate, onList, onChat,
}: AppShellProps) {
  const shell = useRef<HTMLDivElement>(null);
  const listOnly = narrow && pane === "list";
  const projectsVisible = !pageId && (!narrow || listOnly);
  const contextVisible = !pageId && !listOnly && !!contextId;
  const chatVisible = !pageId && !listOnly && !(narrow && contextVisible);
  const sectionId = pageId ? "workspace-page" : contextVisible ? "channel-context" : listOnly ? "project-list" : "channel-chat";
  const destination = `${sectionId}:${pageId ?? contextId ?? ""}`;
  const previous = useRef(destination);
  const origin = useRef<HTMLElement | null>(null);
  const workspaceLabel = navigation.find(item => item.id === pageId)?.label ?? "工作区";

  useLayoutEffect(() => {
    if (previous.current === destination) return;
    previous.current = destination;
    const section = shell.current?.querySelector<HTMLElement>(`#${sectionId}`);
    if (sectionId === "channel-chat" && origin.current && section?.contains(origin.current) && origin.current.getClientRects().length) {
      origin.current.focus({ preventScroll: true });
      origin.current = null;
    } else if (section && !section.contains(document.activeElement)) {
      section.focus({ preventScroll: true });
    }
  }, [destination, sectionId]);

  function navButton(item: ShellNavigation, compact = false) {
    return <div key={item.id} className="workspace-link">
      <button type="button" aria-label={item.label} title={item.label} className={compact ? "icon-button" : undefined}
        aria-current={pageId === item.id ? "page" : undefined} aria-controls="workspace-page" onClick={() => onNavigate(item.id)}>
        <Icon name={item.id} size={compact ? 18 : 20} />
        {!compact && item.label}
      </button>
      {item.reminder && <span className="notification-count" role="status" aria-label={`${item.label}：${item.reminder}`}>{item.reminder}</span>}
    </div>;
  }

  return <div ref={shell} className="ws-shell" data-workspace={!!pageId} data-context={contextVisible ? contextId : undefined}
    onKeyDown={event => {
      if (event.defaultPrevented || event.key !== "Escape" || (!pageId && !contextVisible)) return;
      if (event.target instanceof Element && event.target.closest('dialog, [role="menu"], [role="listbox"], details[open] > summary, select')) return;
      onChat();
    }}>
    <a className="skip-link" href={`#${sectionId}`}>跳到当前内容</a>
    {(!narrow || projectsVisible || pageId) && <header className="ws-titlebar">
      <div className="ws-title"><Icon name={pageId ? "settings" : "folder"} size={15} /><span>{pageId ? "工作区" : title}</span></div>
      {!pageId && <nav aria-label="工作区通知">
        {navigation.filter(item => item.id === "inbox" || item.id === "journal").map(item => navButton(item, true))}
      </nav>}
      {pageId && <button type="button" className="icon-button" aria-label="聊天" title="返回聊天" onClick={onChat}><Icon name="close" /></button>}
    </header>}
    <aside id="project-list" className="ws-sidebar" aria-label="项目列表" tabIndex={-1} hidden={!projectsVisible}>
      {projects}
      <div className="ws-account">
        <div className="account-face" data-status={status}><Avatar kind="user" id="me" size={34} /></div>
        <div className="account-name"><strong>本地用户</strong><small>{connection[status]}</small></div>
        {navigation.filter(item => item.id === "profiles" || item.id === "runs").map(item => navButton(item, true))}
        <button type="button" className="icon-button" aria-label="工作区设置" title="工作区设置" onClick={() => onNavigate("providers")}><Icon name="settings" /></button>
      </div>
    </aside>
    {pageId && <nav className="ws-settings-nav" aria-label="工作区导航">
      <button type="button" className="back-to-list" aria-label="项目" onClick={onList}><Icon name="back" />返回项目</button>
      {navigation.map(item => navButton(item))}
    </nav>}
    <main className="ws-main" hidden={!pageId && listOnly}>
      <section id="workspace-page" className="ws-global" key={pageId} aria-label={workspaceLabel} tabIndex={-1} hidden={!pageId}>{page}</section>
      <section id="channel-chat" className="im-chat" aria-label="频道聊天" tabIndex={-1} hidden={!chatVisible}
        onClickCapture={event => {
          if (event.target instanceof Element) origin.current = event.target.closest("button, summary");
        }}>{chat}</section>
      <aside id="channel-context" className="im-context" aria-label="频道详情" tabIndex={-1} hidden={!contextVisible}>
        {contextLabel ? <section aria-label={contextLabel} key={contextId}>{context}</section> : context}
      </aside>
    </main>
    {notice}
  </div>;
}
