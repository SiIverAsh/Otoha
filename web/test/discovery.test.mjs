import assert from "node:assert/strict";
import test from "node:test";
import { addClicks, checkActivity } from "../src/discovery.js";
import { favoritePage, visibleLibraryWork } from "../src/library.js";
import { loadCandidates, profileFor } from "../src/recommendations.js";

const day = 86_400_000;
const references = [
  { workno: "RJ000001", tags: [{ name: "掏耳" }] },
  { workno: "RJ000002", tags: [{ name: "Wind" }] },
];
const sources = {
  asmrone: [
    { Name: "掏耳", Value: "耳かき" },
    { Name: "Wind", Value: "風" },
  ],
  asmr18: [{ Name: "耳かき", Value: "ear" }],
};

test("aliases and editions share one interest, favorites and recent copies are excluded", () => {
  const profile = profileFor(
    {
      favorites: [references[0]],
      clicks: [{ name: "Wind", time: 0 }],
      recent: [{ workno: "RJ000003" }],
      sources,
      known: references,
    },
    day * 14,
  );
  assert.deepEqual(
    profile.queries.map(({ tag }) => tag),
    ["耳かき", "風", "ear"],
  );
  const ranked = profile.rank([
    ...references,
    {
      workno: "RJ000004",
      original_workno: "RJ000003",
      tags: references[0].tags,
    },
    { workno: "RJ000005", tags: [{ name: "耳かき" }] },
    { workno: "RJ000006", original_workno: "RJ000005", archiveTag: "耳かき" },
    {
      workno: "RJ000007",
      original_workno: "RJ000001",
      tags: references[0].tags,
    },
  ]);
  assert.deepEqual(
    ranked.map(({ workno }) => workno),
    ["RJ000005", "RJ000002"],
  );
});

test("recommendation fetches retain healthy source results and page only past excluded works", async () => {
  const profile = profileFor(
    {
      favorites: [references[0]],
      clicks: [],
      recent: [],
      sources,
      known: references,
    },
    day,
  );
  const calls = [];
  const batch = await loadCandidates(
    profile,
    async ({ source }, page) => {
      calls.push([source, page]);
      if (source === "asmrone") throw new Error("offline");
      const work =
        page === 1
          ? references[0]
          : {
              workno: "RJ000009",
              source_url: "https://asmr18.fans/allages/rj000009/",
            };
      return {
        works: [
          {
            source_url: "https://asmr18.fans/allages/rj000001/",
            ...work,
            age_category: 1,
          },
        ],
        hasNext: true,
      };
    },
    (work) => visibleLibraryWork(work, "general"),
  );
  assert.equal(batch.incomplete, true);
  assert.deepEqual(calls, [
    ["asmrone", 1],
    ["asmr18", 1],
    ["asmr18", 2],
  ]);
  assert.equal(batch.works[1].live_category, "allages");
  assert.deepEqual(
    profile.rank(batch.works).map(({ workno }) => workno),
    ["RJ000009"],
  );
});

test("tag clicks expire independently and invalid activity is rejected", () => {
  const previous = [{ time: 0, name: "Wind" }];
  assert.deepEqual(addClicks(previous, ["Wind", "Wind"], day - 1), previous);
  assert.equal(addClicks(previous, ["Wind"], day).length, 2);
  assert.throws(() => checkActivity({ clicks: [{ time: -1 }], searches: [] }));
  assert.throws(() => checkActivity({ clicks: [], searches: [true] }));
});

test("favorite pages clamp after filtering and preserve ties with missing dates last", () => {
  const works = Array.from({ length: 32 }, (_, index) => ({
    workno: String(index),
    age_category: index ? 1 : 3,
    release_date: index === 1 ? "" : "2026-02-02",
  }));
  const last = favoritePage(works, "general", "desc", 4);
  assert.equal(last.page, 2);
  assert.equal(last.total, 31);
  assert.equal(last.works[0].workno, "1");
  const first = favoritePage(works, "general", "asc", 0);
  assert.equal(first.works[0].workno, "2");
  assert.equal(first.works.length, 30);
  assert.deepEqual(favoritePage([], "all", "", 2), {
    works: [],
    count: 1,
    total: 0,
    page: 1,
  });
  assert.equal(visibleLibraryWork({}, "general"), false);
  assert.equal(visibleLibraryWork({ age_category: 2 }, "r15"), true);
});

test("local favorites match across fields before sorting, age checks and pagination", () => {
  const works = [
    ...Array.from({ length: 38 }, () => ({ title: "Other", age_category: 1 })),
    {
      ...references[0],
      age_category: 1,
      vas: ["Voice"],
      circle_name: "Studio",
      series_name: "Album",
    },
    { ...references[0], age_category: 3, vas: ["Voice"] },
  ];
  for (const query of ["voice", "Studio", " Album ", "掏耳", "rj000001"]) {
    const result = favoritePage(works, "general", "", 1, query);
    assert.equal(result.works.length, 1);
    assert.equal(result.works[0].workno, "RJ000001");
  }
});
