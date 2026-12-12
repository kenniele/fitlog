// Package motionreport generates an optional, evidence-linked report for a private analysis.
package motionreport

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
)

type options struct {
	AI     bool     `json:"ai_enabled"`
	Images bool     `json:"allow_ai_frames"`
	View   string   `json:"camera_view"`
	Weight *float64 `json:"weight_kg"`
	Reps   *int     `json:"declared_reps"`
	RIR    *float64 `json:"rir"`
}

type rep struct {
	Index     int      `json:"index"`
	Start     float64  `json:"start_s"`
	Turn      float64  `json:"turn_s"`
	End       float64  `json:"end_s"`
	Manual    string   `json:"provenance"`
	Amplitude *float64 `json:"amplitude_relative"`
}
type frame struct {
	T       float64              `json:"t"`
	Quality string               `json:"quality"`
	Angle   *float64             `json:"projected_elbow_deg"`
	Side    string               `json:"side"`
	Rep     *int                 `json:"rep"`
	Points  map[string][]float64 `json:"landmarks"`
}
type summary struct {
	Pull     *float64 `json:"median_pull_s"`
	Return   *float64 `json:"median_return_s"`
	Cycle    *float64 `json:"median_cycle_s"`
	Coverage *float64 `json:"coverage"`
}
type result struct {
	Duration    float64  `json:"duration_s"`
	Width       int      `json:"width"`
	Height      int      `json:"height"`
	Repetitions []rep    `json:"repetitions"`
	Frames      []frame  `json:"frames"`
	Limitations []string `json:"limitations"`
	Summary     summary  `json:"summary"`
}
type metric struct {
	Value      float64 `json:"value"`
	Unit       string  `json:"unit"`
	Provenance string  `json:"provenance"`
}
type evidence struct {
	Exercise    string             `json:"exercise"`
	View        string             `json:"camera_view"`
	Metrics     map[string]metric  `json:"metrics"`
	Limitations []string           `json:"limitations"`
	FrameTimes  map[string]float64 `json:"frame_times_s"`
}

func makeEvidence(r result, o options) evidence {
	e := evidence{"lat_pulldown_wide", o.View, map[string]metric{}, r.Limitations, map[string]float64{}}
	e.Metrics["clip.duration_s"] = metric{r.Duration, "s", "video_timing"}
	e.Metrics["set.rep_count"] = metric{float64(len(r.Repetitions)), "count", "segmentation"}
	for key, val := range map[string]*float64{"median_pull_s": r.Summary.Pull, "median_return_s": r.Summary.Return, "median_cycle_s": r.Summary.Cycle} {
		if val != nil {
			e.Metrics["set."+key] = metric{*val, "s", "video_timing"}
		}
	}
	if cov := r.Summary.Coverage; cov != nil {
		e.Metrics["clip.observed_coverage"] = metric{*cov, "fraction", "projected_2d"}
	}
	for _, v := range r.Repetitions {
		provenance := "video_timing"
		if v.Manual == "manual" {
			provenance = "manual"
		}
		prefix := fmt.Sprintf("rep.%d.", v.Index)
		if v.Amplitude != nil {
			e.Metrics[prefix+"relative_amplitude"] = metric{*v.Amplitude, "fraction", "projected_2d"}
		}
		for _, side := range []string{"L", "R"} {
			var lowest, highest *float64
			for _, f := range r.Frames {
				if f.Rep == nil || *f.Rep != v.Index || f.Side != side || f.Quality == "low" || f.Angle == nil {
					continue
				}
				if lowest == nil || *f.Angle < *lowest {
					lowest = f.Angle
				}
				if highest == nil || *f.Angle > *highest {
					highest = f.Angle
				}
			}
			if lowest != nil {
				e.Metrics[prefix+"elbow_"+side+"_min"] = metric{*lowest, "deg", "projected_2d"}
				e.Metrics[prefix+"elbow_"+side+"_max"] = metric{*highest, "deg", "projected_2d"}
			}
		}
		for key, val := range map[string]float64{"start_s": v.Start, "end_s": v.End, "pull_s": v.Turn - v.Start, "return_s": v.End - v.Turn, "duration_s": v.End - v.Start} {
			e.Metrics[prefix+key] = metric{val, "s", provenance}
		}
	}
	if o.Weight != nil {
		e.Metrics["user.weight_kg"] = metric{*o.Weight, "kg", "user_input"}
	}
	if o.Reps != nil {
		e.Metrics["user.declared_reps"] = metric{float64(*o.Reps), "count", "user_input"}
	}
	if o.RIR != nil {
		e.Metrics["user.rir"] = metric{*o.RIR, "count", "user_input"}
	}
	return e
}

