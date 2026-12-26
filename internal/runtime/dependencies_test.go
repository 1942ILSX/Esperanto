package runtime_test

import (
	"os/exec"
	"strings"
	"testing"
)

// Inspect production dependencies, not test helpers. A transport or command
// accidentally importing a default implementation would force every build to
// ship that implementation, even an API-only host with a different backend.
func TestModuleDependencies(t *testing.T) {
	cmd := exec.CommandContext(t.Context(), "go", "list", "-mod=readonly", "-f", `{{.ImportPath}} {{join .Deps " "}}`,
		"../..", ".", "../web", "../../core", "../../backend", "../../config", "../../ui",
		"../../config/fileconfig", "../../backend/sqlite", "../sqlite", "../cli", "../access", "../../backend/contract")
	data, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("go list: %v\n%s", err, data)
	}
	const prefix = "github.com/1942ILSX/Esperanto/"
	for line := range strings.Lines(string(data)) {
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		pkg := strings.TrimPrefix(strings.TrimPrefix(fields[0], prefix), "internal/")
		for _, dep := range fields[1:] {
			if !strings.HasPrefix(dep, prefix) {
				continue
			}
			name := strings.TrimPrefix(strings.TrimPrefix(dep, prefix), "internal/")
			switch {
			case pkg == "access":
				if name != "core" && name != "backend" && name != "config" {
					t.Errorf("project access depends on %s", name)
				}
			case pkg == "backend/sqlite":
				if name != "sqlite" && name != "backend" && name != "core" {
					t.Errorf("%s imports non-storage package %s", pkg, name)
				}
			case name == "ui", name == "sqlite", name == "config/fileconfig", name == "backend/sqlite":
				t.Errorf("%s imports default implementation %s", pkg, name)
			case pkg == "core", pkg == "ui":
				t.Errorf("%s depends on Esperanto package %s", pkg, name)
			case (pkg == "web" || pkg == "config" || pkg == "backend" || pkg == "backend/contract") && name != "core":
				t.Errorf("%s depends on %s", pkg, name)
			case pkg == "sqlite" && name != "core" && name != "backend":
				t.Errorf("storage depends on %s", name)
			case pkg == "config/fileconfig" && name != "config" && name != "filelock" && name != "core":
				t.Errorf("configuration depends on %s", name)
			}
		}
	}
}
