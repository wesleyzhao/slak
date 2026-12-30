package main

import (
	"sync"
	"time"
)

const (
	maxHandlers     = 64
	maxEventReads   = 32
	maxRequestsSec  = 80
	maxLoginMin     = 10
	maxJoinMin      = 10
	loginBodyLimit  = 1024
	writeBodyLimit  = 16384
	ownerCodeTTL    = 10 * time.Minute
	ownerSessionTTL = 8 * time.Hour
	defaultInvite   = time.Hour
	minInviteTTL    = time.Minute
	maxInviteTTL    = 24 * time.Hour
)

type limiter struct {
	mu         sync.Mutex
	sec        int64
	secCount   int
	loginMin   int64
	loginCount int
	joinMin    int64
	joinCount  int
}

func (l *limiter) allow(now time.Time, kind string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	unix := now.Unix()
	if unix != l.sec {
		l.sec, l.secCount = unix, 0
	}
	if l.secCount >= maxRequestsSec {
		return false
	}
	l.secCount++
	minute := unix / 60
	switch kind {
	case "login":
		if minute != l.loginMin {
			l.loginMin, l.loginCount = minute, 0
		}
		if l.loginCount >= maxLoginMin {
			return false
		}
		l.loginCount++
	case "join":
		if minute != l.joinMin {
			l.joinMin, l.joinCount = minute, 0
		}
		if l.joinCount >= maxJoinMin {
			return false
		}
		l.joinCount++
	}
	return true
}

func (a *app) acquire(event bool) bool {
	select {
	case a.handlers <- struct{}{}:
	default:
		return false
	}
	if event {
		select {
		case a.eventSlots <- struct{}{}:
			return true
		default:
			<-a.handlers
			return false
		}
	}
	return true
}

func (a *app) release(event bool) {
	if event {
		<-a.eventSlots
	}
	<-a.handlers
}
