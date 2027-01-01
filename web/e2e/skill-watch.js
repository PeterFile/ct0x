async page => {
  const by = (role, name) => page.getByRole(role, { name, exact: true });
  const button = name => by("button", name);
  const panel = by("region", "管理导入的技能");
  const watch = by("switch", "监听本地更新");
  const read = path => page.evaluate(async path => {
    const response = await fetch("/api/v1/" + path);
    if (!response.ok) throw Error("读取技能失败 " + response.status);
    return response.json();
  }, path);
  async function submit(action, path, method = "POST") {
    const [response] = await Promise.all([
      page.waitForResponse(r => r.request().method() === method && r.url().endsWith("/api/v1/" + path)),
      action.click(),
    ]);
    const data = await response.json();
    if (!response.ok()) throw Error("技能操作失败 " + response.status + " " + data.error?.message);
    return data;
  }
  async function capture(file, action) {
    await action.scrollIntoViewIfNeeded();
    await action.click({ trial: true });
    if (!await action.evaluate(el => {
      const rect = el.getBoundingClientRect();
      return rect.left >= 0 && rect.right <= innerWidth && rect.top >= 0 && rect.bottom <= innerHeight &&
        document.documentElement.scrollWidth <= innerWidth;
    })) throw Error(file + " 的页面或操作超出视口");
    await page.screenshot({ path: file + ".png" });
  }

  await page.setViewportSize({ width: 1440, height: 900 });
  await button("项目").click();
  await button("群").click();
  const [project] = (await read("projects")).items;
  if (!project?.root_path) throw Error("缺少本地技能目录");
  for (const [name, width, projectID] of [["team-notes", 1440], ["project-notes", 390, project.id]]) {
    await page.setViewportSize({ width, height: width === 390 ? 844 : 900 });
    if (projectID) {
      await button("频道侧栏").click();
      await button("资料库").click();
      await button("项目技能").click();
    } else {
      await button("工作区设置").click();
      await page.locator('#settings-navigation [data-route="skills"]').click();
    }
    await button(projectID ? "导入技能" : "添加技能").click();
    await by("textbox", "目录路径").fill(project.root_path + "/" + name);
    await submit(button("预览导入"), "skill-imports/preview");
    await by("checkbox", name).check();
    if (await watch.getAttribute("aria-checked") !== "false") throw Error("首次导入不应默认开启监听");
    if (projectID) await page.emulateMedia({ reducedMotion: "reduce" });
    await watch.press("Space");
    if (await watch.getAttribute("aria-checked") !== "true") throw Error("空格键未开启本地监听");
    await capture(name + "-watch-" + width, button("确认导入"));
    const [original] = (await submit(button("确认导入"), "skill-imports")).items;
    if (!original.id || original.name !== name || original.project_id !== projectID || original.local_watch !== "watching") {
      throw Error("未在所选范围内启用本地监听");
    }
    const versions = "skills/" + original.id + "/versions" + (projectID ? "?project_id=" + projectID : "");
    async function assertCurrent(id, count) {
      const data = await read(versions);
      if (data.current_id !== id || data.items.length !== count) throw Error(name + " 的生效版本或归档数量异常");
    }
    await panel.getByText("有更新", { exact: true }).waitFor();
    await capture(name + "-notice-" + width, button("检查更新"));
    await assertCurrent(original.id, 1);
    const [item] = (await submit(button("检查更新"), "skill-imports/preview")).items;
    if (item.current_id !== original.id || item.skill.id === original.id || item.skill.content !== original.content) {
      throw Error(name + " 没有识别仅附属资源有变化的版本");
    }
    await capture(name + "-preview-" + width, button("取消更新"));
    await button("取消更新").click();
    await assertCurrent(original.id, 1);
    await submit(button("检查更新"), "skill-imports/preview");
    const [updated] = (await submit(button("确认更新"), "skill-imports")).items;
    if (updated.id !== item.skill.id || updated.local_watch !== "watching") throw Error("更新后监听或快照不符");
    await panel.getByText("有更新", { exact: true }).waitFor({ state: "hidden" });
    if (await watch.getAttribute("aria-checked") !== "true") throw Error("更新后未保持本地监听");
    await button("恢复").click();
    await page.getByRole("article", { name: /^技能版本/ }).nth(1).getByRole("button").click();
    await button("回滚到此版本").click();
    const restored = await submit(button("确认回滚"), "skills/" + original.id + "/rollback");
    if (restored.id !== original.id) throw Error("回滚后快照不符");
    await panel.getByText("有更新", { exact: true }).waitFor();
    await assertCurrent(original.id, 2);
    await capture(name + "-rolled-back-" + width, watch);
    const toggle = "skills/" + original.id + "/local-watch";
    const disabled = await submit(watch, toggle, "PUT");
    if (disabled.local_watch || disabled.id !== original.id) throw Error("停用监听后状态不符");
    const enabled = await submit(watch, toggle, "PUT");
    if (!enabled.local_watch || enabled.id !== original.id) throw Error("重新监听时未保留回滚版本");
    await panel.getByText("有更新", { exact: true }).waitFor();
    await assertCurrent(original.id, 2);
    if (!projectID) await button("关闭技能详情").click();
    await button(projectID ? "返回聊天" : "返回工作区").click();
  }
  await page.emulateMedia({ reducedMotion: null });
  await page.setViewportSize({ width: 1440, height: 900 });
  await button("工作区设置").click();
  await page.locator('#settings-navigation [data-route="skills"]').click();
  await button("添加技能").click();
  await by("textbox", "目录路径").fill(project.root_path + "/same-copy");
  const [copy] = (await submit(button("预览导入"), "skill-imports/preview")).items;
  if (!copy.directory_revision || copy.current_id !== copy.skill.id) throw Error("未识别相同内容的新目录");
  await by("article", "same-copy").getByText("目录已更换", { exact: true }).waitFor();
  const authorize = by("checkbox", "same-copy");
  if (await authorize.isChecked() || await button("确认导入").isEnabled()) throw Error("未选择时允许重新授权");
  await authorize.check();
  for (const width of [1440, 390]) {
    await page.setViewportSize({ width, height: width === 390 ? 844 : 900 });
    await capture("directory-replaced-" + width, button("确认导入"));
  }
  const [rebound] = (await submit(button("确认导入"), "skill-imports")).items;
  if (rebound.id !== copy.current_id || rebound.local_watch) throw Error("重新授权改变了快照或监听");
  await panel.waitFor();
  const enabled = await submit(watch, "skills/" + rebound.id + "/local-watch", "PUT");
  if (enabled.local_watch !== "watching" || (await read("skills/" + rebound.id + "/versions")).items.length !== 1) {
    throw Error("同内容授权后没有恢复监听或产生了额外版本");
  }
  await capture("directory-restored-390", button("检查更新"));
  return "skill-watch-e2e passed";
}
