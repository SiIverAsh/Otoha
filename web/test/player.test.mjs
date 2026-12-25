import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import test from "node:test";
import { setImmediate } from "node:timers/promises";
import { Script } from "node:vm";
import { visibleLibraryWork } from "../src/library.js";

// Exercise the player with browser, drawer and network test doubles.
const source = readFileSync(new URL("../src/app.js", import.meta.url), "utf8")
  .replaceAll("\r\n", "\n")
  .replace(/^import \{[\s\S]*?\} from "\.\/library\.js";\n/, "")
  .replace(/^import \{ closeDropdown, enhanceDropdowns \} from "\.\/dropdowns\.js";\n/m, "")
  .replace(/\nstartApp\(\);\s*$/, "");
const playerScript = new Script(`${source}
  const renders = { full: 0, player: 0 };
  render = () => { renders.full++; };
  renderPlayerOnly = () => { renders.player++; };
  const notices = [];
  notify = (message, options) => notices.push({ message, ...options });
  openWorkDrawer = async (workno) => loadWorkDetail(workno);
  ({ audio, player: state.player, playSavedQueue, playQueueIndex, resetPlayer,
    seekTrack, resumeTrack, resumeFromHistory, setSleepTimer, renderPlayerHTML,
    changeAge(age) { state.browseQuery = "?age=" + age; syncPlaybackAge(age); },
    clearHistory() { revokePlayerRecording(); },
    openDetail(detail) { state.detail = detail; syncWorkResume(); },
    togglePlayerCollapse, setQueueOpen, setSleepMenuOpen, closePlayerOverlay, renders, notices });
`, { filename: "web/src/app.js" });

const firstTrack = {
  id: 1,
  title: "第一话",
  workno: "RJ100001",
  workTitle: "第一部作品",
  workVas: ["声优甲"],
  duration: 22,
};
const secondTrack = {
  id: 2,
  title: "第二话",
  workno: "RJ100002",
  workTitle: "第二部作品",
  workVas: ["声优乙"],
  duration: 45,
};

class FakeAudio extends EventTarget {
  volume = 1;
  paused = true;
  ended = false;
  readyState = 0;
  currentTime = 0;
  duration = 120;

  async play() {
    this.paused = false;
    this.dispatchEvent(new Event("play"));
  }

  pause() {
    if (this.paused) return;
    this.paused = true;
    this.dispatchEvent(new Event("pause"));
  }

  removeAttribute(name) {
    delete this[name];
  }

  load() {
    this.ended = false;
    this.readyState = 0;
    this.currentTime = 0;
  }

  loadMetadata() {
    this.readyState = 1;
    this.dispatchEvent(new Event("loadedmetadata"));
  }

  finish() {
    this.currentTime = this.duration;
    this.ended = true;
    this.dispatchEvent(new Event("timeupdate"));
    this.pause();
    this.dispatchEvent(new Event("ended"));
  }

  canPlayType() {
    return "";
  }
}

function fakeResponse(body) {
  return { ok: true, json: async () => body };
}

function createPlayer(
  workDetail,
  { elements = new Map(), preferences = new Map(), clipboard, prompt, onSyncTracks,
    onHistoryQueue, now = () => 1000 } = {},
) {
  const heartbeats = [];
  const syncRequests = [];
  const subtitle = { textContent: "", hidden: true };
  const pendingSubtitles = new Map();
  const windowTarget = new EventTarget();
  const navigatorState = { clipboard, onLine: true };
  const hls = {
    source: null,
    destroyed: false,
    instances: 0,
    config: null,
    loadSourceCalls: 0,
    startLoadCalls: 0,
    recoverMediaCalls: 0,
    listeners: new Map(),
    emit(event, data) {
      for (const listener of this.listeners.get(event) ?? []) {
        listener(event, data);
      }
    },
  };
  let clickListener;
  let nextTimerId = 1;
  const timers = new Map();

  class FakeHls {
    static Events = {
      ERROR: "error",
      FRAG_BUFFERED: "fragBuffered",
      MANIFEST_PARSED: "manifestParsed",
      MEDIA_ATTACHED: "mediaAttached",
    };
    static ErrorTypes = { NETWORK_ERROR: "networkError", MEDIA_ERROR: "mediaError" };
    static ErrorDetails = {
      MANIFEST_LOAD_ERROR: "manifestLoadError",
      MANIFEST_LOAD_TIMEOUT: "manifestLoadTimeOut",
    };

    static isSupported() {
      return true;
    }

    constructor(config) {
      hls.instances++;
      hls.config = config;
      hls.listeners = new Map();
    }

    loadSource(url) {
      hls.source = url;
      hls.loadSourceCalls++;
    }

    attachMedia() {}

    on(event, listener) {
      const list = hls.listeners.get(event) ?? [];
      list.push(listener);
      hls.listeners.set(event, list);
    }

    startLoad() {
      hls.startLoadCalls++;
    }

    recoverMediaError() {
      hls.recoverMediaCalls++;
    }

    destroy() {
      hls.destroyed = true;
    }
  }

  const app = playerScript.runInNewContext({
    Audio: FakeAudio,
    FormData,
    performance: { now },
    URLSearchParams,
    AbortSignal,
    AbortController,
    window: {
      Hls: FakeHls,
      matchMedia: () => new EventTarget(),
      addEventListener: (type, listener) => windowTarget.addEventListener(type, listener),
      prompt,
    },
    navigator: navigatorState,
    handleLibraryAction: () => false,
    isFavorite: () => false,
    visibleLibraryWork,
    localStorage: {
      getItem: (key) => preferences.get(key) ?? null,
      setItem: (key, value) => preferences.set(key, String(value)),
    },
    document: {
      addEventListener(type, listener) {
        if (type === "click") clickListener = listener;
      },
      querySelector: (selector) => elements.get(selector) ?? null,
      querySelectorAll: (selector) => elements.get(selector) ?? [],
      getElementById: (id) => id === "player-sub" ? subtitle : elements.get(`#${id}`) ?? null,
    },
    loadWorkDetail(workno) {
      assert.equal(workno, workDetail?.workno);
      return workDetail;
    },
    async fetch(path, options) {
      const subtitlePath = "/api/subtitle/";
      if (path.startsWith(subtitlePath)) {
        const trackId = Number(path.slice(subtitlePath.length));
        return new Promise((resolve) => pendingSubtitles.set(trackId, resolve));
      }
      if (path.includes("/sync-tracks")) {
        syncRequests.push({ path, method: options?.method });
        if (onSyncTracks) {
          return onSyncTracks(path, options);
        }
        return fakeResponse({});
      }
      if (path.includes("/queue?")) return onHistoryQueue(path);
      assert.equal(path, "/api/history/heartbeat");
      heartbeats.push(JSON.parse(options.body));
      return fakeResponse({});
    },
    setTimeout(callback, delay) {
      const id = nextTimerId++;
      timers.set(id, { id, callback, delay });
      return id;
    },
    clearTimeout(id) {
      timers.delete(id);
    },
  });

  return {
    ...app,
    heartbeats,
    syncRequests,
    subtitle,
    hls,
    timers,
    clickAction(action, dataset = {}) {
      return clickListener({ target: {
        dataset: { action, ...dataset },
        closest(selector) { return selector === "[data-action]" ? this : null; },
      } });
    },
    get sleepSchedule() {
      return [...timers.values()].at(-1);
    },
    resolveSubtitle(trackId, text) {
      pendingSubtitles.get(trackId)(fakeResponse({
        found: true,
        cues: [{ start: 0, end: 5, text }],
      }));
    },
    sendSubtitles(trackId, response) {
      pendingSubtitles.get(trackId)(response);
    },
    expireSleepTimer() {
      const timer = [...timers.values()].at(-1);
      timers.delete(timer.id);
      timer.callback();
    },
    async runTimer(delay) {
      const timer = [...timers.values()].find((entry) => entry.delay === delay);
      assert.ok(timer, `Expected scheduled timer with delay ${delay}ms, active: ${[...timers.values()].map((t) => t.delay)}`);
      timers.delete(timer.id);
      await timer.callback();
      await setImmediate();
    },
    setOnline(online) {
      navigatorState.onLine = online;
      windowTarget.dispatchEvent(new Event(online ? "online" : "offline"));
    },
  };
}

