package main

import (
	"bytes"
	"encoding/base64"
	"github.com/jrdyangtao/QuotaPort/release"
	"image/png"
	"path/filepath"
	"testing"
	"time"
)

func TestUpdateSchedule(t *testing.T) {
	f := filepath.Join(t.TempDir(), "prefs", "updates.json")
	p := readUpdates(f)
	n := time.Now()
	if !p.due(n, true, n) || p.due(n, false, n.Add(-5*time.Hour)) || !p.due(n, false, n.Add(-6*time.Hour)) || p.Options.Beta || p.Options.OnQuit || !p.Options.Download {
		t.Fatal("defaults")
	}
	p.Options.Startup = false
	p.Options.Hours = 0
	p.Skipped = 24
	p.Later = n.Add(time.Hour).Unix()
	if p.due(n, true, time.Time{}) || !p.hidden(24, n.Add(2*time.Hour)) || p.hidden(25, n.Add(2*time.Hour)) || !p.hidden(25, n) {
		t.Fatal("snooze")
	}
	if p.save(f) != nil || readUpdates(f) != p {
		t.Fatal("persistence")
	}
	p.Options.Download = false
	p.Options.OnQuit = true
	if p.save(f) == nil {
		t.Fatal("invalid mode saved")
	}
	if len(release.PublicKey()) != 32 {
		t.Fatal("bad public key")
	}
}
func TestTemplateIcon(t *testing.T) {
	s := trayState{Rows: []Row{{Five: &Window{Left: 0}}, {Five: &Window{Left: 80}}, {Five: &Window{Left: 22}, Offline: true}}}
	if got := s.gauge(1); got.Percent != 40 {
		t.Fatal(got)
	}
	a := gauge{0, false}.icon()
	b := gauge{100, false}.icon()
	if a == b || b == (gauge{100, true}).icon() {
		t.Fatal("status never changes")
	}
	raw, e := base64.StdEncoding.DecodeString(a)
	if e != nil {
		t.Fatal(e)
	}
	image, e := png.Decode(bytes.NewReader(raw))
	if e != nil || image.Bounds().Dx() != 54 {
		t.Fatal(e)
	}
}
