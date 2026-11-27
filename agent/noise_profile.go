package agent

import (
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/feelmypain/sentry/egress"
)

const noiseProfileHeader = "[Noise profile: "

// NoisePromptBlock returns a concise, actionable low-and-slow guidance block
// for the given egress noise profile, listing its per-host limits and exact
// rate/delay/concurrency CLI flags for common scanners. Returns "" when p is
// egress.ProfileOff or unknown so prompts stay byte-for-byte unchanged by default.
func NoisePromptBlock(p egress.Profile) string {
	if p == egress.ProfileOff {
		return ""
	}
	limits := egress.LimitsFor(p)
	if limits.Name == egress.ProfileOff || limits.RPSPerHost <= 0 {
		return ""
	}

	rpsFlag := int(math.Round(limits.RPSPerHost))
	if rpsFlag < 1 {
		rpsFlag = 1
	}
	conc := limits.MaxInFlightHost
	if conc < 1 {
		conc = 1
	}
	delayMS := int(math.Round(1000.0 / limits.RPSPerHost))
	if delayMS < 1 {
		delayMS = 1
	}
	delaySecVal := math.Round((1.0/limits.RPSPerHost)*100) / 100
	delaySec := strconv.FormatFloat(delaySecVal, 'f', -1, 64)
	rpsDisplay := strconv.FormatFloat(limits.RPSPerHost, 'f', -1, 64)

	inFlight := fmt.Sprintf("%d requests", conc)
	if conc == 1 {
		inFlight = "1 request"
	}

	timing := "-T3"
	retries := "2"
	switch limits.Name {
	case egress.ProfileQuiet:
		timing = "-T2"
		retries = "2"
	case egress.ProfileBalanced:
		timing = "-T3"
		retries = "2"
	case egress.ProfileAggressive:
		timing = "-T4"
		retries = "1"
	}

	nmapFlags := fmt.Sprintf("%s --max-rate %d --max-retries %s", timing, rpsFlag, retries)
	ffufFlags := fmt.Sprintf("-rate %d -t %d", rpsFlag, conc)
	dalfoxFlags := fmt.Sprintf("--rate-limit %d --workers %d", rpsFlag, conc)
	if limits.RPSPerHost < 1 {
		nmapFlags = fmt.Sprintf("%s --max-rate %d --scan-delay %dms --max-retries %s", timing, rpsFlag, delayMS, retries)
		ffufFlags = fmt.Sprintf("-rate %d -t %d -p %s", rpsFlag, conc, delaySec)
		dalfoxFlags = fmt.Sprintf("--rate-limit %d --delay %d --workers %d", rpsFlag, delayMS, conc)
	}

	var b strings.Builder
	fmt.Fprintf(&b, "%s%s. Operator setting, not a target fact.]\n", noiseProfileHeader, limits.Name)
	fmt.Fprintf(&b, "Active target noise limits: <= %s req/s per host (burst %d), <= %s in flight per host (%d global), jitter %d-%d ms, >= %d ms between requests.\n",
		rpsDisplay, limits.BurstPerHost, inFlight, limits.MaxInFlightGlobal, limits.JitterMinMs, limits.JitterMaxMs, delayMS)
	b.WriteString("Use low-and-slow scanner flags matching this profile:\n")
	fmt.Fprintf(&b, "- nmap: %s\n", nmapFlags)
	fmt.Fprintf(&b, "- nuclei: -rate-limit %d -c %d\n", rpsFlag, conc)
	fmt.Fprintf(&b, "- httpx: -rl %d -t %d\n", rpsFlag, conc)
	fmt.Fprintf(&b, "- katana: -rl %d -c %d\n", rpsFlag, conc)
	fmt.Fprintf(&b, "- ffuf: %s\n", ffufFlags)
	fmt.Fprintf(&b, "- dalfox: %s\n", dalfoxFlags)
	fmt.Fprintf(&b, "- sqlmap: --delay=%s --threads=1\n", delaySec)
	fmt.Fprintf(&b, "For any other tool, stay at or below %s req/s per host, at most %s in flight, and at least %d ms between requests. Prefer passive/read-only checks, test one host at a time, do not run multiple scanners against the same host in parallel, back off on 429/503, and never raise the rate for a deadline.\n",
		rpsDisplay, inFlight, delayMS)
	b.WriteString("Sentry paces platform HTTP traffic and capture-proxy traffic under this profile; raw scanners (such as nmap) and commands bypassing the proxy are not paced automatically, so always pass the flags above.")
	return b.String()
}
