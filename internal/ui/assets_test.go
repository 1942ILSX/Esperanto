package ui

import (
	"io/fs"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"

	"github.com/1942ILSX/Esperanto/internal/core"
	"github.com/1942ILSX/Esperanto/internal/web"
)

var (
	htmlAssetRe  = regexp.MustCompile(`(?:href|src)="(/[^"]+)"`)
	inlineScript = regexp.MustCompile(`(?is)<script[^>]*>[^<]+</script>`)
	inlineEvent  = regexp.MustCompile(`(?i)\bon(?:click|load|error|mouseover|focus|blur|change|submit|keydown|keyup)\s*=`)
	externalRef  = regexp.MustCompile(`(?i)(?:<(?:script|img|iframe)[^>]+src=["'](?:https?:|//)|<link[^>]+href=["'](?:https?:|//)|@import\s+url\(\s*["']?(?:https?:|//)|url\(\s*["']?(?:https?:|//))`)
	cssFontRe    = regexp.MustCompile(`url\((fonts/[^)]+)\)`)
)

func TestOfflineTheme(t *testing.T) {
	for _, name := range []string{"mark.svg", "terrain.svg", "fonts/Saira-var.woff2", "fonts/Saira-OFL.txt"} {
		data, err := fs.ReadFile(Files(), name)
		if err != nil {
			t.Errorf("default UI is missing %q: %v", name, err)
			continue
		}
		if strings.HasSuffix(name, ".woff2") && !strings.HasPrefix(string(data), "wOF2") {
			t.Errorf("%q is not a WOFF2 font", name)
		}
		if strings.HasSuffix(name, ".txt") && !strings.Contains(string(data), "SIL OPEN FONT LICENSE") {
			t.Errorf("%q lacks its license text", name)
		}
	}
}

func TestEmbeddedAssetsAndNoExternalLoads(t *testing.T) {
	h, err := web.NewHandler(web.Config{
		UI:       Files(),
		Project:  core.Project{ID: "proj-assets", Name: "atlas"},
		Executor: new(core.Service),
		Token:    "synthetic-asset-token-123456",
		Origin:   "http://127.0.0.1:8080",
	})
	if err != nil {
		t.Fatalf("NewHandler: %v", err)
	}

	indexBytes, err := assets.ReadFile("static/index.html")
	if err != nil {
		t.Fatalf("read index.html: %v", err)
	}
	indexHTML := string(indexBytes)
	if inlineScript.MatchString(indexHTML) {
		t.Fatal("index.html must not contain inline <script> body")
	}

	matches := htmlAssetRe.FindAllStringSubmatch(indexHTML, -1)
	if len(matches) == 0 {
		t.Fatal("no local assets found in index.html")
	}
	seen := make(map[string]bool)
	for _, m := range matches {
		assetURL := m[1]
		if seen[assetURL] {
			continue
		}
		seen[assetURL] = true
		req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8080"+assetURL, nil)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Errorf("GET %s = %d, want 200", assetURL, rec.Code)
			continue
		}
		if csp := rec.Header().Get("Content-Security-Policy"); !strings.Contains(csp, "default-src 'none'") {
			t.Errorf("GET %s missing strict CSP: %q", assetURL, csp)
		}
		if rec.Header().Get("Content-Type") == "" {
			t.Errorf("GET %s missing Content-Type", assetURL)
		}
	}

	// Verify every font referenced by katex.min.css exists in embed.FS and serves as font/woff2.
	katexCSS, err := assets.ReadFile("static/lib/katex.min.css")
	if err != nil {
		t.Fatalf("read katex.min.css: %v", err)
	}
	fontMatches := cssFontRe.FindAllStringSubmatch(string(katexCSS), -1)
	if len(fontMatches) == 0 {
		t.Fatal("no font URLs found in katex.min.css")
	}
	for _, m := range fontMatches {
		fontPath := "/lib/" + m[1]
		if !strings.HasSuffix(fontPath, ".woff2") {
			t.Errorf("katex.min.css references non-woff2 font: %s", fontPath)
			continue
		}
		req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8080"+fontPath, nil)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Errorf("GET %s = %d, want 200", fontPath, rec.Code)
		}
		if ct := rec.Header().Get("Content-Type"); ct != "font/woff2" {
			t.Errorf("GET %s Content-Type = %q, want font/woff2", fontPath, ct)
		}
	}

	// Verify no HTML, CSS, or JS asset loads external http/https resources.
	err = fs.WalkDir(assets, "static", func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil || d.IsDir() {
			return walkErr
		}
		if !strings.HasSuffix(p, ".html") && !strings.HasSuffix(p, ".css") && !strings.HasSuffix(p, ".js") {
			return nil
		}
		if strings.HasSuffix(p, "katex.min.js") {
			return nil
		}
		b, err := assets.ReadFile(p)
		if err != nil {
			return err
		}
		if loc := externalRef.FindString(string(b)); loc != "" {
			t.Errorf("%s contains external resource load: %q", p, loc)
		}
		if strings.HasSuffix(p, ".html") {
			if loc := inlineEvent.FindString(string(b)); loc != "" {
				t.Errorf("%s contains inline event handler: %q", p, loc)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("WalkDir static: %v", err)
	}
}
