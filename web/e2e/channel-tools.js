async page => {
  const button = name => page.getByRole("button", { name, exact: typeof name === "string" });
  const resize = async width => {
    await page.setViewportSize({ width, height: 844 });
    await page.evaluate(async () => {
      const header = document.querySelector(".im-chat-header");
      const visible = selector => Boolean(header.querySelector(selector)?.getBoundingClientRect().width);
      for (let frame = 0; frame < 3; frame++) {
        if (frame) await new Promise(resolve => requestAnimationFrame(resolve));
        const input = visible(".channel-search-input");
        const icon = visible(".channel-search-trigger");
        if (input === icon || innerWidth < 896 && input) throw Error("切换频道工具时出现重复或缺失的入口 " + innerWidth + " / " + frame);
        if (header.querySelector(".project-tools")) throw Error("顶栏不应再包含项目资料入口");
      }
    });
  };
  const focus = async item => {
    if (!await item.evaluate(node => document.activeElement === node)) throw Error("焦点没有回到原入口");
  };
  const draft = page.locator("#channel-chat .composer-line textarea");
  const original = await draft.inputValue();
  await draft.fill("标题与菜单切换");
  if (await button(/^查看频道资料，/).count()) throw Error("频道标题不应可点击");
  const heading = page.locator(".im-chat-header .channel-name");
  await heading.waitFor();
  await heading.click();
  if (await page.getByRole("dialog", { name: "频道资料" }).count()) throw Error("点击频道名不应打开频道资料弹层");
  const widths = [];
  for (const width of [1440, 896, 895, 896, 895, 704, 703, 704, 500, 460, 390, 360]) {
    await resize(width);
    const data = await page.locator(".im-chat-header").evaluate(el => {
      const visible = selector => el.querySelector(selector)?.getBoundingClientRect().width ?? 0;
      if (el.scrollWidth > el.clientWidth || document.documentElement.scrollWidth !== innerWidth) throw Error("顶栏越界");
      return { available: el.clientWidth, title: visible(".channel-name span"), search: visible(".channel-search-input"),
        icon: visible(".channel-search-trigger") };
    });
    if (!data.title || Boolean(data.search) === Boolean(data.icon) || (width < 896 && !data.icon)) throw Error(JSON.stringify(data));
    if (Boolean(await button("搜索历史").count()) !== Boolean(data.icon)) throw Error("频道工具重复或不可操作");
    widths.push({ width, ...data });
  }
  const sidebar = button("频道侧栏");
  await sidebar.press("Enter");
  const tabs = page.getByRole("navigation", { name: "频道侧栏" });
  await tabs.waitFor();
  for (const label of ["项目变更", "项目经验", "项目技能"]) {
    await tabs.getByRole("button", { name: label, exact: true }).waitFor();
  }
  await tabs.getByRole("button", { name: "项目经验", exact: true }).click();
  await button("返回聊天").click();
  await focus(sidebar);
  if (await draft.inputValue() !== "标题与菜单切换") throw Error("频道稿丢失");
  await resize(1440);
  await button("频道侧栏").click();
  await tabs.getByRole("button", { name: "项目变更", exact: true }).waitFor();
  await button("关闭详情").click();
  await draft.fill(original);
  return widths;
}
