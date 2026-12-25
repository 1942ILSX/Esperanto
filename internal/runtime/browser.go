package runtime

import (
	"fmt"
	"os/exec"
	goruntime "runtime"

	"github.com/1942ILSX/Esperanto/internal/web"
)

// OpenBrowser launches the system default browser for rawURL on a best-effort
// basis. Only valid HTTPS or loopback HTTP origins are accepted.
func OpenBrowser(rawURL string) error {
	origin, err := web.ParseOrigin(rawURL)
	if err != nil {
		return fmt.Errorf("refusing to open invalid URL: %w", err)
	}
	target := origin.String()

	var cmd *exec.Cmd
	switch goruntime.GOOS {
	case "darwin":
		cmd = exec.Command("open", target)
	case "linux", "freebsd", "openbsd", "netbsd":
		cmd = exec.Command("xdg-open", target)
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", target)
	default:
		return fmt.Errorf("unsupported platform %q for opening browser", goruntime.GOOS)
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start browser opener: %w", err)
	}
	go func() {
		_ = cmd.Wait()
	}()
	return nil
}
