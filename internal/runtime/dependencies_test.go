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
	cmd := exec.CommandContext(t.Context(), "go", "list", "-mod=readonly", "-f", `{{.ImportPath}} {{join .Deps " "}}`, ".", "../web", "../core", "../ui", "../config/fileconfig", "../sqlite", "../cli")
	data, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("go list: %v\n%s", err, data)
	}
	const prefix = "github.com/1942ILSX/Esperanto/internal/"
	for line := range strings.Lines(string(data)) {
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		pkg := strings.TrimPrefix(fields[0], prefix)
		for _, dep := range fields[1:] {
			if !strings.HasPrefix(dep, prefix) {
				continue
			}
			name := strings.TrimPrefix(dep, prefix)
			switch {
			case name == "ui", name == "sqlite", name == "config/fileconfig", name == "sqlite/cli":
				t.Errorf("%s imports default implementation %s", pkg, name)
			case pkg == "core", pkg == "ui":
				t.Errorf("%s depends on internal package %s", pkg, name)
			case pkg == "web" && name != "core":
				t.Errorf("transport depends on %s", name)
			case pkg == "sqlite" && (name == "cli" || name == "runtime" || name == "web"):
				t.Errorf("storage depends on %s", name)
			case pkg == "config/fileconfig" && name != "config" && name != "filelock":
				t.Errorf("configuration depends on %s", name)
			}
		}
	}
}
