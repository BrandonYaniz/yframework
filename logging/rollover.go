package logging

import (
	"compress/gzip"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/klauspost/compress/zstd"
)

// Compression identifies the archive compression algorithm for rolled-over logs.
type Compression string

const (
	CompressionZstd Compression = "zstd"
	CompressionGzip Compression = "gzip"
	CompressionNone Compression = "none"
)

// RotatingFileOptions configures a daily local-midnight + emergency size rotating log sink.
type RotatingFileOptions struct {
	Directory   string
	StreamName  string
	Compression Compression
	MaxBytes    int64
	Now         func() time.Time
}

// RotatingFileSink writes JSONL log streams with daily local-midnight rollover,
// emergency size rollover, atomic compressed archiving (.zst or .gz), and startup recovery.
type RotatingFileSink struct {
	mu          sync.Mutex
	dir         string
	streamName  string
	compression Compression
	maxBytes    int64
	now         func() time.Time

	file       *os.File
	activeDay  string
	bytesCount int64
	closed     bool
}

// NewRotatingFileSink opens or creates the active log file and recovers any interrupted archives.
func NewRotatingFileSink(opts RotatingFileOptions) (*RotatingFileSink, error) {
	if opts.Directory == "" {
		return nil, fmt.Errorf("log directory is required")
	}
	stream := opts.StreamName
	if stream == "" {
		stream = "application"
	}
	comp := opts.Compression
	if comp == "" {
		comp = CompressionZstd
	}
	nowFn := opts.Now
	if nowFn == nil {
		nowFn = time.Now
	}

	if err := os.MkdirAll(opts.Directory, 0o750); err != nil {
		return nil, fmt.Errorf("create log directory: %w", err)
	}

	s := &RotatingFileSink{
		dir:         opts.Directory,
		streamName:  stream,
		compression: comp,
		maxBytes:    opts.MaxBytes,
		now:         nowFn,
	}

	if err := s.recoverStartup(); err != nil {
		return nil, err
	}
	if err := s.openActive(nowFn()); err != nil {
		return nil, err
	}
	return s, nil
}

func (s *RotatingFileSink) activePath() string {
	return filepath.Join(s.dir, s.streamName+".log")
}

// NextLocalMidnight calculates the next server-local midnight using timezone rules
// rather than adding 24 hours (handling DST transitions accurately).
func NextLocalMidnight(t time.Time) time.Time {
	loc := t.Location()
	return time.Date(t.Year(), t.Month(), t.Day()+1, 0, 0, 0, 0, loc)
}

func (s *RotatingFileSink) recoverStartup() error {
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		return fmt.Errorf("read log directory for recovery: %w", err)
	}
	prefix := s.streamName + "-"
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		if !strings.HasPrefix(name, prefix) {
			continue
		}
		full := filepath.Join(s.dir, name)
		// Clean up interrupted .tmp archives without touching valid verified archives.
		if strings.HasSuffix(name, ".tmp") {
			_ = os.Remove(full)
			continue
		}
		// Compress any leftover uncompressed dated .jsonl archive.
		if strings.HasSuffix(name, ".jsonl") && s.compression != CompressionNone {
			_ = s.compressAndVerify(full)
		}
	}
	return nil
}

func (s *RotatingFileSink) openActive(now time.Time) error {
	path := s.activePath()
	// Check if an existing non-empty active file belongs to a previous local day.
	if info, err := os.Stat(path); err == nil && info.Size() > 0 {
		modDay := info.ModTime().In(now.Location()).Format("2006-01-02")
		today := now.Format("2006-01-02")
		if modDay != today {
			if err := s.archiveFile(path, modDay); err != nil {
				return err
			}
		}
	}

	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o640)
	if err != nil {
		return fmt.Errorf("open active log file: %w", err)
	}
	info, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return fmt.Errorf("stat active log file: %w", err)
	}
	s.file = f
	s.activeDay = now.Format("2006-01-02")
	s.bytesCount = info.Size()
	return nil
}

// Write appends p to the active log file, rolling over on local day change or size threshold.
func (s *RotatingFileSink) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return 0, io.ErrClosedPipe
	}

	now := s.now()
	today := now.Format("2006-01-02")
	needDayRoll := today != s.activeDay && s.bytesCount > 0
	needSizeRoll := s.maxBytes > 0 && s.bytesCount > 0 && (s.bytesCount+int64(len(p))) > s.maxBytes

	if needDayRoll || needSizeRoll {
		if err := s.rollLocked(now); err != nil {
			return 0, err
		}
	} else if today != s.activeDay {
		// Empty active file on a new day: do not archive empty logs.
		s.activeDay = today
	}

	n, err := s.file.Write(p)
	s.bytesCount += int64(n)
	return n, err
}

