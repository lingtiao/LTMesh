package manage

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

var redactPattern = regexp.MustCompile(`(?i)\b(private[_-]?key|session[_-]?key|e2e[_-]?key|secret|password|token|authorization)\b\s*[:=]\s*[^\s,;]+`)

type redactor struct {
	secrets []*regexp.Regexp
}

func newRedactor(secrets []string) *redactor {
	r := &redactor{}
	for _, secret := range secrets {
		secret = strings.TrimSpace(secret)
		if secret == "" {
			continue
		}
		pattern := regexp.MustCompile(`(?i)` + regexp.QuoteMeta(secret))
		r.secrets = append(r.secrets, pattern)
	}
	return r
}

func (r *redactor) redact(line string) string {
	if r == nil {
		return redactPattern.ReplaceAllString(line, "$1=[REDACTED]")
	}
	line = redactPattern.ReplaceAllString(line, "$1=[REDACTED]")
	for _, pattern := range r.secrets {
		line = pattern.ReplaceAllString(line, "[REDACTED]")
	}
	return line
}

func logLevel(message string) string {
	lower := strings.ToLower(message)
	for _, marker := range []string{"error", "failed", "fatal", "panic", "timeout", "unavailable", "denied", "refused", "invalid"} {
		if strings.Contains(lower, marker) {
			return "error"
		}
	}
	for _, marker := range []string{"warn", "fallback", "restart required", "changing"} {
		if strings.Contains(lower, marker) {
			return "warn"
		}
	}
	return "info"
}

// LogRing is a bounded, thread-safe in-memory log buffer with secret
// redaction. It implements io.Writer for use with the standard logger.
type LogRing struct {
	mu      sync.Mutex
	entries []LogEntry
	max     int
	pending string
	red     *redactor
}

// NewLogRing creates a log ring. secrets are exact strings (for example the
// local identity's private key hex) that must never appear in log output.
func NewLogRing(maxEntries int, secrets ...string) *LogRing {
	if maxEntries <= 0 {
		maxEntries = 1000
	}
	return &LogRing{max: maxEntries, red: newRedactor(secrets)}
}

// Write splits a logger write into lines and stores redacted entries.
func (r *LogRing) Write(p []byte) (int, error) {
	if r == nil {
		return len(p), nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.pending += string(p)
	for {
		index := strings.IndexByte(r.pending, '\n')
		if index < 0 {
			break
		}
		line := strings.TrimRight(r.pending[:index], "\r")
		r.pending = r.pending[index+1:]
		r.addLocked(line)
	}
	if len(r.pending) > 16384 {
		r.addLocked(r.pending)
		r.pending = ""
	}
	return len(p), nil
}

func (r *LogRing) addLocked(line string) {
	if strings.TrimSpace(line) == "" {
		return
	}
	line = r.red.redact(line)
	r.entries = append(r.entries, LogEntry{Time: time.Now(), Level: logLevel(line), Message: line})
	if len(r.entries) > r.max {
		copy(r.entries, r.entries[len(r.entries)-r.max:])
		r.entries = r.entries[:r.max]
	}
}

// Entries returns the most recent entries, oldest first. level is "all",
// "info", "warn", or "error"; warn includes warnings/errors.
func (r *LogRing) Entries(level string, limit int) []LogEntry {
	if r == nil {
		return []LogEntry{}
	}
	if limit <= 0 {
		limit = 200
	}
	if limit > 1000 {
		limit = 1000
	}
	level = strings.ToLower(strings.TrimSpace(level))
	r.mu.Lock()
	defer r.mu.Unlock()
	filtered := make([]LogEntry, 0, len(r.entries))
	for _, entry := range r.entries {
		switch level {
		case "", "all":
			filtered = append(filtered, entry)
		case "info":
			if entry.Level == "info" {
				filtered = append(filtered, entry)
			}
		case "warn":
			if entry.Level == "warn" || entry.Level == "error" {
				filtered = append(filtered, entry)
			}
		case "error":
			if entry.Level == "error" {
				filtered = append(filtered, entry)
			}
		}
	}
	if len(filtered) > limit {
		filtered = filtered[len(filtered)-limit:]
	}
	return filtered
}

// OpenRotatingLog opens a 0600 append-only log with bounded size and a small
// number of rotated backups. Each write is redacted before reaching disk.
func OpenRotatingLog(path string, maxBytes int64, backups int, secrets ...string) (io.WriteCloser, error) {
	if strings.TrimSpace(path) == "" {
		return nil, fmt.Errorf("log path is required")
	}
	if maxBytes <= 0 {
		maxBytes = 2 << 20
	}
	if backups < 0 {
		backups = 0
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, fmt.Errorf("create log directory: %w", err)
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, fmt.Errorf("open log file: %w", err)
	}
	_ = os.Chmod(path, 0o600)
	info, err := file.Stat()
	if err != nil {
		_ = file.Close()
		return nil, err
	}
	return &rotatingLog{
		path: path, file: file, size: info.Size(),
		maxBytes: maxBytes, backups: backups, red: newRedactor(secrets),
	}, nil
}

type rotatingLog struct {
	mu       sync.Mutex
	path     string
	file     *os.File
	size     int64
	maxBytes int64
	backups  int
	red      *redactor
	closed   bool
}

func (l *rotatingLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed {
		return 0, os.ErrClosed
	}
	text := l.red.redact(string(p))
	if l.size > 0 && l.size+int64(len(text)) > l.maxBytes {
		if err := l.rotateLocked(); err != nil {
			return 0, err
		}
	}
	n, err := l.file.WriteString(text)
	l.size += int64(n)
	return n, err
}

func (l *rotatingLog) rotateLocked() error {
	if err := l.file.Close(); err != nil {
		return err
	}
	if l.backups > 0 {
		oldest := fmt.Sprintf("%s.%d", l.path, l.backups)
		_ = os.Remove(oldest)
		for i := l.backups - 1; i >= 1; i-- {
			_ = os.Rename(fmt.Sprintf("%s.%d", l.path, i), fmt.Sprintf("%s.%d", l.path, i+1))
		}
		_ = os.Remove(fmt.Sprintf("%s.1", l.path))
		_ = os.Rename(l.path, fmt.Sprintf("%s.1", l.path))
	} else {
		_ = os.Remove(l.path)
	}
	file, err := os.OpenFile(l.path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_ = os.Chmod(l.path, 0o600)
	l.file = file
	l.size = 0
	return nil
}

func (l *rotatingLog) Close() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed {
		return nil
	}
	l.closed = true
	return l.file.Close()
}
