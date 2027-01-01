async page => {
  page.setDefaultTimeout(15000);
  const button = (name, root = page) => root.getByRole("button", { name, exact: true });
  const details = page.getByRole("complementary", { name: "频道详情" });
  const roster = page.getByRole("dialog", { name: "频道成员", exact: true });
  const toggle = button("频道侧栏");
  const close = button("关闭详情", details);
  const faces = page.locator(".channel-profile-faces .avatar-group");
  const settled = async (inPanel = true) => {
    await page.locator(".channel-flight").waitFor({ state: "detached" });
    const group = inPanel ? faces : page.locator(".channel-members-trigger .avatar-group");
    if (!await group.isVisible() || await group.locator(".avatar-art").count() !== 4) throw Error("成员头像没有完整落位");
    if (await page.locator(".channel-members-trigger, .channel-profile-faces").count() !== 1) throw Error("出现重复头像组");
  };
  await page.setViewportSize({ width: 1440, height: 900 });
  await page.emulateMedia({ reducedMotion: "no-preference", colorScheme: "dark" });
  await button("项目").click();
  await button("头脑风暴群").click();
  const memberTrigger = button("频道成员，共 4 人");
  await memberTrigger.click();
  const row = roster.getByRole("article").filter({ hasText: "实验员" });
  await row.hover();
  const remove = button("将实验员移出频道", roster);
  await remove.waitFor();
  await remove.evaluate(async node => {
    await Promise.all(node.getAnimations().map(animation => animation.finished.catch(() => {})));
    if (getComputedStyle(node).opacity !== "1") throw Error("悬停时未显示移出操作");
  });
  await page.screenshot({ path: "member-popup.png" });
  await remove.click();
  await button("确认移出实验员", roster).waitFor();
  await button("取消", roster).click();
  if (!await remove.evaluate(node => node === document.activeElement)) throw Error("取消后未回到移出操作");
  await page.keyboard.press("Escape");
  await roster.waitFor({ state: "hidden" });
  await memberTrigger.waitFor();
  const movement = await page.evaluate(async () => {
    function locate(selector) {
      return [...document.querySelectorAll(selector + " [data-avatar-id]")].map(node => {
        const box = node.querySelector(".avatar-art").getBoundingClientRect();
        return { id: node.dataset.avatarId, x: box.left + box.width / 2, y: box.top + box.height / 2 };
      });
    }
    function compare(from, to) {
      if (from.length !== 4 || to.length !== 4) throw Error("移动中的头像数量有误");
      for (const a of from) {
        const b = to.find(item => item.id === a.id);
        if (!b || Math.hypot(a.x - b.x, a.y - b.y) > 1) throw Error("头像在交接时跳动");
      }
    }
    const click = async selector => {
      document.querySelector(selector).click();
      await Promise.resolve();
    };
    const seek = async ms => {
      const avatars = [...document.querySelectorAll(".channel-flight > span")];
      if (avatars.length !== 4) throw Error("没有播放头像移动");
      const animations = avatars.map(node => node.getAnimations()[0]);
      const delays = animations.map(animation => animation.effect.getTiming().delay);
      if (new Set(delays).size !== animations.length) throw Error("头像未依次出发");
      for (const animation of animations) {
        animation.pause();
        animation.currentTime = ms;
      }
      return locate(".channel-flight");
    };
    const header = locate(".channel-members-trigger");
    await click(".channel-sidebar-toggle");
    const start = await seek(0);
    compare(header, start);
    const middle = await seek(145);
    const targets = locate(".channel-profile-faces");
    if (!middle.every((point, i) => point.y > start[i].y && point.y < targets[i].y)) throw Error("头像中途未向右栏靠近");
    await click('#channel-context [aria-label="关闭详情"]');
    compare(middle, await seek(0));
    const returning = await seek(88);
    await click(".channel-sidebar-toggle");
    compare(returning, await seek(0));
    const active = [...document.querySelectorAll(".channel-flight > span")].map(node => node.getAnimations()[0]);
    const ending = await seek(500);
    compare(ending, locate(".channel-profile-faces"));
    for (const animation of active) animation.finish();
    return { start, middle, ending };
  });
  await settled();
  await details.getByRole("region", { name: "任务列表" }).waitFor();
  const width = await details.evaluate(panel => {
    const chat = document.getElementById("channel-chat");
    if ("CSSPropertyRule" in window && getComputedStyle(chat).getPropertyValue("--detail-width")) {
      throw Error("消息区继承了侧栏专用宽度");
    }
    return panel.getBoundingClientRect().width;
  });
  if (Math.abs(width - 331.2) > 1) throw Error("频道侧栏默认宽度错误");
  const name = details.getByRole("textbox", { name: "名称" });
  const description = details.getByRole("textbox", { name: "简介" });
  await name.fill("头脑风暴");
  await name.press("Enter");
  await page.getByRole("heading", { name: "头脑风暴", exact: true }).waitFor();
  await description.fill("整理发布前的核对清单");
  const patched = page.waitForResponse(response => response.request().method() === "PATCH" && response.url().includes("/channels/"));
  await description.press("Enter");
  if (!(await patched).ok()) throw Error("编辑简介失败");
  const recipient = details.getByRole("combobox", { name: "默认接话人" });
  await recipient.selectOption({ label: "研究员" });
  await button("保存", details).click();
  await button("保存", details).waitFor({ state: "hidden" });
  await page.screenshot({ path: "details.png" });
  await button("筛选任务", details).click();
  const search = details.getByRole("searchbox", { name: "筛选任务" });
  if (!await search.evaluate(node => node === document.activeElement)) throw Error("展开筛选框未聚焦");
  await search.fill("查询不存在的任务");
  await search.press("Escape");
  if (await search.inputValue()) throw Error("清空筛选失败");
  await search.press("Escape");
  if (await search.count() || !await button("筛选任务", details).evaluate(node => node === document.activeElement)) throw Error("筛选关闭后焦点未还原");
  await button("更多频道操作", details).click();
  await page.getByRole("menuitem", { name: "项目变更", exact: true }).press("Enter");
  const changes = details.getByRole("region", { name: "实时变更列表", exact: true });
  await changes.getByText("暂无文件变更", { exact: true }).waitFor();
  const projectArtifacts = button("项目产物", changes);
  await projectArtifacts.press("Enter");
  const artifacts = page.getByRole("dialog", { name: "项目产物", exact: true });
  await artifacts.getByText("暂无产物", { exact: true }).waitFor();
  await page.screenshot({ path: "project-artifacts.png" });
  await button("关闭产物", artifacts).click();
  await artifacts.waitFor({ state: "detached" });
  if (!await projectArtifacts.evaluate(node => node === document.activeElement)) throw Error("关闭产物后未回到项目变更入口");
  if (await details.getByRole("button", { name: /^(终端|会话|项目变更)$/ }).count()) throw Error("仍有独立的会话、终端或变更按钮");
  await button("资料库", details).click();
  await button("项目技能", details).click();
  await button("项目经验", details).click();
  await button("成员", details).click();
  await button("添加 Bot", details).waitFor();
  await page.screenshot({ path: "members.png" });
  await button("详情", details).click();
  if (await name.inputValue() !== "头脑风暴" || await description.inputValue() !== "整理发布前的核对清单" ||
      (await recipient.locator("option:checked").textContent()) !== "研究员") throw Error("频道信息未持久化");
  await close.click();
  await settled(false);
  await toggle.click();
  await page.setViewportSize({ width: 390, height: 844 });
  await settled();
  if (await page.evaluate(() => document.documentElement.scrollWidth > innerWidth)) throw Error("窄屏右栏超出可视范围");
  await page.emulateMedia({ colorScheme: "light", reducedMotion: "no-preference" });
  await page.screenshot({ path: "mobile-light-preference.png" });
  await button("返回聊天", details).click();
  await settled(false);
  await page.setViewportSize({ width: 1440, height: 900 });
  await toggle.click();
  await page.emulateMedia({ reducedMotion: "reduce" });
  await settled();
  await close.click();
  await settled(false);
  const reduced = await page.evaluate(async () => {
    document.querySelector(".channel-sidebar-toggle").click();
    await Promise.resolve();
    return Boolean(document.querySelector(".channel-flight"));
  });
  if (reduced) throw Error("减少动态效果时仍在移动头像");
  await settled();
  return "channel-sidebar-e2e passed " + JSON.stringify(movement);
}
