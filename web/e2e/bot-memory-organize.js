async page => {
  page.setDefaultTimeout(10000);
  const by = (host, role, name) => host.getByRole(role, { name, exact: true });
  const settings = by(page, "dialog", "工作区设置");
  const button = (name, host = settings) => by(host, "button", name);
  const entries = by(settings, "region", "记忆条目");
  const preview = by(settings, "region", "整理预览");
  const organize = button("整理记忆");
  const cancel = button("取消整理", preview);
  const confirm = button("确认整理", preview);
  const undo = button("撤销上次操作");
  const row = n => by(entries, "article", "记忆 " + n);
  const checkbox = name => by(preview, "checkbox", "移出" + name);
  const hand = checkbox("重复记忆 2");
  const shift = checkbox("过期记忆 4");
  const approved = checkbox("重复记忆 5");
  const meeting = checkbox("过期记忆 7");
  const scope = "项目 测试 · 频道 群";
  const errors = [];
  let writes = 0;
  page.on("pageerror", error => errors.push(error.message));
  page.on("request", request => {
    const path = new URL(request.url()).pathname;
    if (request.method() === "POST" && path.endsWith("/memory/actions")) writes++;
    if (request.method() === "PUT" && path.includes("/documents/")) errors.push("整理时绕过条目操作改写了文档");
  });

  const capture = async (stage, target, focused = false) => {
    await target.waitFor();
    if (!focused) await target.scrollIntoViewIfNeeded();
    const issue = await target.evaluate(async (node, checkFocus) => {
      await new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve)));
      if (checkFocus && document.activeElement !== node) return "未聚焦预期操作";
      const rect = node.getBoundingClientRect();
      if (!node.contains(document.elementFromPoint(rect.x + rect.width / 2, rect.y + rect.height / 2))) return "目标被遮挡或未滚入视野";
      if (document.documentElement.scrollWidth > innerWidth) return "页面横向溢出";
      const root = node.closest("#workspace-page");
      for (const el of [root, ...root.querySelectorAll('section, article, details, button, input, [role="tabpanel"]')]) {
        if (!el.clientWidth) continue;
        const box = el.getBoundingClientRect();
        if (box.left < 0 || box.right > innerWidth || (!el.matches("input") && el.scrollWidth > el.clientWidth)) {
          return "横向溢出 " + (el.getAttribute("aria-label") || el.tagName);
        }
      }
    }, focused);
    const name = stage + "-" + page.viewportSize().width;
    await page.screenshot({ path: name + ".png", animations: "disabled" });
    if (issue) throw Error(name + " " + issue);
  };

  await page.setViewportSize({ width: 1440, height: 900 });
  await button("测试", page).click();
  await button("群", page).click();
  await button("工作区设置", page).click();
  await button("Bot 管理").click();
  await button("Bot 文档", by(settings, "article", "林星")).click();
  const [raw] = await Promise.all([
    page.waitForResponse(r => new URL(r.url()).pathname.endsWith("/documents/memory") && r.ok()),
    by(settings, "tab", "MEMORY.md").click(),
  ]);
  const file = await raw.json();
  const path = "/api/v1/bots/" + encodeURIComponent(file.bot_id);
  const [initial] = await Promise.all([
    page.waitForResponse(r => new URL(r.url()).pathname === path + "/memory" && r.ok()),
    button("管理记忆").click(),
  ]);
  const original = await initial.json();
  const [first, second, channel, oldShift, copy, project, oldMeeting] = original.items;
  if (file.revision !== original.revision || original.items.length !== 7 || first.content !== second.content || !copy.source ||
      copy.content !== channel.content || project.content !== channel.content || project.channel_id || !channel.channel_id ||
      channel.project_id !== project.project_id || channel.project_id !== copy.project_id ||
      channel.channel_id !== copy.source.channel_id || copy.channel_id !== channel.channel_id ||
      oldShift.issue !== "expired" || oldMeeting.issue !== "expired") throw Error("整理前记忆条目、来源或范围不符");

  const inspectSource = async item => {
    await item.getByText("查看来源", { exact: true }).click();
    const source = item.locator("details").filter({ hasText: "查看来源" });
    await source.getByText(scope, { exact: true }).waitFor();
    const text = await source.innerText();
    for (const key of ["source", "candidate_id", "member_id", "message_id", "turn_id", "project_id", "channel_id"]) {
      if (!copy.source[key] || !text.includes(copy.source[key])) throw Error("无法核对审批来源 " + key);
    }
  };
  const verifyFile = async (count, revision, content) => {
    const disk = await page.evaluate(async url => {
      const response = await fetch(url);
      if (!response.ok) throw Error("读取磁盘原文失败 " + response.status);
      return response.json();
    }, path + "/documents/memory");
    if (disk.revision !== revision || disk.content !== content || disk.conflict) throw Error("MEMORY.md 版本或原文不符");
    if (writes !== count) throw Error("预期写入 " + count + " 次，实际 " + writes + " 次");
    if (errors.length) throw Error(errors.join("\n"));
    const leaked = await page.evaluate(texts => texts.some(text =>
      JSON.stringify(localStorage).includes(text) || JSON.stringify(sessionStorage).includes(text)),
      [first.content, copy.content, copy.source.source, oldShift.content]);
    if (leaked) throw Error("记忆正文或来源出现在浏览器存储中");
  };
  const submit = async (action, base, selections, expected) => {
    const [response] = await Promise.all([
      page.waitForResponse(r => r.request().method() === "POST" && new URL(r.url()).pathname === path + "/memory/actions"),
      (action === "undo" ? button("确认撤销") : confirm).click(),
    ]);
    const body = response.request().postDataJSON();
    if (body.action !== action || body.base_revision !== base || Object.keys(body).length !== (selections ? 3 : 2) ||
        body.selections?.length !== selections?.length || selections?.some((item, i) => {
          const actual = body.selections[i];
          return Object.keys(actual).length !== Object.keys(item).length || Object.keys(item).some(key => item[key] !== actual[key]);
        })) throw Error(action + " 提交的选择、顺序、保留项或版本不符");
    if (response.status() !== 200) throw Error(action + " 失败 " + response.status());
    const saved = await response.json();
    if (saved.bot_id !== file.bot_id || !saved.revision || saved.revision === base || saved.conflict ||
        !!saved.can_undo !== !!selections || JSON.stringify(saved.items) !== JSON.stringify(expected)) {
      throw Error(action + " 回执未保留条目顺序、范围、来源、过期状态或撤销能力");
    }
    return saved.revision;
  };

  const openPreview = async () => {
    await organize.click();
    await cancel.waitFor();
    if (await preview.getByRole("checkbox").count() !== 4 || !await hand.isChecked() || !await approved.isChecked() ||
        await shift.isChecked() || await meeting.isChecked()) throw Error("预览应只预选重复项，不选过期项或跨范围同文项");
  };
  const block = item => "<!--aw:m " + item.id + "-->\r\n" + item.content + "\r\n<!--aw:/m " + item.id + "-->";
  let revision = original.revision;
  for (const [width, count] of [[1440, 0], [390, 2]]) {
    const narrow = width === 390;
    await page.setViewportSize({ width, height: narrow ? 844 : 900 });
    await row(5).filter({ hasText: scope }).waitFor();
    await openPreview();
    await capture("preview", cancel, true);
    const duplicate = by(preview, "article", "重复记忆 5");
    await duplicate.filter({ hasText: "保留记忆 3" }).filter({ hasText: channel.content }).filter({ hasText: scope }).waitFor();
    await by(preview, "article", "重复记忆 2").filter({ hasText: "保留记忆 1" }).waitFor();
    await by(preview, "article", "过期记忆 4").filter({ hasText: oldShift.content }).filter({ hasText: "项目 测试" }).waitFor();
    await inspectSource(duplicate);
    await capture("source", duplicate.getByText(copy.source.source, { exact: true }));
    await hand.click();
    await approved.click();
    if (!await confirm.isDisabled()) throw Error("未选择任何条目仍可确认整理");
    await meeting.check();
    await capture("selection", meeting, true);
    if (narrow) await page.keyboard.press("Escape");
    else await cancel.click();
    await preview.waitFor({ state: "hidden" });
    await capture("cancel", organize, true);
    await verifyFile(count, revision, file.content);

    await openPreview();
    const selections = [{ id: second.id, reason: "duplicate", keep_id: first.id }];
    const remaining = [first, channel];
    let content = file.content.replace(first.content + "\r\n\r\n" + second.content, first.content).replace("\r\n\r\n" + block(copy), "");
    if (narrow) {
      await shift.check();
      selections.push({ id: oldShift.id, reason: "expired" });
      content = content.replace("\r\n\r\n" + block(oldShift), "");
    } else remaining.push(oldShift);
    selections.push({ id: copy.id, reason: "duplicate", keep_id: channel.id });
    remaining.push(project, oldMeeting);
    await capture("confirm", confirm);
    await verifyFile(count, revision, file.content);
    const saved = await submit("organize", revision, selections, remaining);
    await entries.getByRole("status").filter({ hasText: "已整理 " + selections.length + " 条记忆，可撤销上次操作。" }).waitFor();
    await capture("organized", undo, true);
    await verifyFile(count + 1, saved, content);
    await row(2).filter({ hasText: scope }).filter({ hasText: channel.content }).waitFor();
    await row(remaining.length - 1).getByText("项目 测试", { exact: true }).waitFor();
    await row(remaining.length).filter({ hasText: oldMeeting.content }).filter({ hasText: "已过期" }).waitFor();
    await button("已批准").click();
    const archived = by(entries, "article", "已批准 1");
    await archived.filter({ hasText: "曾批准 · 当前记忆中无此条目" }).waitFor();
    await inspectSource(archived);
    await button("记忆条目").click();
    await undo.click();
    await entries.getByRole("alert").filter({ hasText: saved }).waitFor();
    revision = await submit("undo", saved, undefined, original.items);
    await entries.getByRole("status").filter({ hasText: "已撤销上次操作" }).waitFor();
    await row(4).filter({ hasText: oldShift.content }).filter({ hasText: "已过期" }).waitFor();
    await inspectSource(row(5));
    await capture("restored", row(5).getByText(copy.source.source, { exact: true }));
    await verifyFile(count + 2, revision, file.content);
  }
  return "bot-memory-organize-e2e passed";
}
