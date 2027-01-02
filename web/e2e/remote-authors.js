async page => {
  page.setDefaultTimeout(15000);
  const button = (region, name) => region.getByRole("button", { name, exact: typeof name === "string" });
  const profile = page.getByRole("dialog", { name: "团队 Bot 公开资料" });
  const chat = page.locator(".client-reader");
  const message = text => chat.locator("article").filter({ has: page.locator(".chat-markdown").filter({ hasText: text }) });
  const opened = [];
  const forbidden = [];
  page.on("request", req => {
    const path = new URL(req.url()).pathname;
    if (path.startsWith("/api/v1/bots/") || path.includes("/work-log") || path.includes("/memory") ||
        path.startsWith("/api/v1/me/accounts") || path.startsWith("/api/v1/direct-chats/") ||
        path.startsWith("/api/") && req.method() !== "GET" && path !== "/api/v1/me/inbox/read") {
      forbidden.push(req.method());
    }
  });

  const capture = async (name, control) => {
    await control.scrollIntoViewIfNeeded();
    const issue = await control.evaluate(async node => {
      await new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve)));
      const box = node.getBoundingClientRect();
      if (document.documentElement.scrollWidth > innerWidth || box.left < 0 || box.right > innerWidth) return "横向溢出";
      if (!node.contains(document.elementFromPoint(box.left + box.width / 2, box.top + box.height / 2))) return "控件被遮挡";
    });
    await page.screenshot({ path: name + ".png", animations: "disabled" });
    if (issue) throw Error(name + " " + issue);
  };

  const inspect = async (target, name, part, host = "协作主机", image) => {
    await target.scrollIntoViewIfNeeded();
    const hit = await target.evaluate((node, selector) => {
      const child = node.querySelector(selector);
      if (!node.querySelector("svg") || !child) return;
      const box = node.getBoundingClientRect();
      const point = child.getBoundingClientRect();
      return { x: point.left - box.left + point.width / 2, y: point.top - box.top + point.height / 2 };
    }, part);
    if (!hit) throw Error("身份缺少头像或名字 " + name);
    await target.click({ position: hit });
    await profile.getByRole("heading", { name, exact: true }).waitFor();
    await profile.getByText("团队工作区 · " + host, { exact: true }).waitFor();
    await profile.getByText("负责" + name + "工作", { exact: true }).waitFor();
    if (await profile.getByRole("button").count() !== 1 || await profile.getByRole("link").count()) {
      throw Error("公开资料出现了额外操作");
    }
    const close = button(profile, "关闭");
    if (image) await capture(image, close);
    opened.push(name);
    await close.click();
    await profile.waitFor({ state: "hidden" });
  };

  await page.setViewportSize({ width: 1440, height: 900 });
  await button(page, /团队选题.*团队群聊/).click();
  const active = message("团队回复 3").locator(".client-author button");
  const former = message("团队回复 1").locator(".client-author button");
  const discussion = message("团队回复 2");
  const prior = message("请研究员核对原稿");
  const after = message("请编辑接着核对");
  const membership = chat.locator(".client-group-date[data-message]");
  await former.waitFor();
  if ((await former.innerText()).trim() !== "编辑（已退出）" || (await active.innerText()).trim() !== "编辑") {
    throw Error("重入后未区分历史和当前成员身份");
  }
  if (await message("团队回复 1").locator(".client-group-quote").count() ||
      (await discussion.locator(".client-author button").innerText()).trim() !== "编辑（已退出）" ||
      !(await discussion.locator(".client-group-quote").innerText()).includes("回复 我 · 请讨论一下原稿的修改意见") ||
      !(await after.locator(".client-group-quote").innerText()).includes("编辑（已退出） · 团队回复 1") ||
      !(await message("团队回复 3").locator(".client-group-quote").innerText()).includes("回复 我 · 请讨论一下，请编辑接着核对")) {
    throw Error("普通接话、讨论或直接引用的原消息错误");
  }
  if ((await button(page, "群成员").innerText()).trim() !== "3") throw Error("在群人数混入已退出身份");
  await capture("authors-desktop", former);
  await inspect(former, "编辑", "svg", "协作主机", "author-profile-desktop");
  await inspect(active, "编辑", "strong");
  await inspect(prior.locator(".message-mentions button"), "编辑", "strong");
  if (await prior.locator(".delivery-outcomes").count()) throw Error("成功投递后仍显示回执");
  await inspect(prior.locator(".chat-markdown p button"), "研究员", "strong");
  await inspect(membership.filter({ hasText: "校对员" }).locator("button"), "校对员", "svg");
  await inspect(membership.filter({ hasText: "退出了群聊" }).locator("button"), "编辑", "strong");

  await page.setViewportSize({ width: 390, height: 844 });
  await capture("authors-mobile", after.locator(".client-group-quote button"));
  await inspect(after.locator(".client-group-quote button"), "编辑", "svg", "协作主机", "author-profile-mobile");
  await inspect(chat.locator(".client-progress button"), "编辑", "strong");
  await button(message("团队回复 3"), "回复 编辑").click();
  await inspect(chat.locator(".message-composer .client-group-quote button.chat-bot-link"), "编辑", "strong");
  await button(page, "取消回复").click();
  await button(page, "选择收件人").click();
  const picker = page.getByRole("dialog", { name: "选择收件人" });
  await button(picker, "编辑").waitFor();
  if (await picker.getByText(/已退出/).count()) throw Error("收件人列表显示了旧成员");
  await button(picker, "关闭").click();
  await picker.waitFor({ state: "hidden" });

  await button(page, "返回会话列表").click();
  await button(page, "切换主机").click();
  const switched = page.waitForResponse(res => res.url().endsWith("/_client/control/switch"));
  await button(page, "第二团队").click();
  if (!(await switched).ok()) throw Error("切换团队失败");
  await page.reload();
  await button(page, /团队选题.*团队群聊/).click();
  await inspect(membership.filter({ hasText: "编辑" }).locator("button"), "编辑", "svg", "第二团队", "author-other-team");
  if (await former.count() || await discussion.count() || await active.count() || await profile.count()) throw Error("另一团队仍有旧消息或资料");
  if (forbidden.length || opened.length !== 10) throw Error("资料打开次数或远程访问范围错误");
  return "remote-authors-e2e passed";
}
