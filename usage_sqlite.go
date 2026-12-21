package main

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"sync"

	"github.com/ebitengine/purego"
)

// Bind the system SQLite. These are fixed C signatures (no varargs or
// callbacks). Text is copied immediately on both sides of the ABI boundary.
var sqlNative struct {
	openV2                func(string, *uintptr, int32, uintptr) int32
	open                  func(string, *uintptr) int32
	close                 func(uintptr) int32
	prepare               func(uintptr, string, int32, *uintptr, uintptr) int32
	step, finalize, reset func(uintptr) int32
	bind                  func(uintptr, int32, string, int32, uintptr) int32
	column                func(uintptr, int32) string
}
var loadSQL = sync.OnceValue(func() (err error) {
	defer func() {
		if recover() != nil {
			err = errIndex
		}
	}()
	name := "libsqlite3.so.0"
	if runtime.GOOS == "darwin" {
		name = "/usr/lib/libsqlite3.dylib"
	}
	lib, err := purego.Dlopen(name, purego.RTLD_NOW|purego.RTLD_LOCAL)
	if err != nil {
		return errIndex
	}
	for symbol, fn := range map[string]any{"open_v2": &sqlNative.openV2, "open": &sqlNative.open, "close": &sqlNative.close, "prepare_v2": &sqlNative.prepare, "step": &sqlNative.step, "finalize": &sqlNative.finalize, "reset": &sqlNative.reset, "bind_text": &sqlNative.bind, "column_text": &sqlNative.column} {
		purego.RegisterLibFunc(fn, lib, "sqlite3_"+symbol)
	}
	return nil
})
var errIndex = errors.New("本机用量数据库无法读写，请检查存储空间和目录权限")

type usageDB struct {
	handle uintptr
	dir    string
}

func openUsageDB(dir string) (*usageDB, error) {
	if loadSQL() != nil {
		return nil, errIndex
	}
	dir = filepath.Join(dir, "Usage")
	if os.MkdirAll(dir, 0700) != nil {
		return nil, errIndex
	}
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() || !privateOwner(info) {
		return nil, errIndex
	}
	path := filepath.Join(dir, "usage.sqlite")
	if info, err = os.Lstat(path); os.IsNotExist(err) {
		f, e := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if e != nil {
			return nil, errIndex
		}
		f.Close()
	} else if err != nil || !info.Mode().IsRegular() || !privateOwner(info) {
		return nil, errIndex
	}
	db := &usageDB{dir: dir}
	if sqlNative.open(path, &db.handle) != 0 {
		db.close()
		return nil, errIndex
	}
	for _, stmt := range []string{"PRAGMA busy_timeout=1500", "PRAGMA secure_delete=ON", "CREATE TABLE IF NOT EXISTS ledger (kind TEXT, id TEXT, value TEXT NOT NULL, PRIMARY KEY(kind,id)) WITHOUT ROWID"} {
		if db.exec(stmt) != nil {
			db.close()
			return nil, errIndex
		}
	}
	return db, nil
}
func (db *usageDB) close() {
	if db.handle != 0 {
		sqlNative.close(db.handle)
		db.handle = 0
	}
}
func (db *usageDB) prepare(query string) (uintptr, error) {
	var st uintptr
	if sqlNative.prepare(db.handle, query, -1, &st, 0) != 0 {
		return 0, errIndex
	}
	return st, nil
}
func (db *usageDB) exec(query string) error {
	st, e := db.prepare(query)
	if e != nil {
		return e
	}
	defer sqlNative.finalize(st)
	for {
		switch sqlNative.step(st) {
		case 100:
			continue
		case 101:
			return nil
		default:
			return errIndex
		}
	}
}
func (db *usageDB) read(kind string, decode func(string, []byte) error) error {
	st, e := db.prepare("SELECT id,value FROM ledger WHERE kind=?")
	if e != nil {
		return e
	}
	defer sqlNative.finalize(st)
	if sqlNative.bind(st, 1, kind, -1, ^uintptr(0)) != 0 {
		return errIndex
	}
	for {
		switch sqlNative.step(st) {
		case 100:
			if decode(sqlNative.column(st, 0), []byte(sqlNative.column(st, 1))) != nil {
				return errIndex
			}
		case 101:
			return nil
		default:
			return errIndex
		}
	}
}

type dbWrite func(kind, id string, value any) error

// A cursor and every new record preceding it are committed together.
func (db *usageDB) write(clear bool, fn func(dbWrite) error) error {
	if db.exec("BEGIN IMMEDIATE") != nil {
		return errIndex
	}
	ok := false
	defer func() {
		if !ok {
			db.exec("ROLLBACK")
		}
	}()
	if clear && db.exec("DELETE FROM ledger") != nil {
		return errIndex
	}
	st, e := db.prepare("INSERT OR REPLACE INTO ledger(kind,id,value) VALUES(?,?,?)")
	if e != nil {
		return e
	}
	defer sqlNative.finalize(st)
	e = fn(func(kind, id string, v any) error {
		b, err := json.Marshal(v)
		if err != nil {
			return err
		}
		for i, s := range []string{kind, id, string(b)} {
			// SQLITE_TRANSIENT makes the binding independent of Go string storage.
			if sqlNative.bind(st, int32(i+1), s, -1, ^uintptr(0)) != 0 {
				return errIndex
			}
		}
		if sqlNative.step(st) != 101 || sqlNative.reset(st) != 0 {
			return errIndex
		}
		return nil
	})
	if e != nil {
		return e
	}
	if db.exec("COMMIT") != nil {
		return errIndex
	}
	ok = true
	return nil
}
