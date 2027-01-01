package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/jeremyjang22/cs2-demo-analyzer/packages/analytics"
	"github.com/jeremyjang22/cs2-demo-analyzer/packages/catalog"
	"github.com/jeremyjang22/cs2-demo-analyzer/packages/povclips"
	"github.com/jeremyjang22/cs2-demo-analyzer/packages/store"
)

type clipOptions struct {
	list, videos, ffmpeg, cache string
	dryRun                      bool
}

// clips publishes the POV clips of a clip list that have been recorded: every
// game they are of must be in the catalogue already (a clip is served only as
// part of its game, and a game that is not listed is served to nobody). For
// each game, the videos go up first and its clips.json last, so the list never
// names a clip that is not there yet.
func clips(ctx context.Context, p *catalog.Publisher, o clipOptions) error {
	if o.list == "" || o.videos == "" {
		return errors.New("clips needs -list (the clip list) and -videos (CS Demo Manager's output folder)")
	}
	all, err := povclips.ReadClipList(o.list)
	if err != nil {
		return err
	}
	byDemo := map[string][]analytics.Clip{}
	var demos []string
	for _, c := range all {
		if !povclips.IsRound(c) {
			continue
		}
		if _, ok := byDemo[c.Demo]; !ok {
			demos = append(demos, c.Demo)
		}
		byDemo[c.Demo] = append(byDemo[c.Demo], c)
	}
	if len(demos) == 0 {
		return fmt.Errorf("%s lists no round clips (kind %v)", o.list, povclips.Kinds)
	}

	// Everything is checked before anything is encoded or uploaded.
	type job struct {
		demo  string
		found []povclips.Recording
	}
	var jobs []job
	for _, demo := range demos {
		row, err := catalog.Load(ctx, p.DB, demo)
		if err != nil {
			return err
		}
		if row == nil {
			return fmt.Errorf("%s is not in the catalogue: publish the game first (demo-catalog put), then its clips; nothing was published", demo)
		}
		found, missing, err := povclips.Find(o.videos, byDemo[demo])
		if err != nil {
			return err
		}
		fmt.Printf("%s [%s]: %d of %d clips recorded\n", demo, row.Demo.Audience(), len(found), len(byDemo[demo]))
		for _, c := range missing {
			fmt.Printf("  round %d of %s: no recording in %s\n", c.Round, c.PlayerName, filepath.Join(o.videos, demo))
		}
		jobs = append(jobs, job{demo, found})
	}
	if o.dryRun {
		fmt.Println("dry run: nothing encoded or published")
		return nil
	}

	fmt.Printf("publishing to r2://%s\n", p.Store.Bucket())
	for _, j := range jobs {
		if len(j.found) == 0 {
			continue
		}
		var add []povclips.Clip
		var total int64
		for _, r := range j.found {
			c := r.Clip
			file := povclips.File(c.SteamID, c.Round)
			out := filepath.Join(o.cache, j.demo, filepath.FromSlash(file))
			skipped, err := povclips.Encode(o.ffmpeg, r.Path, out)
			if err != nil {
				return err
			}
			st, err := os.Stat(out)
			if err != nil {
				return err
			}
			if err := p.Store.PutFile(ctx, povclips.Key(j.demo, file), out, "video/mp4"); err != nil {
				return err
			}
			note := "encoded"
			if skipped {
				note = "already encoded"
			}
			fmt.Printf("  round %2d  %s  %5.1f MB  (%s)\n", c.Round, file, float64(st.Size())/(1<<20), note)
			total += st.Size()
			add = append(add, povclips.Clip{
				SteamID: c.SteamID, Round: c.Round, File: file,
				StartTick: c.StartTick, EndTick: c.EndTick, Bytes: st.Size(),
			})
		}
		list := povclips.List{Demo: j.demo, TickRate: j.found[0].Clip.TickRate}
		raw, err := p.Store.Get(ctx, povclips.ListKey(j.demo))
		switch {
		case err == nil:
			if err := json.Unmarshal(raw, &list); err != nil {
				return fmt.Errorf("the published %s does not parse, so it was left alone: %w", povclips.ListKey(j.demo), err)
			}
		case !errors.Is(err, store.ErrNotFound):
			return err
		}
		list = povclips.Merge(list, add)
		b, err := json.Marshal(list)
		if err != nil {
			return err
		}
		if err := p.Store.Put(ctx, povclips.ListKey(j.demo), b, "application/json"); err != nil {
			return err
		}
		fmt.Printf("  %d clips, %.0f MB; %s lists %d\n", len(add), float64(total)/(1<<20), povclips.ListKey(j.demo), len(list.Clips))
	}
	return nil
}
