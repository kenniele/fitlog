package motionlab

import (
	"context"
	"encoding/json"
)

// Health exposes queue pressure and a rolling distribution of actual stage
// timings for the dashboard owner. A crashed worker's expired lease counts as
// waiting until another worker takes over.
type Health struct {
	Active          int             `json:"active_jobs"`
	Waiting         int             `json:"waiting_jobs"`
	Oldest          *float64        `json:"oldest_wait_s"`
	FailedAnalyses  int             `json:"failed_analyses"`
	PartialAnalyses int             `json:"partial_analyses"`
	FailedStages    int             `json:"failed_stages"`
	Latency         json.RawMessage `json:"stage_latency_ms"`
	Days            int             `json:"sample_days"`
}

func (s *Service) health(ctx context.Context, owner int64) (Health, error) {
	h := Health{Days: 30}
	err := s.db.QueryRow(ctx, `
 WITH owned AS MATERIALIZED (
   SELECT id,status,stages,updated_at FROM motion_analyses WHERE owner_id=$1
 ), queue AS (
   SELECT j.available_at,j.lease_until>now() AS active
   FROM motion_jobs j JOIN owned a ON a.id=j.analysis_id
 ), stage_samples AS (
   SELECT stage.key,stage.value
   FROM owned CROSS JOIN LATERAL jsonb_each(owned.stages) stage
   WHERE owned.updated_at>=now()-($2 * interval '1 day')
 ), latency AS (
   SELECT key, count(*) AS samples,
     percentile_cont(0.5) WITHIN GROUP (ORDER BY (value->>'elapsed_ms')::float8) AS p50,
     percentile_cont(0.95) WITHIN GROUP (ORDER BY (value->>'elapsed_ms')::float8) AS p95
   FROM stage_samples WHERE value->>'status'='succeeded' AND value ? 'elapsed_ms'
    AND (value->>'finished_at')::timestamptz>=now()-($2 * interval '1 day')
   GROUP BY key
 )
 SELECT (SELECT count(*) FROM queue WHERE active),
   (SELECT count(*) FROM queue WHERE active IS NOT TRUE),
   (SELECT greatest(0,extract(epoch FROM now()-min(available_at)))::float8 FROM queue WHERE active IS NOT TRUE HAVING count(*)>0),
   (SELECT count(*) FROM owned WHERE status='failed'),
   (SELECT count(*) FROM owned WHERE status='partial'),
   (SELECT count(*) FROM owned CROSS JOIN LATERAL jsonb_each(owned.stages) stage WHERE stage.value->>'status'='failed'),
   (SELECT coalesce(jsonb_object_agg(key,jsonb_build_object('samples',samples,'p50',p50,'p95',p95)),'{}') FROM latency)
 `, owner, h.Days).Scan(&h.Active, &h.Waiting, &h.Oldest, &h.FailedAnalyses, &h.PartialAnalyses, &h.FailedStages, &h.Latency)
	return h, err
}
