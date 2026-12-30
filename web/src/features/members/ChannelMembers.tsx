import { t } from "../../i18n/members";
import { useEffect, useRef, type ComponentProps, type Ref } from "react";
import { AvatarGroup } from "../../Avatar";
import { Icon } from "../../Icon";
import { Popover } from "../../ui/Popover";
import { useMemberActivity } from "./MemberActivity";
import { Members } from "./People";

type ChannelMembersProps = ComponentProps<typeof Members> & {
  open: boolean;
  anchor?: Ref<HTMLSpanElement>;
  onOpenChange: (open: boolean) => void;
};

function inMemberOverlay(target: EventTarget | null) {
  return target instanceof Element && !!target.closest('.member-popup, .context-menu, .member-add-menu, [data-member-popup-sub="true"], dialog');
}

export function ChannelMembers({ open, onOpenChange, anchor, ...roster }: ChannelMembersProps) {
  const trigger = useRef<HTMLButtonElement>(null);
  const { actions, fallback } = useMemberActivity();
  const people = roster.members.filter(member => member.status === "active")
    .map(({ id, name }) => ({ id, name: open ? undefined : name || t("未命名成员"), mood: (actions.get(id) ?? fallback).mood }));
  const label = !people.length && (roster.loading || roster.error) ? t("频道成员") : t("频道成员，共 {0} 人", people.length);

  useEffect(() => {
    if (open) trigger.current?.focus({ preventScroll: true });
  }, [open]);

  return <Popover portal aria-label={t("频道成员")} className="channel-members-popover" align="end" width={328} gap={6} arrow={false}
    showClose closeLabel={t("关闭成员列表")} initialFocus="panel" isNestedOverlay={open ? inMemberOverlay : undefined}
    open={open} onOpenChange={onOpenChange}
    trigger={<button ref={trigger} type="button" className="channel-members-trigger" aria-label={label} data-tip={t("成员")}>
      {people.length ? <AvatarGroup ref={anchor} people={people} size={28} /> : <Icon name="members" size={18} />}
    </button>}>
    <Members {...roster} />
  </Popover>;
}
