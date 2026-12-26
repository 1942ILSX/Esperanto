package runtime

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/1942ILSX/Esperanto/backend"
	"github.com/1942ILSX/Esperanto/config"
	"github.com/1942ILSX/Esperanto/core"
	"github.com/1942ILSX/Esperanto/internal/cli"
	"github.com/1942ILSX/Esperanto/internal/sqlite"
)

func newMaintTestApp(paths config.Paths, stdin io.Reader) (*cli.App, *bytes.Buffer, *bytes.Buffer) {
	var stdout, stderr bytes.Buffer
	opts := maintenanceModules(paths).AppOptions(nil)
	opts.Stdin, opts.Stdout, opts.Stderr = stdin, &stdout, &stderr
	app := cli.NewApp(opts)
	return app, &stdout, &stderr
}

func mustRunMaintJSON(t *testing.T, paths config.Paths, args ...string) []byte {
	t.Helper()
	app, stdout, stderr := newMaintTestApp(paths, nil)
	code := app.Run(context.Background(), args)
	if code != 0 {
		t.Fatalf("cli %v exited %d; stdout=%s stderr=%s", args, code, stdout.String(), stderr.String())
	}
	return stdout.Bytes()
}

func mustRunMaintResult(t *testing.T, paths config.Paths, args ...string) core.Result {
	t.Helper()
	raw := mustRunMaintJSON(t, paths, args...)
	var res core.Result
	if err := json.Unmarshal(raw, &res); err != nil {
		t.Fatalf("cli %v invalid JSON: %v\nstdout=%s", args, err, string(raw))
	}
	return res
}

type projectSnapshot struct {
	posts  []core.Post
	items  []core.Item
	tracks []core.Track
	secret string
}

func readProjectSnapshot(t *testing.T, paths config.Paths, projectName string) projectSnapshot {
	t.Helper()
	dbPath, err := sqlite.ProjectDB(paths.Home, projectName)
	if err != nil {
		t.Fatalf("ProjectDB(%q): %v", projectName, err)
	}
	store, err := sqlite.Open(dbPath, sqlite.OpenOptions{Name: projectName, CreateIfMissing: false})
	if err != nil {
		t.Fatalf("sqlite.Open(%q): %v", projectName, err)
	}
	defer func() {
		_ = store.Close()
	}()

	var snap projectSnapshot
	if err := store.Read(context.Background(), func(rtx core.ReadTx) error {
		meta, err := rtx.Meta()
		if err != nil {
			return err
		}
		snap.secret = meta.CursorSecret

		posts, _, err := rtx.ListPosts(core.PostQuery{IncludeHistory: true, Limit: 200})
		if err != nil {
			return err
		}
		snap.posts = posts

		items, _, err := rtx.ListItems(core.ItemQuery{Limit: 200})
		if err != nil {
			return err
		}
		snap.items = items

		tracks, err := rtx.ListTracks()
		if err != nil {
			return err
		}
		snap.tracks = tracks
		return nil
	}); err != nil {
		t.Fatalf("readProjectSnapshot(%q): %v", projectName, err)
	}
	return snap
}

