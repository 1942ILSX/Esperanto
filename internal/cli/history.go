package cli

import (
	"fmt"
	"io"
	"strings"

	"github.com/1942ILSX/Esperanto/core"
)

func formatHistory(w io.Writer, res core.Result) error {
	var b strings.Builder
	if len(res.Events) == 0 {
		fmt.Fprintf(&b, "No events on this page (%d total).\n", res.Total)
	} else {
		end := res.Offset + len(res.Events)
		fmt.Fprintf(&b, "\nHistory (%d–%d of %d)\n", res.Offset+1, end, res.Total)
		writeHistoryEvents(&b, res.Events)
		if res.More {
			ev := res.Events[0]
			if ev.Op == core.OpSetTrack {
				fmt.Fprintf(&b, "Continue track history with the same --track and --offset %d\n", end)
			} else {
				fmt.Fprintf(&b, "Continue with history %s --offset %d\n", ev.Target, end)
			}
		}
	}
	_, err := io.WriteString(w, b.String())
	return err
}

func writeHistoryEvents(b *strings.Builder, events []core.Event) {
	for _, ev := range events {
		fmt.Fprintf(b, "  #%d %s %s by %s on %s", ev.Seq, ev.CreatedAt, ev.Op, ev.Actor, ev.Target)
		if ev.TargetVersion > 0 {
			fmt.Fprintf(b, " v%d", ev.TargetVersion)
		}
		writeChange(b, ev)
	}
}

func writeChange(b *strings.Builder, ev core.Event) {
	if detail := ev.ActionDetail(); detail != "" {
		fmt.Fprintf(b, " — %s", detail)
	}
	if c := ev.Change; c != nil {
		if c.Snapshot {
			b.WriteString(" [recovered snapshot, notes may carry over]")
		}
		if c.Note != "" {
			if ev.Op == core.OpReopen {
				b.WriteString(": ")
			} else {
				b.WriteString("\n    ")
			}
			b.WriteString(strings.ReplaceAll(c.Note, "\n", "\n    "))
		}
		if c.Truncated {
			b.WriteString("… [read history without --compact for the full note]")
		}
	}
	b.WriteByte('\n')
}
