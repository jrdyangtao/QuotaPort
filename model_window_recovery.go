package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sync"
	"syscall"
	"time"
)

// One machine-wide maintenance window per app data directory (stronger than
// one per site). Never lock out a read of a pre-existing recovery file.
var maintenanceGate sync.RWMutex
var errLocked = errors.New("已有检测或站点操作进行中，请等待恢复完成")

type windowStore struct{ localVault }

func recoveryStore(history string) windowStore {
	return windowStore{localVault{dir: filepath.Join(filepath.Dir(history), "Recovery")}}
}
func (s windowStore) pathName() string { return filepath.Join(s.dir, "pending.v1") }
func (s windowStore) pending() bool    { _, e := os.Lstat(s.pathName()); return !os.IsNotExist(e) }
func (s windowStore) lock() (func(), error) {
	if !maintenanceGate.TryLock() {
		return nil, errLocked
	}
	if s.checkDirectory(true) != nil {
		maintenanceGate.Unlock()
		return nil, errJournal
	}
	f, e := os.OpenFile(filepath.Join(s.dir, "window.lock"), os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0600)
	if e != nil {
		maintenanceGate.Unlock()
		return nil, errJournal
	}
	info, e := f.Stat()
	if e != nil || !info.Mode().IsRegular() || !privateOwner(info) || syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) != nil {
		f.Close()
		maintenanceGate.Unlock()
		return nil, errLocked
	}
	return func() { f.Close(); maintenanceGate.Unlock() }, nil
}

type windowKey struct {
	Name, Proof string
	ID, Owner   int64
	Expires     int64
	Quota       float64
	Created     bool
}
type recoveryPlan struct {
	Drain  bool `json:",omitempty"`
	Conn   windowConn
	Before windowPool
	Target string
	// Only entries with a verified post-write revision can be switched back.
	// Empty revision means an ambiguous write: require human reconciliation.
	Writes  map[string]string
	Key     *windowKey
	Guard   *guardPlan `json:",omitempty"`
	Created int64
}

