import { useEffect, useRef, useState } from "react";
import { seesAllPros } from "../pros";
import { useMe } from "../useMe";

/**
 * A pro's rounds: every round they played, labelled and filterable, watched
 * from their own view where a POV clip was recorded, and replayed together on
 * the 2D map.
 *
 * PREVIEW. The page is moments-poc's -pov page, embedded as it stands from
 * data/_pov/<slug>.html, which is written by hand and exists only in local
 * dev: it is not yet part of the export, the catalogue, R2 or the Worker's
 * access checks, and its clips are served off the recording disk by the dev
 * server (POV_VIDEOS in vite.config.ts). docs/moments.md has the plan for the real
 * thing.
 *
 * The frame grows to the page inside it, so the site scrolls as one page.
 * That page sizes its map by the viewport, and inside a frame sized to its
 * content 100vh would be the frame's own height and grow it forever, so it
 * reads the real viewport from --vh, set here.
 */
export default function ProRounds({ slug, name }: { slug: string; name: string }) {
  const auth = useMe();
  // Built from every one of the pro's games, so it is the role's to see, as
  // those games are. In production the Worker would refuse the file too.
  if (auth.status === "in" && !seesAllPros(auth.me)) {
    return <p className="home-empty muted">{name}'s rounds are open to invited accounts.</p>;
  }
  return <RoundsFrame slug={slug} name={name} />;
}

function RoundsFrame({ slug, name }: { slug: string; name: string }) {
  const frame = useRef<HTMLIFrameElement>(null);
  const [state, setState] = useState<"loading" | "ok" | "none">("loading");

  useEffect(() => {
    setState("loading");
  }, [slug]);

  function onLoad() {
    const f = frame.current;
    const doc = f?.contentDocument;
    // The dev server answers a missing file with the app itself, so what
    // loaded is checked rather than the status.
    if (!f || !doc || !doc.getElementById("mapSw")) {
      setState("none");
      return;
    }
    setState("ok");
    const fit = () => {
      doc.documentElement.style.setProperty("--vh", `${window.innerHeight}px`);
      f.style.height = `${doc.documentElement.scrollHeight}px`;
    };
    fit();
    const ro = new ResizeObserver(fit);
    ro.observe(doc.body);
    window.addEventListener("resize", fit);
    f.contentWindow?.addEventListener("unload", () => {
      ro.disconnect();
      window.removeEventListener("resize", fit);
    });
  }

  return (
    <>
      {state === "loading" && <p className="home-empty muted">Loading…</p>}
      {state === "none" && <p className="home-empty muted">No rounds of {name}'s are recorded yet.</p>}
      <iframe
        ref={frame}
        key={slug}
        className="pro-rounds"
        title={`${name}'s rounds`}
        src={`data/_pov/${encodeURIComponent(slug)}.html?embed=1`}
        onLoad={onLoad}
        // never display:none while it loads: the page inside lays itself out
        // on load, and a hidden frame has no layout to measure
        hidden={state === "none"}
      />
    </>
  );
}
