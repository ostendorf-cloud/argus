package server

import (
	"context"
	"errors"
	"time"
)

// RunUntil is Run for a process that shuts down. It calls Tick every Config.Tick until stop
// is closed. A pass that is running when stop closes may finish for up to grace. After that
// its context ends and the pass returns at its next check of the context. The next start
// heals what a cut pass left, because every pass reads the state again.
//
// A pass that ignores its cancelled context is waited for at most grace more. RunUntil then
// returns ErrTickStuck, and the caller exits non zero.
//
// Only one replica may run it: the pass takes no lock in the database.
func (s *Server) RunUntil(stop <-chan struct{}, grace time.Duration) error {
	return s.runUntil(stop, grace, s.Tick)
}

// ErrTickStuck means a pass of the loop did not end after its context was cancelled.
var ErrTickStuck = errors.New("a pass of the loop did not end after it was cancelled")

func (s *Server) runUntil(stop <-chan struct{}, grace time.Duration, tick func(context.Context)) error {
	tickCtx, cancel := context.WithCancel(context.Background())
	defer cancel()
	t := time.NewTicker(s.cfg.Tick)
	defer t.Stop()
	for {
		select {
		case <-stop:
			return nil
		case <-t.C:
		}
		// Both channels may be ready, and select picks at random. A pass never starts after stop.
		select {
		case <-stop:
			return nil
		default:
		}
		done := make(chan struct{})
		began := time.Now()
		go func() {
			defer close(done)
			tick(tickCtx)
		}()
		select {
		case <-done:
		case <-stop:
			select {
			case <-done:
			case <-time.After(grace):
				s.log.Warn("shutdown: the pass of the loop did not end in time, it is cancelled", "grace", grace)
				cancel()
				select {
				case <-done:
				case <-time.After(grace):
					s.log.Error("shutdown: the pass of the loop ignores its cancelled context, giving up", "grace", grace)
					return ErrTickStuck
				}
			}
			s.metrics.ObserveTick(time.Since(began), s.now())
			return nil
		}
		s.metrics.ObserveTick(time.Since(began), s.now())
	}
}
