// Keep the same weighting and limits as Otoha Mobile's WorkRecommendations.
const HALF_LIFE_MS = 14 * 24 * 60 * 60 * 1000;
const FAVORITE_WEIGHT = 3;
const TAG_LIMIT = 3;
const RESULT_LIMIT = 15;

function normalize(text) {
  const name = text
    .normalize("NFKC")
    .trim()
    .toLowerCase()
    .replace(/\s+/gu, " ");
  if (name === "掏耳") return "耳かき";
  if (name === "耳语" || name === "耳語") return "ささやき";
  return name;
}

function tagNames(work) {
  return (work.tags ?? []).map(({ name }) => name);
}

function groups(works, originals) {
  const grouped = new Map();
  for (const work of works) {
    const key = originals.get(work.workno) ?? work.workno;
    if (!grouped.has(key)) grouped.set(key, []);
    grouped.get(key).push(work);
  }
  return [...grouped.values()];
}

function documentFrequency(documents) {
  const counts = new Map();
  let total = 0;
  for (const tags of documents) {
    if (!tags.size) continue;
    total++;
    for (const tag of tags) counts.set(tag, (counts.get(tag) ?? 0) + 1);
  }
  return (tag) => 1 + Math.log((total + 1) / ((counts.get(tag) ?? 0) + 1));
}

// Ignore ambiguous translations shared by multiple original tags.
function tagResolver(tags) {
  const aliases = new Map();
  for (const { Name, Value } of tags) {
    const name = normalize(Name);
    const key = normalize(Value);
    if (aliases.has(name) && aliases.get(name) !== key) aliases.set(name, null);
    else aliases.set(name, key);
  }
  return (name) => aliases.get(normalize(name)) ?? normalize(name);
}

/** Build a browser-local profile and choose up to three tags per source. */
export function profileFor({ favorites, clicks, known, recent, sources }, now) {
  const originals = new Map();
  function index(works) {
    for (const work of works) {
      if (work.original_workno)
        originals.set(work.workno, work.original_workno);
    }
  }
  index([...known, ...recent, ...favorites]);
  const key = tagResolver(sources.asmrone);
  const labels = (copies) =>
    new Set(copies.flatMap(tagNames).map(key).filter(Boolean));
  const weights = new Map();
  const add = (tag, value) => weights.set(tag, (weights.get(tag) ?? 0) + value);
  for (const copies of groups(favorites, originals)) {
    for (const tag of labels(copies)) add(tag, FAVORITE_WEIGHT);
  }
  for (const click of clicks) {
    add(key(click.name), 0.5 ** (Math.max(0, now - click.time) / HALF_LIFE_MS));
  }
  const corpus = groups(known, originals).map(labels);
  const idf = documentFrequency(corpus);
  const tags = [...weights.keys()].sort(
    (a, b) => weights.get(b) * idf(b) - weights.get(a) * idf(a),
  );
  const queries = [];
  for (const [source, options] of Object.entries(sources)) {
    const available = new Map();
    for (const option of options) {
      const tag =
        source === "asmrone" ? normalize(option.Value) : key(option.Name);
      if (!available.has(tag)) available.set(tag, option.Value);
    }
    for (const tag of tags
      .filter((name) => available.has(name))
      .slice(0, TAG_LIMIT)) {
      queries.push({ source, tag: available.get(tag), name: tag });
    }
  }

  const excluded = new Set(
    [...favorites, ...recent].flatMap((work) =>
      [work.workno, originals.get(work.workno), work.original_workno].filter(
        Boolean,
      ),
    ),
  );
  function seen(work) {
    return (
      excluded.has(work.workno) ||
      excluded.has(work.original_workno) ||
      excluded.has(originals.get(work.workno))
    );
  }

  function rank(candidates) {
    index(candidates);
    const docs = [];
    for (const copies of groups(candidates, originals)) {
      if (copies.some(seen)) continue;
      const tags = labels(copies);
      const detailed = copies.find((work) => work.tags?.length);
      for (const work of copies) {
        if (work.archiveTag) tags.add(work.archiveTag);
      }
      docs.push({
        work: detailed ?? copies[0],
        tags,
        detailed: Boolean(detailed),
      });
    }
    const detailed = docs.filter((doc) => doc.detailed);
    const weight = corpus.some((tags) => tags.size)
      ? idf
      : documentFrequency(detailed.map((doc) => doc.tags));
    const norm = (tags) => Math.hypot(...[...tags].map(weight));
    const norms = detailed.map((doc) => norm(doc.tags)).sort((a, b) => a - b);
    const typical = norms[Math.floor(norms.length / 2)] ?? 0;
    const profileNorm = Math.hypot(
      ...[...weights].map(([tag, value]) => value * weight(tag)),
    );
    if (!profileNorm) return [];
    for (const doc of docs) {
      let dot = 0;
      for (const tag of doc.tags)
        dot += weight(tag) ** 2 * (weights.get(tag) ?? 0);
      const minimum = !doc.detailed && doc.tags.size === 1 ? typical : 0;
      doc.score =
        dot > 0 ? dot / (profileNorm * Math.max(minimum, norm(doc.tags))) : 0;
    }
    return docs
      .filter(({ score }) => score > 0)
      .sort((a, b) => b.score - a.score)
      .slice(0, RESULT_LIMIT)
      .map(({ work }) => work);
  }
  return { queries, rank, seen };
}

/** Only request a second page if the first had no unseen matches. */
export async function loadCandidates(profile, readPage, visible) {
  const batches = await Promise.allSettled(
    profile.queries.map(async (query) => {
      const first = await readPage(query, 1);
      const works = first.works.filter(visible);
      if (first.hasNext && works.every(profile.seen)) {
        const next = await readPage(query, 2);
        works.push(...next.works.filter(visible));
      }
      return works.map((work) => ({
        ...work,
        live_source: query.source,
        live_category:
          query.source === "asmr18"
            ? new URL(work.source_url).pathname.split("/")[1]
            : "",
        archiveTag: query.source === "asmr18" ? query.name : undefined,
      }));
    }),
  );
  return {
    works: batches.flatMap((batch) =>
      batch.status === "fulfilled" ? batch.value : [],
    ),
    incomplete: batches.some((batch) => batch.status === "rejected"),
  };
}
