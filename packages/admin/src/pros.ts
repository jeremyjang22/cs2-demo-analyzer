/**
 * The Pros tab's rules, as pure functions: what a slug made from a name looks
 * like, which Steam accounts a pasted list holds, and what is wrong with an
 * entry before it is sent. The API checks the same (catalog.Pro.Problems);
 * these say it while typing.
 */

/** A pro as the form holds them: accounts as typed, one per line or comma. */
export interface ProDraft {
  slug: string;
  name: string;
  team: string;
  accounts: string;
}

export const NEW_PRO: ProDraft = { slug: "", name: "", team: "", accounts: "" };

const SLUG = /^[a-z0-9][a-z0-9-]{0,31}$/;

/**
 * The slug a name suggests: what goes in the pro page's address. "m0NESY"
 * is m0nesy, "Aleksib" aleksib, "huNter-" hunter; accents dropped, anything
 * else a dash.
 */
export function slugFrom(name: string): string {
  return name
    .normalize("NFD").replace(/[\u0300-\u036f]/g, "")
    .toLowerCase()
    .replace(/[^a-z0-9]+/g, "-")
    .replace(/^-+|-+$/g, "")
    .slice(0, 32)
    .replace(/-+$/, "");
}

/**
 * The 64-bit Steam ids in what was typed or pasted - bare, or inside a
 * steamcommunity.com/profiles/ link - each once, in order. Anything else is
 * returned as not understood: a custom profile link (/id/name) names no
 * account until Steam is asked, so it is refused rather than guessed.
 */
export function parseAccounts(text: string): { ids: string[]; unread: string[] } {
  const ids: string[] = [];
  const unread: string[] = [];
  for (const token of text.split(/[\s,;]+/).filter(Boolean)) {
    const id = /(?:^|\/profiles\/)(7656119\d{10})(?:\/?$)/.exec(token)?.[1];
    if (id) {
      if (!ids.includes(id)) ids.push(id);
    } else {
      unread.push(token);
    }
  }
  return { ids, unread };
}

/** The first thing wrong with a draft, for the form to say; null when it can be sent. */
export function draftProblem(d: ProDraft): string | null {
  if (!d.name.trim()) return "Give the pro a name.";
  if (!SLUG.test(d.slug)) return "The slug goes in the page's address: lowercase letters, digits and dashes, up to 32.";
  const { ids, unread } = parseAccounts(d.accounts);
  if (unread.length) {
    return `${unread[0]} is not a Steam account's 64-bit id. Use the 17-digit id (7656119…), or the profile link with /profiles/ in it, not a custom /id/ link.`;
  }
  if (ids.length === 0) return "Give at least one Steam account: it is how their games are found.";
  return null;
}

/** The pro's page on the public site, or null when the site is not known. */
export function proPageHref(site: string, slug: string): string | null {
  return site ? `${site}/?${new URLSearchParams({ view: "pro", pro: slug })}` : null;
}
