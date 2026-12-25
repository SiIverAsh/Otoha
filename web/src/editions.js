const branchLimit = 8;
const editionPattern = /^RJ(?:\d{6}|\d{8})$/i;

function number(value) {
  return typeof value === "string" && editionPattern.test(value)
    ? value.toUpperCase()
    : "";
}

function languageRecord(metadata) {
  const info = JSON.parse(metadata.translation_info_json || "null");
  const entries = Object.values(
    JSON.parse(metadata.language_editions_json || "[]") ?? {},
  );
  return {
    original: number(info?.original_workno),
    lang: info?.lang,
    children:
      info?.is_parent && Array.isArray(info.child_worknos)
        ? info.child_worknos.map(number).filter(Boolean)
        : null,
    declared: entries
      .filter(
        (item) =>
          number(item?.workno) &&
          (!item.edition_type ||
            String(item.edition_type).toLowerCase() === "language"),
      )
      .sort(
        (a, b) => (a.display_order ?? Infinity) - (b.display_order ?? Infinity),
      ),
  };
}

/**
 * Resolve the root and translated child editions in the same ASMR18
 * category. Confirm each sibling against its published credits only.
 */
export async function discoverEditions(workno, read) {
  let failures = 0;
  async function lookup(id, source) {
    try {
      const result = await read(id, source);
      if (result.workno !== id) throw new Error("音源返回了其他版本的资料");
      return result;
    } catch (error) {
      if (error.name === "AbortError" || error.name === "TimeoutError")
        throw error;
      if (error.status !== 404) failures++;
      return null;
    }
  }
  const record = await lookup(workno, "asmrone");
  if (!record) return { editions: [], failures };
  const current = languageRecord(record);
  let declared = current.declared;
  const original = current.original;
  const candidates = new Map();
  if (original && original !== workno) {
    candidates.set(original, "日本語");
    if (!declared.length) {
      const root = await lookup(original, "asmrone");
      if (root) declared = languageRecord(root).declared;
    }
  }
  for (const edition of declared.slice(0, branchLimit)) {
    const id = number(edition.workno);
    if (id === workno || candidates.has(id)) continue;
    const metadata = await lookup(id, "asmrone");
    const branch = metadata ? languageRecord(metadata) : null;
    const label = edition.label || branch?.lang || edition.lang;
    for (const sibling of branch?.children ?? [id]) {
      if (sibling !== workno && !candidates.has(sibling))
        candidates.set(sibling, label);
      if (candidates.size >= branchLimit) break;
    }
    if (candidates.size >= branchLimit) break;
  }
  const editions = [];
  for (const [id, label] of candidates) {
    const credits = await lookup(id, "asmr18");
    if (credits) editions.push({ workno: id, label: label || credits.title });
  }
  return { editions, failures };
}
