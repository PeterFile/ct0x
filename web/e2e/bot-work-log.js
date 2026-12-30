async page => {
  page.setDefaultTimeout(15000);
  const button = name => page.getByRole("button", { name, exact: true });
  const menu = page.getByRole("menuitem", { name: "工作日志", exact: true });
  const log = page.getByRole("region", { name: "工作日志", exact: true });
  const channel = log.getByRole("link", { name: /日常.*频道.*出版.*已完成/ });
  const resume = log.getByRole("link", { name: /复核附录.*频道.*出版.*日常.*已完成/ });
  const direct = log.getByRole("link", { name: /检查原稿.*私聊.*已完成/ });
  const enter = async () => {
    const bots = button("Bot");
    if (await bots.getAttribute("aria-pressed") !== "true") await bots.click();
    await button("管理 校对员").press("Enter");
    const primary = page.getByRole("menuitem", { name: "主 Bot", exact: true });
    if (!await primary.isDisabled() || !await menu.isEnabled()) throw Error("主 Bot 的工作日志入口不可用或可以重复设为主 Bot");
    await menu.press("Enter");
    await page.getByRole("heading", { name: "校对员的工作日志" }).waitFor();
    await channel.waitFor();
    await direct.waitFor();
    await resume.waitFor();
  };
  const locate = async (row, text) => {
    const params = new URL((await row.getAttribute("href")), page.url()).hash.slice(4);
    const id = new URLSearchParams(params).get("message");
    if (!id) throw Error("工作日志没有消息定位");
    await row.click();
    const message = page.locator('[data-message="' + id + '"][data-located="true"]');
    await message.waitFor();
    if (!(await message.innerText()).includes(text)) throw Error("工作日志跳转到错误的消息");
  };
  await page.setViewportSize({ width: 1440, height: 900 });
  await enter();
  await page.reload();
  await channel.waitFor();
  if (await log.getByRole("link").count() !== 3) throw Error("工作日志刷新后记录不符");
  for (const width of [1440, 390, 320]) {
    await page.setViewportSize({ width, height: 830 });
    const bad = await log.evaluate(async el => {
      await document.fonts.ready;
      await new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve)));
      return document.documentElement.scrollWidth > innerWidth || el.scrollWidth > el.clientWidth ||
        [...el.querySelectorAll("a")].some(row => row.getBoundingClientRect().right > innerWidth || row.scrollWidth > row.clientWidth);
    });
    await page.screenshot({ path: "work-log-" + width + ".png", animations: "disabled" });
    if (bad) throw Error("工作日志横向溢出 " + width);
  }
  await page.setViewportSize({ width: 1440, height: 900 });
  await button("按日期筛选工作日志").click();
  const calendar = page.getByRole("dialog", { name: "按日期筛选工作日志" });
  await calendar.locator('[aria-current="date"]').click();
  await button("全部日期").waitFor();
  await channel.waitFor();
  await button("全部日期").click();
  await locate(direct, "私聊校对完成");
  await enter();
  await locate(channel, "频道校对完成");
  await enter();
  await locate(resume, "附录校对完成");
  return "bot-work-log-e2e passed";
}
