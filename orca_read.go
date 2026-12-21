package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// Only metadata needed to link usage. No Orca conversation bodies, launch
// arguments, resume cursors, credentials or provider IDs cross into the UI.
type orcaBot struct {
	ID, Name, FolderWorkspaceID, ChatSessionID string
}
type orcaRecord struct {
	id, workspace, title, next string
	sessions                   []string
}
type orcaSource struct {
	root     string
	profiles []string
}

var orcaProfileID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,127}$`)
var errOrca = errors.New("Orca 元数据暂不可读")

func orcaFile(path string) bool {
	info, e := os.Lstat(path)
	return e == nil && info.Mode().IsRegular()
}

func orcaJSON(path string, limit int64, dst any) error {
	if !orcaFile(path) {
		return errOrca
	}
	f, e := os.Open(path)
	if e != nil {
		return errOrca
	}
	defer f.Close()
	info, e := f.Stat()
	if e != nil || info.Size() > limit {
		return errOrca
	}
	return json.NewDecoder(io.LimitReader(f, limit)).Decode(dst)
}

func orcaSources(home, path string) ([]orcaSource, string) {
	roots := []string{filepath.Join(home, "Library/Application Support/Orca"), filepath.Join(home, "Library/Application Support/orca"), filepath.Join(home, ".orca")}
	if path != "" {
		if strings.HasPrefix(path, "~/") {
			path = filepath.Join(home, path[2:])
		}
		roots = []string{filepath.Clean(path)}
	}
	var out []orcaSource
	var seen []os.FileInfo
	var stamp strings.Builder
	for _, root := range roots {
		info, err := os.Lstat(root)
		if err != nil || !info.IsDir() {
			continue
		}
		skip := false
		for _, other := range seen {
			if os.SameFile(other, info) {
				skip = true
				break
			}
		}
		if skip {
			continue
		}
		seen = append(seen, info)
		src := orcaSource{root: root}
		index := filepath.Join(root, "orca-profile-index.json")
		var list struct{ Profiles []struct{ ID string } }
		_ = orcaJSON(index, 2<<20, &list)
		paths := map[string]bool{}
		add := func(id string) {
			if !orcaProfileID.MatchString(id) {
				return
			}
			p := filepath.Join(root, "profiles", id)
			if st, e := os.Lstat(p); e == nil && st.IsDir() {
				paths[p] = true
			}
		}
		if st, e := os.Lstat(filepath.Join(root, "profiles")); e == nil && st.IsDir() {
			for _, p := range list.Profiles {
				add(p.ID)
			}
			if len(list.Profiles) == 0 {
				entries, _ := os.ReadDir(filepath.Join(root, "profiles"))
				for _, p := range entries {
					if p.IsDir() {
						add(p.Name())
					}
				}
			}
		}
		for p := range paths {
			src.profiles = append(src.profiles, p)
		}
		sort.Strings(src.profiles)
		// A selected profile may keep records in the shared Orca root.
		// Only use that root when its profile index confirms the location.
		if path != "" && len(src.profiles) == 0 && filepath.Base(filepath.Dir(root)) == "profiles" {
			parent := filepath.Dir(filepath.Dir(root))
			var containing struct{ Profiles []struct{ ID string } }
			if orcaJSON(filepath.Join(parent, "orca-profile-index.json"), 2<<20, &containing) == nil {
				for _, profile := range containing.Profiles {
					if profile.ID == filepath.Base(root) {
						src = orcaSource{root: parent, profiles: []string{root}}
						break
					}
				}
			}
		}
		found := false
		for _, p := range append([]string{src.root}, src.profiles...) {
			for _, n := range []string{"orca-profile-index.json", "orca-data.json", "profile-state.db", "agent-session-journal.db", "agent-session-domain.db"} {
				for _, ext := range []string{"", "-wal", "-shm"} {
					if ext != "" && !strings.HasSuffix(n, ".db") {
						continue
					}
					f := filepath.Join(p, n+ext)
					if st, e := os.Lstat(f); e == nil && st.Mode().IsRegular() {
						found = true
						// Readers update the shm lock area; include only its presence.
						if ext == "-shm" {
							stamp.WriteString(f)
						} else {
							fmt.Fprintf(&stamp, "%s:%d:%d;", f, st.Size(), st.ModTime().UnixNano())
						}
					}
				}
			}
		}
		if found {
			out = append(out, src)
		}
	}
	return out, identity(stamp.String())
}

// Never create Orca files, even for a WAL database. Don't use immutable
// mode on live WALs: recently renamed chats may be present only in the WAL.
func openReadOnlySource(path string, db *usageDB) error {
	if !orcaFile(path) || loadSQL() != nil {
		return errOrca
	}
	// macOS aliases /var and /tmp to /private. Resolve only the parent.
	// Keep SQLITE_OPEN_NOFOLLOW for the database itself.
	dir, err := filepath.EvalSymlinks(filepath.Dir(path))
	if err != nil {
		return errOrca
	}
	path = filepath.Join(dir, filepath.Base(path))
	const readOnlyNoFollow = 1 | 0x01000000
	flags := int32(readOnlyNoFollow)
	if _, e := os.Lstat(path + "-wal"); e == nil {
		if !orcaFile(path+"-wal") || !orcaFile(path+"-shm") {
			return errOrca
		}
	} else if os.IsNotExist(e) {
		path = (&url.URL{Scheme: "file", Path: path, RawQuery: "immutable=1"}).String()
		flags |= 0x40 // SQLITE_OPEN_URI
	} else {
		return errOrca
	}
	if sqlNative.openV2(path, &db.handle, flags, 0) != 0 || db.exec("PRAGMA query_only=ON") != nil || db.exec("PRAGMA trusted_schema=OFF") != nil {
		return errOrca
	}
	return nil
}

func orcaQuery(path, q string, read func(func(int32) string)) error {
	db := &usageDB{}
	defer db.close()
	if err := openReadOnlySource(path, db); err != nil {
		return err
	}
	st, e := db.prepare(q)
	if e != nil {
		return errOrca
	}
	defer sqlNative.finalize(st)
	col := func(i int32) string { return sqlNative.column(st, i) }
	for {
		switch sqlNative.step(st) {
		case 100:
			read(col)
		case 101:
			return nil
		default:
			return errOrca
		}
	}
}

func orcaBots(dir string) ([]orcaBot, error) {
	db := filepath.Join(dir, "profile-state.db")
	var bots []orcaBot
	if orcaFile(db) {
		// The bots domain is stored as one array. Select only the four fields
		// needed, as the rest of a bot definition may include private settings.
		err := orcaQuery(db, `SELECT json_extract(b.value,'$.id'),json_extract(b.value,'$.name'),
   json_extract(b.value,'$.folderWorkspaceId'),json_extract(b.value,'$.chatSessionId')
   FROM profile_state_documents d, json_each(d.payload) b WHERE d.domain='bots' AND b.type='object'`, func(c func(int32) string) {
			bots = append(bots, orcaBot{c(0), c(1), c(2), c(3)})
		})
		return bots, err
	}
	path := filepath.Join(dir, "orca-data.json")
	if !orcaFile(path) {
		return nil, nil
	}
	var data struct{ Bots []orcaBot }
	if orcaJSON(path, 64<<20, &data) != nil {
		return nil, errOrca
	}
	return data.Bots, nil
}

// A single saved Orca chat can have multiple provider handles over time.
// Never match by folder basename, prompt, date, or the fork's parent ID.
const orcaRecordQuery = `SELECT session_id,
 json_extract(record_json,'$.location.workspaceId'),
 json_extract(record_json,'$.conversationName'),
 CASE WHEN json_extract(record_json,'$.conversationCommand.command')='clear'
   AND json_extract(record_json,'$.conversationCommand.phase')='committed'
   THEN json_extract(record_json,'$.conversationCommand.replacementSessionId') END,
 COALESCE(json_extract(h.value,'$.handle.provider'),json_extract(h.value,'$.handle.agent')),
 COALESCE(json_extract(h.value,'$.handle.threadId'),json_extract(h.value,'$.handle.sessionId'),json_extract(h.value,'$.handle.nativeId'))
 FROM agent_session_records
 CROSS JOIN (SELECT '$.providerHandleChain' AS chain UNION ALL SELECT '$.providerHandoff.previousHandleChain') paths
 LEFT JOIN json_each(record_json,paths.chain) h
 WHERE json_valid(record_json) AND (paths.chain='$.providerHandleChain' OR h.key IS NOT NULL)
 AND COALESCE(json_extract(record_json,'$.sessionId'),session_id)=session_id`

func orcaRecords(dir string) (map[string]*orcaRecord, error) {
	var err error
	for _, file := range []string{"agent-session-domain.db", "agent-session-journal.db"} {
		path := filepath.Join(dir, file)
		if !orcaFile(path) {
			continue
		}
		rows := map[string]*orcaRecord{}
		err = orcaQuery(path, orcaRecordQuery, func(c func(int32) string) {
			id := c(0)
			if id == "" || len(id) > 512 {
				return
			}
			r := rows[id]
			if r == nil {
				r = &orcaRecord{id: id, workspace: c(1), title: shortTitle(c(2)), next: c(3)}
				rows[id] = r
			}
			native := c(5)
			if native == "" || len(native) > 512 {
				return
			}
			switch c(4) {
			case "codex":
				r.sessions = append(r.sessions, identity("Codex", native))
			case "claude":
				r.sessions = append(r.sessions, identity("Claude", native))
			}
		})
		if err == nil {
			return rows, nil
		}
	}
	return nil, err
}
