import test from "node:test";
import assert from "node:assert/strict";
import {
  diagnosticLocation,
  newerRelease,
  personalReport,
  restoreBackup,
  validateBackup,
} from "../src/personal.js";

const work = {
  workno: "RJ100001",
  title: "Rain",
  asmrone_id: 100001,
  age_category: 3,
  cover_url: "https://example.invalid/secret",
  tags: [{ name: "Forest" }],
};
const local = {
  library: {
    favorites: [work],
    playlists: [{ id: "one", name: "Ambient", works: [work], tracks: [] }],
  },
  calendar: { bookmarks: [], follows: [], updates: [] },
  activity: { searches: ["private query"], clicks: [] },
  player: { incognito: true, repeat: "one", showSubtitles: true },
  theme: "system",
  view: "grid",
  translation: "zh-CN",
  age: "general",
};
const session = {
  workno: work.workno,
  position: 4.5,
  listened: 2,
  track_id: 8,
  last: 10,
  queue: { playback_rate: 1.5 },
};
const history = {
  sessions: [session, { ...session, listened: 1 }],
  positions: [{ workno: work.workno, track_id: 8, position: 2, updated: 11 }],
  progress: [{ workno: work.workno, value: "listening" }],
};
const value = { format: "otoha-web-backup", formatVersion: 1, local, history };

test("personal report uses a public field allowlist and counts retained sessions once", () => {
  const report = personalReport(
    local,
    { history, works: { [work.workno]: work } },
    123,
  );
  const id = "ASMR_ONE:100001";
  assert.deepEqual(report.favorites, [id]);
  assert.deepEqual(report.recent, [id]);
  assert.deepEqual(report.works[id].tags, ["Forest"]);
  assert.deepEqual(report.playlists[0].works, [id]);
  assert.equal(report.workProgress[id].positionMs, 4500);
  assert.equal(report.workProgress[id].speed, 1.5);
  assert.equal(report.listeningTimeMs, 3000);
  assert.equal(report.trackPositions[0].positionMs, 2000);
  assert.equal(report.workStatus[id], "listening");
  assert.equal(Object.values(report.dailyWorkListeningMs)[0][id], 3000);
  assert.doesNotMatch(
    JSON.stringify(report),
    /secret|private query|https:|theme|incognito/,
  );
});

test("restoration only writes known keys for the active user and rolls back on server rejection", async () => {
  const entries = new Map([
    ["otoha.library.v1.1", "old"],
    ["otoha.library.v1.2", "other"],
  ]);
  const storage = {
    setItem: (key, payload) => entries.set(key, payload),
    getItem: (key) => entries.get(key) ?? null,
    removeItem: (key) => entries.delete(key),
  };
  const original = new Map(entries);
  await assert.rejects(
    restoreBackup(1, value, storage, async () => {
      throw new Error("unavailable");
    }),
    /unavailable/,
  );
  assert.deepEqual(entries, original);
  await restoreBackup(1, value, storage, async (backup) =>
    assert.deepEqual(backup, history),
  );
  assert.equal(entries.get("otoha.library.v1.2"), "other");
  assert.equal(
    JSON.parse(entries.get("otoha.library.v1.1")).favorites[0].title,
    work.title,
  );
  assert.equal(entries.get("otoha.translation.1"), "zh-CN");
});

test("untrusted imports fail before storage changes", () => {
  assert.throws(() => validateBackup({ ...value, formatVersion: 2 }));
  for (const malformed of [
    { age: "r18" },
    { theme: "url" },
    { player: { repeat: "off" } },
    { translation: "<script>" },
    { calendar: { updates: [], bookmarks: [{}], follows: [] } },
    { library: { favorites: [{ workno: "../" }], playlists: [] } },
  ]) {
    assert.throws(() =>
      validateBackup({ ...value, local: { ...local, ...malformed } }),
    );
  }
});

test("release comparison treats numeric components as integers", () => {
  assert.equal(newerRelease("v1.9.9", "v1.10.0"), true);
  assert.equal(newerRelease("1.2.0", "v1.2.0"), false);
  assert.equal(newerRelease("1.2.0", "v1.1.9"), false);
  assert.throws(() => newerRelease("v1.0.0", "dev"));
});

test("diagnostics retain only local script names and line numbers", () => {
  const origin = "https://example.org";
  assert.equal(
    diagnosticLocation(origin + "/assets/app.js?secret=123", origin, 8, 9),
    "/assets/app.js:8:9",
  );
  for (const url of [
    "other",
    origin + "/works/private",
    "https://other.example/assets/app.js",
  ]) {
    assert.equal(diagnosticLocation(url, origin, 8, 9), null);
  }
});
