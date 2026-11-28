package provider

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

// stalePackageServer answers package reads with position 1 for the first
// staleReads requests and position 2 after that, counting every read.
func stalePackageServer(t *testing.T, staleReads int64, reads *atomic.Int64) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		position := 2
		if reads.Add(1) <= staleReads {
			position = 1
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"object":"package","id":"pkg1","lookup_key":"monthly","display_name":"Monthly","position":%d}`, position)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func withoutPackagePositionReadDelays(t *testing.T) {
	t.Helper()
	saved := packagePositionReadDelays
	packagePositionReadDelays = make([]time.Duration, len(saved))
	t.Cleanup(func() { packagePositionReadDelays = saved })
}

func TestReadPackagePositionRetriesUntilPositionMatches(t *testing.T) {
	withoutPackagePositionReadDelays(t)
	var reads atomic.Int64
	client := clientFor(t, stalePackageServer(t, 2, &reads))

	pkg, err := readPackagePosition(context.Background(), client, "proj1", "pkg1", 2)
	if err != nil {
		t.Fatalf("readPackagePosition: %v", err)
	}
	if pkg.Position == nil || *pkg.Position != 2 {
		t.Errorf("position = %s, want 2", int64OrNull(pkg.Position))
	}
	if got := reads.Load(); got != 3 {
		t.Errorf("made %d reads, want 3 (two stale, then the match)", got)
	}
}

func TestReadPackagePositionGivesUpAfterBoundedReads(t *testing.T) {
	withoutPackagePositionReadDelays(t)
	var reads atomic.Int64
	client := clientFor(t, stalePackageServer(t, 1000, &reads))

	pkg, err := readPackagePosition(context.Background(), client, "proj1", "pkg1", 2)
	if err != nil {
		t.Fatalf("readPackagePosition: %v", err)
	}
	if pkg.Position == nil || *pkg.Position != 1 {
		t.Errorf("position = %s, want the last read's stale 1", int64OrNull(pkg.Position))
	}
	if got, want := reads.Load(), int64(len(packagePositionReadDelays)); got != want {
		t.Errorf("made %d reads, want %d", got, want)
	}
}
