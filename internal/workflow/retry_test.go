package workflow

import (
	"strings"
	"testing"
	"time"
)

func TestParseRetryAndTimeout(t *testing.T) {
	tests := []struct{ name, yaml, want string }{
		{"run with all fields", "name: n\nsteps: [{id: a, run: x, timeout: 5m, retry: {max: 3, delay: 2s, backoff: exponential, max_delay: 1m}}]", ""},
		{"prompt", "name: n\nsteps: [{id: a, prompt: x, retry: {max: 1}}]", ""},
		{"call", "name: n\nsteps: [{id: a, call: other, timeout: 1h, retry: {max: 2, backoff: linear}}]", ""},
		{"parallel timeout", "name: n\nsteps: [{id: a, timeout: 1m, parallel: {steps: [{id: b, run: x}, {id: c, run: y}]}}]", ""},
		{"parallel retry", "name: n\nsteps: [{id: a, retry: {max: 1}, parallel: {steps: [{id: b, run: x}, {id: c, run: y}]}}]", "only apply to run, prompt and call"},
		{"wait", "name: n\nsteps: [{id: a, wait: 1s, timeout: 1m}]", "only apply to run, prompt and call"},
		{"input", "name: n\nsteps: [{id: a, input: q, retry: {max: 1}}]", "only apply to run, prompt and call"},
		{"loop", "name: n\nsteps: [{id: a, timeout: 1m, loop: {max: 1, steps: [{id: b, run: x}]}}]", "only apply to run, prompt and call"},
		{"bad timeout", "name: n\nsteps: [{id: a, run: x, timeout: soon}]", "invalid timeout duration"},
		{"zero timeout", "name: n\nsteps: [{id: a, run: x, timeout: 0s}]", "must be positive"},
		{"huge timeout", "name: n\nsteps: [{id: a, run: x, timeout: 3000h}]", "must be at most"},
		{"max 0", "name: n\nsteps: [{id: a, run: x, retry: {max: 0}}]", "retry max must be between"},
		{"max too high", "name: n\nsteps: [{id: a, run: x, retry: {max: 21}}]", "retry max must be between"},
		{"unknown backoff", "name: n\nsteps: [{id: a, run: x, retry: {max: 1, backoff: random}}]", "unknown retry backoff"},
		{"bad delay", "name: n\nsteps: [{id: a, run: x, retry: {max: 1, delay: x}}]", "invalid retry delay duration"},
		{"negative delay", "name: n\nsteps: [{id: a, run: x, retry: {max: 1, delay: -1s}}]", "must be positive"},
		{"bad max_delay", "name: n\nsteps: [{id: a, run: x, retry: {max: 1, max_delay: 0s}}]", "must be positive"},
		{"max_delay below delay", "name: n\nsteps: [{id: a, run: x, retry: {max: 1, delay: 5s, max_delay: 2s}}]", "below the delay"},
		{"max_delay below default delay", "name: n\nsteps: [{id: a, run: x, retry: {max: 1, max_delay: 100ms}}]", "below the delay"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := Parse([]byte(tt.yaml))
			if tt.want == "" && err != nil {
				t.Fatalf("err = %v", err)
			}
			if tt.want != "" && (err == nil || !strings.Contains(err.Error(), tt.want)) {
				t.Fatalf("err = %v, want %q", err, tt.want)
			}
		})
	}
}

func TestRetryDelayFor(t *testing.T) {
	s := time.Second
	tests := []struct {
		name    string
		r       Retry
		attempt int
		want    time.Duration
	}{
		{"default is fixed 1s", Retry{Max: 3}, 3, s},
		{"fixed", Retry{Delay: "2s", Backoff: "fixed"}, 4, 2 * s},
		{"linear 1", Retry{Delay: "2s", Backoff: "linear"}, 1, 2 * s},
		{"linear 3", Retry{Delay: "2s", Backoff: "linear"}, 3, 6 * s},
		{"exponential 1", Retry{Delay: "2s", Backoff: "exponential"}, 1, 2 * s},
		{"exponential 4", Retry{Delay: "2s", Backoff: "exponential"}, 4, 16 * s},
		{"capped", Retry{Delay: "2s", Backoff: "exponential", MaxDelay: "10s"}, 4, 10 * s},
		{"linear capped", Retry{Delay: "4s", Backoff: "linear", MaxDelay: "10s"}, 3, 10 * s},
		{"no overflow", Retry{Delay: "24h", Backoff: "exponential"}, 20, MaxWait},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.r.DelayFor(tt.attempt); got != tt.want {
				t.Errorf("DelayFor(%d) = %v, want %v", tt.attempt, got, tt.want)
			}
		})
	}
}
