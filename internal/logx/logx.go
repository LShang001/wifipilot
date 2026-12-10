package logx

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"wifipilot/internal/policy"
)

// maxSize is the size at which the log file is rotated. It is a variable so
// tests can lower the threshold.
var maxSize int64 = 5 << 20

// reopenInterval throttles reopen attempts after a failed rotation, so a
// broken log file does not turn every single write into a failing open.
var reopenInterval = time.Second

// openFile opens the log file for appending. It is a variable so tests can
// inject open failures.
var openFile = func(path string) (*os.File, error) {
	return os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
}

// Logger appends JSON lines to a file and rotates it by size. It never writes
// response bodies, headers or credentials: only the fields the caller passes.
type Logger struct {
	mu   sync.Mutex
	path string
	f    *os.File
	size int64

	closed  bool      // set by Close; stops further writes and reopens
	lastErr error     // last reopen failure, cleared once the file is back
	dropped int       // records lost while the file was unavailable
	lastTry time.Time // last reopen attempt

	rotateFailedAt time.Time // last failed rotation, throttles retries
}

// New opens the log file. An empty path yields a logger that discards writes.
func New(path string) (*Logger, error) {
	if path == "" {
		return &Logger{}, nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	f, err := openFile(path)
	if err != nil {
		return nil, err
	}
	st, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, err
	}
	return &Logger{path: path, f: f, size: st.Size()}, nil
}

// Write appends one record. If the file became unavailable (a failed
// rotation), the write is retried after a short delay; records lost in the
// meantime are reported once the file is back.
func (l *Logger) Write(rec map[string]any) {
	if l == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.path == "" || l.closed {
		return
	}
	if l.f == nil {
		if !l.reopen() {
			l.dropped++
			return
		}
		l.reportRecovered()
		if l.f == nil {
			l.dropped++
			return
		}
	}
	l.append(rec)
}

// append writes one record to the current file and rotates it when the size
// limit is exceeded. The caller must hold the lock.
func (l *Logger) append(rec map[string]any) {
	if l.f == nil {
		return
	}
	rec["time"] = time.Now().Format(time.RFC3339Nano)
	b, err := json.Marshal(rec)
	if err != nil {
		return
	}
	b = append(b, '\n')
	n, err := l.f.Write(b)
	if err != nil {
		// 写失败（磁盘满、句柄失效）不能静默：丢掉句柄让下一次写入走重开路径，
		// 丢一条记一条，恢复后把丢了多少条补记进日志。
		l.f.Close()
		l.f = nil
		l.dropped++
		l.lastErr = err
		return
	}
	l.size += int64(n)
	if l.size > maxSize {
		// 轮转失败后节流一分钟，避免每条记录都重走一遍开关句柄。
		if !l.rotateFailedAt.IsZero() && time.Since(l.rotateFailedAt) < reopenInterval {
			return
		}
		l.rotate()
	}
}

// rotate renames the current file and starts a new one. A failed reopen is
// remembered instead of leaving the logger in a state where writes are lost
// silently: the next Write retries.
func (l *Logger) rotate() {
	if l.f != nil {
		l.f.Close()
		l.f = nil
	}
	for i := 2; i >= 1; i-- {
		os.Rename(fmt.Sprintf("%s.%d", l.path, i), fmt.Sprintf("%s.%d", l.path, i+1))
	}
	if err := os.Rename(l.path, l.path+".1"); err != nil {
		// Windows 上日志文件被别的进程占着时改名会失败。继续往原文件追加，
		// 记下错误并节流一分钟，否则每条记录都会重走一遍「关句柄→改名→重开」。
		l.lastErr = err
		l.rotateFailedAt = time.Now()
		if f, err := openFile(l.path); err == nil {
			if st, err := f.Stat(); err == nil {
				l.f = f
				l.size = st.Size()
				return
			}
			f.Close()
		}
		return
	}
	l.rotateFailedAt = time.Time{}
	l.size = 0
	l.lastTry = time.Now()
	f, err := openFile(l.path)
	if err != nil {
		l.lastErr = err
		return
	}
	st, err := f.Stat()
	if err != nil {
		f.Close()
		l.lastErr = err
		return
	}
	l.f = f
	l.size = st.Size()
}

// reopen tries to open the log file again after a failed rotation. It reports
// whether the file is usable. The caller must hold the lock.
func (l *Logger) reopen() bool {
	if l.path == "" || l.closed {
		return false
	}
	now := time.Now()
	if !l.lastTry.IsZero() && now.Sub(l.lastTry) < reopenInterval {
		return false
	}
	l.lastTry = now
	f, err := openFile(l.path)
	if err != nil {
		l.lastErr = err
		return false
	}
	st, err := f.Stat()
	if err != nil {
		f.Close()
		l.lastErr = err
		return false
	}
	l.f = f
	l.size = st.Size()
	return true
}

// reportRecovered writes the note about the records lost while the file was
// unavailable and clears the error state. The caller must hold the lock.
func (l *Logger) reportRecovered() {
	if l.lastErr == nil {
		l.dropped = 0
		return
	}
	msg := fmt.Sprintf("log reopen failed; dropped %d records: %v", l.dropped, l.lastErr)
	l.lastErr = nil
	l.dropped = 0
	l.append(map[string]any{"kind": "log_error", "message": msg})
}

// Err returns the error that is currently preventing logging, or nil when the
// logger is healthy.
func (l *Logger) Err() error {
	if l == nil {
		return nil
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.lastErr
}

// Event logs one policy event.
func (l *Logger) Event(e policy.Event) {
	l.Write(map[string]any{
		"kind":    e.Kind,
		"ssid":    e.SSID,
		"target":  e.Target,
		"health":  e.Health.String(),
		"trigger": string(e.Trigger),
		"message": e.Message,
	})
}

// Close releases the file.
func (l *Logger) Close() error {
	if l == nil {
		return nil
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed {
		return nil
	}
	l.closed = true
	if l.f == nil {
		return nil
	}
	err := l.f.Close()
	l.f = nil
	return err
}
