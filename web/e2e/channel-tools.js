async page => {
  const button = name => page.getByRole("button", { name, exact: typeof name === "string" });
  const menu = page.getByRole("menu", { name: "项目资料" });
  const resize = async width => {
    await page.setViewportSize({ width, height: 844 });
    await page.evaluate(async () => {
      const header = document.querySelector(".im-chat-header");
      const visible = selector => Boolean(header.querySelector(selector)?.getBoundingClientRect().width);
      for (let frame = 0; frame < 3; frame++) {
        if (frame) await new Promise(resolve => requestAnimationFrame(resolve));
        const input = visible(".channel-search-input");
        const icon = visible(".channel-search-trigger");
        const compact = visible(".project-tools-toggle");
        const expected = innerWidth < 704 || header.getBoundingClientRect().width < 670;
        if (input === icon || innerWidth < 896 && input || compact !== expected ||
            visible('[aria-label="查看项目技能"]') === compact) throw Error("切换频道工具时出现重复或缺失的入口 " + innerWidth + " / " + frame);
      }
    });
  };
  const focus = async item => {
    if (!await item.evaluate(node => document.activeElement === node)) throw Error("焦点没有回到原入口");
  };
  const draft = page.locator("#channel-chat .composer-line textarea");
  const original = await draft.inputValue();
  await draft.fill("标题与菜单切换");
  const trigger = button("项目资料");
  const name = button(/^查看频道资料，/);
  await name.press("Enter");
  const info = page.getByRole("dialog", { name: "频道资料" });
  await info.waitFor();
  await page.keyboard.press("Escape");
  await info.waitFor({ state: "hidden" });
  await focus(name);
  const widths = [];
  for (const width of [1440, 896, 895, 896, 895, 704, 703, 704, 500, 460, 390, 360]) {
    await resize(width);
    const data = await page.locator(".im-chat-header").evaluate(el => {
      const visible = selector => el.querySelector(selector)?.getBoundingClientRect().width ?? 0;
      if (el.scrollWidth > el.clientWidth || document.documentElement.scrollWidth !== innerWidth) throw Error("顶栏越界");
      const trigger = el.querySelector(".project-tools-toggle");
      if (trigger && (trigger.scrollHeight > trigger.clientHeight || trigger.scrollWidth > trigger.clientWidth)) throw Error("项目资料按钮越界");
      return { available: el.clientWidth, title: visible(".channel-name span"), search: visible(".channel-search-input"),
        compact: visible(".project-tools-toggle"), icon: visible(".channel-search-trigger") };
    });
    if (!data.title || Boolean(data.search) === Boolean(data.icon) || (width < 896 && !data.icon)) throw Error(JSON.stringify(data));
    if (width < 704 && !data.compact || width >= 896 && data.available >= 670 && data.compact) throw Error("资料入口与实际宽度不符");
    if (Boolean(await button("搜索历史").count()) !== Boolean(data.icon) ||
        Boolean(await button("查看项目技能").count()) === Boolean(data.compact)) throw Error("频道工具重复或不可操作");
    widths.push({ width, ...data });
  }
  await trigger.press("Enter");
  const rows = menu.getByRole("menuitem");
  await menu.waitFor();
  if (await rows.count() !== 3) throw Error("缺少项目资料入口");
  await page.locator("#channel-chat .message-history").evaluate(node => node.dispatchEvent(new Event("scroll")));
  await focus(rows.first());
  await page.keyboard.press("End");
  await focus(rows.last());
  await page.keyboard.press("Escape");
  await focus(trigger);
  await trigger.click();
  await trigger.click();
  await menu.waitFor({ state: "hidden" });
  await trigger.click();
  await menu.getByRole("menuitem", { name: "项目经验" }).click();
  await button("返回聊天").click();
  await focus(trigger);
  if (await draft.inputValue() !== "标题与菜单切换") throw Error("频道稿丢失");
  await resize(1440);
  await button("查看项目变更").waitFor();
  await draft.fill(original);
  return widths;
}
