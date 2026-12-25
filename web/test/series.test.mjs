import assert from "node:assert/strict";
import test from "node:test";
import {
  matchFacet,
  matchSeries,
  sectionFor,
  seriesParameters,
} from "../src/series.js";

test("cross-source filters require exactly one native identifier", () => {
  const options = [{ Name: "Ａ Ｂ", Value: "original-id" }];
  assert.equal(matchFacet(" A  b ", "va", "asmr18", options), "original-id");
  assert.equal(matchFacet("original-id", "va", "asmr18", options), null);
  const tags = [{ Name: "耳かき", Value: "%E8%80%B3" }];
  assert.equal(matchFacet("掏耳", "tag", "asmr18", tags), "%E8%80%B3");
  assert.equal(matchFacet("掏耳", "va", "asmr18", tags), null);
  assert.equal(
    matchFacet("耳語", "tag", "asmrone", [{ Name: "私语", Value: "ささやき" }]),
    "ささやき",
  );
  assert.equal(
    matchFacet("掏耳", "tag", "asmr18", [
      ...tags,
      { Name: "掏耳", Value: "other" },
    ]),
    null,
  );
  const album = { name: "夜 空", id: "sky" };
  assert.deepEqual(matchSeries(" 夜    空 ", [album, album]), album);
  assert.equal(
    matchSeries("夜 空", [album, { name: "夜 空", id: "other" }]),
    null,
  );
});

test("series selection keeps matching filters, resets pagination and strips foreign slugs", () => {
  const query =
    "?source=asmrone&tag=雨&extra_tag=海&circle=川&page=3&age=general&q=朝";
  const series = { id: "SRI123", section: "home", name: "A & B" };
  const same = seriesParameters(query, "asmrone", series);
  assert.equal(same.get("extra_tag"), "海");
  assert.equal(same.get("circle"), "川");
  assert.equal(same.get("q"), "朝");
  assert.equal(same.get("series_name"), "A & B");
  assert.equal(same.has("page"), false);
  const switched = seriesParameters(same, "asmr18", {
    ...series,
    id: "%E8%80%B3",
  });
  assert.equal(switched.get("series"), "%E8%80%B3");
  for (const name of ["tag", "extra_tag", "circle", "q"])
    assert.equal(switched.has(name), false);
  const cleared = seriesParameters(same, "asmrone", null);
  assert.equal(cleared.get("age"), "general");
  assert.equal(cleared.has("series"), false);
  assert.equal(cleared.has("series_section"), false);
  assert.equal(cleared.has("series_name"), false);
});

test("storefront follows the current edition and age", () => {
  assert.equal(sectionFor({ workno: "BJ000001", age_category: 1 }), "books");
  assert.equal(sectionFor({ workno: "VJ000001", age_category: 3 }), "pro");
  assert.equal(sectionFor({ workno: "VJ000001", age_category: 1 }), "soft");
  assert.equal(sectionFor({ workno: "RJ000001", age_category: 1 }), "home");
  assert.equal(sectionFor({ workno: "RJ000001", age_category: 2 }), "maniax");
});
