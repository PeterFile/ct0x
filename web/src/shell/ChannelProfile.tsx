import type { ComponentProps, RefObject } from "react";
import { AvatarGroup } from "../Avatar";
import { Icon } from "../Icon";
import type { Member } from "../api/types";
import { useMemberActivity } from "../features/members/MemberActivity";
import { ChannelSettings } from "../features/workspace/ScopeSettings";
import { translator, useLocale } from "../i18n";
import { Button } from "../ui/Button";
import { DropdownMenu } from "../ui/DropdownMenu";
import { moveButtonFocus } from "../ui/Tabs";
import "./channel-profile.css";

const t = translator({
  "详情": "Details", "资料库": "Library", "成员": "Members", "频道侧栏": "Channel sidebar", "查看成员": "View members",
  "资料分类": "Library filters", "项目经验": "Project experience", "项目技能": "Project skills", "经验": "Experience", "技能": "Skills",
  "更多频道操作": "More channel actions", "会话": "Sessions", "终端": "Terminal", "项目变更": "Project changes",
  "归档与删除": "Archive and delete", "恢复与删除": "Restore and delete", "删除频道": "Delete channel",
  "可答 {0}": "{0} to answer",
});

const tools = { sessions: "会话", terminal: "终端", changes: "项目变更" } as const;
const library = { experiences: "项目经验", skills: "项目技能" } as const;
const tabs = { tasks: "详情", experiences: "资料库", members: "成员" } as const;

export type SidebarPanel = keyof typeof tools | keyof typeof tabs | keyof typeof library;

type Props = ComponentProps<typeof ChannelSettings> & {
  panel: SidebarPanel;
  people: Member[];
  anchor: RefObject<HTMLSpanElement | null>;
  pending: number;
  pendingLabel?: string;
  onManage: () => void;
  onSelect: (panel: SidebarPanel, focus?: "tabs" | "library") => void;
};

export function ChannelProfile({ panel, people, anchor, pending, pendingLabel, onManage, onSelect, ...settings }: Props) {
  useLocale();
  const { actions, fallback } = useMemberActivity();
  const members = people.filter(item => item.status === "active").map(({ id }) => {
    const { mood } = actions.get(id) ?? fallback;
    return { id, mood: mood === "idle" ? undefined : mood };
  });
  const { channel, parentArchived } = settings;
  const active = panel === "skills" ? "experiences" : panel;
  const navigation = <nav className="channel-tabs" aria-label={t("频道侧栏")} onKeyDown={moveButtonFocus}>
    {Object.entries(tabs).map(([id, label]) => <button type="button" key={id} aria-pressed={active === id}
      aria-label={t(label)} aria-description={id === "tasks" ? pendingLabel : undefined}
      onClick={event => {
        if (active !== id) onSelect(id as keyof typeof tabs, document.activeElement === event.currentTarget ? "tabs" : undefined);
      }}>{t(label)}
      {id === "tasks" && pending > 0 && <span className="channel-tab-count" aria-hidden="true">{t("可答 {0}", pending)}</span>}
    </button>)}
  </nav>;

  return <div className="channel-profile" data-panel={panel}>
    <DropdownMenu portal align="end" width={190} menuLabel={t("更多频道操作")}
      trigger={<Button type="button" variant="icon" aria-label={t("更多频道操作")} data-tip={t("更多频道操作")}><Icon name="more" size={17} /></Button>}
      groups={[{ items: (Object.keys(tools) as (keyof typeof tools)[]).map(id => ({
        id, label: t(tools[id]), icon: <Icon name={id} size={16} />, onSelect: () => onSelect(id),
      })) }, { items: [{ id: "settings", label: parentArchived ? t("删除频道") : channel.archived_at ? t("恢复与删除") : t("归档与删除"),
        opensDialog: true, icon: <Icon name="settings" size={16} />, onSelect: onManage }] }]} />
    <button type="button" className="channel-profile-faces" aria-label={t("查看成员")} onClick={() => onSelect("members", "tabs")}>
      {members.length ? <AvatarGroup ref={anchor} people={members} size={44} /> : <Icon name="members" size={32} />}
    </button>
    {panel === "tasks" ? <ChannelSettings {...settings}>{navigation}</ChannelSettings> : <>
      <h2 className="channel-profile-name">{channel.name}</h2>
      {navigation}
      {(panel === "experiences" || panel === "skills") && <nav className="channel-library" aria-label={t("资料分类")} onKeyDown={moveButtonFocus}>
        {(Object.keys(library) as (keyof typeof library)[]).map(id => <button type="button" key={id} aria-pressed={id === panel}
          aria-label={t(library[id])} onClick={event => {
            if (id !== panel) onSelect(id, event.currentTarget === document.activeElement ? "library" : undefined);
          }}>{id === "experiences" ? t("经验") : t("技能")}</button>)}
      </nav>}
      {(panel === "sessions" || panel === "terminal" || panel === "changes") && <h3>{t(tools[panel])}</h3>}
    </>}
  </div>;
}
