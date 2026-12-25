import assert from "node:assert/strict";

// Exercise HTML controls without opening a real audio stream or a system window.
function installPlayerDoubles() {
  if (location.hash !== "#mock-player") return;
  window.Audio = class extends EventTarget {
    volume = 1;
    paused = true;
    readyState = 0;
    currentTime = 0;
    duration = 90;

    removeAttribute(name) {
      delete this[name];
    }

    load() {
      this.currentTime = 0;
      this.readyState = 0;
    }

    async play() {
      window.Audio.active = this;
      this.paused = false;
      this.readyState = 1;
      for (const name of ["loadedmetadata", "play", "playing"]) {
        this.dispatchEvent(new Event(name));
      }
    }

    pause() {
      if (this.paused) return;
      this.paused = true;
      this.dispatchEvent(new Event("pause"));
    }
  };
  Object.defineProperty(window, "documentPictureInPicture", {
    value: {
      async requestWindow() {
        const overlay = new EventTarget();
        overlay.document = document.implementation.createHTMLDocument();
        overlay.close = () => overlay.dispatchEvent(new Event("pagehide"));
        return overlay;
      },
    },
  });
}

async function checkPlaybackNavigation(page, base) {
  await page.setViewportSize({ width: 1280, height: 840 });
  await page.goto(base + "/?source=all&age=general#mock-player");
  await page.locator("#filter-age-trigger").click();
  await page.getByRole("option", { name: "仅 R18" }).click();
  await page.getByRole("button", { name: "查看 切页测试" }).click();
  const drawer = page.locator('.drawer[data-workno="RJ200099"]');
  await drawer.locator('[data-action="play-track"]').first().click();
  const player = page.locator("#player-bar");
  await player.locator('.player-play[aria-label="暂停"]').waitFor();
  await page.evaluate(() => {
    const audio = window.Audio.active;
    audio.currentTime = 17;
    audio.dispatchEvent(new Event("timeupdate"));
  });
  for (const tab of ["favorites", "calendar", "works"]) {
    await page.locator(`[data-nav-tab="${tab}"]`).click();
    const state = page.locator(`[data-page-tab="${tab}"]`);
    await state.waitFor({ state: "attached" });
    assert.deepEqual(
      {
        age: new URLSearchParams(
          await state.getAttribute("data-browse-query"),
        ).get("age"),
        playing: await page.evaluate(
          () => window.Audio.active?.paused === false,
        ),
        visible: await player.isVisible(),
        elapsed: await player.locator("#player-elapsed").textContent(),
      },
      { age: "r18", playing: true, visible: true, elapsed: "00:17" },
      tab,
    );
    assert.ok(await player.locator('[data-action="player-next"]').isEnabled());
    if (tab === "favorites") {
      await page.setViewportSize({ width: 390, height: 844 });
    }
    if (tab === "calendar") {
      await page
        .getByRole("combobox", { name: "日历分级" })
        .selectOption("general");
    }
  }
  await player.locator(".player-work-details").click();
  await drawer.locator("[data-playing-marker]:visible").waitFor();
  await drawer.locator('[data-action="close-drawer"]').click();
  await page.locator("#filter-age-trigger").click();
  await page.getByRole("option", { name: "全年龄", exact: true }).click();
  await player.waitFor({ state: "hidden" });
  assert.equal(await page.evaluate(() => window.Audio.active.paused), true);
}

