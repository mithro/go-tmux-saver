package snapshot

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// Issue #62 (a): two saves that compute the same snapshot name must both be
// kept. A host with no RTC stamps its first saves with the same fallback time
// on every boot, so the second Promote used to fail with "file exists" and the
// newer state was lost entirely.
func TestPromoteKeepsBothSnapshotsWhenTheNameIsTaken(t *testing.T) {
	gz, _ := LookupCodec("gzip")
	st := &Store{Dir: t.TempDir(), Codec: gz}
	if err := st.EnsureDir(); err != nil {
		t.Fatal(err)
	}
	ts := time.Date(2026, 2, 6, 18, 39, 45, 0, time.UTC)

	first, err := st.Stage(twoPaneSnap(ts), map[string][]byte{"s_0_0": []byte("old-a"), "s_0_1": []byte("old-b")})
	if err != nil {
		t.Fatal(err)
	}
	dir1, err := first.Promote()
	if err != nil {
		t.Fatal(err)
	}

	second, err := st.Stage(twoPaneSnap(ts), map[string][]byte{"s_0_0": []byte("new-a"), "s_0_1": []byte("new-b")})
	if err != nil {
		t.Fatal(err)
	}
	dir2, err := second.Promote()
	if err != nil {
		t.Fatalf("second Promote: %v (issue #62: a name collision must not fail the save)", err)
	}
	if dir2 == dir1 {
		t.Fatalf("both saves landed in %s; the newer state overwrote the older one", dir1)
	}

	for _, want := range []struct{ dir, body string }{{dir1, "old-a"}, {dir2, "new-a"}} {
		snap, err := st.Load(want.dir)
		if err != nil {
			t.Fatalf("Load(%s): %v", want.dir, err)
		}
		got, err := st.ReadContent(want.dir, snap.Sessions[0].Windows[0].Panes[0])
		if err != nil || string(got) != want.body {
			t.Fatalf("%s pane 0 = %q, %v; want %q", filepath.Base(want.dir), got, err, want.body)
		}
	}

	last, lastDir, err := st.Last()
	if err != nil || lastDir != dir2 || last == nil {
		t.Fatalf("Last = %v %s %v; want the second save %s", last, lastDir, err, dir2)
	}
	if _, err := os.Stat(filepath.Join(st.Dir, "snap-20260206T183945Z")); err != nil {
		t.Fatalf("first snapshot is gone: %v", err)
	}
}

// A collision name must stay parseable, so retention still counts it: an
// unparseable name would be invisible to listSnaps and never pruned.
func TestSnapTimeReadsACollisionSuffix(t *testing.T) {
	want := time.Date(2026, 8, 22, 11, 0, 0, 0, time.UTC)
	for _, name := range []string{"snap-20260822T110000Z", "snap-20260822T110000Z-2", "snap-20260822T110000Z-10"} {
		got, ok := snapTime(name)
		if !ok || !got.Equal(want) {
			t.Errorf("snapTime(%q) = %v, %v; want %v, true", name, got, ok, want)
		}
	}
	for _, bad := range []string{"snap-20260822T110000Z-", "snap-20260822T110000Z-x", "snap-nope", "events.log"} {
		if _, ok := snapTime(bad); ok {
			t.Errorf("snapTime(%q) accepted a name that is not a snapshot", bad)
		}
	}
	dir := t.TempDir()
	for _, n := range []string{"snap-20260822T110000Z", "snap-20260822T110000Z-2"} {
		if err := os.MkdirAll(filepath.Join(dir, n), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if got := listSnaps(dir); len(got) != 2 {
		t.Fatalf("listSnaps = %v; want both snapshots, including the collision suffix", got)
	}
}
