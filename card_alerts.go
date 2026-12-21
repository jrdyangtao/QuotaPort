package main

const cardWarningSeconds int64 = 7 * 24 * 60 * 60

type cardKey struct {
	row    string
	expiry int64
}

type cardAlerts struct {
	// An account can have several cards with the same expiry. Remember the
	// largest count already announced for each mirror, only until that date.
	sent map[cardKey]int
}

func expiringCards(c *Cards, now int64) []int64 {
	if c == nil || c.Cached || c.Count <= 0 {
		return nil
	}
	var due []int64
	left := c.Count
	for _, t := range c.Dates {
		if t <= now {
			left--
		} else if t-now < cardWarningSeconds {
			due = append(due, t)
		}
	}
	if left <= 0 || len(due) == 0 {
		return nil
	}
	return due[:min(left, len(due))]
}

// Keep per-site detail, but base the global indicator and notification on
// the newest usable reading in a group, just like aggregate() in common.js.
// Re-evaluate on the native timer even if the user disabled auto-refresh.
func (a *cardAlerts) review(s *trayState, now int64, notify bool) (count int, firstDue int64) {
	s.Expiring = make(map[string][]int64)
	s.cardFlag = false
	if a.sent == nil {
		a.sent = map[cardKey]int{}
	}
	for k := range a.sent {
		if k.expiry <= now {
			delete(a.sent, k)
		}
	}
	type group struct {
		rows []string
		best string
		at   int64
	}
	groups := map[int]*group{}
	for i, r := range s.Rows {
		id := r.Group
		if id <= 0 {
			id = -1 - i
		}
		g := groups[id]
		if g == nil {
			g = &group{}
			groups[id] = g
		}
		key := rowKey(r)
		g.rows = append(g.rows, key)
		if r.Offline || r.Problem != "" || r.Duplicate || !s.includes(r, now) || r.Cards == nil || r.Cards.Cached {
			continue
		}
		if dates := expiringCards(r.Cards, now); len(dates) > 0 {
			s.Expiring[key] = dates
		}
		if g.best == "" || r.Sample > g.at {
			g.at, g.best = r.Sample, key
		}
	}
	for _, g := range groups {
		dates := s.Expiring[g.best]
		if len(dates) == 0 {
			continue
		}
		s.cardFlag = true
		if !notify || !s.Options.CardNotify || s.Demo || s.Busy {
			continue
		}
		byDate := map[int64]int{}
		for _, d := range dates {
			byDate[d]++
		}
		for d, n := range byDate {
			seen := 0
			for _, id := range g.rows {
				seen = max(seen, a.sent[cardKey{id, d}])
			}
			for _, id := range g.rows {
				a.sent[cardKey{id, d}] = max(seen, n)
			}
			if n <= seen {
				continue
			}
			count += n - seen
			if firstDue == 0 || d < firstDue {
				firstDue = d
			}
		}
	}
	return
}
