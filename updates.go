package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/jrdyangtao/QuotaPort/release"
)

func clientVersion() string { return release.Current.Version }

func clientUserAgent() string { return "QuotaPort/" + clientVersion() }

type updateOptions struct {
	Startup  bool `json:"startup"`
	Hours    int  `json:"hours"`
	Download bool `json:"download"`
	OnQuit   bool `json:"onQuit"`
	Beta     bool `json:"beta"`
}

func (o updateOptions) valid() bool {
	return (!o.OnQuit || o.Download) && (o.Hours == 0 || o.Hours == 1 || o.Hours == 6 || o.Hours == 12 || o.Hours == 24)
}

type updatePrefs struct {
	Options updateOptions `json:"options"`
	Checked int64         `json:"checked"`
	Skipped int           `json:"skipped"`
	Later   int64         `json:"later"`
}
type updateState struct {
	Armed bool `json:"armed"`
	updatePrefs
	Current   release.Version `json:"current"`
	Available string          `json:"available"`
	Notes     string          `json:"notes"`
	Message   string          `json:"message"`
	Busy      bool            `json:"busy"`
	Ready     bool            `json:"ready"`
	Supported bool            `json:"supported"`
}

func readUpdates(path string) updatePrefs {
	var p updatePrefs
	if raw, e := os.ReadFile(path); e != nil || json.Unmarshal(raw, &p) != nil || !p.Options.valid() {
		p = updatePrefs{Options: updateOptions{Startup: true, Hours: 6, Download: true}}
	}
	return p
}
func (p updatePrefs) save(path string) error {
	if !p.Options.valid() {
		return errors.New("invalid options")
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	f, e := os.CreateTemp(dir, "updates-")
	if e != nil {
		return e
	}
	defer os.Remove(f.Name())
	e = json.NewEncoder(f).Encode(p)
	err := f.Close()
	if e != nil {
		return e
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}
func (p updatePrefs) due(now time.Time, first bool, last time.Time) bool {
	if first && p.Options.Startup {
		return true
	}
	if p.Options.Hours == 0 {
		return false
	}
	if last.IsZero() {
		last = time.Unix(p.Checked, 0)
	}
	return now.Sub(last) >= time.Duration(p.Options.Hours)*time.Hour
}
func (p updatePrefs) hidden(build int, now time.Time) bool {
	return build == p.Skipped || now.Unix() < p.Later
}

var updateClient = &http.Client{Timeout: 2 * time.Minute, CheckRedirect: func(req *http.Request, via []*http.Request) error {
	host := req.URL.Hostname()
	if len(via) > 5 || req.URL.Scheme != "https" || req.URL.User != nil || (host != "github.com" && !strings.HasSuffix(host, ".githubusercontent.com")) {
		return errors.New("unexpected redirect")
	}
	return nil
}}
var errPreviewAbsent = errors.New("no preview")

func fetchUpdate(ctx context.Context, url string, max int64) ([]byte, error) {
	req, e := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if e != nil {
		return nil, e
	}
	req.Header.Set("User-Agent", clientUserAgent())
	resp, e := updateClient.Do(req)
	if e != nil {
		return nil, e
	}
	defer resp.Body.Close()
	if url == release.Preview && resp.StatusCode == 404 {
		return nil, errPreviewAbsent
	}
	if resp.StatusCode != 200 || resp.ContentLength > max {
		return nil, fmt.Errorf("unexpected update response %d", resp.StatusCode)
	}
	b, e := io.ReadAll(io.LimitReader(resp.Body, max+1))
	if e != nil || int64(len(b)) > max {
		return nil, errors.New("incomplete or oversized update")
	}
	return b, nil
}
func latestUpdate(beta bool) (release.Item, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	data, e := fetchUpdate(ctx, release.Stable, 256<<10)
	if e != nil {
		return release.Item{}, e
	}
	item, e := release.Parse(data, false)
	if e != nil || !beta {
		return item, e
	}
	preview, e := fetchUpdate(ctx, release.Preview, 256<<10)
	if errors.Is(e, errPreviewAbsent) {
		return item, nil
	}
	if e != nil {
		return release.Item{}, e
	}
	next, e := release.Parse(preview, true)
	if e != nil {
		return release.Item{}, e
	}
	if next.Build > item.Build {
		return next, nil
	}
	return item, nil
}

// A cached disk image never bypasses Sparkle's own pre-extraction verification.
func cacheUpdate(ctx context.Context, item release.Item, path string) error {
	if st, e := os.Lstat(path); e == nil && st.Mode().IsRegular() && st.Size() == item.Length {
		if b, e := os.ReadFile(path); e == nil && item.Verify(b) {
			return nil
		}
	}
	b, e := fetchUpdate(ctx, item.URL(), item.Length)
	if e != nil {
		return e
	}
	if !item.Verify(b) {
		return errors.New("update signature rejected")
	}
	if e = ctx.Err(); e != nil {
		return e
	}
	dir := filepath.Dir(path)
	if e = os.MkdirAll(dir, 0700); e != nil {
		return e
	}
	f, e := os.CreateTemp(dir, "update-")
	if e != nil {
		return e
	}
	defer os.Remove(f.Name())
	_, e = f.Write(b)
	err := f.Close()
	if e != nil {
		return e
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}
