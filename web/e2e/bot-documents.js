async page => {
  page.setDefaultTimeout(10000);
  const by = (host, role, name) => host.getByRole(role, { name, exact: true });
  const settings = by(page, "region", "工作区设置");
  const button = name => by(settings, "button", name);
  const tab = kind => by(settings, "tab", { USER: "用户偏好", SOUL: "角色设定", MEMORY: "记忆" }[kind]);
  const editor = kind => by(settings, "textbox", kind + ".md 内容");
  const memory = editor("MEMORY");
  const disk = by(settings, "textbox", "磁盘内容");
  const capture = async (stage, width, target) => {
    await page.setViewportSize({ width, height: width === 390 ? 844 : 900 });
    await target.scrollIntoViewIfNeeded();
    const overflow = await settings.locator("#workspace-page").evaluate(async root => {
      await new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve)));
      if (document.documentElement.scrollWidth > innerWidth) return "页面";
      for (const node of [root, ...root.querySelectorAll('[role="tabpanel"], button, textarea')]) {
        if (!node.clientWidth) continue;
        const rect = node.getBoundingClientRect();
        if (rect.left < 0 || rect.right > innerWidth ||
            ((node === root || node.getAttribute("role") === "tabpanel") && node.scrollWidth > node.clientWidth)) {
          return node.getAttribute("aria-label") || node.tagName;
        }
      }
    });
    await page.screenshot({ path: stage + "-" + width + ".png", animations: "disabled" });
    if (overflow) throw Error(stage + " 在 " + width + " 像素宽度横向溢出：" + overflow);
  };
  const submit = async (kind, expected, action = "保存文档") => {
    const [response] = await Promise.all([
      page.waitForResponse(r => r.request().method() === "PUT" &&
        new URL(r.url()).pathname.endsWith("/documents/" + kind.toLowerCase())),
      button(action).click(),
    ]);
    if (!response.ok()) throw Error(kind + ".md " + action + " 失败 " + response.status());
    const saved = await response.json();
    await settings.getByText(action === "确认恢复" ? "已恢复历史版本" : "文档已保存").waitFor();
    if (!saved.revision || saved.content !== expected || await editor(kind).inputValue() !== expected) {
      throw Error(kind + ".md " + action + " 后的版本、回执或原文不符");
    }
    return saved.revision;
  };
  const conflict = async (kind, content, draft, external) => {
    await memory.fill(draft);
    await tab(kind).click();
    await editor(kind).fill(content);
    await submit(kind, content);
    await tab("MEMORY").click();
    await disk.waitFor();
    if (await memory.inputValue() !== draft || await disk.inputValue() !== external ||
        !await memory.isEditable() || await disk.isEditable()) {
      throw Error("磁盘修改后未保留可编辑的草稿与只读的磁盘原文");
    }
  };

  const original = "# 周报\n\n  保留原始页码。\n";
  const firstEdit = "复核引用日期。\n";
  const secondEdit = "对照最新目录。\n";
  const draft = "补充附录链接。\n";
  const preference = "先列出本周的变更。\n";
  const style = "标明所有引用的出处。\n";
  await page.setViewportSize({ width: 1440, height: 900 });
  await by(page, "button", "项目").click();
  await by(page, "button", "群").click();
  await by(page, "button", "工作区设置").click();
  await button("Bot 与模板").click();
  await by(by(settings, "article", "林星"), "button", "Bot 文档").press("Enter");
  await editor("USER").waitFor();
  await page.setViewportSize({ width: 390, height: 820 });
  await tab("USER").press("End");
  if (!await tab("MEMORY").evaluate(node => node === document.activeElement)) throw Error("End 未聚焦 MEMORY.md");
  await page.keyboard.press("Enter");
  await memory.waitFor();
  await page.setViewportSize({ width: 320, height: 820 });
  const visible = await tab("MEMORY").evaluate(async node => {
    await new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve)));
    const row = node.closest('[role="tablist"]').parentElement;
    const tab = node.getBoundingClientRect();
    const view = row.getBoundingClientRect();
    return node === document.activeElement && node.getAttribute("aria-selected") === "true" &&
      tab.left >= view.left + 3.5 && tab.right <= view.right - 3.5 && row.scrollLeft + row.clientWidth >= row.scrollWidth - 1;
  });
  await page.screenshot({ path: "tabs-320.png" });
  if (!visible) throw Error("缩窄窗口后 MEMORY.md 和焦点环未完整显示");
  const manual = await tab("MEMORY").evaluate(async node => {
    const row = node.closest('[role="tablist"]').parentElement;
    row.scrollLeft = 0;
    await new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve)));
    return row.scrollLeft;
  });
  if (manual !== 0) throw Error("手动滚动标签栏后被拉回");
  await page.setViewportSize({ width: 1440, height: 900 });
  await memory.fill(original);
  const initial = await submit("MEMORY", original);
  await capture("editor", 1440, memory);

  await conflict("SOUL", style, "这段草稿应在确认后放弃。\n", firstEdit);
  await button("使用磁盘内容").click();
  await button("确认使用磁盘内容").click();
  await disk.waitFor({ state: "hidden" });
  if (await memory.inputValue() !== firstEdit) throw Error("确认使用磁盘内容后仍显示草稿");

  await conflict("USER", preference, draft, secondEdit);
  for (const width of [1440, 1200, 900, 390]) await capture("conflict", width, disk);
  const merged = secondEdit + draft;
  await memory.fill(merged);
  await button("保存合并结果").click();
  await capture("merge", 390, button("确认合并"));
  await page.keyboard.press("Escape");
  await button("确认合并").waitFor({ state: "hidden" });
  if (await memory.inputValue() !== merged || await disk.inputValue() !== secondEdit) throw Error("取消合并时修改了草稿或磁盘原文");
  await button("保存合并结果").click();
  const result = await submit("MEMORY", merged, "确认合并");
  await button("版本历史").click();
  await button("查看版本 " + initial).click();
  const diff = await settings.getByLabel("版本差异").innerText();
  if (!diff.includes("保留原始页码。") || !diff.includes(draft.trim()) || !diff.includes(secondEdit.trim())) {
    throw Error("恢复前未展示历史原文与当前合并结果的差异");
  }
  await capture("history", 390, button("恢复此版本"));
  await button("恢复此版本").click();
  const restored = await submit("MEMORY", original, "确认恢复");
  const [versions] = await Promise.all([
    page.waitForResponse(r => new URL(r.url()).pathname.endsWith("/documents/memory/versions")),
    button("版本历史").click(),
  ]);
  if (!versions.ok()) throw Error("读取版本历史失败 " + versions.status());
  const { items } = await versions.json();
  if (items[0]?.revision !== restored || restored === initial || items[0].origin !== "restore" ||
      !items.some(row => row.revision === result && row.content === merged) ||
      ![firstEdit, secondEdit].every(content => items.some(row => row.origin === "disk" && row.content === content))) {
    throw Error("恢复未新增版本，或丢失了磁盘修改和合并记录");
  }
  await button("查看版本 " + result).waitFor();

  await page.setViewportSize({ width: 1440, height: 900 });
  await button("返回工作区").click();
  await settings.waitFor({ state: "hidden" });
  await page.reload();
  await by(page, "button", "频道侧栏").click();
  const panel = page.locator("#channel-context");
  await by(panel, "button", "频道管理").click();
  await panel.getByRole("button", { name: /^成员头像 林星/ }).press("Enter");
  await by(page, "menuitem", "Bot 文档").press("Enter");
  for (const [kind, expected] of [["USER", preference], ["SOUL", style], ["MEMORY", original]]) {
    await tab(kind).click();
    if (await editor(kind).inputValue() !== expected) throw Error("从成员资料重开后 " + kind + ".md 正文不符");
  }
  await capture("restored", 1440, memory);
  return "bot-documents-e2e passed";
}