test("copy controls preserve full names in the player, mini player and queue", async () => {
  const copied = [];
  const app = createPlayer(undefined, { clipboard: { writeText: async (text) => copied.push(text) } });
  const title = 'Track "1" <雨> & 海';
  await app.playSavedQueue([{ ...firstTrack, title }], 0);
  const html = app.renderPlayerHTML();
  assert.equal(html.match(/data-copy-text="Track &quot;1&quot; &lt;雨&gt; &amp; 海"/g)?.length, 3);
  await app.clickAction("copy-text", { copyText: title });
  assert.deepEqual(copied, [title]);
  assert.equal(app.notices.at(-1)?.tone, "success");
  assert.equal(app.audio.paused, false);

  await app.playSavedQueue([{ ...secondTrack, title: "", rel_path: "voice/track02.mp3" }], 0);
  assert.match(app.renderPlayerHTML(), /data-copy-text="track02.mp3"/);
});

test("unavailable and denied clipboard access offer the exact text for manual copying", async () => {
  for (const clipboard of [undefined, { async writeText() { throw new Error("permission denied"); } }]) {
    const manual = [];
    const app = createPlayer(undefined, { clipboard, prompt: (_, value) => manual.push(value) });
    await app.clickAction("copy-text", { copyText: "RJ01234567" });
    assert.deepEqual(manual, ["RJ01234567"]);
    assert.equal(app.notices.length, 0);
  }
});

test("switching between works saves the previous track's history", async () => {
  const app = createPlayer();
  await app.playSavedQueue([firstTrack, secondTrack], 0);
  app.audio.currentTime = 7;

  await app.playQueueIndex(1, 0);

  assert.equal(app.heartbeats.length, 1);
  assert.equal(app.heartbeats[0].workno, firstTrack.workno);
  assert.equal(app.heartbeats[0].track_id, firstTrack.id);
  assert.equal(app.heartbeats[0].position, 7);
  assert.equal(app.heartbeats[0].queue, null);
  assert.equal(app.player.workno, secondTrack.workno);
  assert.equal(app.player.workTitle, secondTrack.workTitle);
  assert.equal(app.audio.src, `/api/stream/${secondTrack.id}`);
});

test("a late subtitle response cannot replace the current track's subtitles", async () => {
  const app = createPlayer();
  await app.playSavedQueue([firstTrack, secondTrack], 0);
  await app.playQueueIndex(1, 0);
  app.resolveSubtitle(secondTrack.id, "当前音轨字幕");
  await setImmediate();
  app.resolveSubtitle(firstTrack.id, "旧音轨字幕");
  await setImmediate();

  assert.equal(app.subtitle.textContent, "当前音轨字幕");
  assert.equal(app.subtitle.hidden, false);
});

test("the saved HLS flag is sufficient for playback and logout releases the stream", async () => {
  const app = createPlayer();
  await app.playSavedQueue([{ ...secondTrack, streamIsHLS: true }], 0);
  assert.equal(app.hls.source, `/api/stream/${secondTrack.id}`);
  app.player.queueOpen = true;
  app.setSleepTimer(15);

  await app.resetPlayer();

  assert.equal(app.heartbeats.at(-1).track_id, secondTrack.id);
  assert.equal(app.hls.destroyed, true);
  assert.equal(app.audio.paused, true);
  assert.equal(app.player.track, null);
  assert.equal(app.player.queue.length, 0);
  assert.equal(app.player.queueOpen, false);
  assert.equal(app.sleepSchedule, undefined);
});

test("the sleep timer pauses playback and clears its deadline", async () => {
  const app = createPlayer();
  await app.playSavedQueue([firstTrack], 0);
  app.setSleepTimer(5);
  assert.equal(app.sleepSchedule.delay, 5 * 60_000);

  app.expireSleepTimer();

  assert.equal(app.audio.paused, true);
  assert.equal(app.player.playing, false);
  assert.equal(app.player.sleepDeadline, 0);
});

function playerTag(markup, id) {
  const tag = markup.match(new RegExp(`<[^>]+\\bid="${id}"[^>]*>`))?.[0];
  assert.ok(tag, `Expected #${id}`);
  return tag;
}

function assertPlayerSurface(markup, id, isHidden) {
  const tag = playerTag(markup, id);
  assert.ok(tag.includes(`aria-hidden="${isHidden}"`));
  assert.equal(/\sinert(?:[\s=>])/.test(tag), isHidden);
}

function fakePlayerSurface(isHidden) {
  const attributes = new Map([["aria-hidden", String(isHidden)]]);
  return {
    inert: isHidden,
    setAttribute: (name, value) => attributes.set(name, value),
    getAttribute: (name) => attributes.get(name),
  };
}

test("the sleep menu can close and reopen without replacing its animated surface", () => {
  const menu = fakePlayerSurface(true);
  const trigger = fakePlayerSurface(false);
  let focusCount = 0;
  trigger.focus = () => { focusCount++; };
  const elements = new Map([
    ["#player-timer-menu", menu],
    ["#player-timer-trigger", trigger],
  ]);
  const app = createPlayer(undefined, { elements });
  assertPlayerSurface(app.renderPlayerHTML(), "player-timer-menu", true);

  app.setSleepMenuOpen(true);
  assertPlayerSurface(app.renderPlayerHTML(), "player-timer-menu", false);
  assert.equal(menu.inert, false);
  assert.equal(menu.getAttribute("aria-hidden"), "false");
  assert.equal(trigger.getAttribute("aria-expanded"), "true");
  assert.doesNotMatch(menu.innerHTML, /取消定时/);
  const choices = menu.innerHTML;

  assert.equal(app.closePlayerOverlay(), true);
  assert.equal(menu.inert, true);
  assert.equal(menu.getAttribute("aria-hidden"), "true");
  assert.equal(trigger.getAttribute("aria-expanded"), "false");
  assert.equal(focusCount, 1);
  assertPlayerSurface(app.renderPlayerHTML(), "player-timer-menu", true);
  app.setSleepTimer(15);
  assert.equal(menu.innerHTML, choices);

  app.setSleepMenuOpen(true);
  assert.equal(menu.inert, false);
  assert.match(menu.innerHTML, /取消定时/);
  assert.equal(app.renders.player, 0);
});

