package motionlab

import (
	"encoding/json"
)

type changes struct {
	Revision  int             `json:"revision"`
	Stage     string          `json:"stage"`
	Set       json.RawMessage `json:"workout_set_id"`
	Reps      *[]Rep          `json:"repetitions"`
	TrimStart json.RawMessage `json:"trim_start_s"`
	TrimEnd   json.RawMessage `json:"trim_end_s"`
	AthleteX  json.RawMessage `json:"athlete_x"`
	AthleteY  json.RawMessage `json:"athlete_y"`
}

// An omitted field retains its value and explicit null clears it. Trim times
// are source-relative seconds; repetition times are relative to the proxy.
func (c changes) edit(a *Analysis) (string, error) {
	if c.Revision != a.Revision {
		return "", errConflict
	}
	trim := len(c.TrimStart) > 0 || len(c.TrimEnd) > 0
	athlete := len(c.AthleteX) > 0 || len(c.AthleteY) > 0
	if !trim && !athlete {
		if c.Reps == nil {
			return "", errInput
		}
		if a.ClipEnd == nil || a.paths["result.json"] == "" {
			return "", errConflict
		}
		if !validateReps(*c.Reps, *a.ClipEnd) {
			return "", errInput
		}
		a.Reps = c.Reps
		return "metrics", nil
	}
	if c.Reps != nil {
		return "", errInput
	}
	for _, f := range []struct {
		raw    json.RawMessage
		target **float64
	}{
		{c.TrimStart, &a.TrimStart}, {c.TrimEnd, &a.TrimEnd}, {c.AthleteX, &a.AthleteX}, {c.AthleteY, &a.AthleteY},
	} {
		if len(f.raw) == 0 {
			continue
		}
		if err := json.Unmarshal(f.raw, f.target); err != nil || *f.target != nil && **f.target < 0 {
			return "", errInput
		}
	}
	if (a.AthleteX == nil) != (a.AthleteY == nil) || a.AthleteX != nil && (*a.AthleteX > 1 || *a.AthleteY > 1) {
		return "", errInput
	}
	if a.TrimEnd != nil && (*a.TrimEnd <= 0 || a.TrimStart != nil && *a.TrimEnd <= *a.TrimStart) {
		return "", errInput
	}
	a.Reps = nil
	if trim || a.paths["proxy.mp4"] == "" {
		return "normalize", nil
	}
	return "pose", nil
}
