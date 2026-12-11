package server

import (
	"context"
	"time"
)

// RunUntil is Run for a process that shuts down. It calls Tick every Config.Tick until stop
// is closed. A pass that is running when stop closes may finish for up to grace. After that
// its context ends and the pass returns at its next check of the context. The next start
// heals what a cut pass left, because every pass reads the state again.
//
// Only one replica may run it: the pass takes no lock in the database.
func (s *Server) RunUntil(stop <-chan struct{}, grace time.Duration) {
	s.runUntil(stop, grace, s.Tick)
}

func (s *Server) runUntil(stop <-chan struct{}, grace time.Duration, tick func(context.Context)) {
	tickCtx, cancel := context.WithCancel(context.Background())
	defer cancel()
	t := time.NewTicker(s.cfg.Tick)
	defer t.Stop()
	for {
		select {
		case <-stop:
			return
		case <-t.C:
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
				<-done
			}
			s.metrics.ObserveTick(time.Since(began), s.now())
			return
		}
		s.metrics.ObserveTick(time.Since(began), s.now())
	}
}
