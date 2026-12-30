async page => {
  await page.setViewportSize({ width: 1440, height: 900 });
  const button = name => page.getByRole("button", { name, exact: true });
  const content = "---\nname: source-check\ndescription: 检查材料来源\n---\n  逐条检查引用。\n\n\t保留原文。\n";
  const name = page.getByRole("textbox", { name: "技能名称", exact: true });
  const text = page.getByRole("textbox", { name: "SKILL.md 正文", exact: true });
  const posts = [];
  const submitted = response => response.request().method() === "POST" && response.url().endsWith("/skills");
  page.on("request", request => {
    if (request.method() === "POST" && request.url().endsWith("/skills")) posts.push(request.postDataJSON());
  });
  await button("项目").click();
  await button("群").click();
  await button("频道侧栏").click();
  await button("资料库").click();
  await button("项目技能").click();
  await button("新建技能草稿").click();
  const save = button("保存频道技能草稿");
  const outlines = () => Promise.all([name, text].map(field => field.evaluate(async el => {
    const frame = el.parentElement;
    await Promise.all(frame.getAnimations().map(animation => animation.finished));
    return getComputedStyle(frame).boxShadow;
  })));
  const initial = await outlines();
  await save.click();
  if (!await name.evaluate(n => n === document.activeElement) || posts.length) throw Error("空草稿已提交");
  await name.fill("   ");
  await save.click();
  await save.focus();
  const invalid = await outlines();
  if (posts.length || invalid.some((edge, i) => edge === initial[i])) throw Error("技能名称或正文的校验提示在失焦后消失");
  await name.fill("  source-check ");
  await text.fill(content);
  await save.focus();
  const corrected = await outlines();
  if (corrected.some((edge, i) => edge !== initial[i])) throw Error("修改技能名称和正文后仍显示校验错误");
  await page.getByRole("heading", { name: /新建技能草稿.*尚未保存/ }).waitFor();
  await page.screenshot({ path: "skill-editor.png" });
  await button("返回技能列表").click();
  await button("关闭详情").click();
  await button("频道侧栏").click();
  await button("资料库").click();
  await button("项目技能").click();
  await button("新建技能草稿").click();
  if (await text.inputValue() !== content || await name.inputValue() !== "  source-check " || posts.length) throw Error("未提交的技能草稿丢失");
  const saved = page.waitForResponse(submitted);
  await save.click();
  const created = await saved;
  const draft = await created.json();
  if (!created.ok()) throw Error("未创建频道草稿 " + created.status() + " " + draft.error?.message);
  const status = page.getByRole("status");
  await status.filter({ hasText: "技能草稿已保存。" }).waitFor();
  if (!draft.id || draft.source !== "project_draft" || posts.length !== 1 || posts[0].name !== "source-check" ||
      posts[0].content !== content || posts[0].channel_id !== draft.channel_id || posts[0].project_id !== draft.project_id) {
    throw Error("提交的技能、原文或保存范围不符");
  }
  const promotion = page.getByText("提升为全局技能", { exact: true });
  await promotion.press("Enter");
  const agree = page.getByRole("switch", { name: "确认允许在全局技能库复用此正文" });
  const promote = button("确认提升");
  await promote.click();
  if (await agree.isChecked() || !await agree.evaluate(n => n === document.activeElement) || posts.length !== 1) throw Error("缺少全局许可仍能提交");
  await agree.press("Space");
  await page.screenshot({ path: "skill-promotion.png" });
  const receipt = page.waitForResponse(submitted);
  await promote.press("Enter");
  const promoted = await receipt;
  const global = await promoted.json();
  if (!promoted.ok()) throw Error("未提升技能 " + promoted.status() + " " + global.error?.message);
  await status.filter({ hasText: "已保存为全局复用技能。" }).waitFor();
  if (!global.id || global.id === draft.id || global.content_sha256 !== draft.content_sha256 || global.source !== "user" ||
      global.channel_id || global.project_id || posts.length !== 2 || posts[1].promote_from !== draft.id || posts[1].content !== "" ||
      posts[1].project_id !== draft.project_id || posts[1].channel_id !== draft.channel_id) throw Error("提升回执与原快照不符");
  const detail = page.getByRole("region", { name: "技能详情" });
  await detail.getByText("用户安装", { exact: true }).waitFor();
  const facts = detail.getByText("查看技术标识", { exact: true });
  const identifier = detail.getByText(global.id, { exact: true });
  const digest = detail.getByText(global.content_sha256, { exact: true });
  await facts.click();
  await identifier.waitFor();
  await digest.waitFor();
  await facts.press("Space");
  await digest.waitFor({ state: "hidden" });
  await facts.press("Enter");
  await facts.press("Space");
  await facts.press("Enter");
  await facts.evaluate(async node => {
    await Promise.allSettled(node.closest("details").getAnimations({ subtree: true }).map(animation => animation.finished));
  });
  if (!await facts.evaluate(node => node === document.activeElement) || !await identifier.isVisible() || !await digest.isVisible()) {
    throw Error("连续开合后技术标识不可见或焦点丢失");
  }
  if (await promotion.count()) throw Error("全局快照仍可提升");
  await page.screenshot({ path: "skill-saved.png" });
  return "skill-draft-e2e passed";
}
