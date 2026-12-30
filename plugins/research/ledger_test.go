package research_test

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/1942ILSX/Esperanto/core"
	"github.com/1942ILSX/Esperanto/plugins/research"
)

const ledgerFixture = `{"topic":"Method A","hypothesis":"A improves X & Y","conditions":"v1, Panel X","verdict":"NULL","reason":"No clear gain","from":"P0001","retry_when":"v2 changes scoring"}`

func ledgerWrite(action, input string) core.Request {
	return core.Request{Op: core.OpPluginWrite, Actor: "Ada", Plugin: cardCall(action, input)}
}

func TestLedgerPreservesScopeAndEvidenceAcrossRevisions(t *testing.T) {
	p := cardProject(t)
	cardRun(t, p, core.Request{Op: core.OpPost, Track: "alpha", Body: "Report v1"})
	// A moved, superseding post must not change the source of a recorded finding.
	cardRun(t, p, core.Request{Op: core.OpRevise, Track: "beta", Target: "P0001", Body: "Report v2"})
	add := ledgerWrite("ledger.add", ledgerFixture)
	add.RequestID = "experiment-one"
	first := cardData[research.LedgerEntry](t, cardRun(t, p, add))
	if first.ID != "L0001" || first.Version != 1 || first.Track != "alpha" || first.From != "P0001" || first.Verdict != "NULL" || first.Status != "RECORDED" || first.Time == "" || first.Actor != "Ada" {
		t.Fatalf("first finding = %+v", first)
	}
	if r := cardRun(t, p, add); !r.Replayed {
		t.Fatal("duplicate add was not replayed")
	}
	add.Plugin = cardCall("ledger.add", strings.Replace(ledgerFixture, "NULL", "REFUTED", 1))
	cardError(t, p, add, core.ErrConflict)
	matches := cardRead[research.Page[research.LedgerEntry]](t, p, "ledger.search", `{"query":"x & y","topic":"Method A","track":"alpha","verdict":"null","state":"RECORDED"}`)
	if matches.Total != 1 || len(matches.Entries) != 1 || matches.Entries[0] != first {
		t.Fatalf("search = %+v", matches)
	}
	for _, filter := range []string{`{"track":"beta"}`, `{"query":"v3"}`, `{"topic":"Method B"}`, `{"verdict":"REFUTED"}`, `{"state":"REOPENED"}`} {
		if page := cardRead[research.Page[research.LedgerEntry]](t, p, "ledger.list", filter); page.Total != 0 {
			t.Errorf("unexpected match %s: %+v", filter, page)
		}
	}

	reopen := ledgerWrite("ledger.reopen", `{"id":"L0001","expected_version":1,"change_reason":"v2 scoring now includes sample size","from":"P0002"}`)
	reopen.Actor = "Grace"
	second := cardData[research.LedgerEntry](t, cardRun(t, p, reopen))
	if second.Status != "REOPENED" || second.Verdict != "NULL" || second.Conditions != first.Conditions || second.Actor != "Grace" || second.Track != "alpha" || second.From != "P0002" || second.ChangeReason == "" {
		t.Fatalf("reopened = %+v", second)
	}
	if ce := cardError(t, p, reopen, core.ErrConflict); ce.CurrentVersion != 2 {
		t.Errorf("conflict version = %d", ce.CurrentVersion)
	}
	cardError(t, p, ledgerWrite("ledger.reopen", `{"id":"L0001","expected_version":2,"change_reason":"again"}`), core.ErrInvalid)
	cardError(t, p, ledgerWrite("ledger.revise", `{"id":"L0001","expected_version":2,"change_reason":"forgotten verdict"}`), core.ErrInvalid)
	revised := ledgerWrite("ledger.revise", `{"id":"L0001","expected_version":2,"change_reason":"new report","conditions":"v2, Panel Y","track":"beta","verdict":"CLOSED","reason":"Paused for cost","evidence":"report-v2.md"}`)
	third := cardData[research.LedgerEntry](t, cardRun(t, p, revised))
	if third.Version != 3 || third.Status != "RECORDED" || third.Verdict != "CLOSED" || third.Track != "beta" || third.From != "P0002" || third.Conditions != "v2, Panel Y" || third.Evidence != "report-v2.md" {
		t.Fatalf("revised = %+v", third)
	}
	old := cardRead[research.LedgerEntry](t, p, "ledger.show", `{"id":"L0001@v1"}`)
	if old != first {
		t.Fatalf("old finding changed: %+v", old)
	}
	current := cardRead[research.LedgerEntry](t, p, "ledger.show", `{"id":"L0001"}`)
	if current != third {
		t.Fatalf("current finding = %+v", current)
	}
	history := cardRead[research.Page[research.LedgerEntry]](t, p, "ledger.history", `{"id":"L0001","limit":1,"offset":1}`)
	if len(history.Entries) != 1 || history.Entries[0] != second || history.Total != 3 || !history.More || history.Offset != 1 {
		t.Fatalf("history = %+v", history)
	}
	// A superseded revision cannot reappear when the current one no longer matches.
	for _, filter := range []string{`{"track":"alpha"}`, `{"verdict":"NULL"}`, `{"query":"Panel X"}`, `{"state":"REOPENED"}`} {
		if page := cardRead[research.Page[research.LedgerEntry]](t, p, "ledger.list", filter); page.Total != 0 {
			t.Errorf("stale match %s: %+v", filter, page)
		}
	}
	if brief := cardRun(t, p, core.Request{Op: core.OpBrief}); brief.Latest != 2 || brief.Pending != 0 {
		t.Fatalf("plugin writes changed discussion: %+v", brief)
	}
}

