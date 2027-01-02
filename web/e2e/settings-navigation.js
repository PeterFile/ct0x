async page => {
  const button = (name, scope = page) => scope.getByRole("button", { name, exact: true });
  const settings = page.getByRole("region", { name: "工作区设置", exact: true });
  const nav = settings.getByRole("navigation", { name: "工作区导航" });
  const section = settings.locator("#workspace-page");
  const skip = settings.getByRole("link", { name: "跳到当前内容" });
  const switcher = settings.locator(".settings-switch");
  const labels = ["通用", "模型与账号", "用量分析", "技能", "设备与访问"];
  const pages = ["general", "models", "usage", "skills", "devices"];
  const focused = async element => {
    if (!await element.evaluate(el => document.activeElement === el)) throw Error("焦点位置不正确 " + page.url());
  };
  const size = async width => {
    await page.setViewportSize({ width, height: 844 });
    await page.evaluate(() => new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(() => resolve()))));
  };
  const inspect = async (key, width) => {
    const label = labels[pages.indexOf(key)];
    await section.getByRole("heading", { name: label, level: 1, exact: true }).waitFor({ state: "attached" });
    if (await section.getByRole("heading", { name: label, exact: true }).count() !== 1) throw Error("标题重复 " + label);
    if (await button("返回工作区", settings).count() !== 1) throw Error("返回操作重复");
    if (width === 390) {
      await switcher.press("Enter");
      await focused(button(label, nav));
    }
    const visible = await nav.locator("button[data-route]").allTextContents();
    if (JSON.stringify(visible) !== JSON.stringify(labels) || await nav.getByRole("searchbox").count() ||
      await nav.getByRole("heading").count()) throw Error("导航不符 " + JSON.stringify(visible));
    if (await button(label, nav).getAttribute("aria-current") !== "page" ||
      !page.url().includes("page=" + key) || !await button("关于与帮助", nav).isVisible()) throw Error("导航状态不符 " + label);
    if (width === 390) {
      await page.keyboard.press("Escape");
      await nav.waitFor({ state: "hidden" });
      await focused(switcher);
    }
    if (await page.evaluate(() => ["html", ".ws-settings", "#workspace-page", ".ws-settings > header"].some(selector => {
      const el = document.querySelector(selector);
      return el.scrollWidth > el.clientWidth + 1;
    }))) throw Error("横向溢出 " + key + width);
    await page.screenshot({ path: key + "-" + width + ".png", animations: "disabled" });
  };
  await size(1440);
  await button("工作区设置").click();
  await section.waitFor();
  await focused(section);
  const url = page.url();
  if (!url.includes("page=models")) throw Error("首次设置未进入模型与账号");
  await skip.focus();
  await page.keyboard.press("Enter");
  await focused(section);
  if (page.url() !== url) throw Error("跳到正文改变历史");
  for (const [index, key] of pages.entries()) {
    await button(labels[index], nav).click();
    await focused(section);
    for (const width of [1440, 1200, 900, 390, 1440]) {
      await size(width);
      await inspect(key, width);
    }
    if (key === "skills") {
      const search = section.getByRole("searchbox", { name: "搜索技能" });
      await search.fill("整理");
      await search.press("Enter");
      await search.dispatchEvent("keydown", { key: "Escape", isComposing: true });
      if (await search.inputValue() !== "整理") throw Error("输入法确认清空搜索");
      await page.reload();
      await search.waitFor();
      if (await search.inputValue() !== "整理") throw Error("刷新丢失技能查询");
    }
  }
  await page.goBack();
  await section.getByRole("searchbox", { name: "搜索技能" }).waitFor();
  await page.goForward();
  await button("添加设备").waitFor();
  await page.keyboard.press("Escape");
  await settings.waitFor({ state: "hidden" });
  await focused(button("工作区设置"));
  const home = page.url().split("#")[0];
  for (const [old, target] of [
    ["general", "page=general"], ["usage", "page=usage"], ["skills", "page=skills"],
    ["providers", "page=models"], ["accounts", "page=models"], ["remote", "page=devices"],
    ["schedules", "page=automation"], ["profiles", "page=bots&tab=profiles"],
    ["runs", "inbox=pending"], ["reconcile", "inbox=pending"], ["journal", "inbox=pending"],
  ]) {
    await page.goto(home + "#aw?page=" + old);
    await page.waitForFunction(key => location.hash.includes(key), target);
    await page.reload();
    await page.waitForFunction(key => location.hash.includes(key), target);
    if (target === "inbox=pending") {
      await page.getByRole("dialog", { name: "收件箱" }).waitFor();
    } else if (old === "profiles") {
      await page.getByRole("dialog", { name: "管理模板" }).waitFor();
    } else if (old === "schedules") {
      await page.getByRole("region", { name: "自动化", exact: true }).waitFor();
    } else {
      await nav.locator('[aria-current="page"][data-route="' + target.slice(5) + '"]').waitFor();
    }
    if (page.url().includes("page=" + old) && !target.includes(old)) throw Error("地址未规范化 " + old);
  }
  await page.goto(home + "#aw?page=profiles");
  const profiles = page.getByRole("dialog", { name: "管理模板" });
  await profiles.waitFor();
  await page.goto(home + "#aw?page=providers");
  const active = key => nav.locator('[aria-current="page"][data-route="' + key + '"]');
  await active("models").waitFor();
  await page.goBack();
  await profiles.waitFor();
  await page.goForward();
  await active("models").waitFor();
  await page.goto(home + "#aw?page=journal");
  const pending = page.getByRole("dialog", { name: "收件箱" });
  await pending.waitFor();
  await page.goto(home + "#aw?page=remote");
  await active("devices").waitFor();
  await page.goBack();
  await pending.waitFor();
  await page.goBack();
  await active("models").waitFor();
  await page.goForward();
  await pending.waitFor();
  await page.goForward();
  await active("devices").waitFor();
  const checkHeader = async (trigger, title) => {
    await trigger.click();
    const dialog = page.getByRole("dialog", { name: title, exact: true });
    const header = dialog.locator(":scope > .ui-layer-header");
    await header.waitFor();
    for (const width of [1440, 390, 320, 1440]) {
      await size(width);
      const fits = await header.evaluate(async node => {
        await document.fonts.ready;
        const box = node.getBoundingClientRect();
        const button = node.querySelector(".ui-layer-close").getBoundingClientRect();
        const title = node.querySelector("h2").getBoundingClientRect();
        return node.scrollHeight <= node.clientHeight && node.scrollWidth <= node.clientWidth &&
          button.top >= box.top && button.bottom <= box.bottom && button.right <= box.right &&
          title.right <= button.left && title.bottom <= box.bottom;
      });
      if (!fits) throw Error(title + " 标题或关闭按钮超出标题区 " + width);
    }
    await page.keyboard.press("Escape");
    await dialog.waitFor({ state: "hidden" });
  };
  await checkHeader(button("添加设备"), "添加设备");
  await button("模型与账号", nav).click();
  await checkHeader(button("添加服务"), "添加服务");
  await button("用量分析", nav).click();
  await checkHeader(button("设置消费上限"), "设置消费上限");
  await button("技能", nav).click();
  await checkHeader(button("添加技能"), "添加技能");
  await checkHeader(section.locator(".skill-link").first(), "技能详情");
  await checkHeader(button("关于与帮助", nav), "关于与帮助");
  return "settings-navigation-e2e passed";
}
