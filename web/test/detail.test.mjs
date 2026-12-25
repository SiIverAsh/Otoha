import assert from "node:assert/strict";
import test from "node:test";
import { discoverEditions } from "../src/editions.js";
import {
  isTranslationLanguage,
  mergeSeriesRetry,
  parseWorkLink,
  splitName,
} from "../src/detail.js";

test("known work links only resolve a source, edition and category", () => {
  const sample = { workno: "RJ123456", liveSource: "asmrone" };
  for (const raw of [
    " RJ123456 ",
    "rj00123456",
    "https://asmr.one/work/RJ123456",
    "https://api.asmr-200.com/work/123456?mode=play",
    "https://www.dlsite.com/home/work/=/product_id/RJ123456.html",
  ])
    assert.deepEqual(parseWorkLink(raw), sample);
  assert.deepEqual(
    parseWorkLink("https://custom.example/work/RJ123456", "api.custom.example"),
    sample,
  );
  assert.deepEqual(parseWorkLink("https://asmr18.fans/boys/RJ01234567/"), {
    workno: "RJ01234567",
    liveSource: "asmr18",
    liveCategory: "boys",
  });
  for (const invalid of [
    "",
    "RJ000000",
    "RJ12345",
    "BJ123456",
    "https://asmr.one/work/0",
    "https://asmr.one@attacker.example/work/RJ123456",
    "https://user@asmr.one/work/123456",
    "https://asmr.one:443/work/123456",
    "http://asmr18.fans/boys/RJ123456",
    "https://asmr18.fans/test/RJ123456",
    "https://asmr.one/../work/345",
    "https://asmr.one/work/RJ123456%2F",
    "https://dlsite.com.example.com/=/product_id/RJ123456.html",
  ])
    assert.equal(parseWorkLink(invalid), null, invalid);
});

test("translation omits local metadata, numbering and audio extensions", () => {
  assert.deepEqual(splitName("01_雨の\n音.FLAC"), {
    prefix: "01_",
    text: "雨の 音",
    suffix: ".FLAC",
  });
  assert.deepEqual(splitName("【3】 幕間.m4a"), {
    prefix: "【3】 ",
    text: "幕間",
    suffix: ".m4a",
  });
  assert.equal(splitName("03_海边.wav", true), null);
  assert.equal(splitName("03_あさ.mp3", true).text, "あさ");
  assert.equal(splitName("02_Introduction.m4a"), null);
  assert.equal(isTranslationLanguage("en"), true);
  assert.equal(isTranslationLanguage("zh-TW"), true);
  assert.equal(isTranslationLanguage("prototype"), false);
});

test("series retries restore source order, retaining successes and dropping missing works", () => {
  const first = { workno: "RJ000001", work: { title: "First" } };
  const second = { workno: "RJ000002", work: { title: "Second" } };
  const third = { workno: "RJ000003", failed: true };
  const fourth = { workno: "RJ000004", failed: true };
  const before = [
    first,
    { workno: second.workno, failed: true },
    third,
    fourth,
  ];
  assert.deepEqual(mergeSeriesRetry(before, [fourth, second]), [
    first,
    second,
    fourth,
  ]);
  assert.equal(before[1].failed, true);
});

test("ASMR18 edition search follows parent branches and checks the original source", async () => {
  const lookups = [];
  const records = {
    RJ000001: {
      language_editions_json: JSON.stringify([
        { workno: "RJ000001", label: "日本語" },
        { workno: "RJ000002", label: "简体中文", edition_type: "language" },
        { workno: "RJ000003", label: "English", edition_type: "language" },
        { workno: "RJ000004", edition_type: "format" },
        { workno: "RJ000001/../" },
      ]),
    },
    RJ000002: { translation_info_json: '{"original_workno":"RJ000001"}' },
    RJ000003: {
      translation_info_json:
        '{"is_parent":true,"child_worknos":["RJ000007","RJ000008","RJ000007","RJ000002"]}',
    },
  };
  const result = await discoverEditions("RJ000002", async (workno, source) => {
    lookups.push([workno, source]);
    if (workno === "RJ000008")
      throw Object.assign(new Error("missing"), { status: 404 });
    return { workno, ...(source === "asmrone" && records[workno]) };
  });
  assert.deepEqual(lookups, [
    ["RJ000002", "asmrone"],
    ["RJ000001", "asmrone"],
    ["RJ000003", "asmrone"],
    ["RJ000001", "asmr18"],
    ["RJ000007", "asmr18"],
    ["RJ000008", "asmr18"],
  ]);
  assert.deepEqual(result, {
    editions: [
      { workno: "RJ000001", label: "日本語" },
      { workno: "RJ000007", label: "English" },
    ],
    failures: 0,
  });
});

test("edition search preserves verified siblings across transient failures", async () => {
  const result = await discoverEditions("RJ000001", async (workno, source) => {
    if (workno === "RJ000001") {
      return {
        workno,
        language_editions_json: '[{"workno":"RJ000002"},{"workno":"RJ000003"}]',
      };
    }
    if (source === "asmr18" && workno === "RJ000003")
      throw new Error("unavailable");
    return { workno, title: "雨" };
  });
  assert.deepEqual(result, {
    editions: [{ workno: "RJ000002", label: "雨" }],
    failures: 1,
  });
});
