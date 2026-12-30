package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"runtime"
	"strings"
	"text/tabwriter"
	"unicode/utf8"

	"github.com/1942ILSX/Esperanto/core"
)

type jsonErrorEnvelope struct {
	SchemaVersion int         `json:"schema_version"`
	Error         *core.Error `json:"error"`
}

func writeJSON(w io.Writer, v any) error {
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

func formatError(w io.Writer, ce *core.Error, jsonMode bool) error {
	if ce == nil {
		return nil
	}
	if jsonMode {
		return writeJSON(w, jsonErrorEnvelope{
			SchemaVersion: core.SchemaVersion,
			Error:         ce,
		})
	}

	var b strings.Builder
	fmt.Fprintf(&b, "error [%s]: %s\n", ce.Code, ce.Message)
	if ce.CurrentVersion > 0 {
		fmt.Fprintf(&b, "current_version: %d\n", ce.CurrentVersion)
	}
	if ce.CurrentPost != nil {
		p := ce.CurrentPost
		fmt.Fprintf(&b, "current_post: %s (v%d, current: %s, track: %s)", p.ID, p.Version, p.CurrentID, p.Track)
		if p.Title != "" {
			fmt.Fprintf(&b, " %s", p.Title)
		}
		b.WriteByte('\n')
	}
	if ce.CurrentItem != nil {
		it := ce.CurrentItem
		fmt.Fprintf(&b, "current_item: %s (v%d, status: %s", it.ID, it.Version, it.Status)
		if it.Claimant != "" {
			fmt.Fprintf(&b, ", claimant: %s", it.Claimant)
		}
		if it.Disposition != "" {
			fmt.Fprintf(&b, ", disposition: %s", it.Disposition)
		}
		b.WriteString(")\n")
	}
	if ce.RequestID != "" {
		fmt.Fprintf(&b, "request_id: %s\n", ce.RequestID)
	}
	_, err := io.WriteString(w, b.String())
	return err
}

func formatProjects(w io.Writer, res ProjectsResult, jsonMode bool) error {
	if jsonMode {
		return writeJSON(w, res)
	}

	var b strings.Builder
	b.WriteString("Local projects:\n")
	if len(res.Projects) == 0 {
		b.WriteString("  (none)\n")
	} else {
		for _, name := range res.Projects {
			fmt.Fprintf(&b, "  %s\n", name)
		}
	}

	b.WriteString("\nConfigured servers:\n")
	if len(res.Servers) == 0 {
		b.WriteString("  (none)\n")
	} else {
		tw := tabwriter.NewWriter(&b, 0, 2, 2, ' ', 0)
		fmt.Fprintln(tw, "  ALIAS\tURL")
		for _, srv := range res.Servers {
			fmt.Fprintf(tw, "  %s\t%s\n", srv.Name, srv.URL)
		}
		_ = tw.Flush()
	}

	_, err := io.WriteString(w, b.String())
	return err
}

func formatResult(w io.Writer, rctx renderContext, res core.Result, jsonMode bool) error {
	if err := checkResearchResult(rctx.req, res); err != nil {
		return err
	}
	if jsonMode {
		return writeJSON(w, res)
	}

	if rctx.req.Plugin == nil {
		if data := res.Extensions["research"]; data != nil {
			if _, err := io.WriteString(w, "Research Enhancement\n"); err != nil {
				return err
			}
			if err := formatExtension(w, "research", data); err != nil {
				return err
			}
		}
		for _, name := range res.PluginWarnings {
			fmt.Fprintf(w, "Plugin unavailable: %s\n", name)
		}
	}
	switch rctx.op {
	case core.OpPlugins, core.OpPluginSet:
		return formatPlugins(w, res)
	case core.OpPluginRead, core.OpPluginWrite:
		call := rctx.req.Plugin
		if call == nil {
			return invalidArgf("missing plugin action")
		}
		data := res.Extensions[call.Name]
		if len(data) == 0 || string(data) == "null" {
			_, err := fmt.Fprintf(w, "%s %s completed without a result.\n", call.Name, call.Action)
			return err
		}
		return formatExtension(w, call.Name, data)
	case core.OpPost, core.OpReply, core.OpRevise:
		return formatPostWrite(w, res)
	case core.OpShow:
		return formatShow(w, res)
	case core.OpHistory:
		return formatHistory(w, res)
	case core.OpThread:
		return formatThread(w, rctx.req, res)
	case core.OpBrief:
		if rctx.req.FoldByTrack {
			return formatFoldedBrief(w, res)
		}
		return formatBrief(w, res)
	case core.OpSearch:
		return formatSearch(w, res)
	case core.OpListPosts, core.OpListItems:
		return formatPage(w, rctx.req, res)
	case core.OpCatchup:
		return formatCatchup(w, rctx, res)
	case core.OpAsk, core.OpClaim, core.OpRespond, core.OpImplement, core.OpVerify, core.OpResolve, core.OpReopen:
		return formatItemWrite(w, res)
	case core.OpAck:
		return formatAck(w, res)
	case core.OpListTracks, core.OpSetTrack:
		return formatTracks(w, res)
	default:
		return writeJSON(w, res)
	}
}

func formatPostWrite(w io.Writer, res core.Result) error {
	if res.Post == nil {
		return nil
	}
	p := res.Post
	var b strings.Builder
	fmt.Fprintf(&b, "%s [%s] (%s) by %s v%d", p.ID, p.Track, p.Kind, p.Author, p.Version)
	if res.Replayed {
		b.WriteString(" [REPLAYED]")
	}
	b.WriteByte('\n')
	if p.Title != "" {
		fmt.Fprintf(&b, "Title: %s\n", p.Title)
	}
	if p.ParentID != "" {
		if p.Relation != "" && p.Relation != core.RelSupersedes {
			fmt.Fprintf(&b, "Parent: %s (%s)\n", p.ParentID, p.Relation)
		} else {
			fmt.Fprintf(&b, "Parent: %s\n", p.ParentID)
		}
	}
	if p.Supersedes != "" {
		fmt.Fprintf(&b, "Supersedes: %s\n", p.Supersedes)
	}
	if len(p.Refs) > 0 {
		fmt.Fprintf(&b, "Refs: %s\n", strings.Join(p.Refs, ", "))
	}
	if len(res.Relations) > 0 {
		parts := make([]string, 0, len(res.Relations))
		for _, r := range res.Relations {
			parts = append(parts, fmt.Sprintf("%s -> %s", r.Kind, r.ToID))
		}
		fmt.Fprintf(&b, "Relations: %s\n", strings.Join(parts, ", "))
	}
	_, err := io.WriteString(w, b.String())
	return err
}

func formatShow(w io.Writer, res core.Result) error {
	if res.Item != nil {
		if err := formatShowItem(w, *res.Item, res.Post); err != nil || len(res.Events) == 0 {
			return err
		}
		return formatHistory(w, res)
	}
	if res.Post == nil {
		return nil
	}
	p := res.Post
	var b strings.Builder

	fmt.Fprintf(&b, "%s [%s] (%s) by %s  %s  v%d\n", p.ID, p.Track, p.Kind, p.Author, p.CreatedAt, p.Version)
	if p.Title != "" {
		fmt.Fprintf(&b, "Title: %s\n", p.Title)
	}
	if banner := supersededBanner(*p); banner != "" {
		fmt.Fprintf(&b, "%s\n", banner)
	}
	if p.Supersedes != "" {
		fmt.Fprintf(&b, "Supersedes: %s\n", p.Supersedes)
	}
	if p.ParentID != "" {
		if p.Relation != "" && p.Relation != core.RelSupersedes {
			fmt.Fprintf(&b, "Parent: %s (%s)\n", p.ParentID, p.Relation)
		} else {
			fmt.Fprintf(&b, "Parent: %s\n", p.ParentID)
		}
	}
	if p.Summary != "" {
		fmt.Fprintf(&b, "Summary: %s\n", p.Summary)
	}
	if len(p.Refs) > 0 {
		fmt.Fprintf(&b, "Refs: %s\n", strings.Join(p.Refs, ", "))
	}

	b.WriteByte('\n')
	b.WriteString(p.Body)
	if !strings.HasSuffix(p.Body, "\n") {
		b.WriteByte('\n')
	}

	backlinkByID := make(map[string]core.Post, len(res.Backlinks))
	for _, bp := range res.Backlinks {
		backlinkByID[bp.ID] = bp
	}

	var outgoing, incoming []core.Relation
	for _, r := range res.Relations {
		if r.FromID == p.ID {
			outgoing = append(outgoing, r)
		} else if r.ToID == p.ID {
			incoming = append(incoming, r)
		}
	}

	if len(outgoing) > 0 || len(incoming) > 0 {
		b.WriteString("\nRelations:\n")
		for _, r := range outgoing {
			fmt.Fprintf(&b, "  %s -> %s\n", r.Kind, r.ToID)
		}
		for _, r := range incoming {
			if bp, ok := backlinkByID[r.FromID]; ok {
				fmt.Fprintf(&b, "  %s <- %s (by %s: %s)\n", r.Kind, r.FromID, bp.Author, singleLineExcerpt(firstNonEmptyStr(bp.RevisionPreview(), bp.Title, bp.Body), 72))
			} else {
				fmt.Fprintf(&b, "  %s <- %s\n", r.Kind, r.FromID)
			}
		}
	}

	if len(res.Items) > 0 {
		b.WriteString("\nItems:\n")
		for _, it := range res.Items {
			writeItemLine(&b, "  ", it, false)
		}
		if res.ItemTotal > len(res.Items) {
			fmt.Fprintf(&b, "  Showing %d of %d. List all with reviews --post %s\n", len(res.Items), res.ItemTotal, p.ID)
		}
	}

	_, err := io.WriteString(w, b.String())
	return err
}

func writeReviewContext(b *strings.Builder, it core.Item) {
	if it.ImplementationVersion > 0 {
		fmt.Fprintf(b, "Current implementation: v%d\n", it.ImplementationVersion)
	}
	if it.VerificationKind == core.VerificationOrdinary {
		b.WriteString("Ordinary verification")
		if it.VerifiedImplementationVersion > 0 {
			fmt.Fprintf(b, " of implementation v%d", it.VerifiedImplementationVersion)
		} else if it.ImplementationVersion > 0 {
			b.WriteString(" with no linked implementation")
		}
		b.WriteString(". Reviewer independence is unconfirmed.\n")
	}
}

func formatShowItem(w io.Writer, it core.Item, sourcePost *core.Post) error {
	var b strings.Builder

	fmt.Fprintf(&b, "%s (%s) [%s] %s %s", it.ID, it.Kind, it.Track, it.Status, formatVerificationBadge(it))
	if it.Implemented {
		b.WriteString(" [IMPLEMENTED]")
	}
	if it.Disposition != "" {
		fmt.Fprintf(&b, " [%s]", it.Disposition)
	}
	fmt.Fprintf(&b, " v%d\n", it.Version)

	fmt.Fprintf(&b, "Post: %s  Author: %s  Created: %s  Updated: %s\n", it.PostID, it.Author, it.CreatedAt, it.UpdatedAt)
	if it.Recipient != "" {
		fmt.Fprintf(&b, "To: %s\n", it.Recipient)
	}
	if it.Claimant != "" {
		fmt.Fprintf(&b, "Claimant: %s\n", it.Claimant)
	}
	if it.Anchor != "" {
		fmt.Fprintf(&b, "Anchor: %s\n", it.Anchor)
	}
	if it.Quote != "" {
		fmt.Fprintf(&b, "Quote: %s\n", it.Quote)
	}
	if len(it.ResponseIDs) > 0 {
		fmt.Fprintf(&b, "Responses: %s\n", strings.Join(it.ResponseIDs, ", "))
	} else if it.ResponseID != "" {
		fmt.Fprintf(&b, "Response: %s\n", it.ResponseID)
	}
	if it.Implemented {
		fmt.Fprintf(&b, "Implemented: by %s", it.ImplementedBy)
		if it.ImplementedEvidence != "" {
			fmt.Fprintf(&b, " via %s", it.ImplementedEvidence)
		}
		if it.ImplementedAt != "" {
			fmt.Fprintf(&b, " at %s", it.ImplementedAt)
		}
		b.WriteByte('\n')
	}
	if it.Verified || it.HasPriorVerification() {
		label := "Verified"
		if !it.Verified {
			label = "Previous verification (needs re-verify)"
		}
		fmt.Fprintf(&b, "%s: by %s", label, firstNonEmptyStr(it.VerifiedBy, "unknown"))
		if ref := primaryEvidenceRef(it); ref != "" {
			fmt.Fprintf(&b, " via %s", ref)
		}
		if it.VerifiedAt != "" {
			fmt.Fprintf(&b, " at %s", it.VerifiedAt)
		}
		if it.VerifiedNote != "" {
			fmt.Fprintf(&b, " — %s", it.VerifiedNote)
		}
		b.WriteByte('\n')
		if len(it.EvidenceIDs) > 1 {
			fmt.Fprintf(&b, "All evidence refs: %s\n", strings.Join(it.EvidenceIDs, ", "))
		}
	}
	writeReviewContext(&b, it)
	if it.Disposition != "" {
		fmt.Fprintf(&b, "Disposition: %s", it.Disposition)
		if it.ResolvedBy != "" {
			fmt.Fprintf(&b, " (by %s", it.ResolvedBy)
			if it.ResolvedAt != "" {
				fmt.Fprintf(&b, " at %s", it.ResolvedAt)
			}
			b.WriteByte(')')
		}
		b.WriteByte('\n')
	}
	if it.Note != "" {
		fmt.Fprintf(&b, "Note: %s\n", it.Note)
	}

	b.WriteByte('\n')
	b.WriteString(it.Body)
	if !strings.HasSuffix(it.Body, "\n") {
		b.WriteByte('\n')
	}

	if sourcePost != nil {
		b.WriteString("\nSource Post:\n")
		fmt.Fprintf(&b, "  %s [%s] (%s) by %s — %s\n", sourcePost.ID, sourcePost.Track, sourcePost.Kind, sourcePost.Author, firstNonEmptyStr(sourcePost.RevisionPreview(), sourcePost.Title))
		if banner := supersededBanner(*sourcePost); banner != "" {
			fmt.Fprintf(&b, "  %s\n", banner)
		}
	}

	_, err := io.WriteString(w, b.String())
	return err
}

func formatThread(w io.Writer, req core.Request, res core.Result) error {
	var b strings.Builder

	if res.Post != nil {
		p := res.Post
		fmt.Fprintf(&b, "Target: %s [%s] (%s) by %s  v%d\n", p.ID, p.Track, p.Kind, p.Author, p.Version)
		if p.Title != "" {
			fmt.Fprintf(&b, "Title: %s\n", p.Title)
		}
		if banner := supersededBanner(*p); banner != "" {
			fmt.Fprintf(&b, "%s\n", banner)
		}
		if len(p.Refs) > 0 {
			fmt.Fprintf(&b, "Refs: %s\n", strings.Join(p.Refs, ", "))
		}
		b.WriteByte('\n')
		b.WriteString(p.Body)
		if !strings.HasSuffix(p.Body, "\n") {
			b.WriteByte('\n')
		}
	}

	b.WriteString("\nRelated Posts:\n")
	if len(res.Posts) == 0 {
		b.WriteString("  (none)\n")
	} else {
		for _, p := range res.Posts {
			writePostSummaryLine(&b, "  ", p)
		}
	}

	if len(res.Relations) > 0 {
		b.WriteString("\nRelations:\n")
		for _, r := range res.Relations {
			fmt.Fprintf(&b, "  %s --%s--> %s\n", r.FromID, r.Kind, r.ToID)
		}
	}

	if len(res.Items) > 0 {
		b.WriteString("\nItems:\n")
		for _, it := range res.Items {
			writeItemLine(&b, "  ", it, true)
		}
		if len(res.Events) > 0 {
			b.WriteString("\nReview history preview:\n")
			writeHistoryEvents(&b, res.Events)
		}
		b.WriteString("  Use history ITEM_ID to read all actions, notes and evidence.\n")
	}

	if res.ItemTotal > len(res.Items) {
		fmt.Fprintf(&b, "  Showing %d of %d. Use reviews --post POST_ID for each related post.\n", len(res.Items), res.ItemTotal)
	}
	if res.More || res.Omitted > 0 {
		fmt.Fprintf(&b, "\nNotice: showing %d of %d related post(s) (%d omitted).\n", len(res.Posts), res.Total, res.Omitted)
		if req.Depth <= 1 {
			fmt.Fprintf(&b, "Next page with the same filters and --offset %d\n", req.Offset+len(res.Posts))
		} else {
			b.WriteString("Increase --limit to explore more of this graph.\n")
		}
	}

	_, err := io.WriteString(w, b.String())
	return err
}

func writeQueue(b *strings.Builder, label, filter string, items []core.Item, total int) {
	fmt.Fprintf(b, "\n%s:\n", label)
	if len(items) == 0 && total == 0 {
		b.WriteString("  (none)\n")
	}
	for _, item := range items {
		writeItemLine(b, "  ", item, true)
	}
	if total > len(items) {
		fmt.Fprintf(b, "  Showing %d of %d. Continue with reviews --filter %s --offset %d using the same actor and track.\n", len(items), total, filter, len(items))
	}
}

func formatBrief(w io.Writer, res core.Result) error {
	var b strings.Builder
	fmt.Fprintf(&b, "Project: %s (latest: #%d, pending items: %d)\n", res.Project.Name, res.Latest, res.Pending)

	b.WriteString("\nTracks:\n")
	if len(res.Tracks) == 0 {
		b.WriteString("  (none)\n")
	} else {
		writeTracksTable(&b, "  ", res.Tracks)
	}

	b.WriteString("\nRecent Decisions and Proposals:\n")
	if len(res.RecentDecisions) == 0 {
		b.WriteString("  (none)\n")
	} else {
		for _, p := range res.RecentDecisions {
			writePostSummaryLine(&b, "  ", p)
		}
	}

	writeQueue(&b, "Needs You", "needs-you", res.NeedsYou, res.NeedsYouTotal)
	writeQueue(&b, "Waiting", "waiting", res.Waiting, res.WaitingTotal)

	b.WriteString("\nRecent Posts:\n")
	if len(res.Posts) == 0 {
		b.WriteString("  (none)\n")
	} else {
		for _, p := range res.Posts {
			writePostSummaryLine(&b, "  ", p)
		}
		if res.More {
			fmt.Fprintf(&b, "  ... (%d total posts; use search or thread to explore)\n", res.Total)
		}
	}

	_, err := io.WriteString(w, b.String())
	return err
}

func formatFoldedBrief(w io.Writer, res core.Result) error {
	var b strings.Builder
	fmt.Fprintf(&b, "Project: %s · Fold by track · Tracks: %d\n", res.Project.Name, res.Total)
	for i, tr := range res.Tracks {
		fmt.Fprintf(&b, "\n%s · Current posts: %d · Open reviews: %d\n", tr.Name, tr.Count, tr.OpenItems)
		if i < len(res.Posts) {
			writePostSummaryLine(&b, "  ", res.Posts[i])
		}
	}
	if res.More {
		fmt.Fprintf(&b, "\nNext page with the same filters and --offset %d\n", res.Offset+len(res.Tracks))
	}
	if len(res.Tracks) > 0 {
		b.WriteString("\nUse posts --track NAME to expand a track.\n")
	}
	_, err := io.WriteString(w, b.String())
	return err
}

func formatPage(w io.Writer, req core.Request, res core.Result) error {
	var b strings.Builder
	label := "Posts"
	if req.Op == core.OpListItems {
		label = "Reviews"
	}
	count := len(res.Posts) + len(res.Items)
	fmt.Fprintf(&b, "%s · %s · ", res.Project.Name, label)
	if count == 0 {
		fmt.Fprintf(&b, "0 of %d\n", res.Total)
	} else {
		fmt.Fprintf(&b, "%d–%d of %d\n", req.Offset+1, req.Offset+count, res.Total)
	}
	for _, p := range res.Posts {
		writePostSummaryLine(&b, "", p)
	}
	for _, it := range res.Items {
		writeItemLine(&b, "", it, true)
	}
	if res.More && count > 0 {
		fmt.Fprintf(&b, "\nNext page with the same filters and --offset %d\n", req.Offset+count)
	}
	_, err := io.WriteString(w, b.String())
	return err
}

func formatSearch(w io.Writer, res core.Result) error {
	var b strings.Builder
	if res.Total == 0 {
		b.WriteString("Search: 0 matches\n")
		_, err := io.WriteString(w, b.String())
		return err
	}

	fmt.Fprintf(&b, "Search: %d match(es) (showing %d)\n", res.Total, len(res.Posts))
	for _, p := range res.Posts {
		fmt.Fprintf(&b, "\n%s [%s] (%s) by %s — %s", p.ID, p.Track, p.Kind, p.Author, p.Title)
		if p.SupersededBy != "" {
			fmt.Fprintf(&b, " [superseded by %s, current: %s]", p.SupersededBy, p.CurrentID)
		}
		b.WriteByte('\n')
		excerpt := firstNonEmptyStr(p.Summary, p.Preview, singleLineExcerpt(p.Body, 120))
		if excerpt != "" {
			fmt.Fprintf(&b, "  %s\n", excerpt)
		}
	}
	if res.More {
		b.WriteString("\nMore matches available; pass --offset / --limit to paginate.\n")
	}

	_, err := io.WriteString(w, b.String())
	return err
}

func formatCatchup(w io.Writer, rctx renderContext, res core.Result) error {
	var b strings.Builder
	fmt.Fprintf(&b, "Project: %s (acked: #%d, latest: #%d, pending items: %d)\n", res.Project.Name, res.AckedSeq, res.Latest, res.Pending)

	if len(res.RecentDecisions) > 0 {
		b.WriteString("\nRecent Decisions and Proposals:\n")
		for _, p := range res.RecentDecisions {
			writePostSummaryLine(&b, "  ", p)
		}
	}

	writeQueue(&b, "Needs You", "needs-you", res.NeedsYou, res.NeedsYouTotal)
	writeQueue(&b, "Waiting", "waiting", res.Waiting, res.WaitingTotal)

	b.WriteString("\nEvents:\n")
	if len(res.Events) == 0 {
		b.WriteString("  (none)\n")
	} else {
		for _, ev := range res.Events {
			fmt.Fprintf(&b, "  #%d %-9s by %s on %s", ev.Seq, ev.Op, ev.Actor, ev.Target)
			writeChange(&b, ev)
		}
	}

	if len(res.Posts) > 0 {
		b.WriteString("\nReferenced Posts:\n")
		for _, p := range res.Posts {
			writePostSummaryLine(&b, "  ", p)
		}
	}

	if res.Truncated {
		fmt.Fprintf(&b, "\nWarning: catchup output truncated (%d item(s) omitted due to --max-bytes); fetch details with show/thread or raise --max-bytes.\n", res.Omitted)
	} else if res.More {
		b.WriteString("\nNotice: more events available; ack this cursor and run catchup again.\n")
	}

	if res.Cursor != "" {
		fmt.Fprintf(&b, "\nCursor: %s\n", res.Cursor)
		hint := buildAckHint(rctx, res.Cursor)
		label := "Ack"
		if runtime.GOOS == "windows" && strings.Contains(hint, "'") {
			label = "Ack (PowerShell)"
		}
		fmt.Fprintf(&b, "%s: %s\n", label, hint)
	}

	_, err := io.WriteString(w, b.String())
	return err
}

func buildAckHint(rctx renderContext, cursor string) string {
	return buildAckHintForOS(rctx, cursor, runtime.GOOS)
}

func buildAckHintForOS(rctx renderContext, cursor, goos string) string {
	if goos == "windows" {
		for _, v := range []string{rctx.projectRef, rctx.req.Actor, rctx.req.Consumer, rctx.req.Track, cursor} {
			if strings.ContainsAny(v, "\r\n") {
				return "(omitted: argument contains newline; pass values programmatically)"
			}
		}
	}
	quote := func(s string) string {
		if goos == "windows" {
			return psSingleQuote(s)
		}
		return shellQuoteForOS(s, goos)
	}
	var parts []string
	parts = append(parts, "esperanto")
	if rctx.projectRef != "" {
		parts = append(parts, "--project", quote(rctx.projectRef))
	}
	parts = append(parts, "ack")
	if rctx.req.Actor != "" {
		parts = append(parts, "--as", quote(rctx.req.Actor))
	}
	if rctx.req.Consumer != "" {
		parts = append(parts, "--consumer", quote(rctx.req.Consumer))
	}
	if rctx.req.Track != "" {
		parts = append(parts, "--track", quote(rctx.req.Track))
	}
	parts = append(parts, "--cursor", quote(cursor))
	return strings.Join(parts, " ")
}

func formatItemWrite(w io.Writer, res core.Result) error {
	if res.Item == nil {
		return nil
	}
	it := *res.Item
	var b strings.Builder

	fmt.Fprintf(&b, "%s on %s [%s] %s %s", it.ID, it.PostID, it.Track, it.Status, formatVerificationBadge(it))
	if it.Implemented {
		b.WriteString(" [IMPLEMENTED]")
	}
	if it.Disposition != "" {
		fmt.Fprintf(&b, " [%s]", it.Disposition)
	}
	fmt.Fprintf(&b, " v%d", it.Version)
	if res.Replayed {
		b.WriteString(" [REPLAYED]")
	}
	b.WriteByte('\n')

	if it.Recipient != "" {
		fmt.Fprintf(&b, "To: %s\n", it.Recipient)
	}
	if it.Claimant != "" {
		fmt.Fprintf(&b, "Claimant: %s\n", it.Claimant)
	}
	if it.ResponseID != "" {
		fmt.Fprintf(&b, "Response: %s\n", it.ResponseID)
	}
	if it.Implemented {
		fmt.Fprintf(&b, "Implemented: by %s", it.ImplementedBy)
		if it.ImplementedEvidence != "" {
			fmt.Fprintf(&b, " via %s", it.ImplementedEvidence)
		}
		b.WriteByte('\n')
	}
	if it.Verified {
		fmt.Fprintf(&b, "Verified: by %s", it.VerifiedBy)
		if evRef := primaryEvidenceRef(it); evRef != "" {
			fmt.Fprintf(&b, " via %s", evRef)
		}
		if it.VerifiedNote != "" {
			fmt.Fprintf(&b, " — %s", it.VerifiedNote)
		}
		b.WriteByte('\n')
	} else if it.HasPriorVerification() {
		fmt.Fprintf(&b, "Previous verification (needs re-verify): by %s", firstNonEmptyStr(it.VerifiedBy, "unknown"))
		if evRef := primaryEvidenceRef(it); evRef != "" {
			fmt.Fprintf(&b, " via %s", evRef)
		}
		if it.VerifiedNote != "" {
			fmt.Fprintf(&b, " — %s", it.VerifiedNote)
		}
		b.WriteByte('\n')
	}
	writeReviewContext(&b, it)
	if it.Disposition != "" {
		fmt.Fprintf(&b, "Disposition: %s\n", it.Disposition)
	}
	if it.Note != "" {
		fmt.Fprintf(&b, "Note: %s\n", it.Note)
	}

	_, err := io.WriteString(w, b.String())
	return err
}

func formatAck(w io.Writer, res core.Result) error {
	var b strings.Builder
	fmt.Fprintf(&b, "Acked seq #%d (generation: %s, latest: #%d)", res.AckedSeq, res.Generation, res.Latest)
	if res.Replayed {
		b.WriteString(" [REPLAYED]")
	}
	b.WriteByte('\n')
	_, err := io.WriteString(w, b.String())
	return err
}

func formatTracks(w io.Writer, res core.Result) error {
	var b strings.Builder
	if res.Replayed {
		b.WriteString("[REPLAYED]\n")
	}
	if len(res.Tracks) == 0 {
		b.WriteString("No tracks found.\n")
		_, err := io.WriteString(w, b.String())
		return err
	}
	writeTracksTable(&b, "", res.Tracks)
	_, err := io.WriteString(w, b.String())
	return err
}

func writeTracksTable(b *strings.Builder, indent string, tracks []core.Track) {
	tw := tabwriter.NewWriter(b, 0, 2, 2, ' ', 0)
	fmt.Fprintf(tw, "%sTRACK\tSTATE\tPOSTS\tOPEN\tHEADLINE\tNEXT\n", indent)
	for _, t := range tracks {
		state := t.State
		if state == "" {
			state = "-"
		}
		headline := t.Headline
		if headline == "" {
			headline = "-"
		}
		next := t.NextStep
		if next == "" {
			next = "-"
		}
		fmt.Fprintf(tw, "%s%s\t%s\t%d\t%d\t%s\t%s\n", indent, t.Name, state, t.Count, t.OpenItems, headline, next)
	}
	_ = tw.Flush()
}

func writePostSummaryLine(b *strings.Builder, indent string, p core.Post) {
	fmt.Fprintf(b, "%s%s [%s] (%s) by %s", indent, p.ID, p.Track, p.Kind, p.Author)
	preview := p.RevisionPreview()
	if preview == "" && p.Truncated && p.Supersedes != "" && (p.Kind == core.KindDecision || p.Kind == core.KindProposal) {
		// An older host may omit both the body and the preview.
		preview = "Open the revised post"
	}
	if p.Supersedes != "" {
		fmt.Fprintf(b, " [v%d supersedes %s]", p.Version, p.Supersedes)
	}
	fmt.Fprintf(b, " — %s", firstNonEmptyStr(preview, p.Title))
	if p.SupersededBy != "" {
		fmt.Fprintf(b, " [superseded by %s, current: %s]", p.SupersededBy, p.CurrentID)
	}
	b.WriteByte('\n')
	if preview != "" {
		if p.Title != "" && !strings.HasPrefix(preview, p.Title) {
			fmt.Fprintf(b, "%s  Title: %s\n", indent, p.Title)
		}
		fmt.Fprintf(b, "%s  Read full post: show %s\n", indent, p.ID)
	} else if p.Summary != "" {
		fmt.Fprintf(b, "%s  %s\n", indent, p.Summary)
	}
}

func writeItemLine(b *strings.Builder, indent string, it core.Item, includePost bool) {
	fmt.Fprintf(b, "%s%s", indent, it.ID)
	if includePost && it.PostID != "" {
		fmt.Fprintf(b, " on %s", it.PostID)
	}
	fmt.Fprintf(b, " (%s) %s %s", it.Kind, it.Status, formatVerificationBadge(it))
	if it.Implemented {
		b.WriteString(" [IMPLEMENTED]")
	}
	if it.Disposition != "" {
		fmt.Fprintf(b, " [%s]", it.Disposition)
	}
	if it.Recipient != "" {
		fmt.Fprintf(b, " to:%s", it.Recipient)
	}
	if it.Claimant != "" {
		fmt.Fprintf(b, " claimant:%s", it.Claimant)
	}
	fmt.Fprintf(b, " v%d — %s\n", it.Version, singleLineExcerpt(it.Body, 96))
}

func primaryEvidenceRef(it core.Item) string {
	if it.EvidenceID != "" {
		return it.EvidenceID
	}
	if len(it.EvidenceIDs) > 0 {
		return it.EvidenceIDs[len(it.EvidenceIDs)-1]
	}
	return ""
}

func formatVerificationBadge(it core.Item) string {
	evRef := primaryEvidenceRef(it)
	if !it.Verified {
		if it.HasPriorVerification() {
			by := it.VerifiedBy
			if by == "" {
				by = "unknown"
			}
			if evRef != "" {
				return fmt.Sprintf("[NEEDS RE-VERIFY; prev by %s via %s]", by, evRef)
			}
			return fmt.Sprintf("[NEEDS RE-VERIFY; prev by %s]", by)
		}
		return "[unverified]"
	}
	by := it.VerifiedBy
	if by == "" {
		by = "unknown"
	}
	if evRef != "" {
		return fmt.Sprintf("[VERIFIED by %s via %s]", by, evRef)
	}
	return fmt.Sprintf("[VERIFIED by %s]", by)
}

func supersededBanner(p core.Post) string {
	if p.SupersededBy != "" {
		cur := p.CurrentID
		if cur == "" {
			cur = p.SupersededBy
		}
		return fmt.Sprintf("Superseded by %s (current: %s)", p.SupersededBy, cur)
	}
	if p.CurrentID != "" && p.CurrentID != p.ID {
		return fmt.Sprintf("Superseded (current: %s)", p.CurrentID)
	}
	return ""
}

func singleLineExcerpt(s string, maxRunes int) string {
	fields := strings.Fields(s)
	joined := strings.Join(fields, " ")
	if maxRunes <= 0 || utf8.RuneCountInString(joined) <= maxRunes {
		return joined
	}
	r := []rune(joined)
	if maxRunes <= 3 {
		return string(r[:maxRunes])
	}
	return string(r[:maxRunes-3]) + "..."
}

func firstNonEmptyStr(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

func isSafeShellToken(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		isAlphaNum := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')
		if !isAlphaNum && c != '.' && c != '_' && c != '-' && c != '/' && c != ':' && c != '=' {
			return false
		}
	}
	return true
}

var psSingleQuoteReplacer = strings.NewReplacer(
	"'", "''",
	"\u2018", "\u2018\u2018",
	"\u2019", "\u2019\u2019",
	"\u201a", "\u201a\u201a",
	"\u201b", "\u201b\u201b",
)

// psSingleQuote quotes s for PowerShell single-quoted strings so '$', '`',
// '%', and '"' are treated literally. ASCII "'" and PowerShell Unicode
// single-quote delimiters (U+2018, U+2019, U+201A, U+201B) are doubled.
// Callers must reject '\r' and '\n' before displaying a single-line hint.
func psSingleQuote(s string) string {
	if s == "" {
		return "''"
	}
	if isSafeShellToken(s) {
		return s
	}
	return "'" + psSingleQuoteReplacer.Replace(s) + "'"
}

func shellQuoteForOS(s, goos string) string {
	if s == "" {
		if goos == "windows" {
			return `""`
		}
		return "''"
	}
	if isSafeShellToken(s) {
		return s
	}
	if goos == "windows" {
		// Implements CommandLineToArgvW / Go CRT quoting rules: double-quoted
		// with backslashes doubled before '"' and before the closing '"'.
		// This is not safe for PowerShell double-quoted strings (where '\"'
		// terminates the string and '$'/backtick are evaluated; PowerShell
		// requires psSingleQuote) or cmd.exe (which performs '%' expansion
		// and truncates on newlines).
		var b strings.Builder
		b.Grow(len(s) + 2)
		b.WriteByte('"')
		slashes := 0
		for i := 0; i < len(s); i++ {
			c := s[i]
			switch c {
			case '\\':
				slashes++
			case '"':
				for j := 0; j < slashes*2+1; j++ {
					b.WriteByte('\\')
				}
				slashes = 0
				b.WriteByte('"')
			default:
				for j := 0; j < slashes; j++ {
					b.WriteByte('\\')
				}
				slashes = 0
				b.WriteByte(c)
			}
		}
		for j := 0; j < slashes*2; j++ {
			b.WriteByte('\\')
		}
		b.WriteByte('"')
		return b.String()
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
