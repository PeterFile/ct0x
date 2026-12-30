import { t } from "../../i18n/workspace";
import { useId, useMemo, useRef, useState } from "react";
import { createPortal } from "react-dom";
import { channelPath, errorText, quickChannelsPath, request } from "../../api/client";
import { maxBotGroupMembers, minBotGroupMembers, type Channel, type ConversationIndex, type Project, type QuickChannelInput } from "../../api/types";
import { SegmentedControl } from "../../ui/SegmentedControl";
import { Input } from "../../ui/Input";
import { Icon } from "../../Icon";
import { AlertBanner } from "../../ui/Alert";
import { Button } from "../../ui/Button";
import { Dialog, useDialogEntry, useDialogExit } from "../../ui/Dialog";
import { Select } from "../../ui/Select";
import { DirectoryField } from "../directories/DirectoryField";
import { BotPortrait } from "../members/Bots";
import "./quick-channel.css";

type Entry = { trigger: HTMLButtonElement; projectId: string };

type Props = {
  projects?: Project[];
  conversations?: ConversationIndex;
  removedScopes: ReadonlySet<string>;
  updating?: boolean;
  error?: string;
  onRefresh: () => void;
  onCreated: (channel: Channel) => void;
};

function lastProject(index: ConversationIndex | undefined, projects: Project[], removed: ReadonlySet<string>) {
  const available = new Map(projects.map(project => [project.id, project]));
  let latest = "";
  let target: Project | undefined;
  for (const item of index?.items ?? []) {
    const { channel } = item;
    if (!channel || channel.archived_at || !item.last_user_message_at) continue;
    const at = item.last_user_message_at.replace(/Z$/, "");
    if (at <= latest || removed.has(channelPath({ project_id: channel.project_id, channel_id: channel.id }))) continue;
    const project = available.get(channel.project_id);
    if (project) {
      latest = at;
      target = project;
    }
  }
  return target;
}

export function QuickChannel({ projects, conversations, removedScopes, updating, error, onRefresh, onCreated }: Props) {
  const choices = useMemo(() => projects?.filter(project => !project.archived_at && !project.unassigned) ?? [], [projects]);
  const recent = useMemo(() => lastProject(conversations, choices, removedScopes), [conversations, choices, removedScopes]);
  const [entry, show, key] = useDialogEntry<Entry>();
  const [busy, setBusy] = useState(false);
  const [failure, setFailure] = useState("");
  const loading = !error && (updating || !projects || !conversations);

  function choose(trigger: HTMLButtonElement) {
    setFailure("");
    show({ trigger, projectId: recent?.id ?? "" });
  }

  async function create(input: QuickChannelInput, dismiss?: () => void) {
    if (busy || error || loading) return;
    setBusy(true);
    setFailure("");
    try {
      const channel = await request<Channel>(quickChannelsPath, { method: "POST", body: input });
      dismiss?.();
      onCreated(channel);
    } catch (err) {
      setFailure(errorText(err));
    } finally {
      setBusy(false);
    }
  }

  return <>
    <div className="quick-channel-row">
      <Button variant="link" className="notification-button" disabled={busy || loading}
        aria-haspopup={recent && !error ? undefined : "dialog"}
        aria-description={recent && !error ? t("在「{0}」中新建频道", recent.name) : undefined}
        onClick={event => recent && !error ? void create({ project_id: recent.id }) : choose(event.currentTarget)}>
        <Icon name="plus" size={15} />{t("新建")}
      </Button>
      <Button variant="icon" aria-label={t("选择项目和成员")} aria-description={t("自定义频道或创建群聊")} aria-haspopup="dialog" data-tip={t("自定义")} disabled={busy}
        onClick={event => choose(event.currentTarget)}><Icon name="down" size={14} /></Button>
    </div>
    {!entry && failure && <AlertBanner variant="danger" size="sm" title={failure} dismissible onOpenChange={() => setFailure("")} />}
    {entry && createPortal(<QuickChannelForm key={key} entry={entry} choices={choices} conversations={conversations}
      busy={busy} loading={loading} failure={failure} error={error} onRefresh={onRefresh}
      create={create} onClose={() => { show(undefined); setFailure(""); }} />, document.body)}
  </>;
}

