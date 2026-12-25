package main

import (
	"context"
	"errors"
	"time"
)

// Zero is the backwards-compatible default, never unbounded. These are
// independent clocks: reading a report never extends an inference grant.
type auditLimits struct {
	Request, Normal, Drawing, Read, Verify, Workers, Lease int
	Extend, AutoRead, AutoVerify                           bool
}

func (v auditLimits) defaults() auditLimits {
	for p, n := range map[*int]int{&v.Request: 360, &v.Normal: 15, &v.Drawing: 20, &v.Read: 60, &v.Verify: 300, &v.Workers: 3, &v.Lease: 10} {
		if *p == 0 {
			*p = n
		}
	}
	return v
}
func (v auditLimits) valid() bool {
	v = v.defaults()
	return v.Request >= 10 && v.Request <= 600 && v.Normal >= 1 && v.Normal <= 30 && v.Drawing >= 1 && v.Drawing <= 30 && v.Read >= 5 && v.Read <= 90 && v.Verify >= 10 && v.Verify <= 600 && v.Workers >= 1 && v.Workers <= 3 && v.Lease >= 2 && v.Lease <= 20
}

var errAuditLimits = errors.New("请核对检测、报告与核费时限；超过 10 分钟的临时授权必须单独确认，不能自动续签")

func (o windowOptions) accountTime(cpa bool) time.Duration {
	if o.API == "" {
		return 8 * time.Minute
	}
	v := o.Times.defaults()
	n := v.Normal
	if o.Pelican {
		n = v.Drawing
	}
	if cpa {
		n = min(8, n)
	}
	return time.Duration(n) * time.Minute
}
func (o windowOptions) batchTime(n int, cpa bool) time.Duration {
	if o.API == "" {
		return 45 * time.Minute
	}
	v := o.Times.defaults()
	per := o.accountTime(cpa) + 6*time.Minute + time.Duration(v.Verify+v.Read)*time.Second
	if v.AutoRead {
		per += 3 * time.Minute
	}
	if v.AutoVerify {
		per += time.Duration(v.Verify) * time.Second
	}
	return min(3*time.Hour, time.Duration(n)*per)
}
func (o windowOptions) relayContext(ctx context.Context) context.Context {
	if o.API == "" {
		return ctx
	}
	v := limits(ctx)
	dur := time.Duration(o.Times.defaults().Request) * time.Second
	v.insideTotal = dur
	v.insideHead = min(dur, 180*time.Second)
	v.outsideTotal = dur + 45*time.Second
	return context.WithValue(ctx, limitFixture{}, v)
}
