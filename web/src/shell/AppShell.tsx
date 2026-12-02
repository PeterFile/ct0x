import type { AppShellProps } from "./types";
import "./shell.css";

export function AppShell({ projects, chat, context, page, pane, pageId, contextId, navigation, journal, onNavigate, onList, onChat }: AppShellProps) {
  const global = !!pageId;
  return <div className="ws-shell" data-context={!!contextId} data-global={global} data-pane={pane}>
    <a className="skip-link" href={global ? "#workspace-page" : contextId ? "#channel-context" : pane === "list" ? "#project-list" : "#channel-chat"}>跳到当前内容</a>
    <nav className="ws-rail" aria-label="主导航">
      <div className="ws-rail-group">
        <button className="ws-rail-btn" aria-controls="project-list" aria-current={!global && pane === "list" ? "page" : undefined} onClick={onList}>项目</button>
        <button className="ws-rail-btn" aria-controls="channel-chat" aria-current={!global && pane === "chat" && !contextId ? "page" : undefined} onClick={onChat}>聊天</button>
      </div>
      <div className="ws-rail-group">
        {navigation.map(item => <div key={item.id} className="ws-rail-item">
          <button className="ws-rail-btn" aria-controls="workspace-page" aria-current={pageId === item.id ? "page" : undefined} onClick={() => onNavigate(item.id)}>{item.label}</button>
          {item.reminder && <span className="ws-rail-reminder" role="status" aria-label={`${item.label}：${item.reminder}`}>{item.reminder}</span>}
        </div>)}
        {journal}
      </div>
    </nav>
    <aside id="project-list" className="ws-sidebar" aria-label="项目列表" tabIndex={-1} hidden={global}>{projects}</aside>
    <main className="ws-main">
      <section id="workspace-page" className="ws-global" tabIndex={-1} hidden={!global}>{page}</section>
      <section id="channel-chat" className="im-chat" aria-label="频道聊天" tabIndex={-1} hidden={global}>{chat}</section>
      <aside id="channel-context" className="im-context" aria-label="频道详情" tabIndex={-1} hidden={global || !contextId}>{context}</aside>
    </main>
  </div>;
}
