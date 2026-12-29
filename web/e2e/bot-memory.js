async page => {
  page.setDefaultTimeout(10000);
  const by = (host, role, name) => host.getByRole(role, { name, exact: true });
  const settings = by(page, "region", "工作区设置");
  const button = (name, host = settings) => by(host, "button", name);
  const tab = kind => by(settings, "tab", { USER: "用户偏好", SOUL: "角色设定", MEMORY: "记忆" }[kind]);
  const raw = by(settings, "textbox", "MEMORY.md 内容");
  const list = settings.getByLabel("记忆条目", { exact: true });
  const row = text => list.getByRole("article").filter({ hasText: text });
  const editor = by(settings, "textbox", "记忆内容");
  const project = by(settings, "combobox", "适用项目");
  const channel = by(settings, "combobox", "适用频道");
  const expires = settings.getByLabel("到期时间", { exact: true });
  const note = "周报保留原始页码。";
  const external = "周报保留修订后的页码。";
  const draft = note + "附上引用日期。";
  const merged = external + "附上引用日期。";
  const scope = "项目 测试 频道 群";

  const capture = async (stage, width, target) => {
    await page.setViewportSize({ width, height: width === 390 ? 844 : 900 });
    await target.scrollIntoViewIfNeeded();
    const issue = await target.evaluate(async action => {
      await new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve)));
      const rect = action.getBoundingClientRect();
      const hit = document.elementFromPoint(rect.left + rect.width / 2, rect.top + rect.height / 2);
      if (!action.contains(hit)) return "操作被遮挡";
      if (document.documentElement.scrollWidth > innerWidth) return "页面横向溢出";
      const root = action.closest("#workspace-page");
      for (const node of [root, ...root.querySelectorAll('[role="tabpanel"], article, form, button, input, textarea, select')]) {
        if (!node.clientWidth) continue;
        const box = node.getBoundingClientRect();
        if (box.left < 0 || box.right > innerWidth ||
            (!node.matches("input, textarea, select") && node.scrollWidth > node.clientWidth)) {
          return "横向溢出 " + (node.getAttribute("aria-label") || node.tagName);
        }
      }
    });
    await page.screenshot({ path: stage + "-" + width + ".png", animations: "disabled" });
    if (issue) throw Error(stage + " 在 " + width + " 像素宽度下" + issue);
  };
  const checkRow = async (content, range, source, revision, ...labels) => {
    const item = row(content);
    await item.filter({ hasText: revision }).filter({ hasText: range }).waitFor();
    const facts = item.getByText("版本详情", { exact: true });
    if (!await item.getByText(revision, { exact: true }).isVisible()) await facts.click();
    const text = await item.innerText();
    for (const label of [range, source, "来源版本", revision, ...labels]) {
      if (!text.includes(label)) throw Error("记忆条目未显示" + label);
    }
  };
  const confirm = async ({ projectID, channelID, expiresAt, undo, content = note }) => {
    await button(undo ? "撤销上次操作" : "保存记忆").click();
    const [response] = await Promise.all([
      page.waitForResponse(r => r.request().method() === "POST" && new URL(r.url()).pathname.endsWith("/memory/actions")),
      button(undo ? "确认撤销" : "确认保存").click(),
    ]);
    if (response.status() !== 200) throw Error("记忆操作失败 " + response.status());
    const saved = await response.json();
    const item = saved.items.find(entry => entry.content === content);
    if (!saved.revision || saved.conflict || !item || item.project_id !== projectID ||
        (item.channel_id || "") !== (channelID || "") || item.origin !== "editor" ||
        item.source_revision !== (undo || saved.revision) ||
        (item.expires_at ? Date.parse(item.expires_at) : undefined) !== expiresAt ||
        (item.issue || "") !== (expiresAt ? "expired" : "")) {
      throw Error("记忆操作回执中的正文、范围、来源或期限不符");
    }
    await editor.waitFor({ state: "hidden" });
    await checkRow(content, channelID ? scope : "项目 测试", "界面编辑", item.source_revision, ...(expiresAt ? ["已过期"] : []));
    return saved.revision;
  };

  await page.setViewportSize({ width: 1440, height: 900 });
  await button("项目", page).click();
  await button("群", page).click();
  await button("工作区设置", page).click();
  await button("Bot 与模板").click();
  await button("Bot 文档", by(settings, "article", "林星")).click();
  const [initial] = await Promise.all([
    page.waitForResponse(r => new URL(r.url()).pathname.endsWith("/documents/memory") && r.ok()),
    tab("MEMORY").click(),
  ]);
  const file = await initial.json();
  if (file.origin !== "disk" || await raw.inputValue() !== note + "\n\n  每周五汇总。  \n") {
    throw Error("MEMORY.md 没有按原文读取磁盘上的手写段落");
  }
  await button("管理记忆").click();
  await checkRow(note, "此 Bot 跨频道", "磁盘编辑", file.revision);
  const edit = button("编辑记忆", row(note));
  await capture("handwritten", 1440, edit);
  await edit.click();
  if (await project.inputValue() || await editor.inputValue() !== note) throw Error("手写段落默认范围或内容不符");
  const [projectID] = await project.selectOption({ label: "测试" });
  await confirm({ projectID });
  await edit.click();
  if (await project.inputValue() !== projectID || await channel.inputValue()) throw Error("项目范围未保留");
  const [channelID] = await channel.selectOption({ label: "群" });
  for (const width of [1440, 1200, 900, 390]) await capture("channel", width, button("保存记忆"));
  const active = await confirm({ projectID, channelID });

  await edit.click();
  const past = "2001-02-03T12:30";
  await expires.fill(past);
  await confirm({ projectID, channelID, expiresAt: await page.evaluate(value => Date.parse(value), past) });
  await capture("expired", 390, button("撤销上次操作"));
  await confirm({ projectID, channelID, undo: active });
  await edit.click();
  if (await expires.inputValue() || await channel.inputValue() !== channelID) throw Error("撤销未恢复频道范围和长期有效状态");
  await editor.fill(draft);
  await button("返回 Bot 列表").click();
  await button("继续编辑").click();
  await page.waitForFunction(() => document.activeElement?.tagName === "TEXTAREA");
  if (await editor.inputValue() !== draft || !await editor.evaluate(node => document.activeElement === node)) {
    throw Error("取消离开后草稿或编辑焦点丢失");
  }

  await tab("SOUL").click();
  await by(settings, "textbox", "SOUL.md 内容").fill("校对引用和页码。");
  await button("保存文档").click();
  await settings.getByText("文档已保存").waitFor();
  await tab("MEMORY").click();
  await settings.getByText("文档已变更，草稿已保留").waitFor();
  if (await editor.inputValue() !== draft || await button("保存记忆").isEnabled()) {
    throw Error("外部修改后草稿丢失或仍可直接覆盖磁盘");
  }
  if (await page.evaluate(texts => texts.some(text => JSON.stringify(localStorage).includes(text)), [note, external])) {
    throw Error("记忆正文或草稿写入了本地存储");
  }
  const latest = await page.evaluate(async id => {
    const response = await fetch("/api/v1/bots/" + encodeURIComponent(id) + "/memory");
    if (!response.ok) throw Error("读取磁盘记忆失败 " + response.status);
    return response.json();
  }, file.bot_id);
  const conflict = latest.items.find(item => item.content === external);
  if (latest.conflict || conflict?.issue !== "conflict" || conflict.project_id !== projectID || conflict.channel_id !== channelID) {
    throw Error("外部修改没有保留原范围并标记单条冲突");
  }
  await capture("conflict", 390, button("取消编辑"));
  const jump = button("查看最新内容");
  if (!await jump.evaluate(node => {
    const rect = node.getBoundingClientRect();
    return rect.top >= 0 && rect.bottom <= innerHeight && node.contains(document.elementFromPoint(rect.x + rect.width / 2, rect.y + rect.height / 2));
  })) throw Error("保存按钮附近无法查看冲突原因");
  await jump.click();
  const notice = settings.getByText("文档已变更，草稿已保留");
  if (!await notice.evaluate(node => document.activeElement === node) || await editor.inputValue() !== draft) {
    throw Error("查看最新内容时未聚焦冲突或遗失了草稿");
  }
  await capture("latest", 390, notice);
  await button("取消编辑").click();
  await button("放弃草稿").click();
  const review = button("核对记忆", row(external));
  await capture("review", 390, review);
  await checkRow(external, scope, "磁盘编辑", latest.revision);
  await review.click();
  if (await editor.inputValue() !== external || await project.inputValue() !== projectID || await channel.inputValue() !== channelID) {
    throw Error("核对时未保留磁盘原文或原范围");
  }
  await editor.fill(merged);
  const resolved = await confirm({ projectID, channelID, content: merged });
  await capture("resolved", 1440, button("编辑记忆", row(merged)));
  await button("编辑原文").click();
  await settings.getByText("文件详情", { exact: true }).click();
  await settings.getByText(resolved, { exact: true }).waitFor();
  const content = await raw.inputValue();
  if (!content.includes(merged) || !content.endsWith("\n\n  每周五汇总。  \n")) throw Error("核对后原文丢失修改或破坏其他段落");
  return "bot-memory-e2e passed";
}
