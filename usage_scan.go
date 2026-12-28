package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/klauspost/compress/zstd"
)

type usageIndex struct {
	book            priceBook
	orca            orcaCache
	watch           map[string]bool
	modelFiles      map[string]bool
	db              *usageDB
	home            string
	config          UsageConfig
	events          map[string]usageRecord
	cursors         map[string]usageCursor
	files, problems int
}

func initIndex(dir, home string) (*usageIndex, error) {
	db, err := openUsageDB(dir)
	if err != nil {
		return nil, err
	}
	u := &usageIndex{db: db, home: home, config: defaultUsage(), events: map[string]usageRecord{}, cursors: map[string]usageCursor{}}
	for k, read := range map[string]func(string, []byte) error{
		"config": func(_ string, b []byte) error {
			if err := json.Unmarshal(b, &u.config); err != nil {
				return err
			}
			var legacy struct{ AutoRate *bool }
			if err := json.Unmarshal(b, &legacy); err != nil {
				return err
			}
			if legacy.AutoRate == nil && u.config.Rate != 7 {
				u.config.AutoRate = false
			}
			return nil
		},
		"cursor": func(id string, b []byte) error {
			var c usageCursor
			err := json.Unmarshal(b, &c)
			u.cursors[id] = c
			return err
		},
		"event": func(id string, b []byte) error {
			var r usageRecord
			err := json.Unmarshal(b, &r)
			u.events[id] = r
			return err
		},
	} {
		if db.read(k, read) != nil {
			db.close()
			return nil, errIndex
		}
	}
	if !u.config.valid() {
		db.close()
		return nil, errIndex
	}
	u.loadRates()
	return u, nil
}
func (u *usageIndex) save(cfg UsageConfig, clear bool) error {
	if clear {
		cfg.Paused = true
		cfg.Projects = map[string]ProjectRule{}
		cfg.Orca.Rules = nil
		cfg.Orca.Aliases = nil
	}
	if !cfg.valid() {
		return errors.New("请检查监测目录、汇率、单价、模型别名、项目合并和 Orca 设置")
	}
	next := u.book
	if clear {
		next.History = nil
	} else {
		now := time.Now()
		names := u.priceNames(u.config)
		for model := range cfg.Prices {
			names[model] = true
		}
		for model := range cfg.PriceAliases {
			names[model] = true
		}
		next.record(names, u.config, now)
		next.record(names, cfg, now)
	}
	if e := u.db.write(clear, func(put dbWrite) error {
		if e := put("config", "settings", cfg); e != nil {
			return e
		}
		if clear {
			if e := put("rates", "catalog", next.Cards); e != nil {
				return e
			}
			return put("rates", "status", next.priceStatus)
		}
		return put("rates", "history", next.History)
	}); e != nil {
		return e
	}
	u.config = cfg
	u.book = next
	if clear {
		u.cursors = map[string]usageCursor{}
		u.events = map[string]usageRecord{}
		u.files = 0
		u.problems = 0
	}
	return nil
}
func (u *usageIndex) sources() ([]string, int) {
	var dirs, files []string
	var problems int
	if u.config.Codex {
		dirs = append(dirs, "~/.codex/sessions", "~/.codex/archived_sessions")
	}
	if u.config.Claude {
		dirs = append(dirs, "~/.claude/projects")
	}
	n := len(dirs)
	for _, home := range u.config.CodexHomes {
		if strings.HasPrefix(home, "~/") {
			home = filepath.Join(u.home, home[2:])
		}
		for _, sub := range []string{"sessions", "archived_sessions"} {
			d := filepath.Join(home, sub)
			if sub == "archived_sessions" {
				if _, err := os.Lstat(d); os.IsNotExist(err) {
					continue
				}
			}
			dirs = append(dirs, d)
		}
	}
	dirs = append(dirs, u.config.Paths...)
	seen := map[string]bool{}
	for i, path := range dirs {
		if strings.HasPrefix(path, "~/") {
			path = filepath.Join(u.home, path[2:])
		}
		path = filepath.Clean(path)
		info, err := os.Lstat(path)
		if err != nil || !info.IsDir() {
			if i >= n || !os.IsNotExist(err) {
				problems++
			}
			continue
		}
		filepath.WalkDir(path, func(p string, d fs.DirEntry, e error) error {
			if e != nil {
				problems++
				return nil
			}
			if d.IsDir() {
				if d.Name() == ".git" || d.Name() == "node_modules" {
					return filepath.SkipDir
				}
				return nil
			}
			if !d.Type().IsRegular() || seen[p] || (!strings.HasSuffix(p, ".jsonl") && !strings.HasSuffix(p, ".jsonl.zst")) {
				return nil
			}
			seen[p] = true
			if strings.HasSuffix(p, ".zst") && seen[strings.TrimSuffix(p, ".zst")] {
				return nil
			}
			files = append(files, p)
			return nil
		})
	}
	return files, problems
}

func tailMark(f *os.File, pos int64) string {
	if pos <= 0 {
		return ""
	}
	b := make([]byte, min(pos, 1024))
	if _, err := f.ReadAt(b, pos-int64(len(b))); err != nil {
		return ""
	}
	return identity(b)
}

