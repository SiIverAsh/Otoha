import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import test from "node:test";
import { Script } from "node:vm";

import {
  meterLevel,
  parsePlayerSettings,
  syncMediaPosition,
} from "../src/player.js";

const settings = {
  incognito: false,
  repeat: "one",
  showSubtitles: true,
  position: { x: 0.3, y: 1 },
};

test("player backups contain validated preferences only, with normalized overlay coordinates", () => {
  const saved = parsePlayerSettings({
    ...settings,
    track: { stream_url: "https://example.invalid" },
    privateQueue: true,
  });
  assert.deepEqual(saved, settings);
  for (const invalid of [
    { incognito: "true" },
    { showSubtitles: 1 },
    { repeat: "random" },
    { position: { x: 0, y: NaN } },
    { position: { x: -1, y: 0 } },
    { position: { x: 0, y: 1.1 } },
  ]) {
    assert.throws(
      () => parsePlayerSettings({ ...settings, ...invalid }),
      TypeError,
    );
  }
});

test("RMS meter responds to silence, gain, and clipping on a decibel scale", () => {
  assert.equal(meterLevel([0, 0], 1), 0);
  assert.equal(meterLevel([1, -1], 0), 0);
  assert.equal(meterLevel([1, -1], 0.01), 6);
  assert.equal(meterLevel([1, -1], 1), 18);
  assert.equal(meterLevel([2, -2], 1), 18);
});

test("lock screen positions stay within the current split chapter", () => {
  const calls = [];
  const session = { setPositionState: (state) => calls.push(state) };
  syncMediaPosition(session, { duration: 0, currentTime: 2, playbackRate: 1 });
  syncMediaPosition(session, {
    duration: 12.5,
    currentTime: 99,
    playbackRate: 1.25,
  });
  assert.deepEqual(calls, [
    undefined,
    { duration: 12.5, position: 12.5, playbackRate: 1.25 },
  ]);
});

const code = readFileSync(
  new URL("../src/player.js", import.meta.url),
  "utf8",
).replace(/^export /gm, "");
const moduleScript = new Script(`${code}\ncreateBrowserPlayer`, {
  filename: "player.js",
});

function browserFixture() {
  const notices = [];
  const preferences = new Map([["otoha.player.7", JSON.stringify(settings)]]);
  const actions = new Map();
  const session = {
    setActionHandler(name, handler) {
      if (name === "unsupported")
        throw new DOMException("unsupported", "NotSupportedError");
      actions.set(name, handler);
    },
  };
  const player = {
    track: { id: 1, title: "Track" },
    workTitle: "Album",
    workno: "RJ123456",
    workVas: ["Actor"],
    activeSubtitle: "Intro",
    duration: 30,
    currentTime: 0,
    playbackRate: 1,
    playing: true,
  };
  class Metadata {
    constructor(values) {
      Object.assign(this, values);
    }
  }
  const floating = new EventTarget();
  const line = { style: {} };
  floating.document = {
    createElement: () => line,
    body: { style: {}, append() {} },
  };
  floating.close = () => floating.dispatchEvent(new Event("pagehide"));
  const window = Object.assign(new EventTarget(), {
    documentPictureInPicture: { requestWindow: async () => floating },
    MediaMetadata: Metadata,
  });
  const document = Object.assign(new EventTarget(), {
    getElementById: () => null,
    querySelector: () => null,
    querySelectorAll: () => [],
  });
  const create = moduleScript.runInNewContext({
    window,
    document,
    navigator: { mediaSession: session },
    clearInterval,
    MediaMetadata: Metadata,
    innerWidth: 400,
    innerHeight: 800,
    localStorage: {
      getItem: (key) => preferences.get(key) ?? null,
      setItem: (key, raw) => preferences.set(key, raw),
    },
  });
  let paused = false;
  const controller = create({
    player,
    audio: new EventTarget(),
    userID: "7",
    actions: {
      unsupported: () => {},
      pause: () => {
        paused = true;
      },
    },
    notify: (message) => notices.push(message),
    render() {},
  });
  return {
    controller,
    window,
    player,
    actions,
    session,
    preferences,
    line,
    notices,
    paused: () => paused,
  };
}

test("media actions remain available and private queues redact lock screen metadata", () => {
  const { controller, player, session, actions, paused, preferences } =
    browserFixture();
  assert.equal(player.repeat, "one");
  controller.sync();
  assert.equal(session.metadata.artist, "Actor");
  assert.equal(session.metadata.album, "Album");
  assert.equal(session.playbackState, "playing");
  actions.get("pause")();
  assert.equal(paused(), true);
  player.privateQueue = true;
  controller.sync();
  assert.equal(session.metadata.title, "Otoha · 无痕");
  assert.equal(session.metadata.album, undefined);
  assert.equal(session.metadata.artwork, undefined);
  player.repeat = "all";
  controller.save();
  assert.deepEqual(JSON.parse(preferences.get("otoha.player.7")), {
    ...settings,
    repeat: "all",
  });
});

test("cross-tab incognito activation revokes recording after the other tab exits incognito", () => {
  const { window, player, preferences } = browserFixture();
  const key = "otoha.player.7";
  for (const incognito of [true, false]) {
    preferences.set(key, JSON.stringify({ ...settings, incognito }));
    window.dispatchEvent(Object.assign(new Event("storage"), { key }));
    assert.equal(player.incognito, incognito);
    assert.equal(player.privateQueue, true);
  }
});

test("picture in picture uses text nodes, follows the subtitle clock and detaches on close", async () => {
  const { controller, line, player } = browserFixture();
  await controller.toggleOverlay();
  assert.equal(line.textContent, "Intro");
  player.activeSubtitle = "<test>\nSecond";
  controller.syncTime();
  assert.equal(line.textContent, "<test>\nSecond");
  player.playing = false;
  controller.syncTime();
  assert.equal(line.textContent, "已暂停");
  controller.closeOverlay();
  player.playing = true;
  controller.syncTime();
  assert.equal(line.textContent, "已暂停");
});

test("switching from system captions to inline captions leaves only one overlay", async () => {
  const { controller, line, player } = browserFixture();
  await controller.toggleOverlay();
  controller.toggleInlineCaptions();
  assert.equal(player.showSubtitles, true);
  player.activeSubtitle = "Inline only";
  controller.syncTime();
  assert.equal(line.textContent, "Intro");
  controller.toggleInlineCaptions();
  assert.equal(player.showSubtitles, false);
});

test("dragging clamps the subtitle to the viewport and stores the relative position", () => {
  const { controller, preferences } = browserFixture();
  const button = Object.assign(new EventTarget(), {
    getBoundingClientRect: () => ({ left: 120, top: 550 }),
    setPointerCapture() {},
    offsetWidth: 120,
    offsetHeight: 55,
    style: {},
  });
  controller.bindSubtitle(button);
  function dispatch(type, clientX, clientY) {
    const fields = {
      isPrimary: true,
      pointerId: 1,
      button: 0,
      clientX,
      clientY,
    };
    button.dispatchEvent(Object.assign(new Event(type), fields));
  }
  dispatch("pointerdown", 125, 560);
  dispatch("pointermove", 1800, -800);
  dispatch("lostpointercapture", 1800, -800);
  assert.equal(button.style.left, "270px");
  assert.equal(button.style.top, "10px");
  assert.deepEqual(JSON.parse(preferences.get("otoha.player.7")).position, {
    x: 1,
    y: 0,
  });
});
