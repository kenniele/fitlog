package controlcenter

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"

	"fitlog/internal/domain"
)

type coachStore interface {
	createCoachLink(context.Context, int64, []byte, coachLink) (coachLink, error)
	listCoachLinks(context.Context, int64) ([]coachLink, error)
	findCoachLink(context.Context, int64, []byte) (coachLink, error)
	revokeCoachLink(context.Context, int64, int64) error
	DailyWindow(context.Context, int64, DateRange, *time.Location) ([]DailyPoint, error)
	coachWorkouts(context.Context, int64, domain.TimeRange) (map[string][]json.RawMessage, error)
}

var _ coachStore = (*PostgresRepository)(nil)

func (r *PostgresRepository) createCoachLink(ctx context.Context, ownerID int64, hash []byte, link coachLink) (coachLink, error) {
	// If we roll back the image, the previous release can still list and
	// revoke expiring archive links and only sees the shortest rolling window.
	err := r.pool.QueryRow(ctx, `INSERT INTO coach_links
  (owner_id, token_hash, label, history_days, nutrition, training, recovery, expires_at, all_history)
  VALUES ($1,$2,$3,CASE WHEN $9 THEN 7 ELSE $4 END,$5,$6,$7,$8,$9) RETURNING id`,
		ownerID, hash, link.Label, link.HistoryDays, link.Nutrition, link.Training, link.Recovery, link.ExpiresAt, link.AllHistory).Scan(&link.ID)
	return link, err
}

func (r *PostgresRepository) listCoachLinks(ctx context.Context, ownerID int64) ([]coachLink, error) {
	rows, err := r.pool.Query(ctx, `SELECT id, label, CASE WHEN NOT all_history THEN history_days END, all_history, nutrition, training, recovery, expires_at
  FROM coach_links WHERE owner_id=$1 AND (expires_at IS NULL OR expires_at>now()) ORDER BY id DESC`, ownerID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[coachLink])
}

func (r *PostgresRepository) findCoachLink(ctx context.Context, ownerID int64, hash []byte) (coachLink, error) {
	var link coachLink
	err := r.pool.QueryRow(ctx, `SELECT id,history_days,all_history,nutrition,training,recovery,expires_at
  FROM coach_links WHERE owner_id=$1 AND token_hash=$2 AND (expires_at IS NULL OR expires_at>now())`, ownerID, hash).
		Scan(&link.ID, &link.HistoryDays, &link.AllHistory, &link.Nutrition, &link.Training, &link.Recovery, &link.ExpiresAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return coachLink{}, ErrNotFound
	}
	return link, err
}

func (r *PostgresRepository) revokeCoachLink(ctx context.Context, ownerID, id int64) error {
	tag, err := r.pool.Exec(ctx, `DELETE FROM coach_links WHERE owner_id=$1 AND id=$2`, ownerID, id)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// Use the actual start day and the recorded session snapshot. The dashboard
// projection also includes notes, planned sets and results outside the grant.
func (r *PostgresRepository) coachWorkouts(ctx context.Context, ownerID int64, window domain.TimeRange) (map[string][]json.RawMessage, error) {
	rows, err := r.pool.Query(ctx, `
  SELECT to_char(s.started_at AT TIME ZONE $4,'YYYY-MM-DD'),
   jsonb_build_object(
    'name', s.program_name,
    'duration_seconds', extract(epoch FROM s.finished_at-s.started_at)::bigint,
    'exercises', COALESCE((
     SELECT jsonb_agg(jsonb_build_object('name',e.name,'sets',completed.items) ORDER BY e.position)
     FROM training_session_exercises e
     CROSS JOIN LATERAL (
      SELECT jsonb_agg(jsonb_build_object(
       'type',t.type,'weight_kg',t.actual_weight_kg,'reps',t.actual_reps,'rir',t.actual_rir
      ) ORDER BY t.position) AS items
      FROM training_sets t WHERE t.session_exercise_id=e.id AND t.completed_at IS NOT NULL
     ) completed
     WHERE e.session_id=s.id AND completed.items IS NOT NULL
    ),'[]'::jsonb))
  FROM training_sessions s
  WHERE s.owner_id=$1 AND s.status='finished' AND s.started_at >= $2 AND s.started_at < $3
  ORDER BY s.started_at,s.id`, ownerID, window.From, window.To, window.From.Location().String())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := make(map[string][]json.RawMessage)
	for rows.Next() {
		var day string
		var session json.RawMessage
		if err := rows.Scan(&day, &session); err != nil {
			return nil, err
		}
		result[day] = append(result[day], session)
	}
	return result, rows.Err()
}