// Parse a bounded snapshot of a file. Keep the offset before an unfinished
// last line so the next append can complete it, even across a restart.
func readUsageFile(path string, prev usageCursor, force bool, roots rootCache) (usageCursor, map[string]usageRecord, error) {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() {
		return prev, nil, errIndex
	}
	force = force || !prev.IndexedModels || !prev.IndexedRates
	size, stamp := info.Size(), info.ModTime().UnixNano()
	ino := uint64(info.Sys().(*syscall.Stat_t).Ino)
	if !force && prev.Inode == ino && prev.Size == size && prev.Modified == stamp {
		return prev, nil, nil
	}
	f, err := os.Open(path)
	if err != nil {
		return prev, nil, err
	}
	defer f.Close()
	actual, err := f.Stat()
	if err != nil || !os.SameFile(info, actual) {
		return prev, nil, errIndex
	}
	packed := strings.HasSuffix(path, ".zst")
	c := usageCursor{Session: identity("file", strings.TrimSuffix(filepath.Base(path), ".zst"))}
	if !force && !packed && ino == prev.Inode && prev.Offset > 0 && size > prev.Size && prev.Tail != "" && tailMark(f, prev.Offset) == prev.Tail {
		c = prev
		c.Track.Changes = append([]modelChange(nil), prev.Track.Changes...)
	}
	if _, e := f.Seek(c.Offset, io.SeekStart); e != nil {
		return prev, nil, e
	}
	reader := io.LimitReader(f, size-c.Offset)
	var limited *io.LimitedReader
	if packed {
		dec, e := zstd.NewReader(reader, zstd.WithDecoderConcurrency(1), zstd.WithDecoderMaxMemory(64<<20))
		if e != nil {
			return prev, nil, e
		}
		defer dec.Close()
		limited = &io.LimitedReader{R: dec, N: 512 << 20}
		reader = limited
	}
	br := bufio.NewReaderSize(reader, 64<<10)
	batch := map[string]usageRecord{}
	const maxLine = 16 << 20
	for {
		line, e := br.ReadSlice('\n')
		length := len(line)
		if e == bufio.ErrBufferFull {
			a := bytes.Clone(line)
			for e == bufio.ErrBufferFull {
				line, e = br.ReadSlice('\n')
				length += len(line)
				if length <= maxLine {
					a = append(a, line...)
				}
			}
			line = a
		}
		if e != nil && e != io.EOF {
			return prev, nil, e
		}
		if length > maxLine {
			c.Bad++
		} else if len(bytes.TrimSpace(line)) > 0 {
			if e == io.EOF && !json.Valid(line) {
				break
			}
			key, r := c.parse(line, roots)
			if key != "" {
				if old, ok := batch[key]; !ok || r.total() >= old.total() {
					batch[key] = r
				}
			}
		}
		c.Offset += int64(length)
		if e == io.EOF {
			break
		}
	}
	if limited != nil && limited.N == 0 {
		return prev, nil, errIndex
	}
	c.IndexedModels = true
	c.IndexedRates = true
	if c.Track.At > 0 {
		c.Track.Home = codexRoot(path)
	}
	c.Size = size
	c.Modified = stamp
	c.Inode = ino
	if !packed {
		c.Tail = tailMark(f, c.Offset)
	}
	return c, batch, nil
}
func (u *usageIndex) scan(force bool, progress func(int, int)) (bool, error) {
	if u.config.Paused {
		return false, nil
	}
	files, bad := u.sources()
	u.watch = map[string]bool{}
	oldFiles := u.modelFiles
	u.modelFiles = map[string]bool{}
	since := time.Now().Add(-sessionTTL).UnixNano()
	changed := false
	events := map[string]usageRecord{}
	cursors := map[string]usageCursor{}
	commit := func() error {
		if len(cursors) == 0 {
			return nil
		}
		err := u.db.write(false, func(put dbWrite) error {
			for k, v := range events {
				if err := put("event", k, v); err != nil {
					return err
				}
			}
			for k, v := range cursors {
				if err := put("cursor", k, v); err != nil {
					return err
				}
			}
			return nil
		})
		if err == nil {
			for k, v := range events {
				u.events[k] = v
			}
			for k, v := range cursors {
				u.cursors[k] = v
			}
			changed = changed || len(events) > 0
			clear(events)
			clear(cursors)
		}
		return err
	}
	roots := rootCache{}
	start := time.Now()
	for i, path := range files {
		if progress != nil && time.Since(start) > 250*time.Millisecond {
			progress(i, len(files))
			start = time.Now()
		}
		id := identity(path)
		c, batch, err := readUsageFile(path, u.cursors[id], force, roots)
		if err != nil {
			bad++
			continue
		}
		if c.Track.At > 0 {
			changed = changed || !oldFiles[id]
			u.modelFiles[id] = true
		}
		if !u.config.DisableSessions && c.Modified >= since && sessionCandidate(path) {
			u.watch[path] = true
		}
		if c.Bad > 0 {
			bad++
		}
		if batch == nil {
			continue
		}
		changed = changed || c.Track.At != 0 || u.cursors[id].Track.At != 0
		cursors[id] = c
		for k, v := range batch {
			old, ok := events[k]
			if !ok {
				old, ok = u.events[k]
			}
			if ok && v.Tool == "Claude Code" {
				if v.total() < old.total() {
					continue
				}
				v.At = min(v.At, old.At)
			}
			if !ok || v != old {
				events[k] = v
			}
		}
		if len(cursors) >= 64 || len(events) >= 10000 {
			if err := commit(); err != nil {
				return changed, err
			}
		}
	}
	if err := commit(); err != nil {
		return changed, err
	}
	changed = changed || len(oldFiles) != len(u.modelFiles) || len(files) != u.files || bad != u.problems
	u.files = len(files)
	u.problems = bad
	return changed, nil
}
