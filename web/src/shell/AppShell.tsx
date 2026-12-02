import type { AppShellProps, ShellContext } from "./types";
import "./shell.css";

const contextItems: readonly { key: ShellContext; label: string; controls: string }[] = [
  { key: "members", label: "成员", controls: "im-members" },
  { key: "tasks", label: "任务", controls: "im-tasks" },
  { key: "history", label: "搜索", controls: "im-history" },
];

export function AppShell(props: AppShellProps) {
  const {
    slots,
    groupsProps,
    pane,
    context,
    globalPages,
    globalPage,
    onGlobalPage,
    onList,
    onChat,
    onContext,
    contextTriggers,
  } = props;
  const { className: groupsClassName, ...restGroupsProps } = groupsProps;
  const sidebarClassName = groupsClassName ? `ws-sidebar ${groupsClassName}` : "ws-sidebar";
  const inGlobal = globalPage !== null;

  return (
    <div
      className="ws-shell"
      data-context={context !== null}
      data-global={inGlobal}
      data-pane={pane}
    >
      {slots.skip}
      <nav className="ws-rail" aria-label="主导航">
        <div className="ws-rail-group">
          <button
            type="button"
            className="ws-rail-btn"
            aria-controls={groupsProps.id}
            aria-current={!inGlobal && pane === "list" && context === null ? "page" : undefined}
            onClick={onList}
          >
            群组
          </button>
          <button
            type="button"
            className="ws-rail-btn"
            aria-controls="im-chat"
            aria-current={!inGlobal && pane === "chat" && context === null ? "page" : undefined}
            onClick={onChat}
          >
            讨论
          </button>
          {contextItems.map(item => (
            <button
              key={item.key}
              type="button"
              ref={contextTriggers[item.key]}
              className="ws-rail-btn"
              aria-expanded={context === item.key}
              aria-controls={item.controls}
              onClick={() => onContext(item.key)}
            >
              {item.label}
            </button>
          ))}
        </div>
        <div className="ws-rail-group">
          {globalPages.map(page => (
            <div key={page.id} className="ws-rail-item">
              <button
                type="button"
                className="ws-rail-btn"
                aria-controls={page.id}
                aria-current={globalPage === page.id ? "page" : undefined}
                onClick={() => onGlobalPage(page.id)}
              >
                {page.label}
              </button>
              {page.reminder ? (
                <span className="ws-rail-reminder" role="status" aria-label={`${page.label}：${page.reminder}`}>
                  {page.reminder}
                </span>
              ) : null}
            </div>
          ))}
        </div>
      </nav>
      <aside className={sidebarClassName} {...restGroupsProps}>
        {slots.groups}
      </aside>
      <div className="ws-main">
        {globalPages.map(page => (
          <section
            key={page.id}
            id={page.id}
            className="ws-global"
            tabIndex={-1}
            aria-label={page.label}
            hidden={globalPage !== page.id}
          >
            {page.content}
          </section>
        ))}
        {slots.chat}
        {slots.context}
      </div>
    </div>
  );
}
