package workers

import (
	"context"
	"encoding/json"
	"strings"
)

type acpConfigOption struct {
	ID           string               `json:"id"`
	Category     string               `json:"category"`
	CurrentValue string               `json:"currentValue"`
	Options      []acpSelectOptionAny `json:"options"`
}

type acpSelectOptionAny struct {
	Value   string               `json:"value"`
	Name    string               `json:"name"`
	Group   string               `json:"group"`
	Options []acpSelectOptionAny `json:"options"`
}

func (s *acpSession) indexConfigOptions(opts []acpConfigOption, captureNative bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.indexConfigOptionsLocked(opts, captureNative)
}

func (s *acpSession) indexConfigOptionsLocked(opts []acpConfigOption, captureNative bool) {
	capturedAny := false
	for _, opt := range opts {
		switch opt.ID {
		case "model":
			s.currentModel = opt.CurrentValue
			if captureNative && !s.nativeCaptured {
				s.nativeModel = opt.CurrentValue
				capturedAny = true
			}
			s.modelOptions = map[string]string{}
			flattenACPOptions(opt.Options, func(val, name string) {
				s.modelOptions[val] = val
				s.modelOptions[strings.ToLower(val)] = val
				if name != "" {
					s.modelOptions[strings.ToLower(name)] = val
				}
				var tuple []string
				if json.Unmarshal([]byte(val), &tuple) == nil && len(tuple) >= 2 {
					s.modelOptions[strings.ToLower(tuple[1])] = val
					s.modelOptions[strings.ToLower(tuple[0]+"/"+tuple[1])] = val
				}
			})
		case "reasoning_effort", "thought_level":
			s.currentEffort = opt.CurrentValue
			if captureNative && !s.nativeCaptured {
				s.nativeEffort = opt.CurrentValue
				capturedAny = true
			}
			s.effortOptions = map[string]string{}
			flattenACPOptions(opt.Options, func(val, name string) {
				s.effortOptions[val] = val
				s.effortOptions[strings.ToLower(val)] = val
				if name != "" {
					s.effortOptions[strings.ToLower(name)] = val
				}
			})
		}
	}
	if captureNative && !s.nativeCaptured && capturedAny {
		s.nativeCaptured = true
	}
}

func flattenACPOptions(items []acpSelectOptionAny, fn func(val, name string)) {
	for _, it := range items {
		if len(it.Options) > 0 {
			flattenACPOptions(it.Options, fn)
			continue
		}
		if strings.TrimSpace(it.Value) != "" {
			fn(strings.TrimSpace(it.Value), strings.TrimSpace(it.Name))
		}
	}
}

func (s *acpSession) resolveModelOption(want string) string {
	want = strings.TrimSpace(want)
	if want == "" {
		return ""
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if v, ok := s.modelOptions[want]; ok {
		return v
	}
	if v, ok := s.modelOptions[strings.ToLower(want)]; ok {
		return v
	}
	return want
}

func (s *acpSession) resolveEffortOption(want string) string {
	want = strings.TrimSpace(want)
	if want == "" {
		return ""
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if v, ok := s.effortOptions[want]; ok {
		return v
	}
	if v, ok := s.effortOptions[strings.ToLower(want)]; ok {
		return v
	}
	return strings.ToLower(want)
}

func (s *acpSession) configureTurn(ctx context.Context, spec TurnStartSpec) error {
	if s.adapter != nil && s.adapter.agy != nil {
		return s.configureAgyTurn(ctx, spec)
	}
	return s.applyDeepSeekOverrides(ctx, spec.Model, spec.ReasoningEffort)
}
