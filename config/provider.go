package config

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"
)

// Provider resolves the local user profile and remote aliases. Paths, Identity
// and DefaultProject must not create state. Servers returns alias -> URL
// without credentials. PutServer must preserve unrelated concurrent changes.
type Provider interface {
	Paths() (Paths, error)
	Identity() string
	DefaultProject() string
	Servers(context.Context) (map[string]string, error)
	LookupServer(ctx context.Context, alias string) (ServerConfig, bool, error)
	PutServer(context.Context, ServerConfig) error
}

// ErrBusy indicates a transient conflict updating the user's settings.
var ErrBusy = errors.New("configuration is busy, try again")

// ServerConfig stores one remote Esperanto server alias.
// Providers must keep tokens private and out of project repositories.
type ServerConfig struct {
	Name  string `json:"name"`
	URL   string `json:"url"`
	Token string `json:"token,omitempty"`
	// ProjectID binds an alias to the project verified at connect time.
	// An empty value keeps aliases saved before ID binding readable.
	ProjectID string `json:"project_id,omitempty"`
}

// String redacts Token and URL userinfo so logging never exposes secrets.
func (s ServerConfig) String() string {
	return fmt.Sprintf("ServerConfig{Name:%q, URL:%q, HasToken:%v}", s.Name, RedactURL(s.URL), s.Token != "")
}

// GoString redacts Token and URL userinfo for %#v formatting.
func (s ServerConfig) GoString() string {
	return s.String()
}

// ValidateServerURL ensures raw is an http or https URL with a host and no
// embedded userinfo credentials.
func ValidateServerURL(raw string) error {
	if strings.TrimSpace(raw) == "" {
		return errors.New("server URL must not be empty")
	}
	if strings.ContainsRune(raw, 0) {
		return errors.New("server URL must not contain NUL bytes")
	}
	u, err := url.Parse(raw)
	if err != nil {
		return errors.New("invalid server URL")
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return fmt.Errorf("server URL scheme must be http or https (got %q)", u.Scheme)
	}
	if u.Host == "" {
		return errors.New("server URL must include a host")
	}
	if u.User != nil {
		return errors.New("server URL must not embed credentials")
	}
	return nil
}

// RedactURL omits userinfo, queries and fragments. Malformed values are
// withheld because even an invalid URI can contain a secret.
func RedactURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return "[invalid origin]"
	}
	u = &url.URL{Scheme: u.Scheme, Host: u.Host, Path: u.Path, RawPath: u.RawPath}
	return u.String()
}
