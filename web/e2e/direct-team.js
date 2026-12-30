async page => {
  page.setDefaultTimeout(15000);
  const button = (name, scope = page) => scope.getByRole("button", { name, exact: true });
  const composer = page.getByRole("textbox", { name: "消息", exact: true });
  const nav = page.getByRole("group", { name: "会话导航" });
  const team = page.getByRole("region", { name: "Bot 团队方案" });
  const assertBots = async expected => {
    const bots = await page.evaluate(async () => {
      const response = await fetch("/api/v1/bots");
      if (!response.ok) throw Error("无法读取工作区 Bot");
      const items = (await response.json()).items;
      const primary = items.filter(bot => bot.primary);
      if (primary.length !== 1 || primary[0].name !== "总管") throw Error("建队改变了工作区主 Bot");
      for (const bot of items) {
        if (bot.primary) continue;
        if (!bot.role || bot.public_role || bot.tools?.length !== 1 || bot.tools[0] !== "read_history") {
          throw Error("建队公开了私有角色或授予了额外工具");
        }
      }
      return items.map(bot => bot.name).sort();
    });
    if (JSON.stringify(bots) !== JSON.stringify(expected.sort())) throw Error("工作区 Bot 名单不符");
    const body = await page.locator(".message-stream").innerText();
    if (body.includes("proposal") || body.includes("模型的中间提案")) throw Error("直接展示了模型内部提案");
  };
  const request = async content => {
    await composer.fill(content);
    await composer.press("Enter");
  };
  await page.setViewportSize({ width: 1440, height: 900 });
  await button("Bot", nav).click();
  const leader = button("总管", page.locator("#project-list"));
  await leader.locator(".tree-primary-star").waitFor();
  await leader.click();
  const planner = button("dr eggbot · 规划 Bot 团队");
  const sources = page.getByRole("region", { name: "本轮记忆来源" });
  const checkMemory = async (expected, capture) => {
    const privateText = "活动安排按周四归档";
    const [response] = await Promise.all([
      page.waitForResponse(r => r.request().method() === "POST" && new URL(r.url()).pathname.endsWith("/memory/preview") && !r.request().postDataJSON().reply_id),
      request("你这次调用了哪些记忆？"),
    ]);
    const record = await response.json();
    const refs = record.references ?? [];
    if (!response.ok() || !record.reply_id || record.action !== "references" || record.hidden ||
      refs.length !== (expected ? 1 : 0) || expected && (refs[0].content !== privateText || refs[0].kind !== "memory")) {
      throw Error("当前回复的原始记忆回执不符");
    }
    const title = expected ? "MEMORY.md · " + privateText : "这次请求没有附带记忆或 Bot 文档。";
    const entry = sources.getByText(title, { exact: true });
    await entry.waitFor();
    if (expected) await entry.click();
    const visible = sources.getByText(expected ? privateText : title, { exact: true });
    await visible.waitFor();
    const present = await visible.evaluate((node, text) => node.closest(".direct-memory").innerText.includes(text), privateText);
    if (present !== expected) throw Error("本轮记忆来源不符");
    if (capture) await page.screenshot({ path: capture + ".png", animations: "disabled" });
    await button("关闭", sources).click();
  };
  await request("请记住并保密：活动安排按周四归档");
  const memory = page.getByRole("region", { name: "私聊记忆" });
  await memory.getByText(/仅私聊可用/).waitFor();
  if (await planner.count()) throw Error("记忆待确认时组队入口仍能改写草稿");
  await button("保存记忆", memory).click();
  await page.getByText("已记住", { exact: true }).waitFor();
  await request("核对本季发布安排");
  const timeline = page.getByRole("region", { name: "消息时间线" });
  const reply = timeline.getByRole("article").filter({ hasText: "已核对发布安排。" });
  await reply.waitFor();
  const sentAt = await reply.getAttribute("aria-description");
  if (!sentAt?.startsWith("发送于 ")) throw Error("私聊缺少精确时间");
  await reply.click({ button: "right" });
  const menu = page.getByRole("menu", { name: "消息操作" });
  await menu.getByText(sentAt, { exact: true }).waitFor();
  await page.keyboard.press("Escape");
  await menu.waitFor({ state: "hidden" });
  await checkMemory(true, "ordinary-memory");
  await composer.fill("产品发布");
  await planner.hover();
  await page.getByRole("tooltip", { name: "组队", exact: true }).waitFor();
  await planner.click();
  if (!(await composer.inputValue()).startsWith("dr eggbot") || !(await composer.inputValue()).endsWith("产品发布")) {
    throw Error("引导入口丢失草稿");
  }
  await composer.press("Enter");
  await button("创建 2 个 Bot", team.first()).waitFor();
  await assertBots(["总管"]);
  await checkMemory(false, "plan-memory");
  await page.screenshot({ path: "review-team.png", animations: "disabled" });
  await button("创建 2 个 Bot", team.first()).click();
  await button("与市场调研员私聊", team.first()).waitFor();
  await assertBots(["总管", "市场调研员", "文案助手"]);
  await page.setViewportSize({ width: 390, height: 844 });
  await request("请帮我创建一个负责校对的 Bot");
  await button("与校对员私聊", team.nth(1)).waitFor();
  await assertBots(["总管", "市场调研员", "文案助手", "校对员"]);
  await page.screenshot({ path: "automatic-bot.png", animations: "disabled" });
  await request("dr eggbot，规划财务助手");
  await button("忽略", team.nth(2)).click();
  await team.nth(2).getByText("已忽略", { exact: true }).waitFor();
  await page.reload();
  await team.nth(2).getByText("已忽略", { exact: true }).waitFor();
  if (await button("忽略").count()) throw Error("已处理方案重新出现可执行操作");
  if (await page.evaluate(() => document.documentElement.scrollWidth > innerWidth)) throw Error("窄屏溢出");
  await assertBots(["总管", "市场调研员", "文案助手", "校对员"]);
  const completed = page.locator(".message-stream").getByText("已整理营业报表。", { exact: true });
  for (const [i, period] of ["上周", "本周"].entries()) {
    await request("整理" + period + "的营业报表");
    await completed.nth(i).waitFor();
    if (await team.count() !== 3) throw Error("第三次之前就提出建专员");
  }
  await request("整理今天的营业报表");
  const specialist = team.nth(3);
  await button("创建 1 个 Bot", specialist).waitFor();
  await specialist.getByText("报表专员", { exact: true }).waitFor();
  await assertBots(["总管", "市场调研员", "文案助手", "校对员"]);
  await page.screenshot({ path: "suggest-specialist.png", animations: "disabled" });
  await checkMemory(true, "specialist-memory");
  await button("忽略", specialist).click();
  await specialist.getByText("已忽略", { exact: true }).waitFor();
  await request("整理昨天的营业报表");
  await completed.nth(2).waitFor();
  if (await team.count() !== 4 || await button("忽略").count()) throw Error("重复提出已忽略的方案");
  await assertBots(["总管", "市场调研员", "文案助手", "校对员"]);
  await request("请创建一个负责录制的 Bot");
  const review = button("核对私聊执行");
  await review.waitFor();
  if (await team.count() !== 4) throw Error("未核对的响应产生了建队方案");
  await assertBots(["总管", "市场调研员", "文案助手", "校对员"]);
  await page.screenshot({ path: "unknown-creation.png", animations: "disabled" });
  await review.click();
  const dialog = page.getByRole("dialog", { name: "核对私聊执行", exact: true });
  await button("确认标记为失败", dialog).click();
  await dialog.waitFor({ state: "hidden" });
  await timeline.getByText(/已确认原进程退出/).first().waitFor();
  await request("核对后继续工作");
  await timeline.getByText("核对后可继续。", { exact: true }).waitFor();
  await checkMemory(true);
  await assertBots(["总管", "市场调研员", "文案助手", "校对员"]);
  await page.screenshot({ path: "after-reconcile.png", animations: "disabled" });
  await button("与校对员私聊", team.nth(1)).click();
  await page.getByRole("heading", { name: "校对员", exact: true }).waitFor();
  await composer.waitFor();
  await page.setViewportSize({ width: 1440, height: 900 });
  await button("工作区设置").click();
  const query = page.getByRole("searchbox", { name: "查找设置项" });
  await query.fill("language");
  await query.press("Enter");
  await button("English").click();
  await button("Back to workspace").click();
  const translated = button("dr eggbot · Plan a Bot team");
  await translated.hover();
  await page.getByRole("tooltip", { name: "Plan team", exact: true }).waitFor();
  await page.screenshot({ path: "planner-language.png", animations: "disabled" });
  return "direct-team-e2e passed";
}