func (s windowStore) sync() error {
	d, e := os.Open(s.dir)
	if e != nil {
		return errJournal
	}
	defer d.Close()
	if d.Sync() != nil {
		return errJournal
	}
	return nil
}
func (s windowStore) save(p *recoveryPlan) error {
	box, e := s.box(true)
	if e != nil {
		return errJournal
	}
	plain, e := json.Marshal(p)
	if e != nil || len(plain) > 8<<20 {
		return errJournal
	}
	defer clear(plain)
	buf := box.Seal(nil, nil, plain, []byte(s.pathName()))
	if s.write(s.pathName(), buf, false) != nil || s.sync() != nil {
		return errJournal
	}
	check, e := s.load()
	if e != nil {
		return e
	}
	b, _ := json.Marshal(check)
	defer clear(b)
	if !bytes.Equal(plain, b) {
		return errJournal
	}
	return nil
}
func (s windowStore) load() (*recoveryPlan, error) {
	if s.checkDirectory(false) != nil {
		return nil, errJournal
	}
	f, e := os.OpenFile(s.pathName(), os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if e != nil {
		return nil, errJournal
	}
	defer f.Close()
	st, e := f.Stat()
	if e != nil || !privateOwner(st) || !st.Mode().IsRegular() || st.Size() > 9<<20 {
		return nil, errJournal
	}
	buf, e := io.ReadAll(io.LimitReader(f, 9<<20))
	if e != nil {
		return nil, errJournal
	}
	box, e := s.box(false)
	if e != nil {
		return nil, errJournal
	}
	plain, e := box.Open(nil, nil, buf, []byte(s.pathName()))
	if e != nil {
		return nil, errJournal
	}
	defer clear(plain)
	var p recoveryPlan
	if json.Unmarshal(plain, &p) != nil || p.Conn.Admin == "" || p.Conn.Site.Root == "" || !p.Conn.Site.approved() || p.Before[p.Target].Mark == "" || p.Writes == nil {
		return nil, errJournal
	}
	return &p, nil
}
func (p *recoveryPlan) verify(live windowPool) error {
	if len(live) != len(p.Before) {
		return errDrift
	}
	for mark, old := range p.Before {
		m, ok := live[mark]
		if !ok || m.Version != old.Version || m.Relevant != old.Relevant {
			return errDrift
		}
		if rev, touched := p.Writes[mark]; touched {
			if rev == "" || m.Revision != rev || !m.Off || m.Eligible {
				return errDrift
			}
			continue
		}
		if m.Off != old.Off || m.State != old.State || m.Eligible != old.Eligible || mark != p.Target && m.Relevant && m.Revision != old.Revision {
			return errDrift
		}
	}
	return nil
}
func (p *recoveryPlan) isolate(ctx context.Context, s windowStore) error {
	for _, mark := range p.Before.order() {
		if mark == p.Target {
			continue
		}
		live, e := p.Conn.read(ctx, false, p.Before)
		if e != nil {
			return e
		}
		if e = p.verify(live); e != nil {
			return e
		}
		if e = p.Conn.quiet(ctx, live); e != nil {
			return e
		}
		old := live[mark]
		p.Writes[mark] = ""
		if e = s.save(p); e != nil {
			return e
		}
		if e = p.change(ctx, old, true); e != nil {
			return e
		}
		// An acknowledged write still needs its revision even when the user
		// cancels between the mutation and its verification GET.
		verifyCtx, done := context.WithTimeout(context.WithoutCancel(ctx), 20*time.Second)
		after, e := p.Conn.read(verifyCtx, false, p.Before)
		done()
		if e != nil {
			return e
		}
		m := after[mark]
		if p.Guard != nil && p.Writes[mark] != m.Revision || !m.Off || m.Version != old.Version || m.Revision == old.Revision || m.Revision == "" {
			return errDrift
		}
		p.Writes[mark] = m.Revision
		if e = s.save(p); e != nil {
			return e
		}
		if e = p.verify(after); e != nil {
			return e
		}
	}
	return p.exclusive(ctx, true)
}
func (p *recoveryPlan) exclusive(ctx context.Context, quiet bool) error {
	// Re-check group fallbacks on every admission. Re-discover CPA model
	// membership at window boundaries, not only at the initial preview.
	live, e := p.Conn.read(ctx, quiet || !p.Conn.cpa(), p.Before)
	if e != nil {
		return e
	}
	if e = p.verify(live); e != nil {
		return e
	}
	if !slices.Equal(live.order(), []string{p.Target}) {
		return errDrift
	}
	if quiet {
		return p.Conn.quiet(ctx, live)
	}
	return nil
}

// Always try to restore unrelated, verifiably owned changes even when a Key
// cleanup fails. Never assume failure means a write did not reach the server.
func (s windowStore) restore(ctx context.Context, p *recoveryPlan) error {
	return s.restoreTarget(ctx, p, false)
}

// Only the live batch coordinator can keep a disabled key. Crash recovery
// and manual recovery always call restore, which revokes unconditionally.
func (s windowStore) restoreTarget(ctx context.Context, p *recoveryPlan, parked bool) error {
	// A target may hit a cooldown mid-request. It must not block recovery
	// of healthy peers. Check every owned revision as strictly as before.
	restoring := p.Conn
	restoring.restoring = true
	var problem error
	if p.Guard != nil {
		if _, err := p.revokeGuard(ctx); err != nil {
			return fmt.Errorf("%w · %w", err, errPending)
		}
		if e := s.save(p); e != nil {
			return e
		}
	}
	if !parked && p.Key != nil {
		if e := p.revoke(ctx); e != nil {
			problem = errWindowKey
		} else {
			p.Key = nil
			if e := s.save(p); e != nil {
				problem = e
			}
		}
	}
	// A lost helper, cancelled socket or timed-out provider can leave work at
	// the gateway. Revoke the lease first and preserve the journal until the
	// gateway independently reports a quiet pool. The crash guardian does this too.
	if p.Drain {
		// A still-live group lease could route to peers after they are re-enabled.
		if p.Key != nil && !parked {
			return fmt.Errorf("%w · %w", errWindowKey, errPending)
		}
		for attempt := 0; ; attempt++ {
			live, e := restoring.read(ctx, false, p.Before)
			if e != nil {
				return fmt.Errorf("%w · %w", e, errPending)
			}
			if e = restoring.quiet(ctx, live); e == nil {
				break
			}
			if attempt >= 12 {
				return fmt.Errorf("%w · %w", e, errPending)
			}
			select {
			case <-ctx.Done():
				return errPending
			case <-time.After(500 * time.Millisecond):
			}
		}
	}
	// Recheck after draining, directly before bringing peers online.
	if parked {
		if e := p.readBatchKey(ctx, "inactive"); e != nil {
			return e
		}
	}
	for mark, rev := range p.Writes {
		old, ok := p.Before[mark]
		if !ok || old.Off || !old.Eligible || mark == p.Target {
			problem = errDrift
			continue
		}
		live, e := restoring.read(ctx, false, p.Before)
		if e != nil {
			problem = e
			break
		}
		m, ok := live[mark]
		if !ok || m.Version != old.Version {
			problem = errDrift
			continue
		}
		if m.Off {
			if rev == "" || rev != m.Revision || m.Active != 0 || (!p.Conn.cpa() && m.State != "paused") {
				problem = errDrift
				continue
			}
			if e = p.change(ctx, m, false); e != nil {
				problem = e
				continue
			}
			live, e = restoring.read(ctx, false, p.Before)
			if e != nil {
				problem = e
				break
			}
			m = live[mark]
		}
		if m.Off || m.Version != old.Version || m.State != old.State || !m.Eligible {
			problem = errDrift
			continue
		}
		delete(p.Writes, mark)
		if e = s.save(p); e != nil {
			problem = e
		}
	}
	if problem != nil || p.Key != nil && !parked || len(p.Writes) != 0 {
		if problem == nil {
			problem = errPending
		}
		return fmt.Errorf("%w · %w", problem, errPending)
	}
	// The final read is independent of the per-record write acknowledgements.
	live, e := restoring.read(ctx, false, p.Before)
	if e != nil {
		return errPending
	}
	for mark, m := range p.Before {
		if cur, ok := live[mark]; ok && cur.Off != m.Off {
			return fmt.Errorf("%w · %w", errDrift, errPending)
		}
	}
	if p.Guard != nil {
		if _, e := p.guardStep(ctx, "close", "idle", poolMember{}); e != nil {
			return errPending
		}
	}
	if parked {
		if live.scope() != p.Before.scope() {
			return errDrift
		}
		return s.save(p)
	}
	if os.Remove(s.pathName()) != nil || s.sync() != nil {
		return errJournal
	}
	if live.scope() != p.Before.scope() {
		return errDrift
	}
	return nil
}
func (s windowStore) outstanding() string {
	p, e := s.load()
	if e != nil {
		return errJournal.Error()
	}
	text := fmt.Sprintf("站点 %s · 待核对调度 %d 项", p.Conn.Site.Root, len(p.Writes))
	for mark := range p.Writes {
		m := p.Before[mark]
		text += " · " + m.Name + " (" + mark[:min(10, len(mark))] + ")"
	}
	if p.Guard != nil {
		text += " · CPA 公网授权待复核，请保持停流并连接原组件"
	}
	if p.Key != nil {
		text += " · 待清理临时 Key 名称 " + p.Key.Name
	}
	return text
}
func (s windowStore) recover() error { return s.recoverWith("", nil) }
func (s windowStore) recoverWith(token string, d probeDirectory) error {
	unlock, e := s.lock()
	if e != nil {
		return e
	}
	defer unlock()
	if !s.pending() {
		return nil
	}
	p, e := s.load()
	if e != nil {
		return e
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	if d != nil {
		t := d[p.Conn.Site.ID]
		if t.key != "" && t.site.Root == p.Conn.Site.Root && platform(t.site.Platform) == platform(p.Conn.Site.Platform) && t.site.approved() && !t.site.Disabled {
			p.Conn.Admin = t.key
		}
	}
	if token != "" {
		if p.Key == nil || p.Conn.cpa() || p.Key.Owner == 0 || len(token) > 4096 || token == p.Conn.Admin {
			return errWindowKey
		}
		renewed := p.Conn
		renewed.User = token
		var profile struct{ ID int64 }
		if renewed.request(ctx, "GET", "/api/v1/user/profile", nil, &profile) != nil || profile.ID != p.Key.Owner {
			return errWindowKey
		}
		p.Conn.User = token
	}
	return s.restore(ctx, p)
}

// The ad-hoc signed executable also has a headless recovery-only mode. The
// child receives no secrets/URLs on argv, stdin or in the environment. EOF
// from a crash/normal quit releases the parent's flock; no launch agent.
func (s windowStore) watch() (func(), error) {
	exe, e := os.Executable()
	if e != nil {
		return nil, errJournal
	}
	cmd := exec.Command(exe, "--window-recovery-guard")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	cmd.Env = []string{"HOME=" + os.Getenv("HOME"), "PATH=/usr/bin:/bin"}
	pipe, e := cmd.StdinPipe()
	if e != nil {
		return nil, errJournal
	}
	ready, e := cmd.StdoutPipe()
	if e != nil {
		return nil, errJournal
	}
	if cmd.Start() != nil {
		return nil, errJournal
	}
	ch := make(chan bool, 1)
	go func() { var b [1]byte; _, e := io.ReadFull(ready, b[:]); ch <- e == nil && b[0] == 1 }()
	done := func() { pipe.Close(); go cmd.Wait() }
	select {
	case ok := <-ch:
		if ok {
			return done, nil
		}
	case <-time.After(5 * time.Second):
	}
	done()
	return nil, errJournal
}
func windowGuard(appDir string) {
	s := recoveryStore(filepath.Join(appDir, "ModelChecks", "history.json"))
	if s.checkDirectory(false) != nil {
		return
	}
	os.Stdout.Write([]byte{1})
	io.Copy(io.Discard, os.Stdin)
	for _, wait := range []time.Duration{time.Second, 5 * time.Second, 20 * time.Second, 60 * time.Second} {
		time.Sleep(wait)
		if !s.pending() || s.recover() == nil {
			return
		}
	}
}
