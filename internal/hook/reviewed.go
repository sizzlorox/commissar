package hook

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/sizzlorox/commissar/internal/transcript"
)

// unreviewed cuts the turn down to what happened since the last review of it.
// A turn can stop many times (background tasks wake the agent without a new
// prompt); each stop judges only the work after the one before. written is how
// many of the turn's events the transcript itself holds: the closing message the
// hook adds when the transcript lags is not counted, so the next read, which has
// it, does not skip real work. fresh is false when nothing is new.
func (c Config) unreviewed(session string, t transcript.Turn, written int) (rest transcript.Turn, fresh bool) {
	p := c.logFile(session, ".reviewed")
	key := t.Time.UTC().Format("2006-01-02T15:04:05.000000000Z")
	seen := 0
	if b, err := os.ReadFile(p); err == nil {
		var at string
		var n int
		if _, err := fmt.Sscanf(string(b), "%s %d", &at, &n); err == nil && at == key && n <= written {
			seen = n
		}
	}
	if seen > 0 && seen >= written {
		return t, false
	}
	_ = os.MkdirAll(filepath.Dir(p), 0o700)
	_ = os.WriteFile(p, fmt.Appendf(nil, "%s %d\n", key, written), 0o600)
	t.Events = t.Events[seen:]
	return t, true
}
