import { useLayoutEffect, useRef, useState } from "react";
import { QuotaShortcut } from "../features/accounts/QuotaMonitor";
import { Icon } from "../Icon";
import { Input } from "../ui/Input";
import type { AppShellProps, ShellNavigation } from "./types";
import { PaneDivider } from "./PaneDivider";
import { SettingsExit } from "./settingsExit";
import { Badge } from "../ui/Badge";
import { Button } from "../ui/Button";
import { DialogSurface } from "../ui/Dialog";
import "./shell.css";

export const journalHint = "本浏览器等待系统回执的写入";
const connection = { connecting: "正在连接", offline: "连接中断，正在重连" } as const;

export function AppShell({
  projects, projectsVisible, onDismissDrawer, header, chat, chatLabel, subarea, context, page, pane, pageId, contextId, contextLabel, status, navigation, alerts, notice, layout,
  onNavigate, onList, onChat, onUseChat, onCloseSubarea, settingsExit,
}: AppShellProps) {
  const shell = useRef<HTMLDivElement>(null);
  const settings = useRef<HTMLDialogElement>(null);
  const localExit = useRef<((leave: () => void) => void) | null>(null);
  const exit = settingsExit ?? localExit;
  const narrow = layout === "single";
  const listOnly = narrow && projectsVisible;
  const drawer = layout === "split" && projectsVisible;
  const sidebarStatus = projectsVisible && (listOnly || drawer || status === "connecting");
  const contextVisible = !pageId && !listOnly && !!contextId;
  const subareaVisible = !pageId && !narrow && !listOnly && !!subarea;
  const headerVisible = !listOnly && !!header && !(narrow && contextVisible);
  const chatVisible = !listOnly && !(narrow && contextVisible);
  const sectionId = pageId ? "workspace-page" : drawer ? "project-list" : contextVisible ? "channel-context" :
    pane === "list" && projectsVisible ? "project-list" : "channel-chat";
  const destination = `${sectionId}:${pageId ?? contextId ?? ""}:${chatVisible}`;
  const previous = useRef({ destination, listOnly });
  const origin = useRef<HTMLElement | null>(null);
  const returnRoute = useRef<string | undefined>(undefined);
  const [filter, setFilter] = useState("");
  const [navigationOpen, setNavigationOpen] = useState(false);
  const navigationButton = useRef<HTMLButtonElement>(null);
  const skipNavigation = useRef(false);
  const search = useRef<HTMLInputElement>(null);
  const term = filter.trim().toLowerCase();
  const entries = navigation.filter(item => item.label.toLowerCase().includes(term) ||
    item.id === "remote" && "局域网配对设备扫码".includes(term) || item.id === "reconcile" && "执行对账".includes(term) || item.id === "skills" && "全局技能库".includes(term));
  const workspace = entries.filter(item => ["schedules", "inbox", "bots", "profiles", "usage", "skills", "providers", "accounts", "remote"].includes(item.id));
  const recovery = entries.filter(item => ["runs", "reconcile", "journal"].includes(item.id));
  const workspaceLabel = pageId === "skills" ? "全局技能库" : navigation.find(item => item.id === pageId)?.label ?? "工作区";

  useLayoutEffect(() => {
    setFilter("");
    setNavigationOpen(false);
    settings.current?.querySelector<HTMLElement>('[aria-current="page"]')?.scrollIntoView?.({ block: "nearest", inline: "nearest" });
  }, [pageId]);

  useLayoutEffect(() => {
    if (skipNavigation.current && !navigationOpen) {
      skipNavigation.current = false;
      settings.current?.querySelector<HTMLElement>("#workspace-page")?.focus({ preventScroll: true });
    }
    if (!narrow) setNavigationOpen(false);
    else if (navigationOpen) settings.current?.querySelector<HTMLButtonElement>('[aria-current="page"]')?.focus();
  }, [narrow, navigationOpen]);

  function dismissNavigation() {
    setFilter("");
    setNavigationOpen(false);
    navigationButton.current?.focus();
  }

  function choosePage(id: string) {
    if (narrow) dismissNavigation();
    else setFilter("");
    if (id === pageId) onNavigate(id);
    else leavePage(() => onNavigate(id));
  }

  function leavePage(leave: () => void) {
    if (exit.current) exit.current(leave);
    else leave();
  }

  function captureOrigin(target: EventTarget | null) {
    if (target instanceof Element && !target.closest('[role="menu"]')) {
      origin.current = target.closest("button, summary");
    }
  }

  function returnToChat() {
    if (navigationOpen) dismissNavigation();
    leavePage(() => {
      returnRoute.current = pageId;
      onChat();
    });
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
    const prior = previous.current;
    previous.current = { destination, listOnly };
    if (prior.destination === destination) return;
    if (!pageId && prior.listOnly && projectsVisible && document.activeElement?.closest("#project-list")) return;
    if (!pageId && chatVisible && document.activeElement?.matches(".composer-line textarea")) return;
    if (!pageId && headerVisible && (contextId === "history" || sectionId === "channel-chat") && document.activeElement?.matches(".channel-search-input input")) return;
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
      (section?.contains(origin.current) || origin.current.closest(".im-header-slot"))) {
      origin.current.focus({ preventScroll: true });
      origin.current = null;
    } else if (section && !section.contains(document.activeElement)) {
      section.focus({ preventScroll: true });
    }
  }, [pageId, destination, sectionId, chatVisible, headerVisible, contextId, listOnly, projectsVisible]);

  function navButton(item: ShellNavigation) {
    const detail = item.id === "inbox" ? "工作区内需要你答复的事项" : item.id === "journal" ? journalHint : undefined;
    return <div key={item.id} className="workspace-link">
      <button type="button" aria-label={item.label}
        aria-description={detail && (item.reminder ? `${detail}，${item.reminder} 项` : detail)}
        data-route={item.id}
        aria-current={pageId === item.id ? "page" : undefined} aria-controls="workspace-page" onClick={() => choosePage(item.id)}>
        <Icon name={item.id} size={15} />
        <span>{item.label}</span>
        {entries.length === 1 && filter.trim() && <kbd>Enter</kbd>}
        {item.reminder && <span className="notification-count" role="status" aria-live="off" aria-label={`${item.label}：${item.reminder}`}>{item.reminder}</span>}
      </button>
    </div>;
  }

  const skip = <a className="skip-link" href={`#${sectionId}`} onClick={event => {
    event.preventDefault();
    if (navigationOpen) {
      skipNavigation.current = true;
      setFilter("");
      setNavigationOpen(false);
    } else {
      shell.current?.querySelector<HTMLElement>(`#${sectionId}`)?.focus({ preventScroll: true });
    }
  }}>跳到当前内容</a>;

  return <div ref={shell} className="ws-shell" data-layout={layout} data-workspace={!!pageId} data-context={contextVisible ? contextId : undefined}
    data-subarea-split={subareaVisible || undefined} data-sidebar={drawer ? "drawer" : projectsVisible ? "open" : "hidden"}
    onMouseDownCapture={event => {
      if (!narrow && event.target instanceof Element && document.activeElement?.matches(".composer-line textarea") &&
        event.target.closest(".channel-nav > button:not(.channel-search), .channel-tabs > button, .im-context-header > button, .history-header > button, .ops-title > button, .im-subarea-split-header > .subarea-split-actions > button")) event.preventDefault();
    }}
    onKeyDown={event => {
      if (event.nativeEvent.isComposing || event.nativeEvent.keyCode === 229) return;
      if (event.defaultPrevented || event.key !== "Escape") return;
      if (event.target instanceof Element && event.target.closest('dialog, [role="menu"], [role="listbox"], details[open] > summary, select')) return;
      if (drawer && !pageId) {
        event.preventDefault();
        onDismissDrawer?.();
      } else if (pageId || contextVisible) {
        returnToChat();
      } else if (subareaVisible && onCloseSubarea) {
        const insideSubarea = event.target instanceof Element && !!event.target.closest("#subarea-split");
        onCloseSubarea();
        if (insideSubarea) shell.current?.querySelector<HTMLElement>("#channel-chat")?.focus({ preventScroll: true });
      }
    }}>
    {!pageId && skip}
    {drawer && <div className="ws-sidebar-dismiss" onClick={onDismissDrawer} />}
    <aside id="project-list" className="ws-sidebar" aria-hidden={!!pageId} aria-label="项目列表" tabIndex={-1} hidden={!projectsVisible}>
      {projects}
      <div className="ws-utility" role="navigation" aria-label="工作区工具">
        <Button type="button" variant="icon" className="ws-utility-settings" data-route="providers" aria-label="工作区设置" data-tip="设置" onClick={() => onNavigate("providers")}>
          <Icon name="settings" size={15} />
        </Button>
        <QuotaShortcut onNavigate={onNavigate} />
        {status !== "live" && sidebarStatus &&
          <Badge size="sm" tone="warning" className="ws-connection-pill" data-status={status} role="status">{connection[status]}</Badge>}
      </div>
    </aside>
    {pageId && <DialogSurface open className="ui-dialog ws-settings" aria-label="工作区设置" ref={settings}
      dismissOnBackdrop={false} onDismiss={navigationOpen ? dismissNavigation : returnToChat}>
      {skip}
      <header>
        {narrow ? <Button type="button" variant="ghost" size="sm" className="settings-switch" ref={navigationButton}
          aria-expanded={navigationOpen} aria-controls="settings-navigation"
          onClick={() => navigationOpen ? dismissNavigation() : setNavigationOpen(true)}>
          {workspaceLabel}<Icon name="down" size={14} />
        </Button> : <strong aria-hidden="true">{workspaceLabel}</strong>}
        <Button type="button" variant="icon" aria-label="关闭设置，返回聊天" onClick={returnToChat}><Icon name="close" size={16} /></Button>
      </header>
      {narrow && navigationOpen && <div className="settings-dismiss" onClick={dismissNavigation} />}
      <nav id="settings-navigation" className="ws-settings-nav" aria-label="工作区导航" hidden={narrow && !navigationOpen}>
        <div className="settings-identity">
          <strong>工作区设置</strong>
        </div>
        <label htmlFor="settings-query">查找设置项</label>
        <Input type="search" size="sm" ref={search} id="settings-query" value={filter} className="settings-search"
          leadingIcon={<Icon name="search" size={14} />} aria-describedby={entries.length ? undefined : "settings-no-match"}
          onValueChange={setFilter}
          onKeyDown={event => {
            if (event.nativeEvent.isComposing || event.nativeEvent.keyCode === 229) return;
            if (event.key === "Escape" && filter) {
              event.preventDefault();
              setFilter("");
            } else if (event.key === "Enter" && filter.trim() && workspace.length + recovery.length === 1) {
              event.preventDefault();
              choosePage((workspace[0] ?? recovery[0]).id);
            }
          }} />
        {workspace.length > 0 && <h2>工作区</h2>}
        {workspace.map(item => navButton(item))}
        {recovery.length > 0 && <h2>运行与恢复</h2>}
        {recovery.map(item => navButton(item))}
        {!entries.length && <>
          <small role="status" id="settings-no-match">未找到匹配的设置项</small>
          <Button type="button" variant="ghost" size="sm" onClick={() => { setFilter(""); search.current?.focus(); }}>清除筛选</Button>
        </>}
        <Button type="button" variant="ghost" size="sm" className="back-to-list" aria-label="项目" onClick={() => {
          if (navigationOpen) dismissNavigation();
          leavePage(onList);
        }}><Icon name="back" size={14} />返回项目</Button>
      </nav>
      <section id="workspace-page" className="ws-global" key={pageId} aria-label={workspaceLabel} inert={narrow && navigationOpen} tabIndex={-1}>
        {status === "offline" && <p className="connection-warning" role="status">{connection.offline}</p>}
        <SettingsExit.Provider value={exit}>{page}</SettingsExit.Provider>
      </section>
    </DialogSurface>}
    <main className="ws-main" aria-hidden={!!pageId || drawer} inert={drawer} hidden={listOnly}>
      <div className="im-header-slot" hidden={!headerVisible} onClickCapture={event => captureOrigin(event.target)}>{header}</div>
      <section id="channel-chat" className="im-chat" aria-label={chatLabel ?? "频道聊天"} tabIndex={-1} hidden={!chatVisible}
        onFocusCapture={event => { if (event.currentTarget !== event.target) onUseChat?.(); }}
        onClickCapture={event => { captureOrigin(event.target); onUseChat?.(); }}>
        {status !== "live" && !sidebarStatus && chatVisible && !pageId &&
          <p className="connection-warning" role="status">{connection[status]}</p>}
        {!projectsVisible && chatVisible && alerts}
        {chat}
      </section>
      {subareaVisible && <PaneDivider pane="subarea" />}
      {subareaVisible && subarea}
      {contextVisible && !narrow && <PaneDivider pane="context" />}
      <aside id="channel-context" className="im-context" aria-label="频道详情" tabIndex={-1} hidden={!contextVisible}>
        {status !== "live" && narrow && contextVisible && <p className="connection-warning" role="status">{connection[status]}</p>}
        {!projectsVisible && narrow && contextVisible && alerts}
        {contextLabel ? <section aria-label={contextLabel} key={contextId}>{context}</section> : context}
      </aside>
    </main>
    <div className="ws-notices">{notice}</div>
  </div>;
}
