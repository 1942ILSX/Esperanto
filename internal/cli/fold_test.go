package cli

import (
	"strings"
	"testing"
)

func TestBriefFoldByTrack(t *testing.T) {
	env := newCLIEnv(t)
	env.env["ESPERANTO_PROJECT"] = "atlas"
	env.mustRunText("post", "--track", "quiet", "Awaiting review")
	env.mustRunText("post", "--track", "busy", "Old progress")
	env.mustRunText("post", "--track", "busy", "New progress")
	if scoped := env.mustRunText("brief", "--track", "quiet"); !strings.Contains(scoped, "quiet") || strings.Contains(scoped, "busy") {
		t.Errorf("leaked another track: %s", scoped)
	}
	folded := env.mustRunText("brief", "--fold-by-track")
	if !strings.Contains(folded, "Awaiting review") || !strings.Contains(folded, "New progress") ||
		strings.Contains(folded, "Old progress") || !strings.Contains(folded, "Current posts: 2") {
		t.Errorf("wrong fold: %s", folded)
	}
	page := env.mustRunJSON("brief", "--fold-by-track", "--compact", "--limit", "1", "--offset", "1", "--json")
	if page.Offset != 1 || page.Total != 2 || page.More || len(page.Posts) != 1 || page.Posts[0].ID != "P0001" || !page.Posts[0].Truncated {
		t.Errorf("wrong compact fold: %+v", page)
	}
	for _, args := range [][]string{{"brief", "--limit", "1"}, {"brief", "--fold-by-track", "--history"}} {
		if env.run(args...).code == 0 {
			t.Errorf("%v unexpectedly succeeded", args)
		}
	}
}
