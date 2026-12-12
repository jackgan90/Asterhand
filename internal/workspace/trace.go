package workspace

import (
	"sync/atomic"
)

func (s *Service) EnableTrace(limit int) {
	s.traceMu.Lock()
	defer s.traceMu.Unlock()
	s.traceEnabled = limit > 0
	s.traceLimit = limit
	s.traceSeq = 0
	s.trace = nil
}

func (s *Service) TraceEvents() []TraceEvent {
	s.traceMu.Lock()
	defer s.traceMu.Unlock()
	return append([]TraceEvent(nil), s.trace...)
}

func (s *Service) SetIOHook(fn func(callID, tool string, eff Effect, relPath string)) {
	s.traceMu.Lock()
	s.ioHook = fn
	s.traceMu.Unlock()
}

func (s *Service) SetEndHook(fn func(callID, stage string)) {
	s.traceMu.Lock()
	s.endHook = fn
	s.traceMu.Unlock()
}

func (s *Service) recordTrace(callID, tool, stage string, eff Effect, root, key, access string) {
	s.traceMu.Lock()
	defer s.traceMu.Unlock()
	if !s.traceEnabled {
		return
	}
	seq := atomic.AddInt64(&s.traceSeq, 1)
	if len(s.trace) < s.traceLimit {
		s.trace = append(s.trace, TraceEvent{Seq: seq, CallID: callID, Tool: tool, Stage: stage, Effect: string(eff), Root: root, Key: key, Access: access})
	}
}

func (s *Service) fireIOHook(callID, tool string, eff Effect, relPath string) {
	s.traceMu.Lock()
	fn := s.ioHook
	s.traceMu.Unlock()
	if fn != nil {
		fn(callID, tool, eff, relPath)
	}
}

func (s *Service) fireEndHook(callID, stage string) {
	s.traceMu.Lock()
	fn := s.endHook
	s.traceMu.Unlock()
	if fn != nil {
		fn(callID, stage)
	}
}
