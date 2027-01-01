import { useLayoutEffect, useRef, useState } from "react";
import { createPortal } from "react-dom";
import { t } from "../../i18n/members";
import { api, errorText, request } from "../../api/client";
import type { AgentProfile, ProviderStatus } from "../../api/types";
import { Avatar, MemberName } from "../../Avatar";
import { Icon } from "../../Icon";
import { SettingsExit, useSettingsExit } from "../../shell/settingsExit";
import { AlertBanner } from "../../ui/Alert";
import { Badge } from "../../ui/Badge";
import { Button } from "../../ui/Button";
import { Dialog, useDialogExit } from "../../ui/Dialog";
import { EmptyState } from "../../ui/EmptyState";
import { Input } from "../../ui/Input";
import { Data } from "../../ui/ReadState";
import { matching, useProfileLink } from "./catalogLink";
import { ProfileEditor } from "./ProfileEditor";
import { ProfileSummary } from "./ProfileSummary";
import "./people.css";

type ProfileProps = {
  profiles?: AgentProfile[]; providers: ProviderStatus[]; error?: string; updating?: boolean; onMutation: () => void;
};

export function ProfileDialog({ onClose, trigger, ...props }: ProfileProps & {
  onClose: () => void; trigger?: HTMLElement | null;
}) {
  const { onDismiss: close, ...layer } = useDialogExit(onClose);
  const exit = useRef<((leave: () => void) => void) | null>(null);
  function leave(next: () => void) {
    if (exit.current) exit.current(next);
    else next();
  }
  useSettingsExit(leave);
  return createPortal(<Dialog {...layer} trigger={trigger} title={t("管理模板")} icon={false}
    className="profile-dialog" bodyClassName="bot-dialog" dismissOnBackdrop={false} onDismiss={() => leave(close)}>
    <SettingsExit.Provider value={exit}>
      <Profiles {...props} />
    </SettingsExit.Provider>
  </Dialog>, document.body);
}

function TemplateRole({ role, name }: { role: string; name: string }) {
  const [expanded, setExpanded] = useState(false);
  const first = role.split(/\r?\n/, 1)[0];
  const content = useRef<HTMLSpanElement>(null);
  const [clipped, setClipped] = useState(false);
  useLayoutEffect(() => {
    if (expanded || first !== role) return;
    const node = content.current!;
    const measure = () => setClipped(node.scrollHeight > node.clientHeight);
    measure();
    if (typeof ResizeObserver === "undefined") return;
    const observer = new ResizeObserver(measure);
    observer.observe(node);
    return () => observer.disconnect();
  }, [first, role, expanded]);
  return <p data-expanded={expanded}><span ref={content}>{expanded ? role : first}</span>
    {(clipped || first !== role) && <Button type="button" variant="link" aria-expanded={expanded} aria-description={name}
      onClick={() => setExpanded(current => !current)}>{expanded ? t("收起角色") : t("展开角色")}</Button>}
  </p>;
}

