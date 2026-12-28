package model

import "strings"

const (
	SpeedStandard  = ""
	SpeedFast      = "fast"
	SpeedUltrafast = "ultrafast"
)

// NormalizeSpeed validates and canonicalizes a requested speed tier.
func NormalizeSpeed(raw string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "standard", "default":
		return SpeedStandard, true
	case SpeedFast:
		return SpeedFast, true
	case SpeedUltrafast:
		return SpeedUltrafast, true
	default:
		return "", false
	}
}

// CanonicalSpeeds returns the supported non-standard speed tiers in display order.
func CanonicalSpeeds(speeds []string, fast bool) []string {
	hasFast := fast
	hasUltrafast := false
	for _, raw := range speeds {
		switch strings.ToLower(strings.TrimSpace(raw)) {
		case SpeedFast, "priority":
			hasFast = true
		case SpeedUltrafast:
			hasUltrafast = true
		}
	}
	if !hasFast && !hasUltrafast {
		return nil
	}
	out := make([]string, 0, 2)
	if hasFast {
		out = append(out, SpeedFast)
	}
	if hasUltrafast {
		out = append(out, SpeedUltrafast)
	}
	return out
}

func effectiveSpeed(speed string, fast bool) string {
	trimmed := strings.ToLower(strings.TrimSpace(speed))
	if trimmed != "" {
		if normalized, ok := NormalizeSpeed(trimmed); ok {
			return normalized
		}
		return trimmed
	}
	if fast {
		return SpeedFast
	}
	return SpeedStandard
}

func (s Selection) EffectiveSpeed() string {
	return effectiveSpeed(s.Speed, s.Fast)
}

func (s *Selection) SyncSpeed() {
	speed := s.EffectiveSpeed()
	s.Speed = speed
	s.Fast = speed == SpeedFast
}

func (p Profile) EffectiveSpeed() string {
	return effectiveSpeed(p.Speed, p.Fast)
}

func (p *Profile) SyncSpeed() {
	speed := p.EffectiveSpeed()
	p.Speed = speed
	p.Fast = speed == SpeedFast
}

func (m ModelInfo) EffectiveSpeeds() []string {
	return CanonicalSpeeds(m.Speeds, m.Fast)
}
