async page => {
  page.setDefaultTimeout(15000);
  const button = (name, scope = page) => scope.getByRole("button", { name, exact: true });
  const composer = page.getByRole("textbox", { name: "消息", exact: true });
  const teams = page.getByRole("region", { name: "Bot 团队方案" });
  const control = card => card.getByRole("switch", { name: "向工作区公开以上职责" });
  const capture = async name => {
    if (await page.evaluate(() => document.documentElement.scrollWidth > innerWidth)) throw Error("内容超出屏幕");
    await page.screenshot({ path: name + ".png", animations: "disabled" });
  };
  const request = async text => {
    await composer.fill(text);
    await composer.press("Enter");
  };
  const verifyGroup = async (card, title, action, names, publish) => {
    const [response] = await Promise.all([
      page.waitForResponse(r => r.request().method() === "POST" && new URL(r.url()).pathname.includes("/team-plans/")),
      button(title, card).click(),
    ]);
    const body = response.request().postDataJSON();
    if (!response.ok() || body.action !== action || !body.review || !!body.publish_roles !== publish ||
        Object.keys(body).some(k => !["action", "review", "publish_roles"].includes(k))) throw Error("审批范围不符");
    const result = await response.json();
    const group = result.group;
    if (result.state !== "created" || !group?.channel_id || !group.project_id || !group.name || !!result.roles_published !== publish) {
      throw Error("未取得实际群聊或职责回执");
    }
    const members = await page.evaluate(async g => {
      const base = "/api/v1/projects/" + g.project_id + "/channels/" + g.channel_id;
      const get = async path => {
        const r = await fetch(path);
        if (!r.ok) throw Error("未找到新群的实际资料");
        return r.json();
      };
      const bots = (await get("/api/v1/bots")).items;
      const team = (await get(base + "/members")).items;
      const channel = await get(base);
      if (!channel.bot_group || channel.default_chat_member_id || channel.name !== g.name) throw Error("群聊身份或接话人错误");
      if (bots.filter(b => b.primary).length !== 1 || !bots.some(b => b.primary && b.name === "总管")) throw Error("主 Bot 发生变化");
      return team.map(member => bots.find(bot => bot.id === member.bot_id));
    }, group);
    if (members.length !== names.length || names.some(n => !members.some(b => b?.name === n)) ||
      members.some(b => !b.role || b.tools?.length !== 1 || b.tools[0] !== "read_history" || (b.public_role ?? "") !== (publish ? b.role : ""))) {
      throw Error("成员、原有工具或公开职责不符");
    }
    await button("打开群聊", card).waitFor();
    if (await control(card).count()) throw Error("建群后仍可重复批准");
    return group;
  };
  await page.setViewportSize({ width: 1440, height: 900 });
  await button("Bot", page.getByRole("group", { name: "会话导航" })).click();
  const leader = button("总管", page.locator("#project-list"));
  await leader.locator(".tree-primary-star").waitFor();
  await leader.click();
  await request("dr eggbot，规划两人产品团队");
  const first = teams.first();
  await button("创建并建群", first).waitFor();
  if (await control(first).isChecked()) throw Error("默认公开了私有职责");
  await first.getByText(/同一主机上的 2 到 6 个 Bot/).waitFor();
  await capture("review-private");
  const privateGroup = await verifyGroup(first, "创建并建群", "create_group", ["市场调研员", "文案助手"], false);
  await capture("private-group");
  await page.setViewportSize({ width: 390, height: 844 });
  await request("创建两个 Bot，分别负责财务核对和记账");
  const second = teams.nth(1);
  await button("为 2 个 Bot 建群", second).waitFor();
  if (await control(second).isChecked() || await button("打开群聊", second).count()) throw Error("直接创建时额外授权或建群");
  await control(second).click();
  if (!(await control(second).isChecked())) throw Error("公开职责未获得确认");
  await capture("confirm-sharing");
  const publicGroup = await verifyGroup(second, "为 2 个 Bot 建群", "group", ["核账员", "记账员"], true);
  if (privateGroup.channel_id === publicGroup.channel_id) throw Error("两支团队共用了同一群");
  await page.reload();
  await second.getByText("以上职责已向工作区公开。", { exact: true }).waitFor();
  await button("打开群聊", second).waitFor();
  await button("打开群聊", first).waitFor();
  if (await button("创建并建群").count() || await control(first).count()) throw Error("刷新恢复了旧操作");
  await capture("refreshed-group");
  await button("打开群聊", second).click();
  await page.getByRole("heading", { name: publicGroup.name, exact: true }).first().waitFor();
  const timeline = page.getByRole("region", { name: "消息时间线" });
  const joined = timeline.getByRole("article").filter({ hasText: "加入了群聊" });
  await joined.nth(1).waitFor();
  const text = await timeline.innerText();
  if (await joined.count() !== 2 || !text.includes("核账员") || !text.includes("记账员") ||
      text.includes("核对票据") || text.includes("登记账目") || text.includes("市场调研员")) throw Error("群聊事件重复或透露私聊正文");
  await capture("actual-group");
  return "direct-team-group-e2e passed";
}