func (s *RotatingFileSink) rollLocked(now time.Time) error {
	if s.file != nil {
		_ = s.file.Sync()
		if err := s.file.Close(); err != nil {
			return err
		}
		s.file = nil
	}
	if err := s.archiveFile(s.activePath(), s.activeDay); err != nil {
		return err
	}
	return s.openActive(now)
}

func (s *RotatingFileSink) archiveFile(activePath, day string) error {
	info, err := os.Stat(activePath)
	if err != nil {
		return err
	}
	if info.Size() == 0 {
		// Never archive empty logs.
		return nil
	}
	uncompressed := s.uniqueArchivePath(day, ".jsonl")
	if err := os.Rename(activePath, uncompressed); err != nil {
		return fmt.Errorf("rename active log to archive: %w", err)
	}
	if s.compression == CompressionNone {
		return nil
	}
	return s.compressAndVerify(uncompressed)
}

func (s *RotatingFileSink) uniqueArchivePath(day, ext string) string {
	base := filepath.Join(s.dir, fmt.Sprintf("%s-%s", s.streamName, day))
	candidate := base + ext
	if !exists(candidate) && !exists(candidate+".zst") && !exists(candidate+".gz") {
		return candidate
	}
	for seq := 1; ; seq++ {
		c := fmt.Sprintf("%s-%d%s", base, seq, ext)
		if !exists(c) && !exists(c+".zst") && !exists(c+".gz") {
			return c
		}
	}
}

func (s *RotatingFileSink) compressAndVerify(uncompressedPath string) error {
	var finalPath string
	switch s.compression {
	case CompressionZstd:
		finalPath = uncompressedPath + ".zst"
	case CompressionGzip:
		finalPath = uncompressedPath + ".gz"
	default:
		return nil
	}
	tmpPath := finalPath + ".tmp"

	src, err := os.Open(uncompressedPath)
	if err != nil {
		return err
	}
	dst, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o640)
	if err != nil {
		_ = src.Close()
		return err
	}

	var copyErr error
	switch s.compression {
	case CompressionZstd:
		enc, err := zstd.NewWriter(dst, zstd.WithEncoderLevel(zstd.SpeedDefault))
		if err != nil {
			copyErr = err
		} else {
			if _, err := io.Copy(enc, src); err != nil {
				copyErr = err
			}
			if err := enc.Close(); err != nil && copyErr == nil {
				copyErr = err
			}
		}
	case CompressionGzip:
		gz := gzip.NewWriter(dst)
		if _, err := io.Copy(gz, src); err != nil {
			copyErr = err
		}
		if err := gz.Close(); err != nil && copyErr == nil {
			copyErr = err
		}
	}

	_ = src.Close()
	if copyErr == nil {
		copyErr = dst.Sync()
	}
	if err := dst.Close(); err != nil && copyErr == nil {
		copyErr = err
	}
	if copyErr != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("compress log archive: %w", copyErr)
	}

	if err := s.verifyCompressed(tmpPath); err != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("verify compressed log archive: %w", err)
	}

	if err := os.Rename(tmpPath, finalPath); err != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("atomic rename log archive: %w", err)
	}
	return os.Remove(uncompressedPath)
}

func (s *RotatingFileSink) verifyCompressed(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()

	switch s.compression {
	case CompressionZstd:
		dec, err := zstd.NewReader(f)
		if err != nil {
			return err
		}
		defer dec.Close()
		_, err = io.Copy(io.Discard, dec)
		return err
	case CompressionGzip:
		gz, err := gzip.NewReader(f)
		if err != nil {
			return err
		}
		defer gz.Close()
		_, err = io.Copy(io.Discard, gz)
		return err
	default:
		return nil
	}
}

func (s *RotatingFileSink) Flush() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.file == nil {
		return nil
	}
	return s.file.Sync()
}

func (s *RotatingFileSink) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil
	}
	s.closed = true
	if s.file == nil {
		return nil
	}
	_ = s.file.Sync()
	err := s.file.Close()
	s.file = nil
	return err
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}
