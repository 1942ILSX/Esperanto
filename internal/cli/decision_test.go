package cli

import (
	"strings"
	"testing"
)

func TestBriefRevisedDecision(t *testing.T) {
	env := newCLIEnv(t)
	env.env["ESPERANTO_PROJECT"] = "atlas"
	env.mustRunText("post", "--kind", "decision", "--title", "允许下一轮", "--summary", "按原计划", "允许下一轮")
	env.mustRunText("revise", "P0001", "--expected-version", "1", "撤销，暂停执行")
	for _, args := range [][]string{{"brief"}, {"brief", "--compact"}} {
		text := env.mustRunText(args...)
		for _, part := range []string{"撤销，暂停执行", "v2", "supersedes P0001", "show P0002"} {
			if strings.Count(text, part) != 2 || strings.Contains(text, "允许下一轮") || strings.Contains(text, "按原计划") {
				t.Fatalf("%v missing current decision in either list:\n%s", args, text)
			}
		}
	}

	// An explicit title may be identical to an older title. Existing projects
	// can contain this same pairing of an inherited title and a new body.
	body := strings.Repeat("暂停", 180) + "待补充证据"
	env.mustRunText("revise", "P0002", "--title", "允许下一轮", body)
	for _, args := range [][]string{{"brief"}, {"brief", "--compact"}} {
		text := env.mustRunText(args...)
		for _, part := range []string{"暂停暂停", "…", "show P0003", "supersedes P0002", "允许下一轮"} {
			if !strings.Contains(text, part) || strings.Contains(text, "待补充证据") {
				t.Fatalf("%v invalid preview:\n%s", args, text)
			}
		}
	}
	current := env.mustRunJSON("show", "P0003", "--json").Post
	if current.Body != body || current.Title != "允许下一轮" || current.Summary != "" || current.Version != 3 {
		t.Fatalf("show lost current text or metadata: %+v", current)
	}
	if text := env.mustRunText("search", "暂停", "--compact"); !strings.Contains(text, "暂停暂停") {
		t.Fatalf("compact search lost the new decision:\n%s", text)
	}
	env.mustRunText("revise", "P0003", "--title", "评审", "--summary", "等待数据", "Longer explanation")
	if text := env.mustRunText("brief", "--compact"); !strings.Contains(text, "等待数据") || !strings.Contains(text, "评审") {
		t.Fatalf("missing explicit revision summary and title:\n%s", text)
	}
	original := env.mustRunJSON("show", "P0001", "--json").Post
	if original.CurrentID != "P0004" || original.SupersededBy != "P0002" || original.Body != "允许下一轮" {
		t.Fatalf("unexpected revision lineage: %+v", original)
	}
}