func TestLedgerOverviewAndPaging(t *testing.T) {
	p := cardProject(t)
	cardRun(t, p, core.Request{Op: core.OpPost, Track: "alpha", Body: "Report"})
	cardRun(t, p, core.Request{Op: core.OpSetTrack, Track: "beta"})
	for i := 0; i < 5; i++ {
		input := strings.Replace(ledgerFixture, "Method A", fmt.Sprintf("Method %d", i), 1)
		input = strings.Replace(input, "No clear gain", strings.Repeat("条件", 130), 1)
		cardRun(t, p, ledgerWrite("ledger.add", input))
	}
	cardRun(t, p, ledgerWrite("ledger.add", `{"track":"beta","topic":"other","hypothesis":"B improves X","verdict":"REFUTED","conditions":"v1, Panel X","reason":"B worsened X","evidence":"B.md","retry_when":"v2"}`))
	res := cardRun(t, p, core.Request{Op: core.OpBrief, Track: "alpha", Compact: true})
	brief := cardData[struct {
		Ledger struct {
			research.Page[research.LedgerEntry]
			Action string `json:"action"`
			Track  string `json:"track"`
		} `json:"ledger"`
	}](t, res)
	if brief.Ledger.Action != "ledger.list" || brief.Ledger.Track != "alpha" || len(brief.Ledger.Entries) != 3 || brief.Ledger.Total != 5 || !brief.Ledger.More {
		t.Fatalf("brief = %+v", brief)
	}
	for _, r := range brief.Ledger.Entries {
		if r.Track != "alpha" || r.Conditions == "" || r.RetryWhen == "" || !r.Truncated || utf8.RuneCountInString(r.Reason) > 160 {
			t.Fatalf("brief entry = %+v", r)
		}
	}
	rest := cardRead[research.Page[research.LedgerEntry]](t, p, "ledger.list", `{"track":"alpha","limit":3,"offset":3}`)
	if rest.Total != 5 || len(rest.Entries) != 2 || rest.More || rest.Entries[0].ID != "L0002" || rest.Entries[1].ID != "L0001" || rest.Entries[0].Truncated || rest.Entries[0].Reason != strings.Repeat("条件", 130) {
		t.Fatalf("second page = %+v", rest)
	}
}

