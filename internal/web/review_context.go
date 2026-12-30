package web

import (
	"slices"

	"github.com/1942ILSX/Esperanto/core"
)

func legacyItem(item core.Item) core.Item {
	item.ImplementationVersion = 0
	item.VerifiedImplementationVersion = 0
	item.VerificationKind = ""
	return item
}

// Strict API v1 clients reject unknown fields. Work on copies so concurrent
// readers and receipt replays keep their version metadata and previews.
func omitReviewContext(result *core.Result) {
	if result.Item != nil {
		item := legacyItem(*result.Item)
		result.Item = &item
	}
	for _, list := range []*[]core.Item{&result.Items, &result.NeedsYou, &result.Waiting} {
		items := slices.Clone(*list)
		for i, item := range items {
			items[i] = legacyItem(item)
		}
		*list = items
	}
	for _, list := range []*[]core.Post{&result.Posts, &result.RecentDecisions, &result.Backlinks} {
		posts := slices.Clone(*list)
		for i := range posts {
			posts[i].Preview = ""
		}
		*list = posts
	}
}
