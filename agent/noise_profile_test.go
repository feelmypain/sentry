package agent

import (
	"strings"
	"testing"

	"github.com/feelmypain/sentry/egress"
)

func TestNoisePromptBlockOffAndUnknown(t *testing.T) {
	t.Parallel()
	for _, p := range []egress.Profile{"", egress.ProfileOff, egress.Profile("unknown"), egress.Profile("turbo")} {
		if got := NoisePromptBlock(p); got != "" {
			t.Errorf("NoisePromptBlock(%q) = %q, want empty", p, got)
		}
	}
}

func TestNoisePromptBlockProfiles(t *testing.T) {
	t.Parallel()
	cases := []struct {
		profile egress.Profile
		want    []string
	}{
		{
			profile: egress.ProfileQuiet,
			want: []string{
				"[Noise profile: quiet.",
				"0.5 req/s per host",
				"burst 2",
				"1 request in flight per host (4 global)",
				"jitter 400-1200 ms",
				"- nmap: -T2 --max-rate 1 --scan-delay 2000ms --max-retries 2",
				"- nuclei: -rate-limit 1 -c 1",
				"- httpx: -rl 1 -t 1",
				"- katana: -rl 1 -c 1",
				"- ffuf: -rate 1 -t 1 -p 2",
				"- dalfox: --rate-limit 1 --delay 2000 --workers 1",
				"- sqlmap: --delay=2 --threads=1",
			},
		},
		{
			profile: egress.ProfileBalanced,
			want: []string{
				"[Noise profile: balanced.",
				"3 req/s per host",
				"burst 6",
				"3 requests in flight per host (12 global)",
				"jitter 80-250 ms",
				"- nmap: -T3 --max-rate 3 --max-retries 2",
				"- nuclei: -rate-limit 3 -c 3",
				"- httpx: -rl 3 -t 3",
				"- katana: -rl 3 -c 3",
				"- ffuf: -rate 3 -t 3",
				"- dalfox: --rate-limit 3 --workers 3",
				"- sqlmap: --delay=0.33 --threads=1",
			},
		},
		{
			profile: egress.ProfileAggressive,
			want: []string{
				"[Noise profile: aggressive.",
				"15 req/s per host",
				"burst 20",
				"8 requests in flight per host (32 global)",
				"jitter 10-40 ms",
				"- nmap: -T4 --max-rate 15 --max-retries 1",
				"- nuclei: -rate-limit 15 -c 8",
				"- httpx: -rl 15 -t 8",
				"- katana: -rl 15 -c 8",
				"- ffuf: -rate 15 -t 8",
				"- dalfox: --rate-limit 15 --workers 8",
				"- sqlmap: --delay=0.07 --threads=1",
			},
		},
	}

	for _, tc := range cases {
		got := NoisePromptBlock(tc.profile)
		if got == "" {
			t.Fatalf("%s: got empty block", tc.profile)
		}
		for _, want := range tc.want {
			if !strings.Contains(got, want) {
				t.Errorf("%s: missing %q in:\n%s", tc.profile, want, got)
			}
		}
	}
}

func TestPromptBuildersNoiseProfileInjection(t *testing.T) {
	prev := egress.CurrentProfile()
	prevOverride := PromptOverride
	t.Cleanup(func() {
		_ = egress.SetProfile(prev)
		PromptOverride = prevOverride
	})
	// Use a deterministic body so wall-clock {{.Now}} ticks cannot flake byte-for-byte checks.
	PromptOverride = func(string) (string, bool) { return "BASE_PROMPT", true }

	builders := map[string]func() string{
		"planner":   func() string { return plannerSystem("goal", "/data", "/work") },
		"worker":    func() string { return workerSystem("", "", "/data", "/run") },
		"mainagent": func() string { return mainAgentSystem("goal", "/data", "/work") },
		"chat":      func() string { return chatSystem("auto", "/data", "/work") },
	}

	if err := egress.SetProfile(egress.ProfileOff); err != nil {
		t.Fatal(err)
	}
	baselines := map[string]string{}
	for name, build := range builders {
		got := build()
		if strings.Contains(got, noiseProfileHeader) {
			t.Errorf("%s with ProfileOff unexpectedly contains noise block", name)
		}
		baselines[name] = got
	}

	for _, p := range []egress.Profile{egress.ProfileQuiet, egress.ProfileBalanced, egress.ProfileAggressive} {
		if err := egress.SetProfile(p); err != nil {
			t.Fatal(err)
		}
		wantSuffix := "\n\n" + NoisePromptBlock(p)
		for name, build := range builders {
			got := build()
			if got != baselines[name]+wantSuffix {
				t.Errorf("%s with %s prompt mismatch:\ngot:  %q\nwant: %q", name, p, got, baselines[name]+wantSuffix)
			}
		}
	}

	if err := egress.SetProfile(egress.ProfileOff); err != nil {
		t.Fatal(err)
	}
	for name, build := range builders {
		if got := build(); got != baselines[name] {
			t.Errorf("%s did not return byte-for-byte baseline after ProfileOff", name)
		}
	}
}
