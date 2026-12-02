package store

import (
	"sync"
	"time"
)

// maxEntries bounds the replay sets and the rate counters. The rate limits
// keep them far below it; reaching it refuses, it never forgets early.
const maxEntries = 100_000

// expirySet holds keys until their time, for the nonces of signed requests
// and the jti of tokens: each may be used once while it could still pass.
type expirySet struct {
	mu sync.Mutex
	m  map[string]time.Time
}

func newExpirySet() *expirySet {
	return &expirySet{m: map[string]time.Time{}}
}

// add records key until the given time. It is false when key is already
// there, or the set is full.
func (s *expirySet) add(key string, until, now time.Time) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if exp, ok := s.m[key]; ok && now.Before(exp) {
		return false
	}
	if len(s.m) >= maxEntries/2 {
		for k, exp := range s.m {
			if !now.Before(exp) {
				delete(s.m, k)
			}
		}
	}
	if len(s.m) >= maxEntries {
		return false
	}
	s.m[key] = until
	return true
}

// limiter counts per key in the current minute.
type limiter struct {
	mu     sync.Mutex
	minute int64
	counts map[string]int
}

func newLimiter() *limiter {
	return &limiter{counts: map[string]int{}}
}

func (l *limiter) roll(now time.Time) {
	if m := now.Unix() / 60; m != l.minute {
		l.minute = m
		clear(l.counts)
	}
}

// take counts one for key, and is false when key has had limit already.
func (l *limiter) take(key string, limit int, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.roll(now)
	n, ok := l.counts[key]
	if n >= limit || (!ok && len(l.counts) >= maxEntries) {
		return false
	}
	l.counts[key] = n + 1
	return true
}

// over is whether key has had limit already, without counting.
func (l *limiter) over(key string, limit int, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.roll(now)
	n, ok := l.counts[key]
	return n >= limit || (!ok && len(l.counts) >= maxEntries)
}

// hit counts one for key.
func (l *limiter) hit(key string, now time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.roll(now)
	if _, ok := l.counts[key]; ok || len(l.counts) < maxEntries {
		l.counts[key]++
	}
}