// Crop the visible athlete's landmarks into memory. Avoid sending full frames or keeping temporary images.
func keyframes(ctx context.Context, dir string, r result, e *evidence) ([]map[string]string, error) {
	var parts []map[string]string
	if len(r.Frames) == 0 || len(r.Repetitions) == 0 {
		return parts, nil
	}
	indices := []int{0, len(r.Repetitions) / 2, len(r.Repetitions) - 1}
	used := map[int]bool{}
	for _, i := range indices {
		v := r.Repetitions[i]
		for _, t := range []float64{v.Start, v.Turn, v.End} {
			best := -1
			dist := 0.20
			for j, f := range r.Frames {
				if delta := math.Abs(f.T - t); delta < dist && f.Quality != "low" && len(f.Points) >= 3 {
					best = j
					dist = delta
				}
			}
			if best < 0 || used[best] {
				continue
			}
			used[best] = true
			f := r.Frames[best]
			left, top, right, bottom := r.Width, r.Height, 0, 0
			for _, p := range f.Points {
				if len(p) < 2 {
					continue
				}
				x, y := int(p[0]), int(p[1])
				left = min(left, x)
				top = min(top, y)
				right = max(right, x)
				bottom = max(bottom, y)
			}
			pad := max(right-left, bottom-top) / 4
			x, y := max(0, left-pad), max(0, top-pad)
			w, h := min(r.Width, right+pad)-x, min(r.Height, bottom+pad)-y
			if w < 16 || h < 16 {
				continue
			}
			filter := fmt.Sprintf("crop=%d:%d:%d:%d,scale=384:384:force_original_aspect_ratio=decrease", w, h, x, y)
			// The input is our H.264 proxy. The crop and seek arguments contain
			// bounded numeric values and are passed directly without a shell.
			cmd := exec.CommandContext(ctx, "ffmpeg", // #nosec G204 -- private generated proxy and numeric crop only
				"-v", "error", "-nostdin", "-protocol_whitelist", "file,pipe", "-format_whitelist", "mov",
				"-ss", strconv.FormatFloat(f.T, 'f', 6, 64), "-i", filepath.Join(dir, "proxy.mp4"),
				"-frames:v", "1", "-vf", filter, "-f", "image2pipe", "-c:v", "mjpeg", "pipe:1")
			cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "LC_ALL=C"}
			var buf bytes.Buffer
			cmd.Stdout = &buf
			if err := cmd.Run(); err != nil {
				return nil, errors.New("report frame extraction failed")
			}
			if buf.Len() == 0 {
				continue
			}
			id := fmt.Sprintf("frame.%d", best)
			e.FrameTimes[id] = f.T
			parts = append(parts, map[string]string{"type": "input_text", "text": id}, map[string]string{"type": "input_image", "image_url": "data:image/jpeg;base64," + base64.StdEncoding.EncodeToString(buf.Bytes()), "detail": "low"})
		}
	}
	return parts, nil
}
func readResult(dir string) (result, error) {
	var r result
	f, err := os.Open(filepath.Join(dir, "result.json"))
	if err != nil {
		return r, err
	}
	defer f.Close()
	if err = json.NewDecoder(io.LimitReader(f, 64<<20)).Decode(&r); err != nil {
		return r, err
	}
	if r.Duration <= 0 || len(r.Repetitions) > 1000 {
		return r, errors.New("invalid result duration or repetitions")
	}
	return r, nil
}
