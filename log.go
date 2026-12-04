package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"sync"
	"time"
)

type logEntry struct {
	Time     string `json:"t"`
	FileID   string `json:"id"`
	Name     string `json:"name"`
	OrigSize int64  `json:"orig"`
	NewSize  int    `json:"new,omitempty"`
	MD5      string `json:"md5,omitempty"`
	Target   int    `json:"target,omitempty"`
	Strategy string `json:"strategy,omitempty"`
	Skipped  string `json:"skipped,omitempty"`
	Error    string `json:"error,omitempty"`
	DryRun   bool   `json:"dry,omitempty"`
}

// Legacy rows only recorded sizes and the tool's default target was 600 KiB.
func (e logEntry) matches(checksum string, size int64, target int) bool {
	if e.Target > 0 {
		return e.Target == target && checksum != "" && checksum == e.MD5
	}
	expected := int64(e.NewSize)
	if e.Skipped != "" {
		expected = e.OrigSize
	}
	return target == 600*1024 && expected > 0 && size == expected
}

type progressLog struct {
	mu sync.Mutex
	f  *os.File
}

func openLog(path string) (*progressLog, error) {
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	// Separate the next entry from a partial JSON line left by a crash.
	info, err := f.Stat()
	if err == nil && info.Size() > 0 {
		var last [1]byte
		_, err = f.ReadAt(last[:], info.Size()-1)
		if err == nil && last[0] != '\n' {
			_, err = f.WriteString("\n")
		}
	}
	if err != nil {
		f.Close()
		return nil, err
	}
	return &progressLog{f: f}, nil
}

func (l *progressLog) Close() error {
	if l == nil || l.f == nil {
		return nil
	}
	return l.f.Close()
}

func (l *progressLog) write(e logEntry) error {
	e.Time = time.Now().UTC().Format(time.RFC3339)
	l.mu.Lock()
	defer l.mu.Unlock()
	enc := json.NewEncoder(l.f)
	return enc.Encode(e)
}

// loadProcessed returns the set of file IDs that previously completed
// successfully, including files skipped for lack of savings. Errors and dry-run
// rows are kept out so re-runs retry them.
func loadProcessed(path string) (map[string]logEntry, error) {
	out := map[string]logEntry{}
	f, err := os.Open(path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return out, nil
		}
		return nil, err
	}
	defer func() { _ = f.Close() }()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64*1024), 1024*1024)
	for sc.Scan() {
		var e logEntry
		if err := json.Unmarshal(sc.Bytes(), &e); err != nil {
			continue
		}
		if e.Error != "" || e.DryRun {
			continue
		}
		if e.FileID == "" {
			continue
		}
		out[e.FileID] = e
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("scan log: %w", err)
	}
	return out, nil
}
