async page => {
  page.setDefaultTimeout(15000);
  const button = (name, root = page) => root.getByRole("button", { name, exact: typeof name === "string" });
  const rail = page.locator("#project-list");
  const navigation = rail.getByRole("group", { name: "会话导航" });
  const composer = page.getByRole("textbox", { name: "消息", exact: true });
  const card = page.locator(".checkin-card");
  const notice = rail.locator(".checkin-trigger");
  const dialog = page.getByRole("dialog", { name: "小满 的跟进" });
  const privateText = "书单按月份还是作者排序？";
  const draft = "跟进之后继续写这段";
  const viewport = width => page.setViewportSize({ width, height: width === 1440 ? 900 : 844 });
  const capture = async (file, target) => {
    await target.scrollIntoViewIfNeeded();
    const issue = await target.evaluate(async node => {
      await new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve)));
      const r = node.getBoundingClientRect();
      const parent = node.closest(".checkin-card, dialog, #project-list");
      const hit = document.elementFromPoint(r.left + r.width / 2, r.top + r.height / 2);
      if (!node.contains(hit)) return "被其他控件遮住";
      if (document.documentElement.scrollWidth > innerWidth || r.left < 0 || r.right > innerWidth ||
          parent && parent.scrollWidth > parent.clientWidth + 1) return "横向溢出";
    });
    await page.screenshot({ path: file + ".png", animations: "disabled" });
    if (issue) throw Error(file + " " + issue);
  };
  const privateLeak = async () => {
    for (const root of [notice, card, dialog]) {
      if (await root.count() && /清和|书单|作者排序/.test(await root.textContent())) throw Error("主 Bot 提醒转述了其他私聊");
    }
  };
  const dismiss = async (label, kind) => {
    const [response] = await Promise.all([
      page.waitForResponse(r => r.request().method() === "PUT" && new URL(r.url()).pathname.endsWith("/check-ins/dismiss")),
      button(label, dialog).click(),
    ]);
    const input = response.request().postDataJSON();
    const receipt = await response.json();
    if (!response.ok() || input.kind !== kind || !input.id || !input.version || Object.keys(input).length !== 3 ||
        input.kind !== receipt.kind || input.id !== receipt.id || input.version !== receipt.version) throw Error("忽略的原身份回执不符");
  };
  await viewport(1440);
  await notice.waitFor();
  await button("Bot", navigation).click();
  await button("小满", rail).click();
  await card.waitFor();
  await composer.fill(draft);
  await capture("primary-1440", button("查看跟进", card));
  await button("查看跟进", card).press("Enter");
  await dialog.waitFor();
  await privateLeak();
  await capture("follow-up-1440", button("查看原问题", dialog));
  await page.keyboard.press("Escape");
  await dialog.waitFor({ state: "hidden" });
  await page.waitForFunction(() => document.activeElement?.closest(".checkin-card") && document.activeElement.textContent === "查看跟进");
  const profile = page.getByRole("region", { name: "Bot 工作区" });
  const role = profile.getByRole("textbox", { name: "角色", exact: true });
  await button("查看 小满 的资料", card).click();
  await role.fill("准备放弃的第一份草稿");
  await notice.click();
  const check = "**/api/v1/bots/*/check-ins";
  const [before] = await Promise.all([page.waitForResponse(check), button("查看原问题", dialog).click()]);
  const prior = await before.json();
  const original = prior.items.filter(item => item.kind === "direct");
  if (!before.ok() || before.request().method() !== "GET" || !prior.bot_id ||
      original.length !== 1 || !original[0].id || original[0].version !== 1) throw Error("没有核对原 Bot 的待答记录");
  await button("放弃修改", profile).waitFor();
  let release;
  const gate = new Promise(resolve => { release = resolve; });
  await page.route(check, async route => {
    const response = await route.fetch();
    await gate;
    await route.fulfill({ response });
  }, { times: 1 });
  const requested = page.waitForRequest(check);
  await button("放弃修改", profile).click();
  await requested;
  try {
    await button("查看 小满 的资料", card).click();
    await role.fill("刚打开的第二份草稿");
  } finally {
    const done = page.waitForResponse(check);
    release();
    const late = await done;
    if (late.status() !== 200 || late.request().method() !== "GET" || await late.finished()) throw Error("延迟核对未成功返回");
    const value = await late.json();
    const active = value.items.filter(item => item.kind === "direct");
    if (value.bot_id !== prior.bot_id || active.length !== 1 ||
        active[0].id !== original[0].id || active[0].version !== original[0].version) {
      throw Error("未收到仍然存在的同一条待答记录");
    }
  }
  await page.evaluate(() => new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve))));
  if (!await role.isVisible() || await role.inputValue() !== "刚打开的第二份草稿") throw Error("迟到的核对响应覆盖了新编辑器");
  await button("返回 Bot 列表", profile).click();
  await button("放弃修改", profile).click();
  await card.waitFor();
  await button("查看 小满 的资料", card).click();
  await role.fill("确认离开前的第三份草稿");
  await notice.click();
  await button("查看原问题", dialog).click();
  await button("放弃修改", profile).click();
  await page.getByRole("region", { name: "消息时间线" }).getByText(privateText, { exact: false }).first().waitFor();
  if (await card.count() || await composer.inputValue()) throw Error("离开资料后打开了错误的会话");
  await button("小满", rail).click();
  await card.waitFor();
  if (await composer.inputValue() !== draft) throw Error("从资料定位后主会话草稿丢失");
  await notice.click();
  await dismiss("知道了", "welcome");
  await dialog.getByText("私聊待答", { exact: true }).waitFor();
  await button("知道了", dialog).waitFor({ state: "hidden" });
  await button("查看原问题", dialog).click();
  await dialog.waitFor({ state: "hidden" });
  await page.getByRole("region", { name: "消息时间线" }).getByText(privateText, { exact: false }).first().waitFor();
  if (await card.count() || await composer.inputValue()) throw Error("原问题串入主 Bot 草稿或主提醒");
  await button("小满", rail).click();
  await card.waitFor();
  if (await composer.inputValue() !== draft) throw Error("主 Bot 草稿丢失");
  await viewport(390);
  await capture("primary-390", button("查看跟进", card));
  await button("查看跟进", card).click();
  await button("忽略", dialog).waitFor();
  if (await button("知道了", dialog).count()) throw Error("已忽略的问候重复出现");
  await privateLeak();
  await capture("follow-up-390", button("查看原问题", dialog));
  await viewport(320);
  await capture("follow-up-320", button("忽略", dialog));
  await dismiss("忽略", "direct");
  await dialog.getByText("没有待跟进的事项。", { exact: true }).waitFor();
  await button("关闭", dialog).click();
  await dialog.waitFor({ state: "hidden" });
  await page.waitForFunction(() => document.activeElement?.matches(".composer-line textarea, .sidebar-toggle"));
  await viewport(1440);
  const [refresh] = await Promise.all([
    page.waitForResponse(r => r.request().method() === "GET" && new URL(r.url()).pathname.endsWith("/check-ins")),
    page.reload(),
  ]);
  if (!refresh.ok() || (await refresh.json()).items.length) throw Error("重载后重新发出已忽略的跟进");
  await composer.waitFor();
  if (await notice.count() || await card.count() || await composer.inputValue() !== draft) throw Error("刷新后出现已忽略的提醒或丢失草稿");
  return "bot-checkins-e2e passed";
}
