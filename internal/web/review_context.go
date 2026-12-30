package web

import (
	"slices"

	"github.com/1942ILSX/Esperanto/core"
)

// Strict API v1 clients reject unknown fields. Work on copies so concurrent
// readers and receipt replays keep their version metadata and previews.
func omitReviewContext(result *core.Result) {
	for _, list := range []*[]core.Post{&result.Posts, &result.RecentDecisions, &result.Backlinks} {
		posts := slices.Clone(*list)
		for i := range posts {
			posts[i].Preview = ""
		}
		*list = posts
	}
}
