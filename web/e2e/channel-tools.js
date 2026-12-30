async page => {
  const button = name => page.getByRole("button", { name, exact: typeof name === "string" });
  const resize = async width => {
    await page.setViewportSize({ width, height: 844 });
    await page.evaluate(async () => {
      const header = document.querySelector(".im-chat-header");
      const visible = selector => Boolean(header.querySelector(selector)?.getBoundingClientRect().width);
      for (let frame = 0; frame < 3; frame++) {
        if (frame) await new Promise(resolve => requestAnimationFrame(resolve));
        const members = visible('button[aria-label^="频道成员"]');
        const icon = visible('button[aria-label="搜索历史"]');
        if (!members || visible('input[type="search"]') || icon !== (innerWidth < 896 || header.clientWidth < 500 || !matchMedia("(hover: hover) and (pointer: fine)").matches)) {
          throw Error("频道成员或搜索入口错误 " + innerWidth + " / " + frame);
        }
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
  const memberButton = button(/^频道成员/);
  const members = page.getByRole("dialog", { name: "频道成员", exact: true });
  const search = page.getByRole("searchbox", { name: "搜索历史", exact: true });
  const widths = [];
  for (const width of [1440, 896, 895, 896, 895, 704, 703, 704, 500, 460, 390, 360, 320, 360]) {
    await resize(width);
    const data = await page.locator(".im-chat-header").evaluate(el => {
      const visible = selector => el.querySelector(selector)?.getBoundingClientRect().width ?? 0;
      if (el.scrollWidth > el.clientWidth || document.documentElement.scrollWidth !== innerWidth) throw Error("顶栏越界");
      return { available: el.clientWidth, title: visible(".channel-name span"), members: visible('button[aria-label^="频道成员"]'),
        icon: visible('button[aria-label="搜索历史"]') };
    });
    if (!data.title || !data.members || await memberButton.count() !== 1 || await search.count() ||
      await button("搜索历史").count() !== Number(Boolean(data.icon))) throw Error(JSON.stringify(data));
    await draft.press("Control+f");
    await search.waitFor();
    await focus(search);
    await search.press("Escape");
    await search.waitFor({ state: "hidden" });
    await memberButton.waitFor();
    widths.push({ width, ...data });
  }
  await button(/^频道成员，共 \d+ 人$/).waitFor();
  await memberButton.press("Enter");
  const add = members.getByRole("button", { name: "添加 Bot", exact: true });
  await add.waitFor();
  const active = await members.locator('button[aria-label^="成员头像 "]:enabled').count();
  const faces = await memberButton.locator(".avatar-art").count();
  const overflow = (await memberButton.innerText()).trim();
  if (await memberButton.getAttribute("aria-label") !== "频道成员，共 " + active + " 人" ||
    faces !== Math.min(active, 4) || overflow !== (active > 4 ? "+" + (active - 4) : "")) {
    throw Error("头像组与频道成员数不一致 " + JSON.stringify({ active, faces, overflow }));
  }
  await add.press("Escape");
  await members.waitFor({ state: "detached" });
  await focus(memberButton);
  await button("搜索历史").click();
  await search.waitFor();
  await focus(search);
  await search.press("Escape");
  await search.waitFor({ state: "hidden" });
  const sidebar = button("频道侧栏");
  await sidebar.press("Enter");
  const tabs = page.getByRole("navigation", { name: "频道侧栏" });
  await tabs.waitFor();
  for (const label of ["详情", "资料库", "成员"]) {
    await tabs.getByRole("button", { name: label, exact: true }).waitFor();
  }
  await tabs.getByRole("button", { name: "资料库", exact: true }).click();
  await button("项目技能").click();
  await button("项目经验").waitFor();
  await button("返回聊天").click();
  await focus(sidebar);
  if (await draft.inputValue() !== "标题与菜单切换") throw Error("频道稿丢失");
  await resize(1440);
  await button("频道侧栏").click();
  await button("更多频道操作").click();
  await page.getByRole("menuitem", { name: "项目变更", exact: true }).waitFor();
  await page.keyboard.press("Escape");
  await button("关闭详情").click();
  await draft.fill(original);
  return widths;
}
