package logx

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// readRecords parses a JSON Lines file into records.
func readRecords(t *testing.T, path string) []map[string]any {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	var recs []map[string]any
	for _, line := range strings.Split(strings.TrimRight(string(b), "\n"), "\n") {
		if line == "" {
			continue
		}
		var m map[string]any
		if err := json.Unmarshal([]byte(line), &m); err != nil {
			t.Fatalf("invalid JSON line %q: %v", line, err)
		}
		recs = append(recs, m)
	}
	return recs
}

func TestWriteProducesJSONLines(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "app.log")
	l, err := New(path)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	for i := 0; i < 3; i++ {
		l.Write(map[string]any{"kind": "test", "seq": i})
	}
	if err := l.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	recs := readRecords(t, path)
	if len(recs) != 3 {
		t.Fatalf("expected 3 records, got %d", len(recs))
	}
	for i, rec := range recs {
		ts, ok := rec["time"].(string)
		if !ok || ts == "" {
			t.Fatalf("record %d has no time field: %v", i, rec)
		}
		if _, err := time.Parse(time.RFC3339Nano, ts); err != nil {
			t.Fatalf("record %d has a bad time %q: %v", i, ts, err)
		}
		if rec["seq"] != float64(i) {
			t.Fatalf("record %d has seq %v", i, rec["seq"])
		}
	}
	if l.Err() != nil {
		t.Fatalf("unexpected error: %v", l.Err())
	}
}

func TestRotateCreatesBackups(t *testing.T) {
	orig := maxSize
	maxSize = 1024
	t.Cleanup(func() { maxSize = orig })

	dir := t.TempDir()
	path := filepath.Join(dir, "app.log")
	l, err := New(path)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer l.Close()

	pad := strings.Repeat("x", 100)
	seq := 0
	for {
		l.Write(map[string]any{"seq": seq, "pad": pad})
		if _, err := os.Stat(path + ".1"); err == nil {
			break
		}
		seq++
		if seq > 500 {
			t.Fatal("rotation never happened")
		}
	}
	rotated := seq
	for i := 0; i < 2; i++ {
		seq++
		l.Write(map[string]any{"seq": seq})
	}

	old := readRecords(t, path+".1")
	if len(old) != rotated+1 {
		t.Fatalf("expected %d old records in %s.1, got %d", rotated+1, path, len(old))
	}
	for i, rec := range old {
		if rec["seq"] != float64(i) {
			t.Fatalf("old record %d has seq %v", i, rec["seq"])
		}
	}

	fresh := readRecords(t, path)
	if len(fresh) != 2 {
		t.Fatalf("expected 2 new records in %s, got %d", path, len(fresh))
	}
	if fresh[0]["seq"] != float64(rotated+1) || fresh[1]["seq"] != float64(rotated+2) {
		t.Fatalf("new records are not the ones written after the rotation: %v", fresh)
	}
}

func TestRotateClosesOldHandle(t *testing.T) {
	orig := maxSize
	maxSize = 1024
	t.Cleanup(func() { maxSize = orig })

	dir := t.TempDir()
	path := filepath.Join(dir, "app.log")
	l, err := New(path)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer l.Close()

	l.mu.Lock()
	old := l.f
	l.mu.Unlock()
	if old == nil {
		t.Fatal("expected an open file handle")
	}

	l.Write(map[string]any{"seq": 0, "pad": strings.Repeat("x", 1200)})
	if _, err := os.Stat(path + ".1"); err != nil {
		t.Fatalf("rotation did not happen: %v", err)
	}
	if _, err := old.Write([]byte("x")); err == nil {
		t.Fatal("expected the old handle to be closed after rotation")
	}
	l.mu.Lock()
	cur := l.f
	l.mu.Unlock()
	if cur == old {
		t.Fatal("expected a new file handle after rotation")
	}
	if l.Err() != nil {
		t.Fatalf("unexpected error after rotation: %v", l.Err())
	}
}

func TestReopenFailureRecovers(t *testing.T) {
	origOpen, origInterval, origMax := openFile, reopenInterval, maxSize
	t.Cleanup(func() {
		openFile, reopenInterval, maxSize = origOpen, origInterval, origMax
	})

	openErr := errors.New("open failed")
	failing := false
	calls := 0
	openFile = func(p string) (*os.File, error) {
		calls++
		if failing {
			return nil, openErr
		}
		return origOpen(p)
	}
	maxSize = 512
	reopenInterval = time.Second

	dir := t.TempDir()
	path := filepath.Join(dir, "app.log")
	l, err := New(path)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer l.Close()

	// A write past the limit rotates the file; the reopen fails.
	failing = true
	l.Write(map[string]any{"seq": 0, "pad": strings.Repeat("x", 600)})
	if _, err := os.Stat(path + ".1"); err != nil {
		t.Fatalf("rotation did not happen: %v", err)
	}
	if l.Err() == nil {
		t.Fatal("expected an error after the failed reopen")
	}

	// Records written while the file is gone are dropped, and the retry is
	// throttled so every write does not hit the disk.
	for i := 1; i <= 3; i++ {
		l.Write(map[string]any{"seq": i})
	}
	if calls != 2 {
		t.Fatalf("expected the reopen to be throttled, got %d open calls", calls)
	}
	if l.Err() == nil {
		t.Fatal("expected an error while the file is unavailable")
	}
	if b, err := os.ReadFile(path); err == nil && len(b) != 0 {
		t.Fatalf("expected no records in %s, got %d bytes", path, len(b))
	}

	// The file comes back: the loss is reported first, then the record.
	failing = false
	reopenInterval = 0
	l.Write(map[string]any{"seq": 4})
	if l.Err() != nil {
		t.Fatalf("expected the logger to recover, got %v", l.Err())
	}
	recs := readRecords(t, path)
	if len(recs) != 2 {
		t.Fatalf("expected the recovery note and one record, got %d: %v", len(recs), recs)
	}
	note := recs[0]
	if note["kind"] != "log_error" {
		t.Fatalf("expected kind log_error, got %v", note["kind"])
	}
	msg, _ := note["message"].(string)
	if !strings.Contains(msg, "dropped 3 records") {
		t.Fatalf("unexpected message %q", msg)
	}
	if !strings.Contains(msg, openErr.Error()) {
		t.Fatalf("message %q does not name the cause", msg)
	}
	if recs[1]["seq"] != float64(4) {
		t.Fatalf("expected seq 4, got %v", recs[1]["seq"])
	}

	// The counter is cleared, so no second note is written.
	l.Write(map[string]any{"seq": 5})
	recs = readRecords(t, path)
	if len(recs) != 3 {
		t.Fatalf("expected 3 records, got %d: %v", len(recs), recs)
	}
}

func TestNewEmptyPathDiscards(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	l, err := New("")
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if l == nil {
		t.Fatal("expected a logger")
	}
	l.Write(map[string]any{"kind": "test"})
	if l.Err() != nil {
		t.Fatalf("unexpected error: %v", l.Err())
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read dir: %v", err)
	}
	if len(entries) != 0 {
		t.Fatalf("expected no files, got %v", entries)
	}
}

func TestWriteAfterClose(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "app.log")
	l, err := New(path)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	l.Write(map[string]any{"seq": 0})
	if err := l.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	l.Write(map[string]any{"seq": 1})
	if err := l.Close(); err != nil {
		t.Fatalf("second Close: %v", err)
	}
	recs := readRecords(t, path)
	if len(recs) != 1 {
		t.Fatalf("expected 1 record, got %d", len(recs))
	}
}
