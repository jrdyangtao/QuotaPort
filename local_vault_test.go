package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLocalVaultFiles(t *testing.T) {
	base := t.TempDir()
	v := newLocalVault(base)
	a, b := "https://a.example.org", "https://a.example.org/cpa"
	if _, err := v.Read(a); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("unexpected first read", err)
	}
	if _, err := os.Stat(v.dir); !os.IsNotExist(err) {
		t.Fatal("empty launch should not create key material")
	}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	load := func(path string) []byte { t.Helper(); data, err := os.ReadFile(path); must(err); return data }
	const key = "mock-private-token-abc"
	must(v.Store(a, key))
	must(v.Store(b, "mock-second"))
	data := load(v.path(a))
	if bytes.Contains(data, []byte(key)) {
		t.Fatal("plaintext credential written")
	}
	for path, mode := range map[string]os.FileMode{v.dir: 0700, v.path(a): 0600, filepath.Join(v.dir, "local.key"): 0600} {
		f, err := os.Lstat(path)
		must(err)
		if f.Mode().Perm() != mode {
			t.Fatal("wrong permissions", f.Mode())
		}
	}
	must(v.Store(a, key))
	if bytes.Equal(data, load(v.path(a))) {
		t.Fatal("missing random nonce")
	}
	v = newLocalVault(base)
	got, err := v.Read(a)
	must(err)
	if got != key {
		t.Fatal("restore")
	}
	must(os.WriteFile(v.path(a), load(v.path(b)), 0600))
	if _, err = v.Read(a); err == nil {
		t.Fatal("cross-site substitution")
	}
	must(os.WriteFile(v.path(a), data[:5], 0600))
	if _, err = v.Read(a); err == nil {
		t.Fatal("truncated record accepted")
	}
	must(v.Store(a, "new-key"))
	must(v.Delete(a))
	must(v.Delete(a))
	if _, err = v.Read(a); !os.IsNotExist(err) {
		t.Fatal("not deleted")
	}
	got, err = v.Read(b)
	must(err)
	if got != "mock-second" {
		t.Fatal("different site removed")
	}
	must(os.Symlink(v.path(b), v.path(a)))
	if _, err = v.Read(a); err == nil {
		t.Fatal("followed symlink")
	}
	must(os.Chmod(v.path(b), 0644))
	if _, err = v.Read(b); err == nil {
		t.Fatal("insecure credential permissions")
	}
	must(os.Chmod(v.dir, 0755))
	if err = v.Store(b, key); err == nil {
		t.Fatal("insecure directory permissions")
	}
}

func TestLocalVaultLifecycle(t *testing.T) {
	const secret = "dummy-management-value"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-API-Key") != secret {
			t.Error("wrong token")
			w.WriteHeader(401)
			return
		}
		fmt.Fprint(w, `{"data":{"items":[],"pages":0}}`)
	}))
	defer srv.Close()
	dir := t.TempDir()
	config := filepath.Join(dir, "settings.json")
	initial := fmt.Sprintf(`{"sites":[{"id":"a","root":%q,"name":"A","remember":true},{"id":"b","root":"https://b.example.org","platform":"cpa","name":"B","disabled":true,"remember":true,"manage":true}],"minutes":15}`, srv.URL)
	if err := os.WriteFile(config, []byte(initial), 0600); err != nil {
		t.Fatal(err)
	}
	imports := 0
	var result Fields
	build := func() *Controller {
		return &Controller{Path: config, Vault: newLocalVault(dir), LegacyRead: func(root string) (string, error) {
			imports++
			if root != "https://b.example.org" {
				t.Fatal("unexpected legacy read")
			}
			if imports == 1 {
				return "", errors.New("denied")
			}
			return secret, nil
		}, Notify: func(m Fields) {
			result = m
			data, _ := json.Marshal(m)
			if bytes.Contains(data, []byte(secret)) {
				t.Fatal("key in native message")
			}
		}}
	}
	c := build()
	send := func(r Request, want string) {
		t.Helper()
		result = nil
		c.handle(context.Background(), r)
		if result.str("event") != want {
			t.Fatalf("%s: %v", r.Action, result)
		}
	}
	boot := func() { c = build(); send(Request{Action: "boot"}, "ready") }
	boot()
	if result.flag("hasKey") || imports != 0 {
		t.Fatal("old credential accessed on launch")
	}
	send(Request{Action: "refresh"}, "snapshot")
	send(Request{Action: "toggle", Site: "a", Disabled: true}, "snapshot")
	send(Request{Action: "toggle", Site: "a"}, "snapshot")
	req := Request{Action: "connect", PlainHTTP: true, Site: "a", Root: srv.URL, Name: "A", Remember: true}
	send(req, "failure")
	req.Key = secret
	send(req, "snapshot")
	boot()
	if !result.flag("hasKey") || imports != 0 || c.live["a"].key != secret {
		t.Fatal("manual replacement failed")
	}
	send(Request{Action: "refresh"}, "snapshot")
	send(Request{Action: "importKey", Site: "a", Root: srv.URL}, "failure")
	send(Request{Action: "importKey", Site: "b", Root: "https://other.example.org"}, "failure")
	if imports != 0 {
		t.Fatal("unexpected import")
	}
	migrate := Request{Action: "importKey", Site: "b", Root: "https://b.example.org"}
	send(migrate, "failure")
	if c.prefs.Sites[1].LocalKey {
		t.Fatal("failed import marked as complete")
	}
	send(migrate, "snapshot")
	boot()
	send(migrate, "failure")
	if imports != 2 || !c.prefs.Sites[1].Manage || !c.prefs.Sites[1].Disabled || !c.prefs.Sites[1].LocalKey {
		t.Fatal("migration did not preserve settings")
	}
	req.Remember = false
	req.Key = ""
	send(req, "snapshot")
	if c.live["a"].key != secret {
		t.Fatal("session credential missing")
	}
	if _, err := c.Vault.Read(srv.URL); !os.IsNotExist(err) {
		t.Fatal("credential still stored")
	}
	boot()
	if result.flag("hasKey") {
		t.Fatal("session key persisted")
	}
	send(Request{Action: "forget", Site: "b"}, "snapshot")
	if _, err := c.Vault.Read(migrate.Root); !os.IsNotExist(err) || imports != 2 {
		t.Fatal("removal reached old keychain or left a credential")
	}
	data, err := os.ReadFile(config)
	if err != nil || strings.Contains(string(data), secret) {
		t.Fatal("settings must not contain keys")
	}
}
