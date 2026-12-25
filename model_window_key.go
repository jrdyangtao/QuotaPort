package main

import (
	"context"
	"crypto/rand"
	"fmt"
	"net/url"
	"time"
)

// Request a unique custom key so even a lost create reply can be reconciled
// without trusting a display name. Only the proof, never the key, is journaled.
type leasedKey struct {
	ID                int64
	User              int64 `json:"user_id"`
	Group             int64 `json:"group_id"`
	Key, Name, Status string
	Quota             float64
	Used              *float64  `json:"quota_used"`
	Expires           time.Time `json:"expires_at"`
	Created           time.Time `json:"created_at"`
}

func (k windowKey) owns(v leasedKey) bool {
	return v.ID > 0 && v.User > 0 && (k.Owner == 0 || k.Owner == v.User) && (k.ID == 0 || v.ID == k.ID) && k.Name == v.Name && v.Key != "" && identity("window-key", v.Key) == k.Proof
}
func (k windowKey) valid(v leasedKey, group int64) bool {
	return k.owns(v) && v.Status == "active" && v.Group == group && v.Quota == k.Quota && v.Used != nil && *v.Used == 0 && v.Expires.Unix() == k.Expires && time.Until(v.Expires) > time.Minute && time.Until(v.Expires) <= 20*time.Minute
}
func (w windowConn) findKey(ctx context.Context, name string) ([]leasedKey, error) {
	var d struct {
		Total *int
		Page  int
		Items []leasedKey
	}
	if e := w.request(ctx, "GET", "/api/v1/keys?page=1&page_size=2&search="+url.QueryEscape(name), nil, &d); e != nil {
		return nil, e
	}
	if d.Page != 1 || d.Total == nil || *d.Total != len(d.Items) || d.Items == nil || len(d.Items) > 1 {
		return nil, errWindowKey
	}
	return d.Items, nil
}
func (w windowConn) preflightUser(ctx context.Context) error {
	var groups []struct {
		ID               int64
		Platform, Status string
	}
	if e := w.request(ctx, "GET", "/api/v1/groups/available", nil, &groups); e != nil {
		return e
	}
	hits := 0
	for _, g := range groups {
		if g.ID == w.Group && g.Status == "active" && g.Platform == "openai" {
			hits++
		}
	}
	if hits != 1 {
		return errWindowKey
	}
	client := probeClient()
	defer client.CloseIdleConnections()
	s := usageProbe{site: w.snapshot(), strict: true}
	r, e := s.lookup(ctx, client, "client:qp-"+rand.Text())
	if e != nil {
		return e
	}
	if r.Account != 0 {
		return errReceipt
	}
	return nil
}
func (p *recoveryPlan) lease(ctx context.Context, s windowStore, quota float64) (string, error) {
	return p.leaseFor(ctx, s, quota, 10, false)
}
func (p *recoveryPlan) leaseFor(ctx context.Context, s windowStore, quota float64, minutes int, extend bool) (string, error) {
	if minutes < 2 || minutes > 20 || extend != (minutes > 10) {
		return "", errAuditLimits
	}
	w := p.Conn
	name := "QP-" + rand.Text()
	secret := "sk-" + rand.Text() + rand.Text()
	prior, e := w.findKey(ctx, name)
	if e != nil {
		return "", e
	}
	if len(prior) != 0 {
		return "", errWindowKey
	}
	k := &windowKey{Name: name, Proof: identity("window-key", secret), Quota: quota, Expires: time.Now().Add(time.Duration(minutes) * time.Minute).Unix()}
	p.Key = k
	if e = s.save(p); e != nil {
		return "", e
	}
	var created leasedKey
	if e = w.request(ctx, "POST", "/api/v1/keys", Fields{"name": name, "custom_key": secret, "quota": quota, "expires_in_days": 1, "group_id": w.Group}, &created); e != nil {
		return "", e
	}
	if !k.owns(created) {
		return "", errWindowKey
	}
	k.ID = created.ID
	k.Owner = created.User
	k.Created = true
	if e = s.save(p); e != nil {
		return "", e
	}
	if created.Group != w.Group || created.Quota != quota || created.Status != "active" || created.Expires.Before(time.Now()) || time.Until(created.Expires) > 26*time.Hour {
		return "", errWindowKey
	}
	path := fmt.Sprintf("/api/v1/keys/%d", k.ID)
	var updated, read leasedKey
	if e = w.request(ctx, "PUT", path, Fields{"expires_at": time.Unix(k.Expires, 0).UTC().Format(time.RFC3339), "quota": quota, "group_id": w.Group}, &updated); e != nil {
		return "", e
	}
	if !k.valid(updated, w.Group) {
		return "", errWindowKey
	}
	if e = w.request(ctx, "GET", path, nil, &read); e != nil {
		return "", e
	}
	if !k.valid(read, w.Group) || read.User != created.User {
		return "", errWindowKey
	}
	return secret, nil
}
func (p *recoveryPlan) revoke(ctx context.Context) error {
	k, w := p.Key, p.Conn
	keys, e := w.findKey(ctx, k.Name)
	if e != nil {
		return e
	}
	if len(keys) == 0 {
		if k.ID > 0 {
			return w.confirmMissing(ctx, k.ID)
		}
		// A timed-out create can commit after a negative read. Do not declare
		// success in that case until even the server's creation TTL has elapsed.
		if !k.Created && time.Since(time.Unix(p.Created, 0)) < 26*time.Hour {
			return errWindowKey
		}
		return nil
	}
	if !k.owns(keys[0]) {
		return errWindowKey
	}
	path := fmt.Sprintf("/api/v1/keys/%d", keys[0].ID)
	var current leasedKey
	if e = w.request(ctx, "GET", path, nil, &current); e != nil {
		return e
	}
	if !k.owns(current) || current.ID != keys[0].ID || current.User != keys[0].User {
		return errWindowKey
	}
	var ack Fields
	if e = w.request(ctx, "DELETE", path, nil, &ack); e != nil {
		return e
	}
	keys, e = w.findKey(ctx, k.Name)
	if e != nil || len(keys) != 0 {
		return errWindowKey
	}
	return w.confirmMissing(ctx, current.ID)
}

// A name search alone cannot distinguish removal from an administrator rename.
func (w windowConn) confirmMissing(ctx context.Context, id int64) error {
	var key leasedKey
	e := w.request(ctx, "GET", fmt.Sprintf("/api/v1/keys/%d", id), nil, &key)
	if e != windowHTTPError(404) {
		return errWindowKey
	}
	return nil
}

// Recheck a live lease on every local admission, including parallel probes.
func (p *recoveryPlan) checkLease(ctx context.Context) error {
	k := p.Key
	if k == nil || !k.Created || k.ID <= 0 || time.Until(time.Unix(k.Expires, 0)) < 16*time.Second {
		return errWindowKey
	}
	var v leasedKey
	if e := p.Conn.request(ctx, "GET", fmt.Sprintf("/api/v1/keys/%d", k.ID), nil, &v); e != nil {
		return e
	}
	if !k.owns(v) || v.Group != p.Conn.Group || v.Status != "active" || v.Quota != k.Quota || v.Expires.Unix() != k.Expires || v.Used == nil || *v.Used < 0 || *v.Used >= k.Quota {
		return errWindowKey
	}
	return nil
}
