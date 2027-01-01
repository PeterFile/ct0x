async page => {
  page.setDefaultTimeout(10000);
  const button = (host, name) => host.getByRole("button", { name, exact: true });
  const skillField = host => host.getByRole("textbox", { name: "技能", exact: true });
  const skillsFilled = async host => {
    const labels = await host.getByRole("button", { name: /^移除 / }).evaluateAll(items => items.map(item => item.getAttribute("aria-label")));
    return labels.join() === "移除 csv,移除 check,移除 review" && await skillField(host).inputValue() === "";
  };
  const retypeReview = async host => {
    const remove = button(host, "移除 review");
    await remove.click();
    await remove.waitFor({ state: "hidden" });
    await skillField(host).fill("review");
  };
  const writes = [];
  page.on("request", request => {
    const path = new URL(request.url()).pathname;
    if (request.method() !== "GET" && /\/(?:agent-profiles|members)(?:\/[^/]+)?$/.test(path)) {
      writes.push({ path, method: request.method(), body: request.postDataJSON() });
    }
  });
  await page.setViewportSize({ width: 1440, height: 900 });
  await button(page, "项目").click();
  await button(page, "群").click();
  await button(page, "工作区设置").click();
  await button(page, "返回工作区").click();
  const channelUrl = page.url();
  await page.getByRole("button", { name: /^频道成员/ }).click();
  const panel = page.getByRole("dialog", { name: "频道成员", exact: true });
  await button(panel, "添加 Bot").click();
  await page.getByRole("menuitem", { name: "浏览模板", exact: true }).click();
  const browser = page.getByRole("dialog", { name: "浏览模板", exact: true });
  const manage = button(browser, "管理模板");
  await manage.click();
  const templates = page.getByRole("dialog", { name: "管理模板", exact: true });
  await button(templates, "新建模板").click();
  const form = templates.locator(".people-editor");
  const name = "资料校对";
  const role = "核实数据。\n保留原文和页码。";
  const roleField = form.getByRole("textbox", { name: "角色", exact: true });
  await form.getByRole("textbox", { name: "名称", exact: true }).fill(name);
  await roleField.fill("核实数据。");
  await page.goBack();
  await button(templates, "继续编辑").click();
  if (page.url() !== channelUrl || await roleField.inputValue() !== "核实数据。" || writes.length) {
    throw Error("浏览器后退丢失模板草稿、来源或提前写入");
  }
  await skillField(form).fill(" csv，check,\n review ");
  const draft = await skillField(form).inputValue();
  const pending = await skillField(form).evaluate(el => new FormData(el.form).get("skills"));
  if (draft.trim() !== "review" || pending !== "csv\ncheck\n" + draft) {
    throw Error("技能标签或未失焦的草稿未进入表单 " + JSON.stringify({ draft, pending }));
  }
  await skillField(form).press("Enter");
  if (!await skillsFilled(form) || writes.length) throw Error("回车未确认技能或提前提交了模板");
  await form.locator(".model-trigger").press("ArrowDown");
  const picker = page.getByRole("dialog", { name: "选择 Agent 和模型", exact: true });
  await picker.waitFor();
  if (await page.locator("dialog:modal").count() !== 1 || !await templates.isVisible()) throw Error("模型选择器替换或遮挡了模板弹窗");
  await page.setViewportSize({ width: 390, height: 844 });
  await picker.getByRole("searchbox").press("Escape");
  await picker.waitFor({ state: "hidden" });
  if (!await form.locator(".model-trigger").evaluate(el => document.activeElement === el) ||
      await roleField.inputValue() !== "核实数据。" || writes.length) throw Error("取消模型选择丢失焦点、修改草稿或提前写入");
  await page.setViewportSize({ width: 1440, height: 900 });
  await form.locator(".model-trigger").click();
  await button(picker, "test").click();
  await button(picker, "应用选择").click();
  if (writes.length) throw Error("选择 Agent 就提交了模板");
  await page.screenshot({ path: "new-template.png" });
  const create = page.waitForResponse(response => response.request().method() === "POST" && response.url().endsWith("/agent-profiles"));
  await button(form, "创建模板").click();
  const profile = await (await create).json();
  if (!profile.id || profile.name !== name || profile.provider_id !== "test" || profile.skills?.join() !== "csv,check,review") {
    throw Error("新建模板的身份、Agent 或技能不符");
  }
  const row = templates.getByRole("article", { name, exact: true });
  await button(row, "编辑模板").click();
  if (!await skillsFilled(form)) throw Error("技能标签没有按顺序预填");
  await roleField.fill(role);
  await page.setViewportSize({ width: 390, height: 844 });
  await retypeReview(form);
  await page.screenshot({ path: "edit-template-390.png" });
  const saveBox = await button(form, "保存更改").boundingBox();
  if (!saveBox || !await skillField(form).evaluate(el => el === document.activeElement &&
      new FormData(el.form).get("skills") === "csv\ncheck\nreview")) throw Error("保存前技能草稿或焦点错误");
  const update = page.waitForResponse(response =>
    response.request().method() === "PUT" && response.url().endsWith("/agent-profiles/" + profile.id));
  await page.mouse.click(saveBox.x + saveBox.width / 2, saveBox.y + saveBox.height / 2);
  const edited = await (await update).json();
  if (edited.id !== profile.id || edited.role !== role) throw Error("更新了错误的模板或角色");
  if (writes.length !== 2 || writes[1].body.skills?.join() !== "csv,check,review" || edited.skills?.join() !== "csv,check,review") {
    throw Error("窄屏单击保存没有按原顺序提交全部技能");
  }
  await page.setViewportSize({ width: 1440, height: 900 });
  await row.waitFor();
  await button(templates, "关闭").click();
  await manage.waitFor();
  if (!await manage.evaluate(el => document.activeElement === el)) throw Error("管理模板关闭后未返回选择器");
  const search = browser.getByRole("searchbox", { name: "搜索模板", exact: true });
  await search.fill(name);
  await page.locator(".template-description").getByText(name, { exact: true }).waitFor();
  await search.press("Enter");
  const dialog = page.getByRole("dialog", { name: "添加成员", exact: true });
  const member = dialog.getByRole("textbox", { name: "名称", exact: true });
  if (await member.inputValue() !== name || await dialog.locator("textarea[name=role]").inputValue() !== role ||
      !await skillsFilled(dialog) || writes.length !== 2) {
    throw Error("模板预填、成员角色或预填时的写入次数错误");
  }
  await member.fill("林晨");
  await button(dialog, "关闭").click();
  await button(dialog, "继续编辑").click();
  if (await member.inputValue() !== "林晨" || writes.length !== 2) throw Error("继续编辑丢失成员资料或提前提交");
  await page.screenshot({ path: "apply-template.png" });
  await retypeReview(dialog);
  await dialog.getByText("csv", { exact: true }).click();
  if (await skillField(dialog).inputValue() !== "review" ||
      await skillField(dialog).evaluate(el => new FormData(el.form).get("skills")) !== "csv\ncheck\nreview") {
    throw Error("点击前面的技能标签丢失末尾草稿");
  }
  const add = page.waitForResponse(response => response.request().method() === "POST" && response.url().endsWith("/members"));
  await button(dialog, "保存成员").click();
  const joined = await (await add).json();
  await panel.getByText("林晨", { exact: true }).first().waitFor();
  if (!joined.id || joined.profile_id !== profile.id || joined.name !== "林晨" || joined.role !== role ||
      joined.status !== "active" || joined.join_kind !== "preset" || writes.length !== 3 ||
      joined.skills?.join() !== "csv,check,review" || writes[2].body.skills?.join() !== "csv,check,review" ||
      writes[2].body.profile_id !== profile.id || !writes[2].body.use_runner_model || !writes[2].body.use_runner_thinking_level ||
      writes[2].path !== "/api/v1/projects/" + joined.project_id + "/channels/" + joined.channel_id + "/members") {
    throw Error("预设模板、成员加入范围或继承标记不符");
  }
  await page.screenshot({ path: "saved-member.png" });
  await button(panel, "设置 林晨 的 Agent").click();
  const editing = page.getByRole("dialog", { name: "编辑成员", exact: true });
  await editing.getByRole("textbox", { name: "角色", exact: true }).fill("  ");
  const patch = page.waitForResponse(response => response.request().method() === "PATCH" && response.url().endsWith("/members/" + joined.id));
  await button(editing, "保存成员").click();
  const updated = await (await patch).json();
  await editing.waitFor({ state: "hidden" });
  if (updated.id !== joined.id || updated.role !== role || updated.profile_id !== profile.id ||
      writes.length !== 4 || writes[3].body.role || writes[3].path !== writes[2].path + "/" + joined.id) {
    throw Error("编辑未沿用模板默认角色或目标成员错误");
  }
  return "template-member-e2e passed";
}
