async page => {
  const button = name => page.getByRole("button", { name, exact: true });
  const input = name => page.getByRole("textbox", { name, exact: true });
  const resize = width => page.setViewportSize({ width, height: width === 390 ? 844 : 900 });
  const read = path => page.evaluate(async path => {
    const response = await fetch("/api/v1/" + path);
    if (!response.ok) throw Error("无法读取 " + path + " " + response.status);
    return response.json();
  }, path);
  async function submit(label, path) {
    const [response] = await Promise.all([
      page.waitForResponse(r => r.request().method() === "POST" && r.url().endsWith("/api/v1/" + path)),
      button(label).click(),
    ]);
    const result = await response.json();
    if (!response.ok()) throw Error(label + "失败 " + response.status() + " " + result.error?.message);
    return result;
  }
  async function capture(file, action) {
    await action.scrollIntoViewIfNeeded();
    await page.screenshot({ path: file + ".png" });
    const bounds = await action.evaluate(el => ({
      box: el.getBoundingClientRect().toJSON(), width: innerWidth, height: innerHeight, pageWidth: document.documentElement.scrollWidth,
    }));
    const { box, width, height, pageWidth } = bounds;
    if (box.left < 0 || box.right > width || box.top < 0 || box.bottom > height || pageWidth > width) {
      throw Error(file + " 的操作按钮或页面超出视口 " + JSON.stringify(bounds));
    }
    await action.click({ trial: true });
  }

  await resize(1440);
  await button("项目").click();
  await button("群").click();
  const [project] = (await read("projects")).items;
  if (!project?.root_path) throw Error("测试项目缺少技能来源目录");
  const list = "skills?project_id=" + project.id;
  const originals = (await read(list)).items;
  const updating = originals.length > 0;
  const first = "按原版清单核对材料";
  const second = "按新版清单核对材料";
  const originalFile = "references/original.md";
  const updatedFile = "references/updated.md";
  for (const [scope, kind, name, width] of [
    ["工作区", "git", "source-review", 1440],
    ["工作区", "local", "style-guide", 390],
    ["项目", "local", "report-check", 1440],
    ["项目", "git", "release-notes", 390],
  ]) {
    const projectID = scope === "项目" ? project.id : undefined;
    const detail = page.getByRole(projectID ? "region" : "dialog", { name: "技能详情", exact: true });
    async function checkDetail(revision, resource) {
      await detail.getByRole("heading", { name, exact: true }).waitFor();
      const body = detail.getByLabel("技能正文");
      if (projectID) await detail.getByText("查看工作方式", { exact: true }).click();
      else await body.getByRole("heading", { name: revision, level: 1 }).waitFor();
      await body.filter({ hasText: revision }).waitFor();
      await detail.getByText(resource, { exact: true }).waitFor();
    }
    const git = kind === "git";
    const file = name + "-" + width;
    async function checkConfirmation(stage, action) {
      const other = width === 390 ? 1440 : 390;
      await capture(file + "-" + stage, action);
      await resize(other);
      await capture(name + "-" + other + "-" + stage, action);
      await resize(width);
    }
    await resize(width);
    if (projectID) {
      await button("频道侧栏").click();
      await button("资料库").click();
      await button("项目技能").click();
    } else {
      if (width === 390) await button("展开侧栏").click();
      await button("工作区设置").click();
      if (width === 390) await page.locator(".settings-switch").click();
      await page.locator('#settings-navigation [data-route="skills"]').click();
    }

    const original = originals.find(item => item.name === name);
    if (updating) {
      if (!original || original.project_id !== projectID) throw Error(name + " 重开后丢失或范围错误");
      await button(name + " " + scope + (git ? " Git 导入" : "本地导入")).click();
      await checkDetail(first, originalFile);
    } else {
      await button(projectID ? "导入技能" : "添加技能").click();
      await page.getByRole("combobox", { name: "来源类型" }).selectOption(kind);
      if (git) {
        await input("仓库地址").fill(project.root_path);
        await input("Git 引用").fill("main");
        await input("子目录").fill("skills");
      } else {
        await input("目录路径").fill(project.root_path + "/local");
      }
    }

    const preview = await submit(updating ? "检查更新" : "预览导入", "skill-imports/preview");
    const choice = preview.items.find(item => item.skill.name === name);
    if (preview.kind !== kind || preview.items.length !== (updating ? 1 : 2) || !choice || choice.current_id !== original?.id ||
        (git && (!preview.commit || preview.commit === original?.commit))) throw Error(name + " 预览来源或当前版本不符");
    const article = page.getByRole("article", { name, exact: true });
    await article.getByText(updating ? updatedFile : originalFile, { exact: true }).waitFor();
    await article.getByText("工具权限", { exact: true }).waitFor();
    await article.getByText("查看技能正文", { exact: true }).click();
    await article.getByText("# " + (updating ? second : first), { exact: true }).waitFor();
    if (!updating) {
      if (await button("确认导入").isEnabled()) throw Error(name + " 未选择时已允许导入");
      await article.getByRole("checkbox", { name, exact: true }).check();
    }
    const before = (await read(list)).items.find(item => item.name === name);
    if (before?.id !== original?.id) throw Error(name + " 预览时已改变技能库");
    const confirm = updating ? "确认更新" : "确认导入";
    await checkConfirmation("preview", button(confirm));
    const result = await submit(confirm, "skill-imports");
    const [saved] = result.items;
    if (result.items.length !== 1 || !saved.id || saved.id === original?.id || saved.name !== name ||
        saved.channel_id || saved.project_id !== projectID || saved.content_sha256 !== choice.skill.content_sha256 ||
        (git && saved.commit !== preview.commit)) throw Error(name + " 导入的快照、范围或内容不符");
    await article.waitFor({ state: "hidden" });
    await checkDetail(updating ? second : first, updating ? updatedFile : originalFile);
    await capture(file + "-saved", button("检查更新"));

    if (updating) {
      await button("恢复").click();
      const history = page.getByRole("article", { name: /^技能版本/ });
      await history.first().getByText("当前版本", { exact: true }).waitFor();
      await history.nth(1).getByRole("button").click();
      await history.filter({ hasText: originalFile }).getByRole("button", { name: "回滚到此版本" }).click();
      const versions = "skills/" + saved.id + "/versions" + (projectID ? "?project_id=" + projectID : "");
      if ((await read(versions)).current_id !== saved.id) throw Error(name + " 确认前已回滚");
      await checkConfirmation("rollback", button("确认回滚"));
      const restored = await submit("确认回滚", "skills/" + original.id + "/rollback");
      await page.getByRole("status").filter({ hasText: "技能已回滚，正文和资源已恢复。" }).waitFor();
      await checkDetail(first, originalFile);
      const current = await read(versions);
      if (restored.id !== original.id || restored.content_sha256 !== original.content_sha256 ||
          current.current_id !== original.id || current.items.length !== 2) throw Error(name + " 回滚未保留原快照和新版历史");
      await capture(file + "-restored", button("检查更新"));
    }
    if (!projectID) await button("关闭技能详情").click();
    await button(projectID ? (width === 390 ? "返回聊天" : "关闭详情") : "返回工作区").click();
  }
  return "skill-import-e2e passed " + (updating ? "update and rollback" : "import");
}
