import assert from "node:assert/strict";

/** Exercise real Templ drawers and synthetic provider replies, without media. */
export async function checkWorkDetail(page, base) {
  let translated;
  let introductions = 0;
  await page.route("**/api/translate", async (route) => {
    translated = route.request().postDataJSON();
    await route.fulfill({
      json: translated.names.map((name) => "译 · " + name),
    });
  });
  await page.route("**/api/works/*/credits?*", (route) =>
    route.fulfill({
      json: {
        workno: route.request().url().split("/works/")[1].split("/")[0],
        age_category: 1,
        illusts: ["Illustrator"],
        series_name: "文库",
        series_id: "SRI0000012345",
      },
    }),
  );
  await page.route("**/api/works/*/introduction?*", (route) => {
    introductions++;
    return route.fulfill({
      json: [
        { kind: "heading", text: "作品紹介" },
        { kind: "paragraph", text: "原文 <em>文字</em>" },
      ],
    });
  });
  await page.route("**/api/works/*/series?*", (route) =>
    route.fulfill({
      json: {
        entries: [
          {
            workno: "RJ100002",
            work: { workno: "RJ100002", title: "Another Work" },
          },
        ],
        has_more: false,
      },
    }),
  );
  await page.goto(base + "/settings?source=all");
  const select = page.locator("#detail-settings select");
  await select.waitFor();
  assert.equal(await select.locator("option").count(), 12);
  await select.selectOption("en");
  await page.goto(base + "/?source=all&age=general");
  await page.locator(".work-card-open").first().click();
  const drawer = page.locator("#drawer-region .drawer");
  const title = await drawer.locator(".drawer-title").textContent();
  await drawer.locator("summary").filter({ hasText: "创作人员与系列" }).click();
  await drawer.getByText("Illustrator", { exact: true }).waitFor();
  await drawer.locator("summary").filter({ hasText: "同系列作品" }).click();
  await drawer.locator(".work-series-members button").waitFor();
  assert.equal(introductions, 0);
  await drawer.locator("summary").filter({ hasText: "作品介绍" }).click();
  await drawer.locator(".work-intro p").waitFor();
  assert.equal(
    await drawer.locator(".work-intro p").textContent(),
    "原文 <em>文字</em>",
  );
  assert.equal(await drawer.locator(".work-intro em").count(), 0);
  const translate = drawer.locator("[data-detail-translate]");
  page.once("dialog", (dialog) => dialog.accept());
  await translate.click();
  await drawer
    .locator('[data-detail-translate][aria-pressed="true"]')
    .waitFor();
  assert.deepEqual(translated, { target: "en", names: [title] });
  assert.equal(
    await drawer.locator(".drawer-title").textContent(),
    "译 · " + title,
  );
  await translate.click();
  assert.equal(await drawer.locator(".drawer-title").textContent(), title);
  await drawer.locator('[data-action="close-drawer"]').click();
  await page.locator('[data-action="open-work-link"]').click();
  await page
    .locator(".work-dialog input")
    .fill("https://asmr18.fans/boys/rj123456");
  await page.locator(".work-dialog button[type=submit]").click();
  await page
    .locator(".work-dialog [role=alert]")
    .filter({ hasText: "分级范围" })
    .waitFor();
  await page.keyboard.press("Escape");
  await page.goto(base + "/?source=asmrone&age=general");
  await page.locator(".catalog-advanced summary").click();
  await page.locator("[data-series-control]").click();
  await page
    .locator(".work-series-list button")
    .filter({ hasText: "文库" })
    .waitFor();
  await page.keyboard.press("Escape");
  await checkReleaseDates(page);
}

async function checkReleaseDates(page) {
  const pattern = "**/api/works/*/release-date";
  const lookups = [];
  let pending = 0;
  let peak = 0;
  const mock = async (route) => {
    const workno = route.request().url().split("/works/")[1].split("/")[0];
    lookups.push(workno);
    peak = Math.max(peak, ++pending);
    await route.fulfill({ json: { workno, release_date: "2025-04-01" } });
    pending--;
  };
  await page.route(pattern, mock);
  await page.evaluate(() => {
    const examples = document.createElement("section");
    examples.id = "date-examples";
    const card = document.querySelector(".work-card").cloneNode(true);
    const work = {
      workno: "RJ800001",
      live_source: "asmr18",
      live_category: "allages",
      age_category: 1,
      title: "Synthetic",
    };
    card.dataset.workCard = work.workno;
    card.querySelector(".card-favorite").dataset.work = JSON.stringify(work);
    for (const element of card.querySelectorAll("[data-workno]")) {
      element.dataset.workno = work.workno;
      element.dataset.liveSource = work.live_source;
      element.dataset.liveCategory = work.live_category;
    }
    examples.innerHTML =
      '<table><tbody><tr data-work-card="RJ800002" data-live-source="asmr18" data-workno="RJ800002"><td data-release-date="">-</td></tr></tbody></table>' +
      '<button class="playlist-track-play" data-live-source="asmr18" data-action="open-work" data-workno="RJ800003" data-release-date="2024-03-02"><span class="playlist-track-meta"><small>2024-03-02 · RJ800003</small></span></button>' +
      '<button hidden class="playlist-track-play" data-action="open-work" data-live-source="asmr18" data-workno="RJ800004"><span class="playlist-track-meta"><small>不可见</small></span></button>';
    examples.prepend(card);
    document.getElementById("page-content").prepend(examples);
    examples.scrollIntoView();
  });
  const examples = page.locator("#date-examples");
  await examples.locator(".work-card-body time").waitFor();
  await examples.locator('td[data-release-date="2025-04-01"]').waitFor();
  assert.equal(
    await examples
      .locator('.playlist-track-play[data-workno="RJ800003"] small')
      .textContent(),
    "2024-03-02 · RJ800003",
  );
  const saved = await examples
    .locator(".card-favorite")
    .getAttribute("data-work");
  assert.equal(JSON.parse(saved).release_date, "2025-04-01");
  await examples.evaluate((element) => {
    const duplicate = element
      .querySelector(".playlist-track-play")
      .cloneNode(true);
    duplicate.dataset.workno = "RJ800001";
    duplicate.dataset.releaseDate = "";
    duplicate.querySelector("small").textContent = "重复作品";
    element.prepend(duplicate);
  });
  await examples
    .locator('[data-workno="RJ800001"].playlist-track-play time')
    .waitFor();
  assert.deepEqual(lookups.sort(), ["RJ800001", "RJ800002"]);
  assert.equal(peak, 1);
  await examples.evaluate((element) => element.remove());
  await page.unroute(pattern, mock);
}
