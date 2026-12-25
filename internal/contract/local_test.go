package contract

import (
	"path/filepath"
	"testing"

	"github.com/1942ILSX/Esperanto/internal/core"
	"github.com/1942ILSX/Esperanto/internal/sqlite"
)

func TestLocalContract(t *testing.T) {
	RunSuite(t, func(t *testing.T, name string) core.Executor {
		t.Helper()
		store, err := sqlite.Open(filepath.Join(t.TempDir(), name+".db"), sqlite.OpenOptions{
			Name:            name,
			CreateIfMissing: true,
		})
		if err != nil {
			t.Fatalf("sqlite.Open(%q): %v", name, err)
		}
		t.Cleanup(func() { _ = store.Close() })
		return core.NewService(store)
	})
}
