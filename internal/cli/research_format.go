package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"runtime"
	"slices"
	"sort"
	"strings"

	"github.com/1942ILSX/Esperanto/core"
)

// The CLI can connect to a host with plugins that the executable didn't
// bundle. Keep a generic renderer for unknown actions and additional fields.
func formatExtension(w io.Writer, name string, data json.RawMessage) error {
	if name != "research" {
		return writeJSON(w, data)
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber() // Preserve selection tokens exactly, even above 2^53.
	var value any
	if err := dec.Decode(&value); err != nil {
		return err
	}
	var b strings.Builder
	renderResearch(&b, value, "")
	_, err := io.WriteString(w, b.String())
	return err
}

// A generic plugin can return success without data. Research commands and
// attachments always return records. Older or custom executors must not make
// a client think it saved a citation by returning only the post.
func checkResearchResult(req core.Request, res core.Result) error {
	if req.Plugin == nil || req.Plugin.Name != "research" || req.Op == core.OpPluginSet {
		return nil
	}
	data := bytes.TrimSpace(res.Extensions["research"])
	if len(data) == 0 || bytes.Equal(data, []byte("null")) {
		return &core.Error{
			Code:      core.ErrUnavailable,
			RequestID: firstNonEmptyStr(res.RequestID, req.RequestID),
			Message:   "missing research result for " + req.Plugin.Action + ", check the project host and inspect any write before retrying",
		}
	}
	return nil
}

func renderResearch(b *strings.Builder, v any, indent string) {
	switch item := v.(type) {
	case map[string]any:
		switch {
		case item["entries"] != nil:
			renderResearchPage(b, item, indent)
		case item["release"] != nil && item["research"] != nil:
			renderResearch(b, item["release"], indent)
			renderResearch(b, item["research"], indent)
		case item["scope"] != nil && item["source"] != nil:
			renderSelection(b, item, indent)
		case item["card"] != nil && item["backlinks"] != nil:
			if card, ok := item["card"].(map[string]any); ok {
				card["current_version"] = item["current_version"]
				renderResearch(b, card, indent)
			}
			fmt.Fprintf(b, "%sCited by\n", indent)
			renderResearch(b, item["backlinks"], indent+"  ")
		default:
			renderResearchRecord(b, item, indent)
		}
	case []any:
		for _, child := range item {
			renderResearch(b, child, indent)
		}
	default:
		fmt.Fprintf(b, "%s%v\n", indent, item)
	}
}

func renderResearchPage(b *strings.Builder, page map[string]any, indent string) {
	entries, _ := page["entries"].([]any)
	fmt.Fprintf(b, "%sShowing %d of %v", indent, len(entries), page["total"])
	if page["action"] == "ledger.list" {
		b.WriteString(" · ledger list")
		if track, _ := page["track"].(string); track != "" {
			b.WriteString(" --track ")
			switch {
			case strings.ContainsAny(track, "\r\n"):
				b.WriteString("NAME")
			case runtime.GOOS == "windows":
				b.WriteString(psSingleQuote(track))
			default:
				b.WriteString(shellQuoteForOS(track, runtime.GOOS))
			}
		}
	}
	b.WriteByte('\n')
	renderResearch(b, entries, indent+"  ")
	if page["more"] == true && page["action"] != "ledger.list" {
		offset, _ := page["offset"].(json.Number)
		n, _ := offset.Int64()
		fmt.Fprintf(b, "%sNext page with the same filters and --offset %d\n", indent, n+int64(len(entries)))
	}
}

func renderSelection(b *strings.Builder, s map[string]any, indent string) {
	label := "Research default"
	switch s["scope"] {
	case "release":
		label = "Official release"
	case "track":
		label = fmt.Sprintf("Research baseline [%v]", s["track"])
	}
	source, _ := s["source"].(string)
	if s["inherited"] == true {
		source = "inherited from " + source
	}
	fmt.Fprintf(b, "%s%s · %s · selection v%v\n", indent, label, source, s["version"])
	baseline, _ := s["baseline"].(map[string]any)
	if baseline != nil {
		renderResearch(b, baseline, indent+"  ")
	}
	if reason := s["reason"]; reason != nil {
		fmt.Fprintf(b, "%s  Selection: %v · %v · %v\n", indent, reason, s["actor"], s["time"])
	}
	if s["truncated"] == true {
		if id, _ := baseline["id"].(string); isSafeShellToken(id) {
			fmt.Fprintf(b, "%s  Full record: baseline show %s\n", indent, id)
		} else {
			fmt.Fprintf(b, "%s  See baseline show for the full selection.\n", indent)
		}
	}
}

// Research records share a stable ID and revision metadata. Put conditions
// next to the hypothesis and keep the original verdict visibly historical
// whenever an entry has been reopened.
func renderResearchRecord(b *strings.Builder, item map[string]any, indent string) {
	if _, ok := item["id"]; ok {
		renderRecordHeading(b, item, indent)
		indent += "  "
	}
	// Keep unknown fields discoverable without letting them displace the
	// ordered fields most important to a handoff.
	var keys, extra []string
	for key := range item {
		switch key {
		case "id", "version", "title", "current_version", "status", "verdict":
			if item["id"] != nil {
				continue
			}
		}
		extra = append(extra, key)
	}
	sort.Strings(extra)
	for _, preferred := range []string{
		"profile", "baselines", "ledger", "track", "topic", "objective", "hypothesis",
		"conditions", "reason", "retry_when", "change_reason", "from", "evidence",
		"revision", "digest", "protocol", "dataset", "result", "post_id", "sources", "summary",
	} {
		if _, ok := item[preferred]; ok {
			keys = append(keys, preferred)
		}
	}
	for _, k := range extra {
		if !slices.Contains(keys, k) {
			keys = append(keys, k)
		}
	}
	for _, k := range keys {
		label := strings.ReplaceAll(k, "_", " ")
		if len(label) > 0 && label[0] >= 'a' && label[0] <= 'z' {
			label = strings.ToUpper(label[:1]) + label[1:]
		}
		switch child := item[k].(type) {
		case map[string]any, []any:
			fmt.Fprintf(b, "%s%s:\n", indent, label)
			renderResearch(b, child, indent+"  ")
		default:
			fmt.Fprintf(b, "%s%s: %v\n", indent, label, child)
		}
	}
	if item["verdict"] != nil && item["truncated"] == true {
		if id, _ := item["id"].(string); isSafeShellToken(id) {
			fmt.Fprintf(b, "%sFull entry: ledger show %s@v%v\n", indent, id, item["version"])
		}
	}
}

func renderRecordHeading(b *strings.Builder, item map[string]any, indent string) {
	fmt.Fprintf(b, "%s%v", indent, item["id"])
	if ver := item["version"]; ver != nil {
		fmt.Fprintf(b, "@v%v", ver)
	}
	if title := item["title"]; title != nil {
		fmt.Fprintf(b, " · %v", title)
	}
	if latest, ok := item["current_version"].(json.Number); ok && latest != item["version"] {
		fmt.Fprintf(b, " (updated: v%v)", latest)
	}
	if verdict := item["verdict"]; verdict != nil {
		if item["status"] == "REOPENED" {
			fmt.Fprintf(b, " [REOPENED · previous verdict %v]", verdict)
		} else {
			fmt.Fprintf(b, " [%v]", verdict)
		}
	}
	b.WriteByte('\n')
}
