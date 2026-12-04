import { useLayoutEffect, useRef, useState } from "react";
import type { AppShellProps } from "./types";
import "./shell.css";

export function AppShell({
  projects, chat, context, page, pane, pageId, pageLabel, contextId, navigation, notice, narrow,
  onNavigate, onList, onChat,
}: AppShellProps) {
  const [projectsExpanded, setProjectsExpanded] = useState(true);
  const shell = useRef<HTMLDivElement>(null);
  const workspacePage = !!pageId;
  const projectsPage = !workspacePage && narrow && pane === "list";
  const projectsVisible = !workspacePage && (narrow ? projectsPage : projectsExpanded);
  const contextVisible = !workspacePage && !projectsPage && !!contextId;
  const chatVisible = !workspacePage && !projectsPage && !(narrow && contextVisible);
  const sectionId = workspacePage ? "workspace-page" : contextVisible ? "channel-context" :
    projectsVisible && pane === "list" ? "project-list" : "channel-chat";
  const destination = `${sectionId}:${pageId ?? contextId ?? ""}`;
  const previous = useRef(destination);

  useLayoutEffect(() => {
    if (previous.current === destination) return;
    previous.current = destination;
    shell.current?.querySelector<HTMLElement>(`#${sectionId}`)?.focus({ preventScroll: true });
  }, [destination, sectionId]);

  function openProjects() {
    if (narrow || workspacePage) {
      setProjectsExpanded(true);
      onList();
      return;
    }
    setProjectsExpanded(expanded => !expanded);
  }

  const workspaceLabel = pageLabel ?? navigation.find(item => item.id === pageId)?.label ?? "工作区";

  return <div ref={shell} className="ws-shell" data-context={contextVisible} data-projects={projectsVisible}>
    <a className="skip-link" href={`#${sectionId}`}>跳到当前内容</a>
    <nav className="ws-rail" aria-label="主导航">
      <div className="ws-rail-group">
        <button className="ws-rail-btn" aria-controls="project-list" aria-expanded={!narrow ? projectsVisible : undefined}
          aria-current={projectsPage ? "page" : undefined} onClick={openProjects}>项目</button>
        <button className="ws-rail-btn" aria-controls="channel-chat" aria-current={chatVisible ? "page" : undefined} onClick={onChat}>聊天</button>
      </div>
      <div className="ws-rail-group ws-rail-pages">
        {navigation.map(item => <div key={item.id} className="ws-rail-item">
          <button className="ws-rail-btn" aria-controls="workspace-page" aria-current={pageId === item.id ? "page" : undefined} onClick={() => onNavigate(item.id)}>{item.label}</button>
          {item.reminder && <span className="ws-rail-reminder" role="status" aria-label={`${item.label}：${item.reminder}`}>{item.reminder}</span>}
        </div>)}
      </div>
    </nav>
    <aside id="project-list" className="ws-sidebar" aria-label="项目列表" tabIndex={-1} hidden={!projectsVisible}>{projects}</aside>
    <main className="ws-main" hidden={projectsPage}>
      <section id="workspace-page" className="ws-global" aria-label={workspaceLabel} tabIndex={-1} hidden={!workspacePage}>{page}</section>
      <section id="channel-chat" className="im-chat" aria-label="频道聊天" tabIndex={-1} hidden={!chatVisible}>{chat}</section>
      <aside id="channel-context" className="im-context" aria-label="频道详情" tabIndex={-1} hidden={!contextVisible}>{context}</aside>
    </main>
    {notice}
  </div>;
}
