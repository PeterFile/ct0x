import { act, fireEvent, render, screen } from "@testing-library/react";
import { expect, it } from "vitest";
import type { BotConversation, Member } from "../../api/types";
import { setLocale } from "../../i18n";
import { stubDialogMethods } from "../../test/dialog";
import { BotText } from "../chat/BotLink";
import { recipientNames } from "../chat/mentions";
import { TeamBotLinks, TeamQuoteAuthor } from "./TeamBotLinks";

stubDialogMethods();

it("英文引用保留原有用语，同一编号改名或改换主机无法接管已打开的资料", async () => {
  const member: Member = { project_id: "p", channel_id: "c", id: "member", name: "Ivy", bot_id: "bot",
    join_kind: "manual", status: "active", created_at: "2026-12-30T00:00:00Z" };
  const view = (id: string, name: string) => {
    const bot: BotConversation = { id: "bot", name, team_host_id: id, avatar: { shape: "star", tint: "blue" } };
    return <TeamBotLinks team={{ id, label: id }} bots={[bot]} members={[member]}>
      <p><TeamQuoteAuthor sender={member.id} names={recipientNames([member])} /></p>
      <BotText text="Ask Ivy" />
    </TeamBotLinks>;
  };
  try {
    await act(async () => { await setLocale("en-US", false); });
    const { container, rerender } = render(view("a", "Ivy"));
    expect(container.querySelector("p")).toHaveTextContent("Reply to Ivy");
    fireEvent.click(container.querySelector("p button")!);
    expect(screen.getByRole("dialog")).toHaveTextContent("Ivy");
    rerender(view("a", "Jordan"));
    expect(screen.queryByRole("dialog")).toBeNull();
    expect(container.querySelector("button")).toBeNull();
    rerender(view("a", "Ivy"));
    expect(screen.queryByRole("dialog")).toBeNull();
    fireEvent.click(container.querySelector("p button")!);
    expect(screen.getByRole("dialog")).toHaveTextContent("Ivy");
    rerender(view("b", "Ivy"));
    expect(screen.queryByRole("dialog")).toBeNull();
  } finally {
    await act(async () => { await setLocale("zh-CN", false); });
  }
});