function queueFixture(isOpen = false) {
  const drawer = { ...fakePlayerSurface(!isOpen), querySelector: () => null };
  const scrim = fakePlayerSurface(!isOpen);
  const trigger = fakePlayerSurface(false);
  trigger.setAttribute("aria-expanded", String(isOpen));
  const focused = [];
  trigger.focus = () => focused.push("trigger");
  const closeButton = {
    focus() {
      assert.equal(drawer.inert, false);
      focused.push("close");
    },
  };
  const elements = new Map([
    ["#player-queue", drawer],
    ["#queue-scrim", scrim],
    ["#queue-close", closeButton],
    ['#player-bar [data-action="toggle-queue"]', trigger],
  ]);
  return { drawer, scrim, trigger, focused, elements };
}

function assertQueueOpen(app, queue, open) {
  assert.equal(app.player.queueOpen, open);
  assert.equal(queue.trigger.getAttribute("aria-expanded"), String(open));
  assert.equal(queue.drawer.inert, !open);
  assert.equal(queue.drawer.getAttribute("aria-hidden"), String(!open));
  assert.equal(queue.scrim.inert, !open);
  assert.equal(queue.scrim.getAttribute("aria-hidden"), String(!open));
  const markup = app.renderPlayerHTML();
  assertPlayerSurface(markup, "player-queue", !open);
  assertPlayerSurface(markup, "queue-scrim", !open);
}

test("collapsing and reopening preserves playback and the scheduled sleep timer", async () => {
  const preferences = new Map();
  const focusOrder = [];
  const layoutClasses = new Set();
  const layout = {
    classList: {
      toggle(name, enabled) {
        if (enabled) layoutClasses.add(name);
        else layoutClasses.delete(name);
      },
    },
  };
  const bar = { ...fakePlayerSurface(false), closest: () => layout };
  const dock = fakePlayerSurface(true);
  const expandButton = {
    focus() {
      assert.equal(dock.inert, false);
      focusOrder.push("expand");
    },
  };
  const collapseButton = {
    focus() {
      assert.equal(bar.inert, false);
      focusOrder.push("collapse");
    },
  };
  const queue = queueFixture(true);
  const elements = new Map([
    ...queue.elements,
    ["#player-bar", bar],
    ["#player-dock", dock],
    ["#player-expand", expandButton],
    ["#player-collapse", collapseButton],
  ]);
  const app = createPlayer(undefined, { elements, preferences });
  await app.playSavedQueue([firstTrack, secondTrack], 0);
  app.audio.currentTime = 7;
  app.audio.dispatchEvent(new Event("timeupdate"));
  app.setSleepTimer(15);
  const { sleepDeadline } = app.player;
  const timer = app.sleepSchedule;
  app.player.queueOpen = true;

  app.togglePlayerCollapse();

  const collapsed = app.renderPlayerHTML();
  assertPlayerSurface(collapsed, "player-bar", true);
  assertPlayerSurface(collapsed, "player-dock", false);
  assert.equal(bar.inert, true);
  assert.equal(bar.getAttribute("aria-hidden"), "true");
  assert.equal(dock.getAttribute("aria-hidden"), "false");
  assert.equal(layoutClasses.has("player-collapsed"), true);
  assertQueueOpen(app, queue, false);
  assert.deepEqual(queue.focused, []);
  assert.equal(preferences.get("otoha.player-collapsed"), "true");
  const restored = createPlayer(undefined, { preferences });
  assertPlayerSurface(restored.renderPlayerHTML(), "player-bar", true);
  assertPlayerSurface(restored.renderPlayerHTML(), "player-dock", false);

  app.togglePlayerCollapse();

  const expanded = app.renderPlayerHTML();
  assertPlayerSurface(expanded, "player-bar", false);
  assertPlayerSurface(expanded, "player-dock", true);
  assert.equal(dock.inert, true);
  assert.equal(dock.getAttribute("aria-hidden"), "true");
  assert.equal(bar.getAttribute("aria-hidden"), "false");
  assert.equal(layoutClasses.has("player-collapsed"), false);
  assert.deepEqual(focusOrder, ["expand", "collapse"]);
  assert.equal(preferences.get("otoha.player-collapsed"), "false");
  assert.equal(app.audio.paused, false);
  assert.equal(app.audio.currentTime, 7);
  assert.equal(app.player.track.id, firstTrack.id);
  assert.equal(app.player.queue.length, 2);
  assert.equal(app.player.sleepDeadline, sleepDeadline);
  assert.equal(app.sleepSchedule, timer);
});

test("reversing the queue drawer preserves its surfaces, focus order, and playback", async () => {
  const queue = queueFixture();
  const app = createPlayer(undefined, { elements: queue.elements });
  await app.playSavedQueue([firstTrack, secondTrack], 0);
  app.audio.currentTime = 7;
  app.audio.dispatchEvent(new Event("timeupdate"));
  const renders = { ...app.renders };
  assertQueueOpen(app, queue, false);

  app.setQueueOpen(true);
  assertQueueOpen(app, queue, true);
  app.setQueueOpen(false);
  assertQueueOpen(app, queue, false);
  app.setQueueOpen(true);
  assertQueueOpen(app, queue, true);

  assert.deepEqual(queue.focused, ["close", "trigger", "close"]);
  assert.deepEqual({ ...app.renders }, renders);
  assert.equal(app.audio.paused, false);
  assert.equal(app.audio.currentTime, 7);
  assert.equal(app.player.track.id, firstTrack.id);
  assert.equal(app.player.queue.length, 2);
});

test("the full and mini players link their cover and titles to the current work", async () => {
  const app = createPlayer();
  const detailButtons = () => Array.from(app.renderPlayerHTML().matchAll(
    /<button\b[^>]*class="player-work-details"[^>]*>[\s\S]*?<\/button>/g,
  ), ([button]) => button);

  const idle = detailButtons();
  assert.equal(idle.length, 2);
  for (const button of idle) {
    assert.match(button, /\sdisabled(?:\s|>)/);
    assert.doesNotMatch(button, /data-action="open-work"/);
  }

  await app.playSavedQueue([firstTrack, secondTrack], 0);
  const [bar, dock] = detailButtons();
  for (const button of [bar, dock]) {
    assert.match(button, /data-action="open-work"/);
    assert.ok(button.includes(`data-workno="${firstTrack.workno}"`));
    assert.ok(button.includes(`src="/api/cover/${firstTrack.workno}"`));
    assert.doesNotMatch(button, /\sdisabled(?:\s|>)/);
  }
  assert.ok(bar.includes(firstTrack.title));
  assert.ok(dock.includes(firstTrack.workTitle));

  await app.playQueueIndex(1, 0);
  app.audio.pause();
  const switched = detailButtons();
  assert.equal(switched.length, 2);
  for (const button of switched) {
    assert.ok(button.includes(`data-workno="${secondTrack.workno}"`));
  }
});

