package backend

import (
	"context"

	"github.com/1942ILSX/Esperanto/core"
)

// Maintenance capabilities are optional and local only. Providers can support
// individual operations without depending on CLI flags, profiles or HTTP.

// BackupProvider saves a consistent project snapshot to a new file.
type BackupProvider interface {
	Backup(ctx context.Context, home, name, outPath string) (core.Project, error)
}

// RestoreProvider creates a new project from a backup. CheckRestore runs before
// acquiring a host lock and must not write anything. Restore must still check
// for concurrent changes and must never overwrite an existing project.
type RestoreProvider interface {
	CheckRestore(ctx context.Context, home, name, fromPath string) error
	Restore(ctx context.Context, home, name, fromPath string) (RestoreReport, error)
}

// ExportProvider writes a new JSONL or Markdown export without overwriting files.
type ExportProvider interface {
	Export(ctx context.Context, home, name, format, outPath string) (ExportReport, error)
}

// DoctorProvider checks storage without changing it. The runtime independently
// adds a check for the active host. Reports must not contain credentials.
type DoctorProvider interface {
	Doctor(ctx context.Context, home, name string) (DoctorReport, error)
}

// DoctorCheck reports the result of one health check performed by Doctor.
type DoctorCheck struct {
	Name     string `json:"name"`
	OK       bool   `json:"ok"`
	Severity string `json:"severity"` // "ok", "warn", "fail"
	Detail   string `json:"detail"`
}

// DoctorStats summarizes row counts from a consistent snapshot.
type DoctorStats struct {
	Posts           int `json:"posts"`
	ActivePosts     int `json:"active_posts"`
	SupersededPosts int `json:"superseded_posts"`
	Items           int `json:"items"`
	OpenItems       int `json:"open_items"`
	UnverifiedItems int `json:"unverified_items"`
	Relations       int `json:"relations"`
	Events          int `json:"events"`
	Tracks          int `json:"tracks"`
}

// DoctorReport contains the checks, stats, and identity metadata from Doctor.
type DoctorReport struct {
	Project       core.Project  `json:"project"`
	Path          string        `json:"path"`
	SchemaVersion int           `json:"schema_version"`
	Generation    string        `json:"generation"`
	OK            bool          `json:"ok"`
	Checks        []DoctorCheck `json:"checks"`
	Stats         DoctorStats   `json:"stats"`
}

// RestoreReport describes a completed restore into a new local project.
type RestoreReport struct {
	SourcePath    string       `json:"source_path"`
	TargetPath    string       `json:"target_path"`
	Project       core.Project `json:"project"`
	OldGeneration string       `json:"old_generation"`
	NewGeneration string       `json:"new_generation"`
	Stats         DoctorStats  `json:"stats"`
}

// ExportReport summarizes a completed project export.
type ExportReport struct {
	Project core.Project `json:"project"`
	Format  string       `json:"format"`
	Path    string       `json:"path"`
	Stats   DoctorStats  `json:"stats"`
	Bytes   int64        `json:"bytes"`
}
