// Package applehealth pairs a private FitLog profile with a write-only iPhone shortcut.
package applehealth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"math"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

var (
	ErrCredential = errors.New("invalid or expired Apple Health credential")
	ErrSample     = errors.New("invalid Apple Health measurement")
)

// InvalidMeasurement identifies the rejected field without echoing private data.
type InvalidMeasurement struct {
	Field   string
	Message string
}

func (e *InvalidMeasurement) Error() string { return e.Message }
func (e *InvalidMeasurement) Unwrap() error { return ErrSample }

type Store struct{ pool *pgxpool.Pool }

func NewStore(pool *pgxpool.Pool) *Store { return &Store{pool: pool} }

type Status struct {
	Enabled      bool       `json:"enabled"`
	LastSyncedAt *time.Time `json:"last_synced_at"`
}

type Reading struct {
	Date   string  `json:"date"`
	Metric string  `json:"metric"`
	Value  float64 `json:"value"`
}

const (
	RestingHeartRate = "resting_heart_rate_bpm"
	RespiratoryRate  = "respiratory_rate"
)

func hash(key string) []byte {
	sum := sha256.Sum256([]byte(key))
	return sum[:]
}

// IssueLink replaces the expiring management link without disturbing the paired phone.
func (s *Store) IssueLink(ctx context.Context, ownerID int64) (string, error) {
	key := rand.Text()
	_, err := s.pool.Exec(ctx, `INSERT INTO apple_health_connections(owner_id,setup_hash,setup_expires_at)
		VALUES ($1,$2,now()+interval '15 minutes')
		ON CONFLICT (owner_id) DO UPDATE SET setup_hash=EXCLUDED.setup_hash,setup_expires_at=EXCLUDED.setup_expires_at`, ownerID, hash(key))
	if err != nil {
		return "", err
	}
	return "/apple-health#" + key, nil
}

func (s *Store) Status(ctx context.Context, setupKey string) (Status, error) {
	var status Status
	err := s.pool.QueryRow(ctx, `SELECT sync_hash IS NOT NULL,last_synced_at FROM apple_health_connections
		WHERE setup_hash=$1 AND setup_expires_at>now()`, hash(setupKey)).Scan(&status.Enabled, &status.LastSyncedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return Status{}, ErrCredential
	}
	return status, err
}

func (s *Store) Connect(ctx context.Context, setupKey string) (string, error) {
	key := rand.Text()
	tag, err := s.pool.Exec(ctx, `UPDATE apple_health_connections SET sync_hash=$2,setup_hash=NULL,
		setup_expires_at=NULL,last_synced_at=NULL WHERE setup_hash=$1 AND setup_expires_at>now()`, hash(setupKey), hash(key))
	if err != nil {
		return "", err
	}
	if tag.RowsAffected() == 0 {
		return "", ErrCredential
	}
	return key, nil
}

func (s *Store) Disconnect(ctx context.Context, setupKey string) error {
	tag, err := s.pool.Exec(ctx, `UPDATE apple_health_connections SET sync_hash=NULL,setup_hash=NULL,
		setup_expires_at=NULL WHERE setup_hash=$1 AND setup_expires_at>now()`, hash(setupKey))
	if err == nil && tag.RowsAffected() == 0 {
		return ErrCredential
	}
	return err
}

func (s *Store) Save(ctx context.Context, syncKey string, sample Reading) error {
	if _, err := time.Parse(time.DateOnly, sample.Date); err != nil || sample.Date < "0001-01-01" {
		return &InvalidMeasurement{Field: "date", Message: "Для синхронизации нужна дата в формате ГГГГ-ММ-ДД. Проверьте формат даты в команде FitLog Health."}
	}
	if sample.Metric != RestingHeartRate && sample.Metric != RespiratoryRate {
		return &InvalidMeasurement{Field: "metric", Message: "Команда должна передать пульс в покое или частоту дыхания."}
	}
	if sample.Value < 0.01 || sample.Value > 999 || math.IsNaN(sample.Value) {
		return &InvalidMeasurement{Field: "value", Message: "Значение измерения должно быть числом от 0,01 до 999. Проверьте, что в команде выбрано значение образца здоровья."}
	}
	var heart, breathing *float64
	if sample.Metric == RestingHeartRate {
		heart = &sample.Value
	} else {
		breathing = &sample.Value
	}

	// The UPDATE locks the connection until the upsert finishes. Revocation and
	// concurrent uploads serialize on this row, including when both metrics arrive together.
	tag, err := s.pool.Exec(ctx, `WITH device AS (
		UPDATE apple_health_connections SET last_synced_at=statement_timestamp() WHERE sync_hash=$1 RETURNING owner_id
	) INSERT INTO recovery_entries(owner_id,source,external_id,entry_date,resting_heart_rate_bpm,respiratory_rate)
		SELECT owner_id,'apple_health','sync:apple-health:' || $2::text,$2::text::date,$3,$4 FROM device
		ON CONFLICT (owner_id,source,external_id) WHERE external_id IS NOT NULL
		DO UPDATE SET resting_heart_rate_bpm=COALESCE(EXCLUDED.resting_heart_rate_bpm,recovery_entries.resting_heart_rate_bpm),
			respiratory_rate=COALESCE(EXCLUDED.respiratory_rate,recovery_entries.respiratory_rate),updated_at=now()`,
		hash(syncKey), sample.Date, heart, breathing)
	if err == nil && tag.RowsAffected() == 0 {
		return ErrCredential
	}
	return err
}

type Profile struct {
	Status
	Readings []Reading
}

func (s *Store) Profile(ctx context.Context, ownerID int64) (Profile, error) {
	var p Profile
	err := s.pool.QueryRow(ctx, `SELECT sync_hash IS NOT NULL,last_synced_at FROM apple_health_connections WHERE owner_id=$1`, ownerID).Scan(&p.Enabled, &p.LastSyncedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return p, nil
	}
	if err != nil {
		return p, err
	}
	rows, err := s.pool.Query(ctx, `SELECT DISTINCT ON (m.metric) to_char(r.entry_date,'YYYY-MM-DD'),m.metric,m.value
		FROM recovery_entries r CROSS JOIN LATERAL (VALUES ('resting_heart_rate_bpm',r.resting_heart_rate_bpm),
			('respiratory_rate',r.respiratory_rate)) AS m(metric,value)
		WHERE owner_id=$1 AND source='apple_health' AND external_id='sync:apple-health:' || to_char(r.entry_date,'YYYY-MM-DD')
		  AND m.value IS NOT NULL
		ORDER BY m.metric,r.entry_date DESC,r.updated_at DESC,r.id DESC`, ownerID)
	if err != nil {
		return p, err
	}
	defer rows.Close()
	p.Readings, err = pgx.CollectRows(rows, pgx.RowToStructByPos[Reading])
	return p, err
}