export function Profiles({ profiles, providers, error, updating, onMutation }: ProfileProps) {
  const link = useProfileLink();
  const [editor, setEditor] = useState<AgentProfile | "create" | null>(link.target === "new" ? "create" : null);
  const [missing, setMissing] = useState(false);
  const [archiving, setArchiving] = useState("");
  const [archived, setArchived] = useState<ReadonlySet<string>>(new Set());
  const shown = profiles?.filter(profile => !archived.has(profile.id));
  const canCreate = !!profiles || updating && !error && archived.size > 0;
  const matches = matching(shown, providers, link.query);
  const create = useRef<HTMLButtonElement>(null);
  const editTrigger = useRef<HTMLButtonElement>(null);
  const results = useRef<HTMLDivElement>(null);
  const [returning, setReturning] = useState<string>();
  const source = useRef<HTMLButtonElement>(null);
  const cancel = useRef<HTMLButtonElement>(null);
  const confirmation = useRef<HTMLDivElement>(null);
  const [busy, setBusy] = useState(false);
  const [failure, setFailure] = useState("");
  const editing = editor && editor !== "create" ? editor : undefined;
  const latest = editing && profiles?.find(item => item.id === editing.id && !item.archived_at);
  const path = `${api}/agent-profiles`;

  useLayoutEffect(() => {
    if (!link.target || editor || !profiles || error || updating) return;
    const profile = profiles.find(item => item.id === link.target && !item.archived_at);
    if (profile) setEditor(profile);
    else { setMissing(true); link.open(); }
  }, [link.target, editor, profiles, error, updating]);

  useLayoutEffect(() => {
    if (archiving && confirmation.current) {
      if (busy) confirmation.current.focus({ preventScroll: true });
      else cancel.current?.focus();
    } else if (source.current) {
      if (busy) return results.current?.focus({ preventScroll: true });
      if (!source.current.isConnected) (create.current ?? results.current)?.focus();
      source.current = null;
    }
  }, [archiving, busy, profiles]);

  useLayoutEffect(() => {
    if (returning !== undefined && !editor) {
      (editTrigger.current ?? create.current ?? results.current?.querySelector("button"))?.focus();
      setReturning(undefined);
    }
  }, [returning, editor]);

  function dismissArchive() {
    setFailure("");
    setArchiving("");
    source.current?.focus({ preventScroll: true });
  }

  async function mutate(operation: () => Promise<AgentProfile>) {
    if (busy) return;
    setBusy(true);
    setFailure("");
    try {
      await operation();
      if (archiving) setArchived(previous => new Set(previous).add(archiving));
      setEditor(null);
      setArchiving("");
      onMutation();
    } catch (error) { setFailure(errorText(error)); }
    finally { setBusy(false); }
  }

  function open(value: typeof editor) {
    setMissing(false);
    link.open(value === "create" ? "new" : value?.id);
    if (!value) setReturning(editing?.id ?? "");
    setEditor(value);
    setArchiving("");
    setFailure("");
  }

  return <div className="ws-stack profiles">
    {!editor && canCreate && <div className="page-heading profile-list-heading">
      {!!shown?.length && <Input className="catalog-search" type="search" aria-label={t("搜索模板")} placeholder={t("搜索名称、角色或模型")}
        leadingIcon={<Icon name="search" size={16} />} clearable value={link.query} disabled={busy}
        onValueChange={value => { setArchiving(""); setFailure(""); link.setQuery(value); }} />}
      <Button type="button" ref={create} variant="primary" disabled={busy} onClick={() => open("create")}>
        <Icon name="plus" size={16} />{t("新建模板")}
      </Button>
    </div>}
    <div className="ws-stack catalog-results" ref={results} role="group" aria-label={t("预设模板列表")} tabIndex={-1}>
      {missing && <AlertBanner variant="warning" size="sm" title={t("原模板已不可用，请重新选择或新建模板。")} />}
      {error && <AlertBanner variant="danger" size="sm"
        title={t("模板读取失败：{0}{1}", error, profiles ? t(" 当前列表可能未更新。") : "")}
        action={{ label: updating ? t("正在读取…") : t("重新读取模板"), disabled: updating || busy, onClick: () => {
          results.current?.focus({ preventScroll: true });
          onMutation();
        } }} />}
      {editor && <ProfileEditor kind="template" record={editing} providers={providers}
        blocked={editing && (updating || error ? <p role="status">{t("模板尚未核实，请在核实后保存。")}</p> :
          latest?.updated_at !== editing.updated_at && <p role="alert">{t("模板已变更或不可用。请保留所需内容，返回列表后重新选择。")}</p>)}
        close={() => open(null)} saved={() => { link.setQuery(""); open(null); onMutation(); }} />}
      {!editor && !!shown?.length && !matches.length && <EmptyState compact announce={false}
        variant="no-results" title={t("没有匹配的模板")} secondaryAction={{ label: t("清除筛选"), onClick: () => link.setQuery("") }} />}
      {!editor && !!matches.length && <div className="profile-list">
        {matches.map(profile => <article key={profile.id} className="profile-row" aria-label={profile.name}
          data-archived={!!profile.archived_at} data-confirming={archiving === profile.id || undefined}>
          <div className="profile-identity">
            <Avatar id={profile.id} size={32} />
            <div><MemberName id={profile.id}>{profile.name}</MemberName>
              {profile.role && <TemplateRole name={profile.name} role={profile.role} />}
            </div>
          </div>
          <div className="profile-provider">
            <ProfileSummary profile={profile} providers={providers} />
          </div>
          {profile.archived_at ? <span className="profile-archived"><Badge>{t("已归档")}</Badge></span> : <div className="member-actions">
            <Button variant="icon" aria-label={t("归档")} aria-description={profile.name} aria-expanded={archiving === profile.id}
              data-tip={t("归档")} disabled={busy} onClick={event => {
                if (archiving === profile.id) return dismissArchive();
                source.current = event.currentTarget;
                setFailure("");
                setArchiving(profile.id);
              }}><Icon name="archive" size={17} /></Button>
            <Button variant="icon" className="profile-edit" ref={returning === profile.id ? editTrigger : undefined} aria-label={t("编辑模板")} aria-description={profile.name}
              data-tip={t("编辑")} disabled={busy} onClick={() => open(profile)}><Icon name="chevronRight" size={17} /></Button>
          </div>}
          {archiving === profile.id && !profile.archived_at && <div className="people-confirm" role="group"
            ref={confirmation} tabIndex={-1} aria-busy={busy}
            aria-label={t("归档模板「{0}」", profile.name)} onKeyDown={event => {
              if (event.key !== "Escape" || event.nativeEvent.isComposing || event.nativeEvent.keyCode === 229) return;
              event.preventDefault();
              event.stopPropagation();
              if (!busy) dismissArchive();
            }}>
            {failure ? <p role="alert">{t("归档「{0}」时出错：{1}", profile.name, failure)}</p> : <p>{t("归档「{0}」？", profile.name)}</p>}
            <p>{t("归档后，新建 Bot 和添加成员时将无法再选择此模板。已有成员和 Bot 不受影响。")}</p>
            <div className="button-row">
              <Button type="button" variant="secondary" ref={cancel} disabled={busy} onClick={dismissArchive}>{t("取消")}</Button>
              <Button type="button" variant="destructive" disabled={busy} onClick={() => void mutate(() => request<AgentProfile>(`${path}/${encodeURIComponent(profile.id)}`, { method: "DELETE" }))}>{t("确认归档")}</Button>
            </div>
          </div>}
        </article>)}
      </div>}
      {!editor && !error && !profiles && <Data label={t("预设模板")} skeleton="rows" data={undefined} />}
      {!editor && !error && shown?.length === 0 && <EmptyState announce={false} title={t("暂无预设模板")} />}
    </div>
  </div>;
}
