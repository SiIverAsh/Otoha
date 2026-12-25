import assert from "node:assert/strict";
import { pathToFileURL } from "node:url";
import { checkPlayer } from "./player.browser.mjs";
import { checkWorkDetail } from "./detail.browser.mjs";

const { chromium } = await import(pathToFileURL(process.env.OTOHA_PLAYWRIGHT));
const base = process.argv[2];
const browser = await chromium.launch({
  executablePath: process.env.OTOHA_CHROME,
  headless: true,
});
try {
  const page = await browser.newPage({
    viewport: { width: 1280, height: 840 },
  });
  page.setDefaultTimeout(6000);
  const errors = [];
  const calendarRequests = [];
  page.on("pageerror", (error) => errors.push(error.message));
  page.on("console", (event) => {
    if (event.type() === "error") errors.push(event.text());
  });
  // Serve only loopback responses and deterministic metadata, never media.
  await page.route("**/*", async (route) => {
    const url = new URL(route.request().url());
    if (
      url.href ===
      "https://api.github.com/repos/SiIverAsh/Otoha/releases/latest"
    ) {
      await route.fulfill({ json: { tag_name: "v1.10.0" } });
    } else if (url.origin !== base || url.pathname.startsWith("/api/stream/")) {
      await route.abort();
    } else if (
      url.pathname.startsWith("/api/discovery/") &&
      url.searchParams.get("source") === "asmrone"
    ) {
      await route.continue();
    } else if (url.pathname === "/api/discovery/facets") {
      await route.fulfill({ json: [{ Name: "Rain", Value: "Rain" }] });
    } else if (url.pathname === "/api/discovery/works") {
      await route.fulfill({ json: { works: [], hasNext: false } });
    } else if (url.pathname === "/api/calendar/source") {
      await route.fulfill({
        json: { archive: "", works: [], has_next: false },
      });
    } else if (url.pathname === "/api/calendar/follow") {
      await route.fulfill({ json: [] });
    } else if (url.pathname === "/api/calendar/released") {
      await route.fulfill({ json: { released: false } });
    } else if (url.pathname === "/api/calendar") {
      const month = url.searchParams.get("month");
      const season = Number(url.searchParams.get("season"));
      const section = url.searchParams.get("section");
      calendarRequests.push({ age: url.searchParams.get("age"), section });
      await route.fulfill({
        json: {
          announcements: [
            {
              workno:
                (section === "home" ? "RJ1000" : "RJ2000") +
                String(season).padStart(2, "0"),
              title: "预告 · " + section,
              circle: "Studio",
              actors: [],
              description: "简介",
              cover: "",
              release_date: "",
              age_category: section === "home" ? 1 : 3,
              month,
              season,
              section,
            },
          ],
          skipped: 0,
          has_next: false,
        },
      });
    } else {
      await route.continue();
    }
  });
  const nav = async (tab) => {
    await page.locator(`[data-nav-tab="${tab}"]`).click();
    await page
      .locator(`[data-page-tab="${tab}"]`)
      .waitFor({ state: "attached" });
  };
  const action = (name) => page.locator(`[data-action="${name}"]`).first();
  async function checkWidth() {
    const overflow = await page
      .locator(".main-pane")
      .evaluate((element) => element.scrollWidth - element.clientWidth);
    if (overflow > 1) {
      const fields = await page.locator(".main-pane").evaluate((element) =>
        [...element.querySelectorAll("*")]
          .filter(
            (child) =>
              child.getBoundingClientRect().right >
              element.getBoundingClientRect().right,
          )
          .map(
            (child) =>
              child.tagName +
              "." +
              child.className +
              ":" +
              child.getBoundingClientRect().right,
          )
          .slice(0, 10),
      );
      assert.fail("Out of bounds at " + page.url() + ": " + fields.join(", "));
    }
  }
  async function capture(name) {
    if (!process.env.OTOHA_PREVIEW_DIR) return;
    await page.screenshot({
      path: process.env.OTOHA_PREVIEW_DIR + "/" + name + ".png",
      animations: "disabled",
    });
  }
  await page.goto(base + "/?source=all");
  await page.locator(".work-card").first().waitFor();
  await checkWidth();
  await capture("desktop");
  await action("toggle-theme").click();
  await page.locator('html[data-theme="dark"]').waitFor();
  for (const width of [768, 520, 320, 390]) {
    await page.setViewportSize({ width, height: 844 });
    await checkWidth();
  }
  await capture("phone");
  await checkWidth();
  await page.locator(".work-card").first().hover();
  await action("toggle-favorite").click();
  await page.locator('.card-favorite[aria-pressed="true"]').first().waitFor();
  await page.locator('#recommendations [data-work-card="RJ100011"]').waitFor();
  await page
    .locator("#page-content > .card-grid .work-card-open")
    .first()
    .click();
  await action("playlist-add-work").waitFor();
  await capture("detail");
  await page.locator(".drawer-tools summary").click();
  await action("sync-work-tracks").waitFor();
  await page.keyboard.press("Escape");
  await action("sync-work-tracks").waitFor({ state: "hidden" });
  const follow = page.locator('.drawer [data-calendar="follow"]').first();
  await follow.click();
  assert.equal(await follow.getAttribute("aria-pressed"), "true");
  await action("playlist-add-work").click();
  await page.locator("#playlist-name-create-and-add").fill("测试列表");
  await page.locator("#playlist-picker button[type=submit]").click();
  await action("close-drawer").click();
  await nav("playlists");
  await page.locator(".playlist-track-play").waitFor();
  await nav("favorites");
  await page.locator("#browser-library .work-card").waitFor();
  await checkWidth();
  const filter = page.getByRole("searchbox", { name: "筛选收藏" });
  await filter.fill("missing");
  await filter.press("Enter");
  await page.getByText("没有符合条件的收藏").waitFor();
  await action("clear-favorite-filter").click();
  await page.locator("#browser-library .work-card").waitFor();
  await nav("calendar");
  const age = page.getByRole("combobox", { name: "日历分级" });
  const store = page.getByRole("combobox", { name: "DLsite 分区" });
  const preview = page.locator("dialog.calendar-preview");
  const announcement = page.locator('[data-calendar="preview"]').first();
  await announcement.click();
  await preview.locator("h2").click();
  await preview.click({ position: { x: 10, y: 20 } });
  assert.ok(await preview.isVisible());
  await page.mouse.click(5, 5);
  await preview.waitFor({ state: "hidden" });
  assert.equal(await age.inputValue(), "general");
  for (const mode of ["sfw_unrated", "r15", "all"]) {
    await age.selectOption(mode);
    await page.getByText("预告 · home").first().waitFor();
    assert.deepEqual(calendarRequests.at(-1), { age: mode, section: "home" });
  }
  await age.selectOption("r18");
  await page.getByText("预告 · maniax").first().waitFor();
  assert.equal(await store.inputValue(), "maniax");
  assert.deepEqual(calendarRequests.at(-1), { age: "r18", section: "maniax" });
  await store.selectOption("girls");
  await page.getByText("预告 · girls").first().waitFor();
  await checkWidth();
  await page.reload();
  await page.getByText("预告 · girls").first().waitFor();
  assert.equal(await age.inputValue(), "r18");
  await store.selectOption("bl");
  await page.getByText("预告 · bl").first().waitFor();
  await age.selectOption("all");
  await page.getByText("预告 · bl").first().waitFor();
  assert.deepEqual(calendarRequests.at(-1), { age: "all", section: "bl" });
  await age.selectOption("general");
  await page.getByText("预告 · home").first().waitFor();
  assert.equal(await store.count(), 0);
  await announcement.click();
  await page.keyboard.press("Escape");
  await preview.waitFor({ state: "hidden" });
  await page.locator('[data-calendar="save"]').first().click();
  await page.locator('[data-calendar="tab"][data-value="bookmarks"]').click();
  await page.locator('[data-calendar="save"][aria-pressed="true"]').waitFor();
  await age.selectOption("r18");
  await page.getByText("预告收藏 · 0").waitFor();
  await age.selectOption("general");
  await page.setViewportSize({ width: 1280, height: 840 });
  await announcement.click();
  await preview.waitFor();
  await page.mouse.click(1100, 420);
  await preview.waitFor({ state: "hidden" });
  await announcement.click();
  await preview.getByRole("button", { name: "关闭预告" }).click();
  await preview.waitFor({ state: "hidden" });
  await page.setViewportSize({ width: 390, height: 844 });
  await checkWidth();
  await capture("calendar");
  await nav("history");
  const recentFilter = page.getByRole("searchbox", { name: "筛选最近播放" });
  await recentFilter.fill("Voice");
  await recentFilter.press("Enter");
  await page.waitForURL(/local_filter=Voice/);
  await recentFilter.waitFor();
  await page.locator(".weekly-chart summary").click();
  await checkWidth();
  await nav("settings");
  await page.locator("#settings-personal-data summary").click();
  await capture("settings");
  await checkWidth();
  for (const name of ["export-personal", "backup-personal"]) {
    const pending = page.waitForEvent("download");
    await action(name).click();
    const download = await pending;
    const content = await download.createReadStream();
    const parsed = JSON.parse(await new Response(content).text());
    if (name === "export-personal") {
      assert.equal(parsed.calendarBookmarks.length, 1);
      assert.equal(parsed.follows.length, 1);
      assert.equal(parsed.favorites.length, 1);
      assert.equal(parsed.playlists.length, 1);
    } else {
      assert.equal(parsed.local.calendar.bookmarks.length, 1);
      await page.evaluate(() => localStorage.removeItem("otoha.library.v1.1"));
      page.once("dialog", (dialog) => dialog.accept());
      const reload = page.waitForEvent("load");
      await page.locator("#personal-file").setInputFiles(await download.path());
      await reload;
      await nav("favorites");
      await page.locator("#browser-library .work-card").waitFor();
    }
  }
  await page.goto(base + "/?source=asmrone");
  await page.locator(".catalog-advanced summary").click();
  await action("select-tags").click();
  await page.locator(".tag-options button").nth(0).click();
  await page.locator(".tag-options button").nth(1).click();
  await page.locator('.tag-picker [value="apply"]').click();
  await page.waitForURL(/extra_tag=/);
  await checkWidth();
  await page.evaluate(() => {
    window.dispatchEvent(
      new ErrorEvent("error", {
        filename: location.origin + "/assets/app.js?private=value",
        lineno: 8,
        colno: 12,
      }),
    );
  });
  await page.reload();
  const recovery = page.locator(".recovery-dialog");
  await recovery.waitFor();
  assert.match(await recovery.textContent(), /app\.js:8:12/);
  assert.doesNotMatch(await recovery.textContent(), /private=value/);
  await recovery.locator("button.primary").click();
  await nav("history");
  page.once("dialog", (dialog) => dialog.accept());
  await page.locator("[data-clear-history]").click();
  await page.waitForFunction(
    () =>
      JSON.parse(localStorage.getItem("otoha.activity.1")).clicks.length === 0,
  );
  assert.equal(
    await page.evaluate(
      () =>
        JSON.parse(localStorage.getItem("otoha.library.v1.1")).favorites.length,
    ),
    1,
  );
  await nav("settings");
  await page.locator("#settings-version summary").click();
  await action("clear-diagnostics").click();
  await action("check-version").click();
  await page.locator("#update-result").filter({ hasText: "v1.10.0" }).waitFor();
  await checkWorkDetail(page, base);
  await checkPlayer(page, base);
  assert.deepEqual(errors, []);
} finally {
  await browser.close();
}
