/**
 * The pro catalogue, for a component: null until the index has loaded, and
 * empty if it could not be - the Pros tab then stays out of the way rather
 * than lead somewhere broken. The fetch is the index's, shared (payload.ts).
 */

import { useEffect, useState } from "react";
import { loadPros } from "./payload";
import type { Pro } from "./pros";

export function usePros(): Pro[] | null {
  const [pros, setPros] = useState<Pro[] | null>(null);
  useEffect(() => {
    let cancelled = false;
    loadPros()
      .then((list) => !cancelled && setPros(list))
      .catch(() => !cancelled && setPros([]));
    return () => { cancelled = true; };
  }, []);
  return pros;
}