function QuickChannelForm({ entry, choices, conversations, busy, loading, failure, error, onRefresh, create, onClose }:
  Pick<Props, "conversations" | "error" | "onRefresh"> & {
    entry: Entry; choices: Project[]; busy: boolean; loading: boolean; failure: string;
    create: (input: QuickChannelInput, dismiss: () => void) => void; onClose: () => void;
  }) {
  const dialog = useDialogExit(onClose);
  const [target, setTarget] = useState(entry.projectId);
  const [kind, setKind] = useState<"channel" | "group">("channel");
  const [groupName, setGroupName] = useState("");
  const group = kind === "group";
  const [folder, setFolder] = useState("");
  const [members, setMembers] = useState<string[]>([]);
  const projectSelect = useRef<HTMLSelectElement>(null);
  const formId = useId();
  const bots = conversations?.bots ?? [];
  const missingProject = !!target && target !== "folder" && !choices.some(p => p.id === target);
  const missingMember = members.some(id => !bots.some(bot => bot.id === id));
  const invalid = !!error || loading || missingMember || (group
    ? members.length < minBotGroupMembers || members.length > maxBotGroupMembers
    : missingProject || target === "folder" && !folder);

  return <Dialog {...dialog} trigger={entry.trigger} initialFocus={projectSelect} title={t("新建会话")} icon={false}
    closeLabel={false} busy={busy} footer={<>
      <Button variant="secondary" disabled={busy} onClick={dialog.onDismiss}>{t("取消")}</Button>
      <Button type="submit" form={formId} disabled={invalid || busy} loading={busy}>{group ? t("创建群聊") : t("创建会话")}</Button>
    </>}>
    <form id={formId} className="ws-form" onSubmit={event => {
      event.preventDefault();
      if (invalid || !dialog.open) return;
      const ids = [...members].sort();
      if (group) {
        void create({ bot_group: true, group_name: groupName.trim() || undefined, bot_ids: ids }, dialog.onDismiss);
        return;
      }
      const input: QuickChannelInput = target === "folder" ? { root_path: folder } : target ? { project_id: target } : {};
      if (ids.length) input.bot_ids = ids;
      void create(input, dialog.onDismiss);
    }}>
      <SegmentedControl label={t("会话类型")} items={[
        { value: "channel", label: t("频道"), disabled: busy },
        { value: "group", label: t("Bot 群聊"), disabled: busy },
      ]} value={kind} onChange={setKind} />
      {group ? <label>{t("群聊名称")}
        <Input value={groupName} placeholder={t("新群聊")} onChange={event => setGroupName(event.target.value)} maxLength={120} disabled={busy} />
      </label> : <label>{t("选择项目")}
        <Select ref={projectSelect} value={target} disabled={busy} onChange={event => setTarget(event.target.value)}>
          <option value="">{t("不选择项目，创建空白会话")}</option>
          <option value="folder">{t("选择本地文件夹")}</option>
          {missingProject && <option value={target} disabled>{t("原项目已不可用，请重新选择")}</option>}
          {choices.map(project => <option key={project.id} value={project.id}>{project.name}</option>)}
        </Select>
      </label>}
      {!group && target === "folder" && <DirectoryField label={t("本机目录路径")} path={folder} disabled={busy} onSelect={setFolder} />}
      <fieldset disabled={busy} className="quick-channel-members">
        <legend>{group ? t("选择 2 到 6 个 Bot，已选 {0} 个", members.length) : t("频道成员")}</legend>
        {bots.map(bot => <label key={bot.id}>
          <input type="checkbox" checked={members.includes(bot.id)}
            disabled={group && members.length >= maxBotGroupMembers && !members.includes(bot.id)} onChange={event =>
            setMembers(event.target.checked ? [...members, bot.id] : members.filter(id => id !== bot.id))} />
          <BotPortrait bot={bot} size={22} /><span>{bot.name}</span>
        </label>)}
        {group && bots.length < minBotGroupMembers && !loading && !error && <small>{t("请先在工作区创建至少两个 Bot。")}</small>}
        {!group && !bots.length && !loading && !error && <small>{t("暂无可选 Bot，可以先创建会话。")}</small>}
      </fieldset>
      {missingMember && <AlertBanner variant="warning" size="sm" title={t("部分成员已不可用，请重新选择。")}
        action={{ label: t("移除不可用成员"), onClick: () => setMembers(members.filter(id => bots.some(bot => bot.id === id))) }} />}
      {error && <AlertBanner variant="danger" size="sm" title={t("无法读取项目或会话，{0}", error)}
        action={{ label: t("重新读取"), onClick: onRefresh }} />}
      {failure && <AlertBanner variant="danger" size="sm" title={failure} />}
    </form>
  </Dialog>;
}