test("the mini player shows the current work and an independent playback control", async () => {
  const preferences = new Map([["otoha.player-collapsed", "true"]]);
  const app = createPlayer(undefined, { preferences });

  const miniPlayer = () => {
    const dock = app.renderPlayerHTML().match(/<aside\b[^>]*\bid="player-dock"[^>]*>[\s\S]*?<\/aside>/)?.[0];
    assert.ok(dock, "Expected mini player markup");
    assertPlayerSurface(dock, "player-dock", false);
    return dock;
  };
  const idle = miniPlayer();
  assert.match(playerTag(idle, "player-dock-toggle"), /\sdisabled(?:\s|>)/);
  assert.doesNotMatch(idle, /\/api\/cover\//);
  assert.match(playerTag(idle, "player-expand"), /data-action="toggle-player-collapse"/);

  await app.playSavedQueue([firstTrack, secondTrack], 0);

  const first = miniPlayer();
  assert.match(first, /class="player-dock-title"[^>]*>第一部作品</);
  assert.match(first, /class="player-dock-track"[^>]*>第一话</);
  assert.ok(first.includes(`src="/api/cover/${firstTrack.workno}"`));
  const playToggle = playerTag(first, "player-dock-toggle");
  assert.match(playToggle, /data-action="player-toggle"/);
  assert.match(playToggle, /aria-label="暂停"/);
  assert.doesNotMatch(playToggle, /\sdisabled(?:\s|>)/);

  await app.playQueueIndex(1, 0);

  const second = miniPlayer();
  assert.match(second, /class="player-dock-title"[^>]*>第二部作品</);
  assert.match(second, /class="player-dock-track"[^>]*>第二话</);
  assert.ok(second.includes(`src="/api/cover/${secondTrack.workno}"`));
  assert.ok(!second.includes(firstTrack.workno));
  app.audio.pause();
  assert.match(playerTag(miniPlayer(), "player-dock-toggle"), /aria-label="播放"/);
});

test("the progress buttons seek five seconds and respect the media bounds", async () => {
  const app = createPlayer();
  const seekButtons = () => app.renderPlayerHTML().match(/<button[^>]+data-action="player-seek-(?:back|forward)"[^>]*>/g);
  const idle = seekButtons();
  assert.equal(idle?.length, 2);
  assert.match(idle[0], /aria-label="倒退 5 秒"[^>]+\bdisabled\b/);
  assert.match(idle[1], /aria-label="快进 5 秒"[^>]+\bdisabled\b/);

  await app.playSavedQueue([firstTrack], 0);
  app.audio.loadMetadata();
  const [back, forward] = seekButtons();
  assert.doesNotMatch(back, /\bdisabled\b/);
  assert.doesNotMatch(forward, /\bdisabled\b/);

  app.audio.currentTime = 8.5;
  await app.clickAction("player-seek-back");
  assert.equal(app.audio.currentTime, 3.5);
  await app.clickAction("player-seek-back");
  assert.equal(app.audio.currentTime, 0);
  await app.clickAction("player-seek-forward");
  assert.equal(app.audio.currentTime, 5);

  app.audio.pause();
  app.audio.currentTime = app.audio.duration - 2;
  await app.clickAction("player-seek-forward");
  app.audio.dispatchEvent(new Event("seeked"));
  assert.equal(app.audio.currentTime, app.audio.duration);
  assert.equal(app.player.currentTime, app.audio.duration);
  assert.equal(app.audio.paused, true);
});

test("progress buttons accumulate pending seeks on the segment timeline", async () => {
  const app = createPlayer();
  const segment = { ...firstTrack, start_seconds: 30, end_seconds: 52, play_position: 4 };
  await app.playQueueIndex(0, null, { tracks: [segment], folderScope: "ASMR18" });

  await app.clickAction("player-seek-back");
  await app.clickAction("player-seek-forward");
  await app.clickAction("player-seek-forward");
  app.audio.loadMetadata();
  assert.equal(app.audio.currentTime, 40);
  assert.equal(app.player.currentTime, 10);

  app.audio.currentTime = 50;
  await app.clickAction("player-seek-forward");
  assert.equal(app.audio.currentTime, 52);
});

test("a segment resumes and seeks relative to its own timeline", async () => {
  const app = createPlayer();
  const segment = { ...firstTrack, start_seconds: 30, end_seconds: 52, play_position: 4 };
  await app.playQueueIndex(0, null, { tracks: [segment], folderScope: "ASMR18" });
  app.audio.loadMetadata();

  assert.equal(app.audio.currentTime, 34);
  assert.equal(app.player.currentTime, 4);
  assert.equal(app.player.duration, 22);
  assert.equal(app.heartbeats.at(-1).position, 4);
  assert.equal(app.heartbeats.at(-1).track_duration, 22);

  app.seekTrack(10);
  app.audio.dispatchEvent(new Event("seeked"));
  assert.equal(app.audio.currentTime, 40);
  assert.equal(app.player.currentTime, 10);
  assert.equal(app.heartbeats.at(-1).position, 10);
});

test("segments advance at their boundary and the last one can be replayed", async () => {
  const app = createPlayer();
  const segments = [
    { ...firstTrack, start_seconds: 0, end_seconds: 22 },
    { ...secondTrack, start_seconds: 22, end_seconds: 67 },
  ];
  await app.playSavedQueue(segments, 0);
  app.audio.loadMetadata();
  app.audio.currentTime = 22.1;
  app.audio.dispatchEvent(new Event("timeupdate"));
  await setImmediate();

  assert.equal(app.player.track.id, secondTrack.id);
  assert.equal(app.heartbeats.at(-1).position, 22);
  app.audio.loadMetadata();
  assert.equal(app.audio.currentTime, 22);
  assert.equal(app.player.currentTime, 0);

  app.audio.currentTime = 67.1;
  app.audio.dispatchEvent(new Event("timeupdate"));
  assert.equal(app.audio.paused, true);
  assert.equal(app.player.currentTime, 45);
  assert.equal(app.heartbeats.at(-1).position, 45);

  await app.resumeTrack();
  assert.equal(app.audio.currentTime, 22);
  assert.equal(app.audio.paused, false);
});

test("legacy history resumes in the segment containing the old position", async () => {
  const oldTrackId = 101;
  const workDetail = {
    workno: firstTrack.workno,
    title: firstTrack.workTitle,
    tracks: [
      { ...firstTrack, source_track_id: oldTrackId, start_seconds: 0, end_seconds: 22 },
      { ...secondTrack, source_track_id: oldTrackId, start_seconds: 22, duration: null },
    ],
  };
  const app = createPlayer(workDetail);
  await app.resumeFromHistory({
    workno: workDetail.workno,
    track_id: oldTrackId,
    position: 35,
    queue_ctx: JSON.stringify({ track_ids: [oldTrackId], folder_scope: "ASMR18" }),
  });
  app.audio.loadMetadata();

  assert.equal(app.player.track.id, secondTrack.id);
  assert.equal(app.player.queue.length, 2);
  assert.equal(app.player.folderScope, "ASMR18");
  assert.equal(app.audio.currentTime, 35);
  assert.equal(app.player.currentTime, 13);
  assert.equal(app.player.duration, 98);
  assert.equal(app.heartbeats.at(-1).track_duration, 98);
});

test("a segment without an end timestamp advances when the media ends", async () => {
  const app = createPlayer();
  await app.playSavedQueue([{ ...firstTrack, start_seconds: 90, duration: null }, secondTrack], 0);
  app.audio.loadMetadata();
  app.audio.finish();
  await setImmediate();

  assert.equal(app.player.track.id, secondTrack.id);
  assert.equal(app.heartbeats.at(-1).position, 30);
  assert.equal(app.heartbeats.at(-1).track_duration, 30);
});

test("same-source HLS segments transition seamlessly without recreating Hls", async () => {
  const app = createPlayer();
  const segments = [
    { ...firstTrack, source_track_id: 99, start_seconds: 0, end_seconds: 22, streamIsHLS: true },
    { ...secondTrack, source_track_id: 99, start_seconds: 22, end_seconds: 67, streamIsHLS: true },
    { ...secondTrack, id: 3, title: "第三话", source_track_id: 99, start_seconds: 67, end_seconds: 120, duration: 53, streamIsHLS: true },
  ];
  await app.playQueueIndex(0, null, { tracks: segments, folderScope: "ASMR18" });
  assert.equal(app.audio.preload, "auto");
  assert.equal(app.hls.instances, 1);
  assert.equal(app.hls.config.lowLatencyMode, false);
  assert.equal(app.hls.config.maxBufferLength, 90);
  assert.equal(app.hls.config.backBufferLength, 90);

  app.audio.loadMetadata();
  app.audio.currentTime = 22.15;
  app.audio.dispatchEvent(new Event("timeupdate"));
  await setImmediate();

  assert.equal(app.hls.instances, 1);
  assert.equal(app.hls.destroyed, false);
  assert.equal(app.audio.paused, false);
  assert.equal(app.audio.currentTime, 22.15);
  assert.equal(app.player.track.id, secondTrack.id);
  assert.equal(app.heartbeats.at(-1).track_id, firstTrack.id);
  assert.equal(app.heartbeats.at(-1).position, 22);

  await app.playQueueIndex(2, 0);
  assert.equal(app.hls.instances, 1);
  assert.equal(app.hls.destroyed, false);
  assert.equal(app.audio.currentTime, 67);
  assert.equal(app.player.track.id, 3);
});

test("HLS starts directly at a segment offset and recovers from transient fatal errors", async () => {
  const app = createPlayer();
  const segment = { ...secondTrack, start_seconds: 300, end_seconds: 345, play_position: 10, streamIsHLS: true };
  await app.playQueueIndex(0, null, { tracks: [segment], folderScope: "ASMR18" });
  assert.equal(app.hls.config.startPosition, 310);

  app.hls.emit("error", { fatal: true, type: "networkError" });
  app.hls.emit("error", { fatal: true, type: "networkError" });
  assert.equal(app.hls.startLoadCalls, 2);
  assert.equal(app.player.error, "");
  assert.equal(app.audio.paused, false);

  app.hls.emit("fragBuffered", {});
  app.hls.emit("error", { fatal: true, type: "networkError" });
  app.hls.emit("error", { fatal: true, type: "networkError" });
  assert.equal(app.hls.startLoadCalls, 4);
  assert.equal(app.player.error, "");

  app.hls.emit("error", { fatal: true, type: "mediaError" });
  app.hls.emit("error", { fatal: true, type: "mediaError" });
  assert.equal(app.hls.recoverMediaCalls, 2);
  assert.equal(app.player.error, "");

  app.hls.emit("error", { fatal: true, type: "networkError" });
  assert.equal(app.audio.paused, true);
  assert.equal(app.player.error, "");
  assert.match(app.player.status, /自动重试/);

  // Exhaust the 3 backoff attempts (1s -> 3s -> 8s) with persistent fatal errors.
  for (const delay of [1_000, 3_000, 8_000]) {
    await app.runTimer(delay);
    // Exhaust local hls.js retries on the reloaded instance to trigger next backoff.
    app.hls.emit("error", { fatal: true, type: "networkError" });
    app.hls.emit("error", { fatal: true, type: "networkError" });
    app.hls.emit("error", { fatal: true, type: "networkError" });
  }
  assert.equal(app.syncRequests.length, 3);
  assert.equal(app.audio.paused, true);
  assert.match(app.player.error, /播放源加载失败/);
});

test("buffering stall triggers sync-tracks URL refresh, remaps split segment position, and resets after stable playback", async () => {
  const refreshedSegments = [
    { id: 201, title: "第一幕", rel_path: "ASMR18/seg1.m3u8", source_track_id: 199, start_seconds: 0, end_seconds: 300, duration: 300, is_remote: true, stream_url: "https://cdn4.cloudintech.net/file/RJ100002/new.m3u8" },
    { id: 202, title: "第二幕", rel_path: "ASMR18/seg2.m3u8", source_track_id: 199, start_seconds: 300, end_seconds: 360, duration: 60, is_remote: true, stream_url: "https://cdn4.cloudintech.net/file/RJ100002/new.m3u8" },
  ];
  const app = createPlayer(undefined, {
    onSyncTracks: async () => fakeResponse({
      workno: secondTrack.workno,
      title: secondTrack.workTitle,
      vas: secondTrack.workVas,
      tracks: refreshedSegments,
    }),
  });
  const oldSegment = {
    ...secondTrack,
    id: 102,
    source_track_id: 99,
    start_seconds: 300,
    end_seconds: 345,
    streamIsHLS: true,
    is_remote: true,
  };
  await app.playQueueIndex(0, 10, { tracks: [oldSegment], folderScope: "ASMR18" });
  app.audio.loadMetadata();
  app.audio.currentTime = 318;
  app.audio.dispatchEvent(new Event("waiting"));

  await app.runTimer(15_000);
  assert.match(app.player.status, /缓冲超时/);

  await app.runTimer(1_000);
  assert.deepEqual(app.syncRequests, [{
    path: `/api/works/${secondTrack.workno}/sync-tracks?source=asmr18`,
    method: "POST",
  }]);
  assert.equal(app.player.track.id, 202);
  assert.equal(app.hls.source, "/api/stream/202");
  assert.equal(app.hls.config.startPosition, 318);
  assert.equal(app.audio.paused, false);

  app.audio.dispatchEvent(new Event("playing"));
  assert.equal(app.player.status, "");
  await app.runTimer(30_000);

  // After 30s of stable playback, attempt budget is reset so another stall starts at 1s.
  app.audio.dispatchEvent(new Event("stalled"));
  await app.runTimer(15_000);
  assert.ok([...app.timers.values()].some((t) => t.delay === 1_000));
});

test("HTTP 403/404 HLS error skips local startLoad and refreshes stream URL via sync-tracks", async () => {
  const app = createPlayer();
  await app.playSavedQueue([{ ...firstTrack, streamIsHLS: true }], 0);

  app.hls.emit("error", { fatal: true, type: "networkError", response: { code: 403 } });
  assert.equal(app.hls.startLoadCalls, 0);
  assert.match(app.player.status, /自动重试/);

  await app.runTimer(1_000);
  assert.equal(app.syncRequests[0]?.path, `/api/works/${firstTrack.workno}/sync-tracks?source=asmr18`);
  assert.equal(app.hls.instances, 2);
});

test("offline pauses remote recovery and returning online refreshes and resumes automatically", async () => {
  const app = createPlayer(undefined, {
    onSyncTracks: async () => fakeResponse({
      workno: firstTrack.workno,
      title: firstTrack.workTitle,
      vas: firstTrack.workVas,
      tracks: [{
        ...firstTrack,
        id: 55,
        rel_path: "audio/01.mp3",
        is_remote: true,
        stream_url: "https://media.example/fresh.mp3",
      }],
    }),
  });
  await app.playSavedQueue([{
    ...firstTrack,
    rel_path: "audio/01.mp3",
    is_remote: true,
    stream_url: "https://media.example/expired.mp3",
  }], 0);
  app.audio.loadMetadata();
  app.audio.currentTime = 14;

  app.setOnline(false);
  app.audio.error = { code: 2 };
  app.audio.dispatchEvent(new Event("error"));

  assert.equal(app.audio.paused, true);
  assert.equal(app.player.error, "");
  assert.match(app.player.status, /等待网络恢复/);
  assert.equal(app.syncRequests.length, 0);

  app.audio.error = null;
  app.setOnline(true);
  await setImmediate();

  assert.deepEqual(app.syncRequests, [{
    path: `/api/works/${firstTrack.workno}/sync-tracks?source=asmrone`,
    method: "POST",
  }]);
  assert.equal(app.player.track.id, 55);
  assert.equal(app.audio.src, "/api/stream/55");
  assert.equal(app.audio.paused, false);
});

test("resuming after NotSupportedError or broken audio source reloads at the current position", async () => {
  const app = createPlayer();
  const segment = { ...secondTrack, source_track_id: 99, start_seconds: 300, end_seconds: 345, streamIsHLS: true };
  await app.playQueueIndex(0, 12, { tracks: [segment], folderScope: "ASMR18" });
  app.audio.loadMetadata();
  app.audio.currentTime = 318;
  app.audio.pause();
  assert.equal(app.hls.instances, 1);

  const originalPlay = app.audio.play.bind(app.audio);
  let failOnce = true;
  app.audio.play = async () => {
    if (failOnce) {
      failOnce = false;
      const err = new Error("The element has no supported sources.");
      err.name = "NotSupportedError";
      throw err;
    }
    return originalPlay();
  };

  await app.clickAction("player-toggle");
  assert.equal(app.notices.length, 0);
  assert.equal(app.hls.instances, 2);
  assert.equal(app.hls.config.startPosition, 318);
  assert.equal(app.audio.paused, false);
});

test("HLS manifest load failure reloads via loadSource and media recovery resumes playback", async () => {
  const app = createPlayer();
  await app.playSavedQueue([{ ...firstTrack, streamIsHLS: true }], 0);
  assert.equal(app.hls.loadSourceCalls, 1);

  app.hls.emit("error", { fatal: true, type: "networkError", details: "manifestLoadError" });
  assert.equal(app.hls.startLoadCalls, 0);
  assert.equal(app.sleepSchedule.delay, 500);
  app.expireSleepTimer();
  assert.equal(app.hls.loadSourceCalls, 2);
  assert.equal(app.player.error, "");

  app.audio.pause();
  app.hls.emit("manifestParsed", {});
  assert.equal(app.audio.paused, false);

  app.hls.emit("error", { fatal: true, type: "mediaError" });
  assert.equal(app.hls.recoverMediaCalls, 1);
  app.audio.pause();
  app.hls.emit("mediaAttached", {});
  assert.equal(app.audio.paused, false);
});

test("explicit pause during HLS recovery cancels the pending automatic resume", async () => {
  const app = createPlayer();
  await app.playSavedQueue([{ ...firstTrack, streamIsHLS: true }], 0);
  app.hls.emit("error", { fatal: true, type: "networkError", details: "manifestLoadError" });
  await app.clickAction("player-toggle");
  app.hls.emit("manifestParsed", {});
  assert.equal(app.audio.paused, true);
  assert.equal(app.player.playing, false);
});

test("non-HLS audio error event flags player error so clicking play reloads cleanly", async () => {
  const app = createPlayer();
  await app.playSavedQueue([firstTrack], 0);
  app.audio.loadMetadata();
  app.audio.currentTime = 9;
  app.audio.dispatchEvent(new Event("timeupdate"));
  app.audio.error = { code: 4 };
  app.audio.networkState = 3;
  app.audio.dispatchEvent(new Event("error"));

  assert.equal(app.player.playing, false);
  assert.match(app.player.error, /音轨加载失败/);

  app.audio.error = null;
  app.audio.networkState = 1;
  await app.clickAction("player-toggle");
  assert.equal(app.notices.length, 0);
  assert.equal(app.player.error, "");
  assert.equal(app.audio.paused, false);
});

test("private listening revokes history for the whole queue, including automatic advance", async () => {
  const app = createPlayer();
  await app.playSavedQueue([firstTrack, secondTrack], 0);
  await app.clickAction("toggle-incognito");
  const recorded = app.heartbeats.length;
  app.audio.currentTime = 12;
  app.audio.dispatchEvent(new Event("seeked"));
  await app.clickAction("toggle-incognito");
  app.audio.finish();
  await setImmediate();
  app.audio.loadMetadata();
  assert.equal(app.player.track.id, secondTrack.id);
  assert.equal(app.heartbeats.length, recorded);

  await app.playSavedQueue([firstTrack], 0);
  app.audio.loadMetadata();
  assert.equal(app.heartbeats.length, recorded + 1);
  assert.equal(app.heartbeats.at(-1).listened_delta, 0);
});

test("resume restores rate without counting buffering or speed as listening time", async () => {
  let clock = 1000;
  const app = createPlayer({
    title: firstTrack.workTitle, workno: firstTrack.workno, tracks: [firstTrack],
  }, { now: () => clock });
  await app.resumeFromHistory({
    workno: firstTrack.workno,
    track_id: firstTrack.id,
    position: 7,
    queue_ctx: JSON.stringify({ track_ids: [1], playback_rate: 1.5 }),
  });
  app.audio.loadMetadata();
  assert.equal(app.audio.playbackRate, 1.5);
  assert.equal(app.audio.currentTime, 7);
  assert.equal(app.heartbeats.at(-1).queue.playback_rate, 1.5);
  app.audio.dispatchEvent(new Event("playing"));
  clock += 2000;
  app.audio.dispatchEvent(new Event("waiting"));
  clock += 10000;
  app.audio.dispatchEvent(new Event("playing"));
  clock += 1000;
  app.audio.pause();
  assert.equal(app.heartbeats.at(-1).listened_delta, 3);
});

test("playlist history restores visible tracks only, in saved order", async () => {
  const app = createPlayer(undefined, {
    onHistoryQueue: (path) => {
      assert.equal(path, "/api/history/42/queue?age=general");
      return fakeResponse({ tracks: [secondTrack, firstTrack] });
    },
  });
  await app.resumeFromHistory({
    id: 42, workno: firstTrack.workno, track_id: 1, position: 5,
    queue_ctx: JSON.stringify({
      playlist: true, current_index: 2, track_ids: [2, 3, 1], playback_rate: 1.25,
    }),
  });
  app.audio.loadMetadata();
  assert.equal(app.player.queueIndex, 1);
  assert.equal(app.audio.currentTime, 5);
  assert.equal(app.audio.playbackRate, 1.25);
  assert.equal(app.heartbeats.at(-1).queue.playlist, true);
  assert.deepEqual(app.heartbeats.at(-1).queue.track_ids, [2, 1]);
});

test("repeat modes restart one track and wrap to the first track in the queue", async () => {
  const app = createPlayer();
  await app.playSavedQueue([firstTrack, secondTrack], 1);
  app.player.repeat = "one";
  app.audio.finish();
  await setImmediate();
  assert.equal(app.audio.paused, false);
  assert.equal(app.player.queueIndex, 1);
  app.player.repeat = "all";
  app.audio.finish();
  await setImmediate();
  assert.equal(app.player.queueIndex, 0);
});

test("short chapters restart on repeat instead of being treated as seamless rollover", async () => {
  const app = createPlayer();
  const chapter = { ...firstTrack, source_track_id: 10, start_seconds: 2, end_seconds: 3, duration: 1 };
  await app.playSavedQueue([chapter], 0);
  app.audio.loadMetadata();
  app.player.repeat = "one";
  app.audio.currentTime = 3.01;
  app.audio.dispatchEvent(new Event("timeupdate"));
  await setImmediate();
  assert.equal(app.audio.currentTime, 2);
  assert.equal(app.player.currentTime, 0);
});

test("cached ASMR18 entries without a page category open by track ID", async () => {
  const app = createPlayer();
  await app.playSavedQueue([{ ...firstTrack, live_source: "asmr18" }], 0);
  const details = app.renderPlayerHTML().match(/class="player-work-details"[^>]+/)[0];
  assert.doesNotMatch(details, /data-live-source/);
  assert.match(details, /data-track-id="1"/);
});

test("network return resets exhausted playback recovery but respects an explicit pause", async () => {
  const app = createPlayer();
  await app.playSavedQueue([{ ...firstTrack, is_remote: true }], 0);
  for (const delay of [1_000, 3_000, 8_000]) {
    app.audio.dispatchEvent(new Event("error"));
    await app.runTimer(delay);
  }
  app.audio.dispatchEvent(new Event("error"));
  assert.ok(app.player.error);
  app.setOnline(false);
  app.setOnline(true);
  await setImmediate();
  assert.equal(app.syncRequests.length, 4);
  assert.equal(app.audio.paused, false);
  await app.clickAction("player-toggle");
  app.setOnline(false);
  app.setOnline(true);
  await setImmediate();
  assert.equal(app.syncRequests.length, 4);
  assert.equal(app.audio.paused, true);
});

test("end-of-work sleep overrides repeat and stops before the next work", async () => {
  const app = createPlayer();
  await app.playSavedQueue([firstTrack, { ...firstTrack, id: 3 }, secondTrack], 0);
  app.player.repeat = "one";
  await app.clickAction("set-sleep-timer", { boundary: "work" });
  app.audio.finish();
  await setImmediate();
  assert.equal(app.player.track.id, 3);
  app.audio.finish();
  await setImmediate();
  assert.equal(app.player.track.id, 3);
  assert.equal(app.audio.paused, true);
  assert.equal(app.player.sleepBoundary, "");
  assert.equal(app.player.repeat, "one");
});

test("end-of-track sleep stops at a split segment; manual next clears it", async () => {
  const app = createPlayer();
  await app.playSavedQueue([{ ...firstTrack, start_seconds: 5, end_seconds: 27 }, secondTrack], 0);
  app.audio.loadMetadata();
  await app.clickAction("set-sleep-timer", { boundary: "track" });
  app.audio.currentTime = 27;
  app.audio.dispatchEvent(new Event("timeupdate"));
  await setImmediate();
  assert.equal(app.audio.paused, true);
  assert.equal(app.player.track.id, 1);
  assert.equal(app.player.sleepBoundary, "");
  await app.clickAction("set-sleep-timer", { boundary: "track" });
  await app.clickAction("player-next");
  assert.equal(app.player.sleepBoundary, "");
});

function subtitleFailure(status, retryAfter) {
  return { ok: false, status, headers: { get: () => retryAfter }, json: async () => ({}) };
}

test("subtitle retries observe Retry-After, stop after two attempts and allow manual retry", async () => {
  const app = createPlayer();
  await app.playSavedQueue([firstTrack], 0);
  app.sendSubtitles(1, subtitleFailure(429, "3"));
  await setImmediate();
  await app.runTimer(3_000);
  app.sendSubtitles(1, subtitleFailure(503));
  await setImmediate();
  await app.runTimer(2_000);
  app.sendSubtitles(1, subtitleFailure(502));
  await setImmediate();
  assert.match(app.renderPlayerHTML(), /重试字幕/);
  assert.ok(![...app.timers.values()].some((timer) => [1_000, 2_000].includes(timer.delay)));
  await app.clickAction("retry-subtitles");
  app.resolveSubtitle(1, "测试");
  await setImmediate();
  assert.equal(app.subtitle.textContent, "测试");
});

test("subtitle retries stop for a missing file, long backoff or a track change", async () => {
  const app = createPlayer();
  for (const response of [subtitleFailure(404), subtitleFailure(429, "30")]) {
    await app.playSavedQueue([firstTrack], 0);
    app.sendSubtitles(1, response);
    await setImmediate();
    assert.doesNotMatch(app.renderPlayerHTML(), /重试字幕/);
    assert.ok(![...app.timers.values()].some((timer) => [1_000, 30_000].includes(timer.delay)));
  }
  await app.playSavedQueue([firstTrack], 0);
  app.sendSubtitles(1, subtitleFailure(500));
  await setImmediate();
  assert.ok([...app.timers.values()].some((timer) => timer.delay === 1_000));
  await app.playSavedQueue([secondTrack], 0);
  assert.ok(![...app.timers.values()].some((timer) => timer.delay === 1_000));
});

test("transient subtitle failure retries on reconnect and overlapping cues remain selectable", async () => {
  const app = createPlayer();
  await app.playSavedQueue([firstTrack], 0);
  app.audio.loadMetadata();
  app.setOnline(false);
  app.sendSubtitles(1, { ok: false, status: 502, json: async () => ({}) });
  await setImmediate();
  assert.match(app.renderPlayerHTML(), /重试字幕/);
  app.setOnline(true);
  app.sendSubtitles(1, fakeResponse({ found: true, format: "srt", cues: [
    { start: 3, end: 5, text: "<绘本>" },
    { start: 1, end: 4, text: "第一行" },
    { start: 1, end: 2, text: "   " },
  ] }));
  await setImmediate();
  app.audio.currentTime = 3.5;
  app.audio.dispatchEvent(new Event("timeupdate"));
  assert.equal(app.subtitle.textContent, "第一行\n<绘本>");
  assert.equal(app.player.cues.length, 2);
  app.audio.pause();
  await app.clickAction("player-cue", { index: "0" });
  assert.equal(app.audio.currentTime, 1);
  assert.equal(app.audio.paused, false);
});

test("refreshing an HLS stream after segment rollover keeps error recovery attached", async () => {
  const app = createPlayer();
  await app.playSavedQueue([
    { ...firstTrack, source_track_id: 15, start_seconds: 0, end_seconds: 22, streamIsHLS: true },
    { ...firstTrack, id: 2, source_track_id: 15, start_seconds: 22, end_seconds: 50, streamIsHLS: true },
  ], 0);
  app.audio.loadMetadata();
  app.audio.currentTime = 22.1;
  app.audio.dispatchEvent(new Event("timeupdate"));
  await setImmediate();
  assert.equal(app.hls.instances, 1);
  app.hls.emit("error", { fatal: true, type: "networkError", response: { code: 403 } });
  assert.match(app.player.status, /自动重试/);
});

test("narrowing visibility drops hidden queue tracks and releases hidden active playback immediately", async () => {
  const app = createPlayer();
  const tracks = [{ ...firstTrack, age_category: 3 }, { ...secondTrack, age_category: 1 }];
  await app.playSavedQueue(tracks, 1, { playlist: true });
  app.changeAge("general");
  assert.equal(app.player.queueIndex, 0);
  assert.equal(app.player.queue.length, 1);
  assert.equal(app.player.track.id, secondTrack.id);
  assert.equal(app.audio.paused, false);
  app.changeAge("all");
  await app.clickAction("toggle-incognito");
  await app.playSavedQueue(tracks, 0, { playlist: true });
  app.changeAge("general");
  assert.equal(app.player.track, null);
  assert.equal(app.player.incognito, true);
  assert.equal(app.audio.paused, true);
  assert.equal(app.audio.src, undefined);
});

test("clearing history revokes checkpoints until a new selection", async () => {
  const app = createPlayer();
  await app.playSavedQueue([firstTrack, secondTrack], 0);
  app.clearHistory();
  app.audio.loadMetadata();
  app.audio.finish();
  await setImmediate();
  app.audio.loadMetadata();
  assert.equal(app.player.track.id, secondTrack.id);
  assert.equal(app.heartbeats.length, 0);
  await app.playSavedQueue([firstTrack], 0);
  app.audio.loadMetadata();
  assert.equal(app.heartbeats.length, 1);
});

test("the work drawer resumes the matching folder, speed and original track", async () => {
  const region = { replaceChildren() { this.innerHTML = ""; } };
  const app = createPlayer(undefined, { elements: new Map([["#resume-work", region]]) });
  const detail = {
    workno: firstTrack.workno, title: firstTrack.workTitle,
    resume: { track_id: firstTrack.id, position: 4, queue_ctx: '{"playback_rate":1.25}' },
    tracks: [{ ...firstTrack, rel_path: "A/01.wav" }, { ...secondTrack, rel_path: "B/01.wav" }],
  };
  app.openDetail(detail);
  assert.match(region.innerHTML, /继续上次收听/);
  await app.clickAction("resume-work");
  app.audio.loadMetadata();
  assert.equal(app.player.queue.length, 1);
  assert.equal(app.player.track.id, 1);
  assert.equal(app.audio.playbackRate, 1.25);
  assert.equal(app.audio.currentTime, 4);
  app.openDetail({ ...detail, tracks: [detail.tracks[1]] });
  assert.equal(region.innerHTML, "");
});

test("sleep deadline is checked against the clock when background timers are suspended", async () => {
  const app = createPlayer();
  await app.playSavedQueue([firstTrack], 0);
  app.setSleepTimer(15);
  app.player.sleepDeadline = Date.now() - 1;
  app.audio.dispatchEvent(new Event("timeupdate"));
  assert.equal(app.player.sleepDeadline, 0);
  assert.equal(app.audio.paused, true);
});

test("the user can cancel pending remote playback while offline", async () => {
  const app = createPlayer();
  await app.playSavedQueue([{ ...firstTrack, is_remote: true }], 0);
  app.setOnline(false);
  app.audio.dispatchEvent(new Event("error"));
  await app.clickAction("player-toggle");
  app.setOnline(true);
  await setImmediate();
  assert.equal(app.audio.paused, true);
  assert.equal(app.player.status, "");
  assert.equal(app.syncRequests.length, 0);
});

test("remote history refresh preserves absolute source time when a chapter boundary moved", async () => {
  const first = { ...firstTrack, id: 10, streamIsHLS: true, start_seconds: 0, end_seconds: 20, source_track_id: 99 };
  const second = { ...first, id: 11, start_seconds: 20, end_seconds: 60, duration: 40 };
  const detail = {
    workno: firstTrack.workno, title: firstTrack.workTitle, tracks: [first, second],
  };
  const app = createPlayer(detail, {
    onSyncTracks: () => fakeResponse({ ...detail, tracks: [
      { ...first, end_seconds: 30, duration: 30 },
      { ...second, start_seconds: 30, duration: 30 },
    ] }),
  });
  await app.resumeFromHistory({
    workno: detail.workno, track_id: second.id, position: 4,
    queue_ctx: JSON.stringify({ track_ids: [10, 11], playback_rate: 1.5 }),
  });
  assert.equal(app.player.track.id, first.id);
  assert.equal(app.hls.config.startPosition, 24);
  assert.equal(app.audio.playbackRate, 1.5);
});

test("refreshing a changed version never silently switches directories with the same track order", async () => {
  const track = { ...firstTrack, ord: 1, rel_path: "SE/01.mp3", is_remote: true };
  const detail = { workno: firstTrack.workno, title: firstTrack.workTitle, tracks: [track] };
  const app = createPlayer(detail, {
    onSyncTracks: () => fakeResponse({ ...detail, tracks: [
      { ...track, id: 110, rel_path: "no-SE/01.mp3" },
    ] }),
  });
  await assert.rejects(app.resumeFromHistory({
    workno: detail.workno, track_id: track.id, position: 4,
    queue_ctx: JSON.stringify({ track_ids: [1] }),
  }), /请选择|重新选择/);
  assert.equal(app.player.track, null);
});
