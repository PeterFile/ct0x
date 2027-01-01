import { useState } from "react";
import { api, ApiError, channelPath, query, readPages, request } from "../../api/client";
import { useRead } from "../../api/queries";
import type { AgentRun, Member, Page } from "../../api/types";
import { t } from "../../i18n/shell";
import { AlertBanner } from "../../ui/Alert";
import { Button } from "../../ui/Button";
import { objectId } from "../../viewLink";

async function readMember(member: string, signal: AbortSignal): Promise<Member | "denied" | "missing" | "mismatch"> {
  try {
    const path = query(api + "/me/agent-runs", { member_id: member, limit: 1 });
    const { items } = await request<Page<AgentRun>>(path, { signal });
    const run = items?.[0];
    if (!run) return "missing";
    if (run.member_id !== member || !objectId(run.project_id) || !objectId(run.channel_id)) return "mismatch";
    const members = await readPages<Member>(channelPath(run) + "/members?include_left=true", signal);
    const target = members.find(item => item.id === member);
    if (!target) return "missing";
    return channelPath(target) === channelPath(run) ? target : "mismatch";
  } catch (error) {
    if (error instanceof ApiError) {
      if (error.status === 401 || error.status === 403) return "denied";
      if (error.status === 404 || error.status === 410) return "missing";
    }
    throw error;
  }
}

export function MemberHistoryLink({ member, onOpen, onReturn }: {
  member: string; onOpen: (target: Member) => void; onReturn: () => void;
}) {
  const [revision, refresh] = useState(0);
  const id = objectId(member);
  const result = useRead(id ?? "", revision, readMember);
  if (id && result.revision !== revision) return <p role="status">{t("正在读取工作记录…")}</p>;
  if (result.error) return <AlertBanner variant="warning" title={t("暂时无法读取工作记录，请检查连接后重试。")}
    action={{ label: t("重新读取"), onClick: () => refresh(revision + 1) }} />;
  const target = result.data;
  if (typeof target === "object") {
    return <Button variant="secondary" onClick={() => onOpen(target)}>{t("查看{0}的工作记录", target.name || t("成员"))}</Button>;
  }
  const title = target === "denied" ? t("你无权查看原工作记录。") : target === "missing" ? t("找不到原工作记录。") :
    target === "mismatch" ? t("工作记录与原成员或频道不符。") : t("工作结果已移至成员工作记录。");
  return <AlertBanner size="sm" variant={target ? "warning" : "info"} title={title}
    action={{ label: t("返回查找成员"), onClick: onReturn }}>
    {t("打开原频道，点成员头像，在「更多操作」中选择「成员工作记录」。")}
  </AlertBanner>;
}
