package server

import (
	"log"
	"net/http"

	"github.com/feelmypain/sentry/db"
	"github.com/feelmypain/sentry/egress"
)

const settingNoiseProfile = "noise_profile"

// startupNoiseProfile resolves the Target Noise Governor profile at startup:
// the persisted noise_profile DB setting overrides SENTRY_NOISE_PROFILE when valid.
func startupNoiseProfile(pg *db.DB) egress.Profile {
	if pg != nil {
		v, ok, err := pg.GetSetting(settingNoiseProfile)
		if err != nil {
			log.Printf("[egress] read %s setting: %v; keeping env profile", settingNoiseProfile, err)
		} else if ok && v != "" {
			if p, valid := egress.ValidProfile(v); valid {
				return p
			}
			log.Printf("[egress] stored %s=%q is invalid (want off, quiet, balanced, or aggressive); keeping env profile", settingNoiseProfile, v)
		}
	}
	return egress.CurrentProfile()
}

// noiseStatus returns the active noise profile, limits, optional User-Agent,
// and live per-host traffic governor counters.
func (s *Server) noiseStatus(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, egress.CurrentSnapshot())
}