func TestLedgerValidation(t *testing.T) {
	p := cardProject(t)
	cardRun(t, p, core.Request{Op: core.OpPost, Track: "alpha", Body: "source"})
	for _, value := range []string{"Method A", "A improves X & Y", "v1, Panel X", "NULL", "No clear gain", "P0001", "v2 changes scoring"} {
		cardError(t, p, ledgerWrite("ledger.add", strings.Replace(ledgerFixture, value, " ", 1)), core.ErrInvalid)
	}
	for _, value := range []string{"P0001@v1", "I001", "P0001\u0000"} {
		cardError(t, p, ledgerWrite("ledger.add", strings.Replace(ledgerFixture, "P0001", value, 1)), core.ErrInvalid)
	}
	cardError(t, p, ledgerWrite("ledger.add", strings.Replace(ledgerFixture, "P0001", "P9999", 1)), core.ErrNotFound)
	cardError(t, p, ledgerWrite("ledger.add", strings.Replace(ledgerFixture, "NULL", "PROVEN", 1)), core.ErrInvalid)
	cardError(t, p, ledgerWrite("ledger.add", strings.Replace(ledgerFixture, "Method A", strings.Repeat("x", 1025), 1)), core.ErrInvalid)
	cardError(t, p, ledgerWrite("ledger.add", strings.Replace(ledgerFixture, `"from":"P0001"`, `"track":"missing","evidence":"E"`, 1)), core.ErrNotFound)
	cardRun(t, p, ledgerWrite("ledger.add", ledgerFixture))
	for _, in := range []string{
		`{"id":"L0001","expected_version":1}`,
		`{"id":"L0001","change_reason":"no version"}`,
		`{"id":"L0001@v1","expected_version":1,"change_reason":"bad ID"}`,
		`{"id":"L0001","expected_version":1,"change_reason":"bad verdict","verdict":"ACCEPT"}`,
	} {
		cardError(t, p, ledgerWrite("ledger.revise", in), core.ErrInvalid)
	}
	cardError(t, p, ledgerWrite("ledger.reopen", `{"id":"L0001","expected_version":1,"change_reason":"invalid","conditions":"different"}`), core.ErrInvalid)
	for _, in := range []string{`{"verdict":"open"}`, `{"state":"NULL"}`, `{"limit":101}`, `{"offset":-1}`} {
		cardError(t, p, core.Request{Op: core.OpPluginRead, Plugin: cardCall("ledger.list", in)}, core.ErrInvalid)
	}
	cardError(t, p, core.Request{Op: core.OpPluginRead, Plugin: cardCall("ledger.search", "{}")}, core.ErrInvalid)
}

func TestLedgerConcurrentRevision(t *testing.T) {
	p := cardProject(t)
	cardRun(t, p, core.Request{Op: core.OpPost, Body: "evidence"})
	cardRun(t, p, ledgerWrite("ledger.add", ledgerFixture))
	start := make(chan struct{})
	results := make(chan error, 2)
	for _, actor := range []string{"Alice", "Bob"} {
		go func() {
			req := ledgerWrite("ledger.revise", `{"id":"L0001","expected_version":1,"verdict":"REFUTED","change_reason":"correction"}`)
			req.Actor = actor
			req.RequestID = actor
			<-start
			_, err := p.Execute(t.Context(), req)
			results <- err
		}()
	}
	close(start)
	success, conflicts := 0, 0
	for range 2 {
		err := <-results
		var ce *core.Error
		switch {
		case err == nil:
			success++
		case errors.As(err, &ce) && ce.Code == core.ErrConflict && ce.CurrentVersion == 2:
			conflicts++
		default:
			t.Fatalf("unexpected race error: %v", err)
		}
	}
	if success != 1 || conflicts != 1 {
		t.Fatalf("success=%d conflict=%d", success, conflicts)
	}
	history := cardRead[research.Page[research.LedgerEntry]](t, p, "ledger.history", `{"id":"L0001"}`)
	if history.Total != 2 || history.Entries[0].Verdict != "REFUTED" || history.Entries[1].Verdict != "NULL" {
		t.Fatalf("history = %+v", history)
	}
}