func TestBackupRestoreExportDoctorEndToEnd(t *testing.T) {
	home := t.TempDir()
	t.Setenv("ESPERANTO_HOME", home)
	paths := config.Paths{Home: home}
	outDir := t.TempDir()

	// Rich Atlas workflow covering post, reply, revise, challenges, ask, claim,
	// respond, implement, verify, resolve, reopen, track set, catchup, ack.
	p1 := mustRunMaintResult(t, paths, "--project", "atlas", "--as", "alice", "--json",
		"post", "--track", "search", "--kind", core.KindProposal, "--title", "中文短词搜索", "第七回合对空不足与漏怪基线方案")
	if p1.Post == nil || p1.Post.ID != "P0001" {
		t.Fatalf("post P0001 = %+v", p1.Post)
	}

	p2 := mustRunMaintResult(t, paths, "--project", "atlas", "--as", "bob", "--json",
		"reply", "P0001", "--track", "search", "--kind", core.KindNote, "补充中文短词测试集")
	if p2.Post == nil || p2.Post.ID != "P0002" {
		t.Fatalf("reply P0002 = %+v", p2.Post)
	}

	p3 := mustRunMaintResult(t, paths, "--project", "atlas", "--as", "alice", "--json",
		"revise", "P0001", "--track", "search", "--kind", core.KindProposal, "--title", "中文短词搜索 v2", "第七回合对空不足与漏怪修订方案")
	if p3.Post == nil || p3.Post.ID != "P0003" {
		t.Fatalf("revise P0003 = %+v", p3.Post)
	}

	p4 := mustRunMaintResult(t, paths, "--project", "atlas", "--as", "carol", "--json",
		"reply", "P0003", "--track", "search", "--kind", core.KindReview, "--relation", core.RelChallenges,
		"--challenges", "P0003", "质疑：英文缩写召回率还需验证")
	if p4.Post == nil || p4.Post.ID != "P0004" {
		t.Fatalf("challenges reply P0004 = %+v", p4.Post)
	}

	i1 := mustRunMaintResult(t, paths, "--project", "atlas", "--as", "carol", "--json",
		"ask", "P0003", "--to", "alice", "--track", "search", "请补测英文缩写精度")
	if i1.Item == nil || i1.Item.ID != "I001" {
		t.Fatalf("ask I001 = %+v", i1.Item)
	}
	mustRunMaintResult(t, paths, "--project", "atlas", "--as", "alice", "--json", "claim", "I001")
	mustRunMaintResult(t, paths, "--project", "atlas", "--as", "alice", "--json",
		"respond", "I001", "--post", "P0004", "--note", "已补充反例")
	mustRunMaintResult(t, paths, "--project", "atlas", "--as", "alice", "--json",
		"implement", "I001", "--evidence", "P0004", "--note", "已落地补测")
	mustRunMaintResult(t, paths, "--project", "atlas", "--as", "carol", "--json",
		"verify", "I001", "--evidence", "P0004", "--note", "复核通过")
	mustRunMaintResult(t, paths, "--project", "atlas", "--as", "alice", "--json",
		"resolve", "I001", "--disposition", core.DispositionAccept, "--note", "同意结案")

	i2 := mustRunMaintResult(t, paths, "--project", "atlas", "--as", "bob", "--json",
		"ask", "P0002", "--to", "alice", "--track", "search", "请复查边缘样本")
	if i2.Item == nil || i2.Item.ID != "I002" {
		t.Fatalf("ask I002 = %+v", i2.Item)
	}
	mustRunMaintResult(t, paths, "--project", "atlas", "--as", "alice", "--json", "claim", "I002")
	mustRunMaintResult(t, paths, "--project", "atlas", "--as", "alice", "--json",
		"resolve", "I002", "--disposition", core.DispositionDefer, "--note", "暂缓")
	mustRunMaintResult(t, paths, "--project", "atlas", "--as", "bob", "--json",
		"reopen", "I002", "--note", "重新开启复查")

	mustRunMaintResult(t, paths, "--project", "atlas", "--as", "alice", "--json",
		"track", "set", "search", "--headline", "搜索基准与精度", "--next", "补齐 10k 压力测试", "--state", "active")

	catchupRes := mustRunMaintResult(t, paths, "--project", "atlas", "--as", "tester", "--json",
		"catchup", "--consumer", "maint-e2e", "--limit", "50")
	if catchupRes.Cursor == "" {
		t.Fatalf("atlas catchup returned empty cursor")
	}
	savedCursor := catchupRes.Cursor
	mustRunMaintResult(t, paths, "--project", "atlas", "--as", "tester", "--json",
		"ack", "--consumer", "maint-e2e", savedCursor)

	// Doctor on atlas.
	docRaw := mustRunMaintJSON(t, paths, "--project", "atlas", "doctor", "--json")
	var docResp struct {
		Report backend.DoctorReport `json:"report"`
	}
	if err := json.Unmarshal(docRaw, &docResp); err != nil {
		t.Fatalf("decode atlas doctor JSON: %v\n%s", err, string(docRaw))
	}
	if !docResp.Report.OK {
		t.Fatalf("atlas doctor report.ok = false; checks=%+v", docResp.Report.Checks)
	}

	// Backup atlas.
	backupPath := filepath.Join(outDir, "atlas.bak")
	mustRunMaintJSON(t, paths, "--project", "atlas", "backup", "--out", backupPath, "--json")

	// Export JSONL and Markdown.
	jsonlPath := filepath.Join(outDir, "atlas.jsonl")
	mdPath := filepath.Join(outDir, "atlas.md")
	mustRunMaintJSON(t, paths, "--project", "atlas", "export", "--format", "jsonl", "--out", jsonlPath, "--json")
	mustRunMaintJSON(t, paths, "--project", "atlas", "export", "--format", "markdown", "--out", mdPath, "--json")

	origSnap := readProjectSnapshot(t, paths, "atlas")
	if origSnap.secret == "" {
		t.Fatalf("atlas cursor_secret is empty")
	}
	for _, exportPath := range []string{jsonlPath, mdPath} {
		data, err := os.ReadFile(exportPath)
		if err != nil {
			t.Fatalf("ReadFile(%q): %v", exportPath, err)
		}
		text := string(data)
		if strings.Contains(text, origSnap.secret) {
			t.Fatalf("export %q leaked cursor_secret value", exportPath)
		}
		if strings.Contains(text, "cursor_secret") {
			t.Fatalf("export %q contains cursor_secret key", exportPath)
		}
	}

	// Refuse overwriting existing files/databases.
	for _, args := range [][]string{
		{"--project", "atlas", "backup", "--out", backupPath, "--json"},
		{"--project", "atlas", "export", "--format", "jsonl", "--out", jsonlPath, "--json"},
		{"--project", "atlas", "restore", "--from", backupPath, "--json"},
	} {
		app, _, _ := newMaintTestApp(paths, nil)
		if code := app.Run(context.Background(), args); code == 0 {
			t.Fatalf("overwrite command %v unexpectedly exited 0", args)
		}
	}

	// Restore into clean project atlas-restored.
	restoreRaw := mustRunMaintJSON(t, paths, "--project", "atlas-restored", "restore", "--from", backupPath, "--json")
	var restoreResp struct {
		Report backend.RestoreReport `json:"report"`
	}
	if err := json.Unmarshal(restoreRaw, &restoreResp); err != nil {
		t.Fatalf("decode restore JSON: %v\n%s", err, string(restoreRaw))
	}
	if restoreResp.Report.OldGeneration == "" || restoreResp.Report.NewGeneration == "" {
		t.Fatalf("restore generation empty: old=%q new=%q", restoreResp.Report.OldGeneration, restoreResp.Report.NewGeneration)
	}
	if restoreResp.Report.OldGeneration == restoreResp.Report.NewGeneration {
		t.Fatalf("restore did not rotate generation: old=new=%q", restoreResp.Report.NewGeneration)
	}

	restoredSnap := readProjectSnapshot(t, paths, "atlas-restored")
	if restoredSnap.secret == "" || restoredSnap.secret == origSnap.secret {
		t.Fatalf("restore did not rotate cursor_secret")
	}

	// Compare all posts, items, and tracks.
	if len(origSnap.posts) != len(restoredSnap.posts) {
		t.Fatalf("post count mismatch: orig=%d restored=%d", len(origSnap.posts), len(restoredSnap.posts))
	}
	for i := range origSnap.posts {
		op, rp := origSnap.posts[i], restoredSnap.posts[i]
		if op.ID != rp.ID || op.Body != rp.Body || op.SupersededBy != rp.SupersededBy || op.CurrentID != rp.CurrentID {
			t.Fatalf("post %d mismatch:\norig=%+v\nrestored=%+v", i, op, rp)
		}
	}

	if len(origSnap.items) != len(restoredSnap.items) {
		t.Fatalf("item count mismatch: orig=%d restored=%d", len(origSnap.items), len(restoredSnap.items))
	}
	for i := range origSnap.items {
		oi, ri := origSnap.items[i], restoredSnap.items[i]
		if oi.ID != ri.ID ||
			oi.Status != ri.Status ||
			oi.Implemented != ri.Implemented ||
			oi.Verified != ri.Verified ||
			!reflect.DeepEqual(oi.EvidenceIDs, ri.EvidenceIDs) ||
			oi.Disposition != ri.Disposition ||
			oi.Note != ri.Note {
			t.Fatalf("item %d mismatch:\norig=%+v\nrestored=%+v", i, oi, ri)
		}
	}

	if !reflect.DeepEqual(origSnap.tracks, restoredSnap.tracks) {
		t.Fatalf("tracks mismatch:\norig=%+v\nrestored=%+v", origSnap.tracks, restoredSnap.tracks)
	}

	// Old cursor from atlas must be rejected on atlas-restored (exit 2 or 4).
	ackApp, ackOut, ackErr := newMaintTestApp(paths, nil)
	ackCode := ackApp.Run(context.Background(), []string{
		"--project", "atlas-restored", "--as", "tester", "--json",
		"ack", "--consumer", "maint-e2e", savedCursor,
	})
	if ackCode != 2 && ackCode != 4 {
		t.Fatalf("ack with old cursor on atlas-restored exited %d, want 2 or 4; stdout=%s stderr=%s",
			ackCode, ackOut.String(), ackErr.String())
	}

	// Doctor on atlas-restored.
	restoredDocRaw := mustRunMaintJSON(t, paths, "--project", "atlas-restored", "doctor", "--json")
	var restoredDocResp struct {
		Report backend.DoctorReport `json:"report"`
	}
	if err := json.Unmarshal(restoredDocRaw, &restoredDocResp); err != nil {
		t.Fatalf("decode atlas-restored doctor JSON: %v\n%s", err, string(restoredDocRaw))
	}
	if !restoredDocResp.Report.OK {
		t.Fatalf("atlas-restored doctor report.ok = false; checks=%+v", restoredDocResp.Report.Checks)
	}
}