/** Check account preferences, resume, captions and private mode on the phone layout. */
export async function checkPlayer(page, base) {
  const track = {
    id: 789,
    title: "测试音轨",
    workno: "RJ999999",
    workTitle: "测试作品",
    workVas: ["演示"],
    duration: 90,
    age_category: 1,
    rel_path: "track.wav",
  };
  const recent = {
    id: 123,
    workno: track.workno,
    work_title: track.workTitle,
    track_id: track.id,
    track_name: track.title,
    position: 12,
    queue_ctx: JSON.stringify({
      playlist: true,
      playback_rate: 1.25,
      track_ids: [track.id],
    }),
  };
  const heartbeats = [];
  const mocks = new Map([
    [
      "**/api/history/recent?*",
      (route) => route.fulfill({ json: { items: [recent] } }),
    ],
    [
      "**/api/history/123/queue?*",
      (route) => route.fulfill({ json: { tracks: [track] } }),
    ],
    [
      "**/api/history/heartbeat",
      (route) => {
        heartbeats.push(route.request().postDataJSON());
        return route.fulfill({ json: {} });
      },
    ],
    [
      "**/api/subtitle/789",
      (route) =>
        route.fulfill({
          json: {
            found: true,
            format: "srt",
            cues: [{ start: 10, end: 20, text: "字幕示例" }],
          },
        }),
    ],
    [
      "**/api/cover/RJ999999",
      (route) =>
        route.fulfill({
          contentType: "image/svg+xml",
          body: '<svg xmlns="http://www.w3.org/2000/svg" width="100" height="100"/>',
        }),
    ],
  ]);
  for (const [pattern, callback] of mocks) await page.route(pattern, callback);
  await page.addInitScript(installPlayerDoubles);
  await page.setViewportSize({ width: 390, height: 844 });
  await page.goto(base + "/settings?source=all&age=general#mock-player");
  const settings = page.locator("#player-settings");
  const privateMode = settings.locator('[data-action="toggle-incognito"]');
  const captions = settings.locator('[data-action="toggle-player-subtitles"]');
  await privateMode.waitFor();
  await privateMode.click();
  await captions.click();
  await page.reload();
  await privateMode.waitFor();
  assert.equal(await privateMode.getAttribute("aria-pressed"), "true");
  assert.equal(await captions.getAttribute("aria-pressed"), "false");
  await captions.click();
  await page.goto(base + "/history?source=all&age=general#mock-player");
  await page.locator('[data-action="resume-recent"]').click();
  const line = page.locator("#player-sub");
  await line.waitFor();
  assert.equal(await line.textContent(), "字幕示例");
  assert.equal(await page.locator("#player-elapsed").textContent(), "00:12");
  const box = await line.boundingBox();
  await page.mouse.move(box.x + 10, box.y + 10);
  await page.mouse.down();
  await page.mouse.move(box.x + 10, box.y - 90, { steps: 5 });
  await page.mouse.up();
  assert.ok((await line.boundingBox()).y < box.y - 60);
  await line.click();
  const panel = page.locator("#player-queue");
  await panel.locator('.player-line[aria-current="true"]').waitFor();
  assert.equal(await panel.locator("#player-rate").inputValue(), "1.25");
  const pip = panel.locator('[data-action="player-pip"]');
  await pip.click();
  await line.waitFor({ state: "hidden" });
  await pip.click();
  await line.waitFor();
  await panel.locator('[data-panel="info"]').click();
  await panel.locator('[data-action="player-art"]').click();
  await page.locator("#player-preview button").click();
  await panel.locator("#player-repeat-trigger").click();
  await page.getByRole("option", { name: "单曲循环" }).click();
  assert.equal(await panel.locator("#player-repeat").inputValue(), "one");
  await panel.locator('[data-action="toggle-incognito"]').click();
  await panel.locator("#queue-close").click();
  await page.locator("#player-bar .player-play").click();
  await page.locator("#player-collapse").click();
  await page.locator("#player-expand").click();
  await page.locator("#player-timer-trigger").click();
  await page.locator('#player-timer-menu [data-boundary="work"]').click();
  assert.equal(
    await page.locator("#player-timer-trigger").getAttribute("title"),
    "播完当前作品停止",
  );
  await page.reload();
  await page.locator('[data-action="resume-recent"]').waitFor();
  assert.deepEqual(heartbeats, []);
  assert.equal(await panel.locator("#player-repeat").inputValue(), "one");
  for (const [pattern, callback] of mocks)
    await page.unroute(pattern, callback);
  await checkPlaybackNavigation(page, base);
}
