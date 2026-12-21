package main

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"syscall"
	"time"
)

// Only display fields go to WebKit. No upstream credit ID, OAuth material,
// auth_index, root URL or server response is written to the journal.
type cardReading struct {
	Five, Week *Window
	Cards      *Cards
}

func cardRead(r Row) *cardReading {
	return &cardReading{Five: r.Five, Week: r.Week, Cards: r.Cards}
}

type cardEntry struct {
	Operation                                 string `json:",omitempty"`
	From                                      string `json:",omitempty"`
	To                                        string `json:",omitempty"`
	Actual                                    string `json:",omitempty"`
	ID, Site, Platform, Account, Status, Note string
	At, Expires                               int64
	Before, After                             *cardReading
}
type storedCard struct {
	cardEntry
	Keys      []string
	Inventory string
}
type cardOperations struct {
	offer      *cardOffer
	history    []storedCard
	reply      *cardReply
	unreadable bool
}

func (c *Controller) publicHistory() []cardEntry {
	out := make([]cardEntry, 0, len(c.cardOps.history))
	for _, e := range c.cardOps.history {
		out = append(out, e.cardEntry)
	}
	return out
}

func (c *Controller) historyPath() string {
	return filepath.Join(filepath.Dir(c.Path), "card-history.json")
}
func (c *Controller) loadCardHistory() (err error) {
	defer func() { c.cardOps.unreadable = err != nil }()
	file, err := os.OpenFile(c.historyPath(), os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if os.IsNotExist(err) {
		c.cardOps.history = nil
		return nil
	}
	if err != nil {
		return err
	}
	defer file.Close()
	st, err := file.Stat()
	if err != nil || !st.Mode().IsRegular() || !privateOwner(st) || st.Size() > 16<<20 {
		return errPrivate
	}
	data, err := readHistoryBytes(file, st.Size())
	if err != nil {
		return err
	}
	var records []storedCard
	if json.Unmarshal(data, &records) != nil || records == nil {
		return errPrivate
	}
	for _, r := range records {
		if r.ID == "" || len(r.Keys) == 0 || r.At <= 0 || !slices.Contains([]string{"done", "pending", "failed", "checked", "seen", "changed", "unchanged", "unverified"}, r.Status) {
			return errPrivate
		}
	}
	c.cardOps.history = records
	return nil
}
func readHistoryBytes(file *os.File, n int64) ([]byte, error) {
	data := make([]byte, n)
	_, err := file.ReadAt(data, 0)
	return data, err
}
func (c *Controller) lockHistory() (*os.File, error) {
	if err := os.MkdirAll(filepath.Dir(c.Path), 0700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(c.historyPath()+".lock", os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW, 0600)
	if err != nil {
		return nil, err
	}
	if syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) != nil {
		f.Close()
		return nil, errors.New("另一窗口正在用卡，请稍后再试")
	}
	return f, nil
}

// Persist a pending record before the first write. A crash after dispatch
// leaves a lock for all known copies of that account, including on relaunch.
func (c *Controller) saveCardHistory() error {
	records := c.cardOps.history
	if len(records) > 300 {
		records = append(records[:300:300], slices.DeleteFunc(records[300:], func(r storedCard) bool {
			return r.Status != "pending" && time.Now().Unix()-r.At > 120
		})...)
	}
	data, err := json.Marshal(records)
	if err != nil || len(data) > 16<<20 {
		return errPrivate
	}
	file, err := os.CreateTemp(filepath.Dir(c.Path), "cards-")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	if _, err = file.Write(data); err == nil {
		err = file.Sync()
	}
	closeErr := file.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	if err = os.Rename(file.Name(), c.historyPath()); err != nil {
		return err
	}
	c.cardOps.history = records
	return nil
}
func cardKeys(s Site, r Row) []string {
	id := strconv.FormatInt(r.ID, 10)
	keys := []string{identity("site", s.Root, id), identity("mirror", first(s.Mirror, s.ID), id)}
	if r.identity != "" {
		keys = append(keys, identity("member", r.identity))
	}
	if link := s.Links[id]; link != "" {
		keys = append(keys, identity("link", link))
	}
	return keys
}
func intersects(a, b []string) bool {
	for _, x := range a {
		if slices.Contains(b, x) {
			return true
		}
	}
	return false
}

// Include transitive links even when the user's display hides duplicates.
func (c *Controller) linkedKeys(s Site, r Row) []string {
	keys := cardKeys(s, r)
	var peers [][]string
	for _, site := range c.prefs.Sites {
		if x := c.live[site.ID]; x != nil {
			for _, other := range x.rows {
				peers = append(peers, cardKeys(site, other))
			}
		}
	}
	for changed := true; changed; {
		changed = false
		for i, k := range peers {
			if !intersects(keys, k) {
				continue
			}
			peers[i] = nil
			for _, v := range k {
				if !slices.Contains(keys, v) {
					keys = append(keys, v)
					changed = true
				}
			}
		}
	}
	return keys
}

func (c *Controller) cardBlock(s Site, r Row) string {
	if c.cardOps.unreadable {
		return "本机操作记录无法读取"
	}
	if r.autoCards {
		return "本站已开启自动用卡，请先在站点关闭，避免重复消耗"
	}
	if r.Disabled || r.Schedulable != nil && !*r.Schedulable || r.Status == "expired" || r.Status == "inactive" || r.Status == "paused" {
		return "此账号当前已停用、暂停或过期"
	}
	if s.Platform == cpaPlatform && !r.remote.writable {
		return "CPA 未提供唯一且可验证的账号索引"
	}
	if s.Platform != cpaPlatform && r.identity == "" {
		return "请授予 accounts.identity.read 权限并刷新，以核对账号身份"
	}
	keys := cardKeys(s, r)
	for _, e := range c.cardOps.history {
		if e.Operation != "" || e.Status == "failed" || e.Status == "checked" || !intersects(keys, e.Keys) {
			continue
		}
		if e.Status == "pending" {
			return "上次结果待确认，请在主界面的操作记录中核对"
		}
		if time.Now().Unix()-e.At < 120 {
			return "刚处理过此账号，请两分钟后再刷新"
		}
		if e.Inventory != "" && e.Inventory == cardInventory(r) && r.Cards != nil && r.Cards.Count > 0 {
			return "卡片清单尚未更新，请先在站点核对"
		}
		break
	}
	return ""
}

func (c *Controller) addEntry(s Site, r Row, expires int64, status, msg string) (*storedCard, error) {
	entry := storedCard{cardEntry: cardEntry{
		ID: rand.Text(), Site: s.Name, Platform: platform(s.Platform), Account: r.Name,
		At: time.Now().Unix(), Expires: expires, Status: status, Note: msg, Before: cardRead(r)},
		Keys: c.linkedKeys(s, r), Inventory: cardInventory(r)}
	return c.persistEntry(entry)
}

func (c *Controller) persistEntry(entry storedCard) (*storedCard, error) {
	c.cardOps.history = append([]storedCard{entry}, c.cardOps.history...)
	if err := c.saveCardHistory(); err != nil {
		_ = c.loadCardHistory()
		return nil, err
	}
	return &c.cardOps.history[0], nil
}
