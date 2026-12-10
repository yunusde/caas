package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"caas-cp/config"
	"caas-shared/schemas"

	_ "github.com/lib/pq"
	_ "modernc.org/sqlite"
)

type sqlDialect int

const (
	dialectSQLite sqlDialect = iota
	dialectPostgres
)

// SQLStore implements Repository for both embedded SQLite (modernc.org/sqlite, CGO_ENABLED=0)
// and PostgreSQL (lib/pq).
type SQLStore struct {
	db      *sql.DB
	dialect sqlDialect
	mu      sync.Mutex // serializes SQLite write transactions cleanly
}

// NewStore opens a Repository according to StorageConfig.
func NewStore(cfg config.StorageConfig) (Repository, error) {
	switch strings.ToLower(strings.TrimSpace(cfg.Driver)) {
	case "", "sqlite":
		return NewSQLiteStore(cfg.DSN)
	case "postgres", "postgresql":
		return NewPostgresStore(cfg.DSN)
	default:
		return nil, fmt.Errorf("unsupported storage driver %q", cfg.Driver)
	}
}

// NewSQLiteStore opens a SQLite database in WAL mode using pure-Go modernc.org/sqlite.
func NewSQLiteStore(path string) (*SQLStore, error) {
	if path == "" {
		return nil, fmt.Errorf("sqlite path cannot be empty")
	}
	if path != ":memory:" && !strings.HasPrefix(path, "file:") {
		dir := filepath.Dir(path)
		if dir != "" && dir != "." {
			if err := os.MkdirAll(dir, 0o755); err != nil {
				return nil, fmt.Errorf("create sqlite dir %q: %w", dir, err)
			}
		}
	}

	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, fmt.Errorf("open sqlite %q: %w", path, err)
	}
	// Single open connection avoids SQLITE_BUSY across goroutines while keeping WAL fast.
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)

	return &SQLStore{db: db, dialect: dialectSQLite}, nil
}

// NewPostgresStore opens a PostgreSQL database using github.com/lib/pq.
func NewPostgresStore(dsn string) (*SQLStore, error) {
	if dsn == "" {
		return nil, fmt.Errorf("postgres dsn cannot be empty")
	}
	db, err := sql.Open("postgres", dsn)
	if err != nil {
		return nil, fmt.Errorf("open postgres: %w", err)
	}
	db.SetMaxOpenConns(20)
	db.SetMaxIdleConns(5)
	db.SetConnMaxLifetime(15 * time.Minute)
	return &SQLStore{db: db, dialect: dialectPostgres}, nil
}

func (s *SQLStore) Close() error {
	if s.db == nil {
		return nil
	}
	return s.db.Close()
}

func (s *SQLStore) lockIfSQLite() func() {
	if s.dialect == dialectSQLite {
		s.mu.Lock()
		return s.mu.Unlock
	}
	return func() {}
}

// rebind converts ? placeholders to $1, $2, ... for PostgreSQL.
func (s *SQLStore) rebind(query string) string {
	if s.dialect != dialectPostgres {
		return query
	}
	return rebindPostgres(query)
}

func rebindPostgres(query string) string {
	var sb strings.Builder
	sb.Grow(len(query) + 16)
	idx := 1
	for i := 0; i < len(query); i++ {
		if query[i] == '?' {
			sb.WriteByte('$')
			sb.WriteString(strconv.Itoa(idx))
			idx++
		} else {
			sb.WriteByte(query[i])
		}
	}
	return sb.String()
}

// Init configures pragmas (for SQLite) and applies idempotent schema migrations.
func (s *SQLStore) Init(ctx context.Context) error {
	unlock := s.lockIfSQLite()
	defer unlock()

	if err := s.db.PingContext(ctx); err != nil {
		return fmt.Errorf("ping database: %w", err)
	}

	if s.dialect == dialectSQLite {
		pragmas := []string{
			"PRAGMA journal_mode=WAL;",
			"PRAGMA synchronous=NORMAL;",
			"PRAGMA busy_timeout=5000;",
			"PRAGMA foreign_keys=ON;",
		}
		for _, p := range pragmas {
			if _, err := s.db.ExecContext(ctx, p); err != nil {
				return fmt.Errorf("sqlite pragma %q: %w", p, err)
			}
		}
	}

	ddl := []string{
		`CREATE TABLE IF NOT EXISTS caas_meta (
			key TEXT PRIMARY KEY,
			int_val BIGINT NOT NULL DEFAULT 0
		)`,
		`CREATE TABLE IF NOT EXISTS services (
			service_id TEXT PRIMARY KEY,
			upstream TEXT NOT NULL,
			host TEXT NOT NULL DEFAULT '',
			path_prefix TEXT NOT NULL DEFAULT '',
			strip_prefix BOOLEAN NOT NULL DEFAULT FALSE
		)`,
		`CREATE TABLE IF NOT EXISTS rules (
			rule_id TEXT PRIMARY KEY,
			version BIGINT NOT NULL DEFAULT 1,
			service_id TEXT NOT NULL,
			method TEXT NOT NULL,
			path_pattern TEXT NOT NULL,
			route_template TEXT NOT NULL,
			cache_key_headers_json TEXT NOT NULL DEFAULT '[]',
			include_request_body BOOLEAN NOT NULL DEFAULT TRUE,
			cache_key_body_fields_json TEXT NOT NULL DEFAULT '[]',
			ignored_response_headers_json TEXT NOT NULL DEFAULT '[]',
			ttl_seconds INTEGER NOT NULL,
			enable_background_refresh BOOLEAN NOT NULL DEFAULT FALSE,
			refresh_interval_seconds INTEGER NOT NULL DEFAULT 0,
			stale_if_error_seconds INTEGER NOT NULL DEFAULT 0,
			canary_sample_rate DOUBLE PRECISION NOT NULL DEFAULT 0.05,
			max_drift_rate DOUBLE PRECISION NOT NULL DEFAULT 0.05,
			phase TEXT NOT NULL DEFAULT 'shadow',
			purge_epoch BIGINT NOT NULL DEFAULT 1,
			status_reason TEXT NOT NULL DEFAULT '',
			created_at TEXT NOT NULL,
			updated_at TEXT NOT NULL
		)`,
		`CREATE INDEX IF NOT EXISTS idx_rules_service_phase ON rules (service_id, phase)`,
		`CREATE INDEX IF NOT EXISTS idx_rules_endpoint ON rules (service_id, method, route_template)`,
		`CREATE TABLE IF NOT EXISTS rule_stats (
			rule_id TEXT PRIMARY KEY,
			shadow_match BIGINT NOT NULL DEFAULT 0,
			shadow_mismatch BIGINT NOT NULL DEFAULT 0,
			canary_match BIGINT NOT NULL DEFAULT 0,
			canary_mismatch BIGINT NOT NULL DEFAULT 0,
			canary_error BIGINT NOT NULL DEFAULT 0,
			hit_l1 BIGINT NOT NULL DEFAULT 0,
			hit_l2 BIGINT NOT NULL DEFAULT 0,
			miss BIGINT NOT NULL DEFAULT 0,
			stale BIGINT NOT NULL DEFAULT 0,
			total_latency_ms BIGINT NOT NULL DEFAULT 0,
			hit_latency_ms BIGINT NOT NULL DEFAULT 0,
			miss_latency_ms BIGINT NOT NULL DEFAULT 0,
			bytes_saved BIGINT NOT NULL DEFAULT 0,
			request_count BIGINT NOT NULL DEFAULT 0,
			updated_at TEXT NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS endpoints (
			id TEXT PRIMARY KEY,
			service_id TEXT NOT NULL,
			method TEXT NOT NULL,
			route_template TEXT NOT NULL,
			total_requests BIGINT NOT NULL DEFAULT 0,
			distinct_keys INTEGER NOT NULL DEFAULT 0,
			distinct_auth_identities INTEGER NOT NULL DEFAULT 0,
			auth_safety TEXT NOT NULL DEFAULT 'public',
			auth_safety_note TEXT NOT NULL DEFAULT '',
			hash_changes_observed BIGINT NOT NULL DEFAULT 0,
			stability_p10_seconds DOUBLE PRECISION NOT NULL DEFAULT 0,
			stability_p50_seconds DOUBLE PRECISION NOT NULL DEFAULT 0,
			stability_p90_seconds DOUBLE PRECISION NOT NULL DEFAULT 0,
			latency_p50_ms DOUBLE PRECISION NOT NULL DEFAULT 0,
			latency_p95_ms DOUBLE PRECISION NOT NULL DEFAULT 0,
			proxy_overhead_p50_ms DOUBLE PRECISION NOT NULL DEFAULT 0,
			proxy_overhead_p95_ms DOUBLE PRECISION NOT NULL DEFAULT 0,
			requests_per_minute DOUBLE PRECISION NOT NULL DEFAULT 0,
			cacheable_status_ratio DOUBLE PRECISION NOT NULL DEFAULT 0,
			error_rate DOUBLE PRECISION NOT NULL DEFAULT 0,
			avg_response_bytes BIGINT NOT NULL DEFAULT 0,
			first_seen TEXT NOT NULL,
			last_seen TEXT NOT NULL,
			sample_paths_json TEXT NOT NULL DEFAULT '[]',
			detected_vary_headers_json TEXT NOT NULL DEFAULT '[]',
			ignored_response_headers_json TEXT NOT NULL DEFAULT '[]',
			suggested_ignored_response_headers_json TEXT NOT NULL DEFAULT '[]',
			has_request_body BOOLEAN NOT NULL DEFAULT FALSE,
			proxy_ids_json TEXT NOT NULL DEFAULT '[]',
			block_reason TEXT NOT NULL DEFAULT '',
			hidden BOOLEAN NOT NULL DEFAULT FALSE
		)`,
		`CREATE INDEX IF NOT EXISTS idx_endpoints_service_safety ON endpoints (service_id, auth_safety)`,
		`CREATE TABLE IF NOT EXISTS suggestions (
			id TEXT PRIMARY KEY,
			endpoint_id TEXT NOT NULL UNIQUE,
			service_id TEXT NOT NULL,
			method TEXT NOT NULL,
			route_template TEXT NOT NULL,
			path_pattern TEXT NOT NULL,
			cache_key_headers_json TEXT NOT NULL DEFAULT '[]',
			include_request_body BOOLEAN NOT NULL DEFAULT TRUE,
			cache_key_body_fields_json TEXT NOT NULL DEFAULT '[]',
			ignored_response_headers_json TEXT NOT NULL DEFAULT '[]',
			suggested_ttl_seconds INTEGER NOT NULL,
			enable_background_refresh BOOLEAN NOT NULL DEFAULT FALSE,
			refresh_interval_seconds INTEGER NOT NULL DEFAULT 0,
			simulated_hit_rate DOUBLE PRECISION NOT NULL DEFAULT 0,
			simulated_staleness_rate DOUBLE PRECISION NOT NULL DEFAULT 0,
			estimated_load_reduction_pct DOUBLE PRECISION NOT NULL DEFAULT 0,
			estimated_latency_saved_ms DOUBLE PRECISION NOT NULL DEFAULT 0,
			confidence_score INTEGER NOT NULL DEFAULT 0,
			auth_safety TEXT NOT NULL DEFAULT 'public',
			auth_safety_note TEXT NOT NULL DEFAULT '',
			rationale TEXT NOT NULL DEFAULT '',
			status TEXT NOT NULL DEFAULT 'pending',
			rule_id TEXT NOT NULL DEFAULT '',
			advice_json TEXT NOT NULL DEFAULT '',
			created_at TEXT NOT NULL,
			updated_at TEXT NOT NULL
		)`,
		`CREATE INDEX IF NOT EXISTS idx_suggestions_status_service ON suggestions (status, service_id)`,
		`CREATE TABLE IF NOT EXISTS circuit_breaker_events (
			id TEXT PRIMARY KEY,
			rule_id TEXT NOT NULL,
			service_id TEXT NOT NULL,
			route_template TEXT NOT NULL,
			from_phase TEXT NOT NULL,
			to_phase TEXT NOT NULL,
			reason TEXT NOT NULL,
			drift_rate DOUBLE PRECISION NOT NULL DEFAULT 0,
			sample_count BIGINT NOT NULL DEFAULT 0,
			timestamp TEXT NOT NULL
		)`,
		`CREATE INDEX IF NOT EXISTS idx_cb_events_timestamp ON circuit_breaker_events (timestamp DESC)`,
		`CREATE TABLE IF NOT EXISTS ruleset_history (
			id TEXT PRIMARY KEY,
			ruleset_version BIGINT NOT NULL,
			action TEXT NOT NULL,
			actor TEXT NOT NULL DEFAULT 'operator',
			rule_id TEXT NOT NULL DEFAULT '',
			rule_version BIGINT NOT NULL DEFAULT 0,
			service_id TEXT NOT NULL DEFAULT '',
			method TEXT NOT NULL DEFAULT '',
			route_template TEXT NOT NULL DEFAULT '',
			summary TEXT NOT NULL DEFAULT '',
			changes_json TEXT NOT NULL DEFAULT '[]',
			timestamp TEXT NOT NULL
		)`,
		`CREATE INDEX IF NOT EXISTS idx_ruleset_history_version ON ruleset_history (ruleset_version DESC)`,
		`CREATE INDEX IF NOT EXISTS idx_ruleset_history_rule ON ruleset_history (rule_id, ruleset_version DESC)`,
	}

	for _, stmt := range ddl {
		if _, err := s.db.ExecContext(ctx, stmt); err != nil {
			return fmt.Errorf("init schema: %w", err)
		}
	}

	if err := s.migrateRuleStatsColumns(ctx); err != nil {
		return err
	}
	if err := s.migrateRuleColumns(ctx); err != nil {
		return err
	}
	if err := s.migrateEndpointColumns(ctx); err != nil {
		return err
	}
	if err := s.migrateSuggestionColumns(ctx); err != nil {
		return err
	}

	// Seed monotonic ruleset_version if not present.
	seedQ := s.rebind(`INSERT INTO caas_meta (key, int_val) VALUES (?, 0) ON CONFLICT(key) DO NOTHING`)
	if _, err := s.db.ExecContext(ctx, seedQ, "ruleset_version"); err != nil {
		return fmt.Errorf("seed ruleset_version: %w", err)
	}

	return nil
}

// migrateRuleStatsColumns safely adds newer benefit-tracking columns to pre-existing rule_stats tables.
func (s *SQLStore) migrateRuleStatsColumns(ctx context.Context) error {
	cols := []string{"hit_latency_ms", "miss_latency_ms", "bytes_saved"}
	for _, col := range cols {
		var stmt string
		if s.dialect == dialectPostgres {
			stmt = fmt.Sprintf("ALTER TABLE rule_stats ADD COLUMN IF NOT EXISTS %s BIGINT NOT NULL DEFAULT 0", col)
		} else {
			stmt = fmt.Sprintf("ALTER TABLE rule_stats ADD COLUMN %s BIGINT NOT NULL DEFAULT 0", col)
		}
		if _, err := s.db.ExecContext(ctx, stmt); err != nil {
			if s.dialect == dialectSQLite && isDuplicateColumnErr(err) {
				continue
			}
			return fmt.Errorf("migrate rule_stats add column %s: %w", col, err)
		}
	}
	return nil
}

// migrateRuleColumns safely adds request-body cache-key columns to pre-existing rules tables.
func (s *SQLStore) migrateRuleColumns(ctx context.Context) error {
	migrations := []struct {
		col string
		def string
	}{
		{"include_request_body", "BOOLEAN NOT NULL DEFAULT TRUE"},
		{"cache_key_body_fields_json", "TEXT NOT NULL DEFAULT '[]'"},
		{"ignored_response_headers_json", "TEXT NOT NULL DEFAULT '[]'"},
	}
	for _, m := range migrations {
		var stmt string
		if s.dialect == dialectPostgres {
			stmt = fmt.Sprintf("ALTER TABLE rules ADD COLUMN IF NOT EXISTS %s %s", m.col, m.def)
		} else {
			stmt = fmt.Sprintf("ALTER TABLE rules ADD COLUMN %s %s", m.col, m.def)
		}
		if _, err := s.db.ExecContext(ctx, stmt); err != nil {
			if s.dialect == dialectSQLite && isDuplicateColumnErr(err) {
				continue
			}
			return fmt.Errorf("migrate rules add column %s: %w", m.col, err)
		}
	}
	return nil
}

// migrateEndpointColumns safely adds newer proxy-overhead and cache-key columns to pre-existing endpoints tables.
func (s *SQLStore) migrateEndpointColumns(ctx context.Context) error {
	migrations := []struct {
		col string
		def string
	}{
		{"proxy_overhead_p50_ms", "DOUBLE PRECISION NOT NULL DEFAULT 0"},
		{"proxy_overhead_p95_ms", "DOUBLE PRECISION NOT NULL DEFAULT 0"},
		{"detected_vary_headers_json", "TEXT NOT NULL DEFAULT '[]'"},
		{"ignored_response_headers_json", "TEXT NOT NULL DEFAULT '[]'"},
		{"suggested_ignored_response_headers_json", "TEXT NOT NULL DEFAULT '[]'"},
		{"has_request_body", "BOOLEAN NOT NULL DEFAULT FALSE"},
		{"proxy_ids_json", "TEXT NOT NULL DEFAULT '[]'"},
		{"hidden", "BOOLEAN NOT NULL DEFAULT FALSE"},
	}
	for _, m := range migrations {
		var stmt string
		if s.dialect == dialectPostgres {
			stmt = fmt.Sprintf("ALTER TABLE endpoints ADD COLUMN IF NOT EXISTS %s %s", m.col, m.def)
		} else {
			stmt = fmt.Sprintf("ALTER TABLE endpoints ADD COLUMN %s %s", m.col, m.def)
		}
		if _, err := s.db.ExecContext(ctx, stmt); err != nil {
			if s.dialect == dialectSQLite && isDuplicateColumnErr(err) {
				continue
			}
			return fmt.Errorf("migrate endpoints add column %s: %w", m.col, err)
		}
	}
	return nil
}

// migrateSuggestionColumns safely adds cache-key header/body columns to pre-existing suggestions tables.
func (s *SQLStore) migrateSuggestionColumns(ctx context.Context) error {
	migrations := []struct {
		col string
		def string
	}{
		{"cache_key_headers_json", "TEXT NOT NULL DEFAULT '[]'"},
		{"include_request_body", "BOOLEAN NOT NULL DEFAULT TRUE"},
		{"cache_key_body_fields_json", "TEXT NOT NULL DEFAULT '[]'"},
		{"ignored_response_headers_json", "TEXT NOT NULL DEFAULT '[]'"},
	}
	for _, m := range migrations {
		var stmt string
		if s.dialect == dialectPostgres {
			stmt = fmt.Sprintf("ALTER TABLE suggestions ADD COLUMN IF NOT EXISTS %s %s", m.col, m.def)
		} else {
			stmt = fmt.Sprintf("ALTER TABLE suggestions ADD COLUMN %s %s", m.col, m.def)
		}
		if _, err := s.db.ExecContext(ctx, stmt); err != nil {
			if s.dialect == dialectSQLite && isDuplicateColumnErr(err) {
				continue
			}
			return fmt.Errorf("migrate suggestions add column %s: %w", m.col, err)
		}
	}
	return nil
}

func isDuplicateColumnErr(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "duplicate column")
}

// --- Ruleset Version ---

func (s *SQLStore) GetRulesetVersion(ctx context.Context) (int64, error) {
	unlock := s.lockIfSQLite()
	defer unlock()

	var ver int64
	q := s.rebind(`SELECT int_val FROM caas_meta WHERE key = ?`)
	err := s.db.QueryRowContext(ctx, q, "ruleset_version").Scan(&ver)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	return ver, err
}

func (s *SQLStore) BumpRulesetVersion(ctx context.Context) (int64, error) {
	unlock := s.lockIfSQLite()
	defer unlock()

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()

	ver, err := s.bumpVersionTx(ctx, tx)
	if err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return ver, nil
}

func (s *SQLStore) bumpVersionTx(ctx context.Context, tx *sql.Tx) (int64, error) {
	var ver int64
	q := s.rebind(`UPDATE caas_meta SET int_val = int_val + 1 WHERE key = ? RETURNING int_val`)
	if err := tx.QueryRowContext(ctx, q, "ruleset_version").Scan(&ver); err != nil {
		return 0, fmt.Errorf("bump ruleset_version: %w", err)
	}
	return ver, nil
}

// --- Services ---

func (s *SQLStore) UpsertService(ctx context.Context, svc schemas.ServiceRoute) error {
	unlock := s.lockIfSQLite()
	defer unlock()

	q := s.rebind(`
		INSERT INTO services (service_id, upstream, host, path_prefix, strip_prefix)
		VALUES (?, ?, ?, ?, ?)
		ON CONFLICT(service_id) DO UPDATE SET
			upstream = excluded.upstream,
			host = excluded.host,
			path_prefix = excluded.path_prefix,
			strip_prefix = excluded.strip_prefix
	`)
	_, err := s.db.ExecContext(ctx, q, svc.ServiceID, svc.Upstream, svc.Host, svc.PathPrefix, svc.StripPrefix)
	return err
}

func (s *SQLStore) DeleteService(ctx context.Context, serviceID string) error {
	unlock := s.lockIfSQLite()
	defer unlock()

	q := s.rebind(`DELETE FROM services WHERE service_id = ?`)
	res, err := s.db.ExecContext(ctx, q, serviceID)
	if err != nil {
		return err
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if affected == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *SQLStore) ListServices(ctx context.Context) ([]schemas.ServiceRoute, error) {
	unlock := s.lockIfSQLite()
	defer unlock()

	rows, err := s.db.QueryContext(ctx, `SELECT service_id, upstream, host, path_prefix, strip_prefix FROM services ORDER BY service_id ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]schemas.ServiceRoute, 0)
	for rows.Next() {
		var svc schemas.ServiceRoute
		if err := rows.Scan(&svc.ServiceID, &svc.Upstream, &svc.Host, &svc.PathPrefix, &svc.StripPrefix); err != nil {
			return nil, err
		}
		out = append(out, svc)
	}
	return out, rows.Err()
}

// --- Cache Rules ---

func (s *SQLStore) CreateRule(ctx context.Context, rule schemas.CacheRule) (int64, error) {
	unlock := s.lockIfSQLite()
	defer unlock()

	headersJSON, err := json.Marshal(nonNilStrings(rule.CacheKeyHeaders))
	if err != nil {
		return 0, err
	}
	bodyFieldsJSON, err := json.Marshal(nonNilStrings(rule.CacheKeyBodyFields))
	if err != nil {
		return 0, err
	}
	ignoredRespHeadersJSON, err := json.Marshal(nonNilStrings(rule.IgnoredResponseHeaders))
	if err != nil {
		return 0, err
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()

	q := s.rebind(`
		INSERT INTO rules (
			rule_id, version, service_id, method, path_pattern, route_template,
			cache_key_headers_json, include_request_body, cache_key_body_fields_json,
			ignored_response_headers_json,
			ttl_seconds, enable_background_refresh,
			refresh_interval_seconds, stale_if_error_seconds, canary_sample_rate,
			max_drift_rate, phase, purge_epoch, status_reason, created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`)
	_, err = tx.ExecContext(ctx, q,
		rule.RuleID, rule.Version, rule.ServiceID, rule.Method, rule.PathPattern, rule.RouteTemplate,
		string(headersJSON), rule.ShouldIncludeRequestBody(), string(bodyFieldsJSON),
		string(ignoredRespHeadersJSON),
		rule.TTLSeconds, rule.EnableBackgroundRefresh,
		rule.RefreshIntervalSeconds, rule.StaleIfErrorSeconds, rule.CanarySampleRate,
		rule.MaxDriftRate, rule.Phase, rule.PurgeEpoch, rule.StatusReason,
		formatTime(rule.CreatedAt), formatTime(rule.UpdatedAt),
	)
	if err != nil {
		return 0, err
	}

	ver, err := s.bumpVersionTx(ctx, tx)
	if err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return ver, nil
}

func (s *SQLStore) UpdateRule(ctx context.Context, rule schemas.CacheRule) (int64, error) {
	unlock := s.lockIfSQLite()
	defer unlock()

	headersJSON, err := json.Marshal(nonNilStrings(rule.CacheKeyHeaders))
	if err != nil {
		return 0, err
	}
	bodyFieldsJSON, err := json.Marshal(nonNilStrings(rule.CacheKeyBodyFields))
	if err != nil {
		return 0, err
	}
	ignoredRespHeadersJSON, err := json.Marshal(nonNilStrings(rule.IgnoredResponseHeaders))
	if err != nil {
		return 0, err
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()

	q := s.rebind(`
		UPDATE rules SET
			version = ?,
			service_id = ?,
			method = ?,
			path_pattern = ?,
			route_template = ?,
			cache_key_headers_json = ?,
			include_request_body = ?,
			cache_key_body_fields_json = ?,
			ignored_response_headers_json = ?,
			ttl_seconds = ?,
			enable_background_refresh = ?,
			refresh_interval_seconds = ?,
			stale_if_error_seconds = ?,
			canary_sample_rate = ?,
			max_drift_rate = ?,
			phase = ?,
			purge_epoch = ?,
			status_reason = ?,
			updated_at = ?
		WHERE rule_id = ?
	`)
	res, err := tx.ExecContext(ctx, q,
		rule.Version, rule.ServiceID, rule.Method, rule.PathPattern, rule.RouteTemplate,
		string(headersJSON), rule.ShouldIncludeRequestBody(), string(bodyFieldsJSON),
		string(ignoredRespHeadersJSON),
		rule.TTLSeconds, rule.EnableBackgroundRefresh,
		rule.RefreshIntervalSeconds, rule.StaleIfErrorSeconds, rule.CanarySampleRate,
		rule.MaxDriftRate, rule.Phase, rule.PurgeEpoch, rule.StatusReason,
		formatTime(rule.UpdatedAt), rule.RuleID,
	)
	if err != nil {
		return 0, err
	}
	affected, _ := res.RowsAffected()
	if affected == 0 {
		return 0, ErrNotFound
	}

	ver, err := s.bumpVersionTx(ctx, tx)
	if err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return ver, nil
}

func (s *SQLStore) DeleteRule(ctx context.Context, ruleID string) (int64, error) {
	unlock := s.lockIfSQLite()
	defer unlock()

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()

	res, err := tx.ExecContext(ctx, s.rebind(`DELETE FROM rules WHERE rule_id = ?`), ruleID)
	if err != nil {
		return 0, err
	}
	affected, _ := res.RowsAffected()
	if affected == 0 {
		return 0, ErrNotFound
	}

	_, _ = tx.ExecContext(ctx, s.rebind(`DELETE FROM rule_stats WHERE rule_id = ?`), ruleID)

	ver, err := s.bumpVersionTx(ctx, tx)
	if err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return ver, nil
}

func (s *SQLStore) PauseAllRules(ctx context.Context, serviceID, reason string) (int, int64, error) {
	unlock := s.lockIfSQLite()
	defer unlock()

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, 0, err
	}
	defer tx.Rollback()

	now := formatTime(time.Now().UTC())
	var res sql.Result
	if serviceID != "" {
		q := s.rebind(`
			UPDATE rules
			SET phase = ?, status_reason = ?, version = version + 1, updated_at = ?
			WHERE phase != ? AND service_id = ?
		`)
		res, err = tx.ExecContext(ctx, q, schemas.PhasePaused, reason, now, schemas.PhasePaused, serviceID)
	} else {
		q := s.rebind(`
			UPDATE rules
			SET phase = ?, status_reason = ?, version = version + 1, updated_at = ?
			WHERE phase != ?
		`)
		res, err = tx.ExecContext(ctx, q, schemas.PhasePaused, reason, now, schemas.PhasePaused)
	}
	if err != nil {
		return 0, 0, err
	}
	affected, _ := res.RowsAffected()
	if affected == 0 {
		var curVer int64
		if err := tx.QueryRowContext(ctx, `SELECT int_val FROM caas_meta WHERE key = 'ruleset_version'`).Scan(&curVer); err != nil {
			return 0, 0, err
		}
		return 0, curVer, nil
	}

	ver, err := s.bumpVersionTx(ctx, tx)
	if err != nil {
		return 0, 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, 0, err
	}
	return int(affected), ver, nil
}

func (s *SQLStore) GetRule(ctx context.Context, ruleID string) (*schemas.CacheRule, error) {
	unlock := s.lockIfSQLite()
	defer unlock()

	q := s.rebind(`
		SELECT rule_id, version, service_id, method, path_pattern, route_template,
		       cache_key_headers_json, include_request_body, cache_key_body_fields_json,
		       ignored_response_headers_json,
		       ttl_seconds, enable_background_refresh,
		       refresh_interval_seconds, stale_if_error_seconds, canary_sample_rate,
		       max_drift_rate, phase, purge_epoch, status_reason, created_at, updated_at
		FROM rules WHERE rule_id = ?
	`)
	rule, err := scanRule(s.db.QueryRowContext(ctx, q, ruleID))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &rule, nil
}

func (s *SQLStore) GetRuleByEndpoint(ctx context.Context, serviceID, method, routeTemplate string) (*schemas.CacheRule, error) {
	unlock := s.lockIfSQLite()
	defer unlock()

	q := s.rebind(`
		SELECT rule_id, version, service_id, method, path_pattern, route_template,
		       cache_key_headers_json, include_request_body, cache_key_body_fields_json,
		       ignored_response_headers_json,
		       ttl_seconds, enable_background_refresh,
		       refresh_interval_seconds, stale_if_error_seconds, canary_sample_rate,
		       max_drift_rate, phase, purge_epoch, status_reason, created_at, updated_at
		FROM rules WHERE service_id = ? AND method = ? AND route_template = ?
		ORDER BY updated_at DESC LIMIT 1
	`)
	rule, err := scanRule(s.db.QueryRowContext(ctx, q, serviceID, method, routeTemplate))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &rule, nil
}

func (s *SQLStore) ListRules(ctx context.Context, phase, serviceID string) ([]schemas.CacheRule, error) {
	unlock := s.lockIfSQLite()
	defer unlock()

	var conds []string
	var args []any
	if phase != "" {
		conds = append(conds, "phase = ?")
		args = append(args, phase)
	}
	if serviceID != "" {
		conds = append(conds, "service_id = ?")
		args = append(args, serviceID)
	}

	q := `
		SELECT rule_id, version, service_id, method, path_pattern, route_template,
		       cache_key_headers_json, include_request_body, cache_key_body_fields_json,
		       ignored_response_headers_json,
		       ttl_seconds, enable_background_refresh,
		       refresh_interval_seconds, stale_if_error_seconds, canary_sample_rate,
		       max_drift_rate, phase, purge_epoch, status_reason, created_at, updated_at
		FROM rules
	`
	if len(conds) > 0 {
		q += " WHERE " + strings.Join(conds, " AND ")
	}
	q += " ORDER BY updated_at DESC, rule_id ASC"

	rows, err := s.db.QueryContext(ctx, s.rebind(q), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]schemas.CacheRule, 0)
	for rows.Next() {
		r, err := scanRule(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

type rowScanner interface {
	Scan(dest ...any) error
}

func scanRule(sc rowScanner) (schemas.CacheRule, error) {
	var r schemas.CacheRule
	var headersJSON, bodyFieldsJSON, ignoredRespHeadersJSON, createdAt, updatedAt string
	var includeBody bool
	err := sc.Scan(
		&r.RuleID, &r.Version, &r.ServiceID, &r.Method, &r.PathPattern, &r.RouteTemplate,
		&headersJSON, &includeBody, &bodyFieldsJSON, &ignoredRespHeadersJSON,
		&r.TTLSeconds, &r.EnableBackgroundRefresh,
		&r.RefreshIntervalSeconds, &r.StaleIfErrorSeconds, &r.CanarySampleRate,
		&r.MaxDriftRate, &r.Phase, &r.PurgeEpoch, &r.StatusReason,
		&createdAt, &updatedAt,
	)
	if err != nil {
		return r, err
	}
	if headersJSON != "" && headersJSON != "[]" {
		_ = json.Unmarshal([]byte(headersJSON), &r.CacheKeyHeaders)
	}
	r.IncludeRequestBody = &includeBody
	if bodyFieldsJSON != "" && bodyFieldsJSON != "[]" {
		_ = json.Unmarshal([]byte(bodyFieldsJSON), &r.CacheKeyBodyFields)
	}
	if ignoredRespHeadersJSON != "" && ignoredRespHeadersJSON != "[]" {
		_ = json.Unmarshal([]byte(ignoredRespHeadersJSON), &r.IgnoredResponseHeaders)
	}
	r.CreatedAt = parseTime(createdAt)
	r.UpdatedAt = parseTime(updatedAt)
	return r, nil
}

// --- Rule Runtime Telemetry Stats ---

func (s *SQLStore) ApplyRuleTelemetryDelta(ctx context.Context, d schemas.RuleTelemetryDelta) (*schemas.RuleRuntimeStats, error) {
	unlock := s.lockIfSQLite()
	defer unlock()

	now := time.Now().UTC()
	q := s.rebind(`
		INSERT INTO rule_stats (
			rule_id, shadow_match, shadow_mismatch, canary_match, canary_mismatch,
			canary_error, hit_l1, hit_l2, miss, stale, total_latency_ms,
			hit_latency_ms, miss_latency_ms, bytes_saved, request_count, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(rule_id) DO UPDATE SET
			shadow_match = rule_stats.shadow_match + excluded.shadow_match,
			shadow_mismatch = rule_stats.shadow_mismatch + excluded.shadow_mismatch,
			canary_match = rule_stats.canary_match + excluded.canary_match,
			canary_mismatch = rule_stats.canary_mismatch + excluded.canary_mismatch,
			canary_error = rule_stats.canary_error + excluded.canary_error,
			hit_l1 = rule_stats.hit_l1 + excluded.hit_l1,
			hit_l2 = rule_stats.hit_l2 + excluded.hit_l2,
			miss = rule_stats.miss + excluded.miss,
			stale = rule_stats.stale + excluded.stale,
			total_latency_ms = rule_stats.total_latency_ms + excluded.total_latency_ms,
			hit_latency_ms = rule_stats.hit_latency_ms + excluded.hit_latency_ms,
			miss_latency_ms = rule_stats.miss_latency_ms + excluded.miss_latency_ms,
			bytes_saved = rule_stats.bytes_saved + excluded.bytes_saved,
			request_count = rule_stats.request_count + excluded.request_count,
			updated_at = excluded.updated_at
	`)
	_, err := s.db.ExecContext(ctx, q,
		d.RuleID, d.ShadowMatch, d.ShadowMismatch, d.CanaryMatch, d.CanaryMismatch,
		d.CanaryError, d.HitL1, d.HitL2, d.Miss, d.Stale, d.TotalLatencyMS,
		d.HitLatencyMS, d.MissLatencyMS, d.BytesSaved, d.RequestCount,
		formatTime(now),
	)
	if err != nil {
		return nil, err
	}

	return s.getRuleStatsUnlocked(ctx, d.RuleID)
}

func (s *SQLStore) GetRuleStats(ctx context.Context, ruleID string) (*schemas.RuleRuntimeStats, error) {
	unlock := s.lockIfSQLite()
	defer unlock()
	return s.getRuleStatsUnlocked(ctx, ruleID)
}

func (s *SQLStore) getRuleStatsUnlocked(ctx context.Context, ruleID string) (*schemas.RuleRuntimeStats, error) {
	q := s.rebind(`
		SELECT rule_id, shadow_match, shadow_mismatch, canary_match, canary_mismatch,
		       canary_error, hit_l1, hit_l2, miss, stale, total_latency_ms,
		       hit_latency_ms, miss_latency_ms, bytes_saved, request_count, updated_at
		FROM rule_stats WHERE rule_id = ?
	`)
	st, err := scanRuleStats(s.db.QueryRowContext(ctx, q, ruleID))
	if errors.Is(err, sql.ErrNoRows) {
		return &schemas.RuleRuntimeStats{RuleID: ruleID}, nil
	}
	if err != nil {
		return nil, err
	}
	return &st, nil
}

func (s *SQLStore) ListRuleStats(ctx context.Context) (map[string]schemas.RuleRuntimeStats, error) {
	unlock := s.lockIfSQLite()
	defer unlock()

	rows, err := s.db.QueryContext(ctx, `
		SELECT rule_id, shadow_match, shadow_mismatch, canary_match, canary_mismatch,
		       canary_error, hit_l1, hit_l2, miss, stale, total_latency_ms,
		       hit_latency_ms, miss_latency_ms, bytes_saved, request_count, updated_at
		FROM rule_stats
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make(map[string]schemas.RuleRuntimeStats)
	for rows.Next() {
		st, err := scanRuleStats(rows)
		if err != nil {
			return nil, err
		}
		out[st.RuleID] = st
	}
	return out, rows.Err()
}

func scanRuleStats(sc rowScanner) (schemas.RuleRuntimeStats, error) {
	var st schemas.RuleRuntimeStats
	var totalLatencyMS, hitLatencyMS, missLatencyMS, reqCount int64
	var updatedAt string
	err := sc.Scan(
		&st.RuleID, &st.ShadowMatch, &st.ShadowMismatch, &st.CanaryMatch, &st.CanaryMismatch,
		&st.CanaryError, &st.HitL1, &st.HitL2, &st.Miss, &st.Stale, &totalLatencyMS,
		&hitLatencyMS, &missLatencyMS, &st.BytesSaved, &reqCount, &updatedAt,
	)
	if err != nil {
		return st, err
	}
	st.UpdatedAt = parseTime(updatedAt)
	if shadowTotal := st.ShadowMatch + st.ShadowMismatch; shadowTotal > 0 {
		st.ShadowAccuracy = float64(st.ShadowMatch) / float64(shadowTotal)
	}
	if canaryTotal := st.CanaryMatch + st.CanaryMismatch; canaryTotal > 0 {
		st.CanaryDrift = float64(st.CanaryMismatch) / float64(canaryTotal)
	}
	hits := st.HitL1 + st.HitL2
	requestsSaved := hits + st.Stale
	st.RequestsSaved = requestsSaved
	if cacheTotal := requestsSaved + st.Miss; cacheTotal > 0 {
		st.HitRate = float64(hits) / float64(cacheTotal)
	}
	if reqCount > 0 {
		st.AvgLatencyMS = float64(totalLatencyMS) / float64(reqCount)
	}
	if requestsSaved > 0 {
		st.AvgHitLatencyMS = float64(hitLatencyMS) / float64(requestsSaved)
	}
	if st.Miss > 0 {
		st.AvgMissLatencyMS = float64(missLatencyMS) / float64(st.Miss)
	}
	return st, nil
}

// --- Endpoints ---

func (s *SQLStore) UpsertEndpoint(ctx context.Context, ep schemas.EndpointProfile) error {
	unlock := s.lockIfSQLite()
	defer unlock()

	samplePathsJSON, err := json.Marshal(nonNilStrings(ep.SamplePaths))
	if err != nil {
		return err
	}
	varyHeadersJSON, err := json.Marshal(nonNilStrings(ep.DetectedVaryHeaders))
	if err != nil {
		return err
	}
	ignoredRespHeadersJSON, err := json.Marshal(nonNilStrings(ep.IgnoredResponseHeaders))
	if err != nil {
		return err
	}
	suggestedIgnoredJSON, err := json.Marshal(nonNilStrings(ep.SuggestedIgnoredResponseHeaders))
	if err != nil {
		return err
	}
	proxyIDsJSON, err := json.Marshal(nonNilStrings(ep.ProxyIDs))
	if err != nil {
		return err
	}

	q := s.rebind(`
		INSERT INTO endpoints (
			id, service_id, method, route_template, total_requests, distinct_keys,
			distinct_auth_identities, auth_safety, auth_safety_note, hash_changes_observed,
			stability_p10_seconds, stability_p50_seconds, stability_p90_seconds,
			latency_p50_ms, latency_p95_ms, proxy_overhead_p50_ms, proxy_overhead_p95_ms, requests_per_minute, cacheable_status_ratio,
			error_rate, avg_response_bytes, first_seen, last_seen, sample_paths_json,
			detected_vary_headers_json, ignored_response_headers_json, suggested_ignored_response_headers_json,
			has_request_body, proxy_ids_json, block_reason
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			total_requests = excluded.total_requests,
			distinct_keys = excluded.distinct_keys,
			distinct_auth_identities = excluded.distinct_auth_identities,
			auth_safety = excluded.auth_safety,
			auth_safety_note = excluded.auth_safety_note,
			hash_changes_observed = excluded.hash_changes_observed,
			stability_p10_seconds = excluded.stability_p10_seconds,
			stability_p50_seconds = excluded.stability_p50_seconds,
			stability_p90_seconds = excluded.stability_p90_seconds,
			latency_p50_ms = excluded.latency_p50_ms,
			latency_p95_ms = excluded.latency_p95_ms,
			proxy_overhead_p50_ms = excluded.proxy_overhead_p50_ms,
			proxy_overhead_p95_ms = excluded.proxy_overhead_p95_ms,
			requests_per_minute = excluded.requests_per_minute,
			cacheable_status_ratio = excluded.cacheable_status_ratio,
			error_rate = excluded.error_rate,
			avg_response_bytes = excluded.avg_response_bytes,
			first_seen = excluded.first_seen,
			last_seen = excluded.last_seen,
			sample_paths_json = excluded.sample_paths_json,
			detected_vary_headers_json = excluded.detected_vary_headers_json,
			suggested_ignored_response_headers_json = excluded.suggested_ignored_response_headers_json,
			has_request_body = excluded.has_request_body,
			proxy_ids_json = excluded.proxy_ids_json,
			block_reason = excluded.block_reason
	`)
	_, err = s.db.ExecContext(ctx, q,
		ep.ID, ep.ServiceID, ep.Method, ep.RouteTemplate, ep.TotalRequests, ep.DistinctKeys,
		ep.DistinctAuthIdentities, ep.AuthSafety, ep.AuthSafetyNote, ep.HashChangesObserved,
		ep.StabilityP10Seconds, ep.StabilityP50Seconds, ep.StabilityP90Seconds,
		ep.LatencyP50MS, ep.LatencyP95MS, ep.ProxyOverheadP50MS, ep.ProxyOverheadP95MS,
		ep.RequestsPerMinute, ep.CacheableStatusRatio,
		ep.ErrorRate, ep.AvgResponseBytes, formatTime(ep.FirstSeen), formatTime(ep.LastSeen),
		string(samplePathsJSON), string(varyHeadersJSON), string(ignoredRespHeadersJSON), string(suggestedIgnoredJSON),
		ep.HasRequestBody, string(proxyIDsJSON), ep.BlockReason,
	)
	return err
}

func (s *SQLStore) GetEndpoint(ctx context.Context, id string) (*schemas.EndpointProfile, error) {
	unlock := s.lockIfSQLite()
	defer unlock()

	q := s.rebind(`
		SELECT id, service_id, method, route_template, total_requests, distinct_keys,
		       distinct_auth_identities, auth_safety, auth_safety_note, hash_changes_observed,
		       stability_p10_seconds, stability_p50_seconds, stability_p90_seconds,
		       latency_p50_ms, latency_p95_ms, proxy_overhead_p50_ms, proxy_overhead_p95_ms, requests_per_minute, cacheable_status_ratio,
		       error_rate, avg_response_bytes, first_seen, last_seen, sample_paths_json,
		       detected_vary_headers_json, ignored_response_headers_json, suggested_ignored_response_headers_json,
		       has_request_body, proxy_ids_json, block_reason, hidden
		FROM endpoints WHERE id = ?
	`)
	ep, err := scanEndpoint(s.db.QueryRowContext(ctx, q, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &ep, nil
}

func (s *SQLStore) ListEndpoints(ctx context.Context, serviceID, authSafety string) ([]schemas.EndpointProfile, error) {
	unlock := s.lockIfSQLite()
	defer unlock()

	var conds []string
	var args []any
	if serviceID != "" {
		conds = append(conds, "service_id = ?")
		args = append(args, serviceID)
	}
	if authSafety != "" {
		conds = append(conds, "auth_safety = ?")
		args = append(args, authSafety)
	}

	q := `
		SELECT id, service_id, method, route_template, total_requests, distinct_keys,
		       distinct_auth_identities, auth_safety, auth_safety_note, hash_changes_observed,
		       stability_p10_seconds, stability_p50_seconds, stability_p90_seconds,
		       latency_p50_ms, latency_p95_ms, proxy_overhead_p50_ms, proxy_overhead_p95_ms, requests_per_minute, cacheable_status_ratio,
		       error_rate, avg_response_bytes, first_seen, last_seen, sample_paths_json,
		       detected_vary_headers_json, ignored_response_headers_json, suggested_ignored_response_headers_json,
		       has_request_body, proxy_ids_json, block_reason, hidden
		FROM endpoints
	`
	if len(conds) > 0 {
		q += " WHERE " + strings.Join(conds, " AND ")
	}
	q += " ORDER BY total_requests DESC, id ASC"

	rows, err := s.db.QueryContext(ctx, s.rebind(q), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]schemas.EndpointProfile, 0)
	for rows.Next() {
		ep, err := scanEndpoint(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, ep)
	}
	return out, rows.Err()
}

func (s *SQLStore) SetEndpointHidden(ctx context.Context, id string, hidden bool) (*schemas.EndpointProfile, error) {
	unlock := s.lockIfSQLite()
	defer unlock()

	res, err := s.db.ExecContext(ctx, s.rebind(`UPDATE endpoints SET hidden = ? WHERE id = ?`), hidden, id)
	if err != nil {
		return nil, err
	}
	affected, _ := res.RowsAffected()
	if affected == 0 {
		return nil, ErrNotFound
	}

	q := s.rebind(`
		SELECT id, service_id, method, route_template, total_requests, distinct_keys,
		       distinct_auth_identities, auth_safety, auth_safety_note, hash_changes_observed,
		       stability_p10_seconds, stability_p50_seconds, stability_p90_seconds,
		       latency_p50_ms, latency_p95_ms, proxy_overhead_p50_ms, proxy_overhead_p95_ms, requests_per_minute, cacheable_status_ratio,
		       error_rate, avg_response_bytes, first_seen, last_seen, sample_paths_json,
		       detected_vary_headers_json, ignored_response_headers_json, suggested_ignored_response_headers_json,
		       has_request_body, proxy_ids_json, block_reason, hidden
		FROM endpoints WHERE id = ?
	`)
	ep, err := scanEndpoint(s.db.QueryRowContext(ctx, q, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &ep, nil
}

func (s *SQLStore) SetEndpointIgnoredResponseHeaders(ctx context.Context, id string, headers []string) (*schemas.EndpointProfile, error) {
	unlock := s.lockIfSQLite()
	defer unlock()

	raw, err := json.Marshal(nonNilStrings(headers))
	if err != nil {
		return nil, err
	}
	res, err := s.db.ExecContext(ctx, s.rebind(`UPDATE endpoints SET ignored_response_headers_json = ? WHERE id = ?`), string(raw), id)
	if err != nil {
		return nil, err
	}
	affected, _ := res.RowsAffected()
	if affected == 0 {
		return nil, ErrNotFound
	}

	q := s.rebind(`
		SELECT id, service_id, method, route_template, total_requests, distinct_keys,
		       distinct_auth_identities, auth_safety, auth_safety_note, hash_changes_observed,
		       stability_p10_seconds, stability_p50_seconds, stability_p90_seconds,
		       latency_p50_ms, latency_p95_ms, proxy_overhead_p50_ms, proxy_overhead_p95_ms, requests_per_minute, cacheable_status_ratio,
		       error_rate, avg_response_bytes, first_seen, last_seen, sample_paths_json,
		       detected_vary_headers_json, ignored_response_headers_json, suggested_ignored_response_headers_json,
		       has_request_body, proxy_ids_json, block_reason, hidden
		FROM endpoints WHERE id = ?
	`)
	ep, err := scanEndpoint(s.db.QueryRowContext(ctx, q, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &ep, nil
}

func scanEndpoint(sc rowScanner) (schemas.EndpointProfile, error) {
	var ep schemas.EndpointProfile
	var firstSeen, lastSeen, samplePathsJSON, varyHeadersJSON, ignoredRespHeadersJSON, suggestedIgnoredJSON, proxyIDsJSON string
	err := sc.Scan(
		&ep.ID, &ep.ServiceID, &ep.Method, &ep.RouteTemplate, &ep.TotalRequests, &ep.DistinctKeys,
		&ep.DistinctAuthIdentities, &ep.AuthSafety, &ep.AuthSafetyNote, &ep.HashChangesObserved,
		&ep.StabilityP10Seconds, &ep.StabilityP50Seconds, &ep.StabilityP90Seconds,
		&ep.LatencyP50MS, &ep.LatencyP95MS, &ep.ProxyOverheadP50MS, &ep.ProxyOverheadP95MS,
		&ep.RequestsPerMinute, &ep.CacheableStatusRatio,
		&ep.ErrorRate, &ep.AvgResponseBytes, &firstSeen, &lastSeen, &samplePathsJSON,
		&varyHeadersJSON, &ignoredRespHeadersJSON, &suggestedIgnoredJSON,
		&ep.HasRequestBody, &proxyIDsJSON, &ep.BlockReason, &ep.Hidden,
	)
	if err != nil {
		return ep, err
	}
	ep.FirstSeen = parseTime(firstSeen)
	ep.LastSeen = parseTime(lastSeen)
	if samplePathsJSON != "" && samplePathsJSON != "[]" {
		_ = json.Unmarshal([]byte(samplePathsJSON), &ep.SamplePaths)
	}
	if varyHeadersJSON != "" && varyHeadersJSON != "[]" {
		_ = json.Unmarshal([]byte(varyHeadersJSON), &ep.DetectedVaryHeaders)
	}
	if ignoredRespHeadersJSON != "" && ignoredRespHeadersJSON != "[]" {
		_ = json.Unmarshal([]byte(ignoredRespHeadersJSON), &ep.IgnoredResponseHeaders)
	}
	if suggestedIgnoredJSON != "" && suggestedIgnoredJSON != "[]" {
		_ = json.Unmarshal([]byte(suggestedIgnoredJSON), &ep.SuggestedIgnoredResponseHeaders)
	}
	if proxyIDsJSON != "" && proxyIDsJSON != "[]" {
		_ = json.Unmarshal([]byte(proxyIDsJSON), &ep.ProxyIDs)
	}
	return ep, nil
}

// --- Suggestions ---

func (s *SQLStore) UpsertSuggestion(ctx context.Context, sug schemas.Suggestion) error {
	unlock := s.lockIfSQLite()
	defer unlock()

	adviceJSON := ""
	if sug.Advice != nil {
		raw, err := json.Marshal(sug.Advice)
		if err != nil {
			return err
		}
		adviceJSON = string(raw)
	}
	headersJSON, err := json.Marshal(nonNilStrings(sug.CacheKeyHeaders))
	if err != nil {
		return err
	}
	bodyFieldsJSON, err := json.Marshal(nonNilStrings(sug.CacheKeyBodyFields))
	if err != nil {
		return err
	}
	ignoredRespHeadersJSON, err := json.Marshal(nonNilStrings(sug.IgnoredResponseHeaders))
	if err != nil {
		return err
	}
	includeBody := sug.IncludeRequestBody == nil || *sug.IncludeRequestBody

	// Preserve existing operator status, rule_id, advice, and created_at when analyzer refreshes stats.
	q := s.rebind(`
		INSERT INTO suggestions (
			id, endpoint_id, service_id, method, route_template, path_pattern,
			cache_key_headers_json, include_request_body, cache_key_body_fields_json,
			ignored_response_headers_json,
			suggested_ttl_seconds, enable_background_refresh, refresh_interval_seconds,
			simulated_hit_rate, simulated_staleness_rate, estimated_load_reduction_pct,
			estimated_latency_saved_ms, confidence_score, auth_safety, auth_safety_note,
			rationale, status, rule_id, advice_json, created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			path_pattern = excluded.path_pattern,
			cache_key_headers_json = excluded.cache_key_headers_json,
			include_request_body = excluded.include_request_body,
			cache_key_body_fields_json = excluded.cache_key_body_fields_json,
			ignored_response_headers_json = excluded.ignored_response_headers_json,
			suggested_ttl_seconds = excluded.suggested_ttl_seconds,
			enable_background_refresh = excluded.enable_background_refresh,
			refresh_interval_seconds = excluded.refresh_interval_seconds,
			simulated_hit_rate = excluded.simulated_hit_rate,
			simulated_staleness_rate = excluded.simulated_staleness_rate,
			estimated_load_reduction_pct = excluded.estimated_load_reduction_pct,
			estimated_latency_saved_ms = excluded.estimated_latency_saved_ms,
			confidence_score = excluded.confidence_score,
			auth_safety = excluded.auth_safety,
			auth_safety_note = excluded.auth_safety_note,
			rationale = excluded.rationale,
			updated_at = excluded.updated_at
	`)
	_, err = s.db.ExecContext(ctx, q,
		sug.ID, sug.EndpointID, sug.ServiceID, sug.Method, sug.RouteTemplate, sug.PathPattern,
		string(headersJSON), includeBody, string(bodyFieldsJSON), string(ignoredRespHeadersJSON),
		sug.SuggestedTTLSeconds, sug.EnableBackgroundRefresh, sug.RefreshIntervalSeconds,
		sug.SimulatedHitRate, sug.SimulatedStalenessRate, sug.EstimatedLoadReductionPct,
		sug.EstimatedLatencySavedMS, sug.ConfidenceScore, sug.AuthSafety, sug.AuthSafetyNote,
		sug.Rationale, sug.Status, sug.RuleID, adviceJSON,
		formatTime(sug.CreatedAt), formatTime(sug.UpdatedAt),
	)
	return err
}

func (s *SQLStore) GetSuggestion(ctx context.Context, id string) (*schemas.Suggestion, error) {
	unlock := s.lockIfSQLite()
	defer unlock()

	q := s.rebind(`
		SELECT id, endpoint_id, service_id, method, route_template, path_pattern,
		       cache_key_headers_json, include_request_body, cache_key_body_fields_json,
		       ignored_response_headers_json,
		       suggested_ttl_seconds, enable_background_refresh, refresh_interval_seconds,
		       simulated_hit_rate, simulated_staleness_rate, estimated_load_reduction_pct,
		       estimated_latency_saved_ms, confidence_score, auth_safety, auth_safety_note,
		       rationale, status, rule_id, advice_json, created_at, updated_at
		FROM suggestions WHERE id = ?
	`)
	sug, err := scanSuggestion(s.db.QueryRowContext(ctx, q, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &sug, nil
}

func (s *SQLStore) GetSuggestionByEndpoint(ctx context.Context, endpointID string) (*schemas.Suggestion, error) {
	unlock := s.lockIfSQLite()
	defer unlock()

	q := s.rebind(`
		SELECT id, endpoint_id, service_id, method, route_template, path_pattern,
		       cache_key_headers_json, include_request_body, cache_key_body_fields_json,
		       ignored_response_headers_json,
		       suggested_ttl_seconds, enable_background_refresh, refresh_interval_seconds,
		       simulated_hit_rate, simulated_staleness_rate, estimated_load_reduction_pct,
		       estimated_latency_saved_ms, confidence_score, auth_safety, auth_safety_note,
		       rationale, status, rule_id, advice_json, created_at, updated_at
		FROM suggestions WHERE endpoint_id = ?
	`)
	sug, err := scanSuggestion(s.db.QueryRowContext(ctx, q, endpointID))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &sug, nil
}

func (s *SQLStore) ListSuggestions(ctx context.Context, status, serviceID string) ([]schemas.Suggestion, error) {
	unlock := s.lockIfSQLite()
	defer unlock()

	var conds []string
	var args []any
	if status != "" {
		conds = append(conds, "status = ?")
		args = append(args, status)
	}
	if serviceID != "" {
		conds = append(conds, "service_id = ?")
		args = append(args, serviceID)
	}

	q := `
		SELECT id, endpoint_id, service_id, method, route_template, path_pattern,
		       cache_key_headers_json, include_request_body, cache_key_body_fields_json,
		       ignored_response_headers_json,
		       suggested_ttl_seconds, enable_background_refresh, refresh_interval_seconds,
		       simulated_hit_rate, simulated_staleness_rate, estimated_load_reduction_pct,
		       estimated_latency_saved_ms, confidence_score, auth_safety, auth_safety_note,
		       rationale, status, rule_id, advice_json, created_at, updated_at
		FROM suggestions
	`
	if len(conds) > 0 {
		q += " WHERE " + strings.Join(conds, " AND ")
	}
	// Rank by estimated impact descending (latency saved & load reduction, then confidence).
	q += " ORDER BY estimated_latency_saved_ms DESC, estimated_load_reduction_pct DESC, confidence_score DESC, id ASC"

	rows, err := s.db.QueryContext(ctx, s.rebind(q), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]schemas.Suggestion, 0)
	for rows.Next() {
		sug, err := scanSuggestion(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, sug)
	}
	return out, rows.Err()
}

func (s *SQLStore) UpdateSuggestionStatus(ctx context.Context, id, status, ruleID string) error {
	unlock := s.lockIfSQLite()
	defer unlock()

	q := s.rebind(`UPDATE suggestions SET status = ?, rule_id = ?, updated_at = ? WHERE id = ?`)
	res, err := s.db.ExecContext(ctx, q, status, ruleID, formatTime(time.Now().UTC()), id)
	if err != nil {
		return err
	}
	affected, _ := res.RowsAffected()
	if affected == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *SQLStore) UpdateSuggestionAdvice(ctx context.Context, id string, advice schemas.Advice) error {
	unlock := s.lockIfSQLite()
	defer unlock()

	raw, err := json.Marshal(advice)
	if err != nil {
		return err
	}
	q := s.rebind(`UPDATE suggestions SET advice_json = ?, updated_at = ? WHERE id = ?`)
	res, err := s.db.ExecContext(ctx, q, string(raw), formatTime(time.Now().UTC()), id)
	if err != nil {
		return err
	}
	affected, _ := res.RowsAffected()
	if affected == 0 {
		return ErrNotFound
	}
	return nil
}

func scanSuggestion(sc rowScanner) (schemas.Suggestion, error) {
	var sug schemas.Suggestion
	var headersJSON, bodyFieldsJSON, ignoredRespHeadersJSON, adviceJSON, createdAt, updatedAt string
	var includeBody bool
	err := sc.Scan(
		&sug.ID, &sug.EndpointID, &sug.ServiceID, &sug.Method, &sug.RouteTemplate, &sug.PathPattern,
		&headersJSON, &includeBody, &bodyFieldsJSON, &ignoredRespHeadersJSON,
		&sug.SuggestedTTLSeconds, &sug.EnableBackgroundRefresh, &sug.RefreshIntervalSeconds,
		&sug.SimulatedHitRate, &sug.SimulatedStalenessRate, &sug.EstimatedLoadReductionPct,
		&sug.EstimatedLatencySavedMS, &sug.ConfidenceScore, &sug.AuthSafety, &sug.AuthSafetyNote,
		&sug.Rationale, &sug.Status, &sug.RuleID, &adviceJSON, &createdAt, &updatedAt,
	)
	if err != nil {
		return sug, err
	}
	if headersJSON != "" && headersJSON != "[]" {
		_ = json.Unmarshal([]byte(headersJSON), &sug.CacheKeyHeaders)
	}
	sug.IncludeRequestBody = &includeBody
	if bodyFieldsJSON != "" && bodyFieldsJSON != "[]" {
		_ = json.Unmarshal([]byte(bodyFieldsJSON), &sug.CacheKeyBodyFields)
	}
	if ignoredRespHeadersJSON != "" && ignoredRespHeadersJSON != "[]" {
		_ = json.Unmarshal([]byte(ignoredRespHeadersJSON), &sug.IgnoredResponseHeaders)
	}
	if adviceJSON != "" {
		var adv schemas.Advice
		if err := json.Unmarshal([]byte(adviceJSON), &adv); err == nil {
			sug.Advice = &adv
		}
	}
	sug.CreatedAt = parseTime(createdAt)
	sug.UpdatedAt = parseTime(updatedAt)
	return sug, nil
}

// --- Circuit-Breaker Audit Events ---

func (s *SQLStore) RecordBreakerEvent(ctx context.Context, ev schemas.CircuitBreakerEvent) error {
	unlock := s.lockIfSQLite()
	defer unlock()

	q := s.rebind(`
		INSERT INTO circuit_breaker_events (
			id, rule_id, service_id, route_template, from_phase, to_phase,
			reason, drift_rate, sample_count, timestamp
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`)
	_, err := s.db.ExecContext(ctx, q,
		ev.ID, ev.RuleID, ev.ServiceID, ev.RouteTemplate, ev.FromPhase, ev.ToPhase,
		ev.Reason, ev.DriftRate, ev.SampleCount, formatTime(ev.Timestamp),
	)
	return err
}

func (s *SQLStore) ListBreakerEvents(ctx context.Context, limit int) ([]schemas.CircuitBreakerEvent, error) {
	unlock := s.lockIfSQLite()
	defer unlock()

	if limit <= 0 {
		limit = 50
	}
	q := s.rebind(`
		SELECT id, rule_id, service_id, route_template, from_phase, to_phase,
		       reason, drift_rate, sample_count, timestamp
		FROM circuit_breaker_events
		ORDER BY timestamp DESC
		LIMIT ?
	`)
	rows, err := s.db.QueryContext(ctx, q, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]schemas.CircuitBreakerEvent, 0)
	for rows.Next() {
		var ev schemas.CircuitBreakerEvent
		var ts string
		if err := rows.Scan(
			&ev.ID, &ev.RuleID, &ev.ServiceID, &ev.RouteTemplate, &ev.FromPhase, &ev.ToPhase,
			&ev.Reason, &ev.DriftRate, &ev.SampleCount, &ts,
		); err != nil {
			return nil, err
		}
		ev.Timestamp = parseTime(ts)
		out = append(out, ev)
	}
	return out, rows.Err()
}

func (s *SQLStore) DeleteBreakerEvent(ctx context.Context, id string) error {
	unlock := s.lockIfSQLite()
	defer unlock()

	q := s.rebind(`DELETE FROM circuit_breaker_events WHERE id = ?`)
	res, err := s.db.ExecContext(ctx, q, id)
	if err != nil {
		return err
	}
	affected, _ := res.RowsAffected()
	if affected == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *SQLStore) ClearBreakerEvents(ctx context.Context) error {
	unlock := s.lockIfSQLite()
	defer unlock()

	_, err := s.db.ExecContext(ctx, `DELETE FROM circuit_breaker_events`)
	return err
}

// --- Ruleset Version History ---

func (s *SQLStore) RecordRulesetHistory(ctx context.Context, entry schemas.RulesetHistoryEntry) error {
	unlock := s.lockIfSQLite()
	defer unlock()

	changes := entry.Changes
	if changes == nil {
		changes = []schemas.RulesetFieldChange{}
	}
	changesJSON, err := json.Marshal(changes)
	if err != nil {
		return fmt.Errorf("marshal ruleset history changes: %w", err)
	}
	if entry.Actor == "" {
		entry.Actor = "operator"
	}

	q := s.rebind(`
		INSERT INTO ruleset_history (
			id, ruleset_version, action, actor, rule_id, rule_version,
			service_id, method, route_template, summary, changes_json, timestamp
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`)
	_, err = s.db.ExecContext(ctx, q,
		entry.ID, entry.RulesetVersion, entry.Action, entry.Actor,
		entry.RuleID, entry.RuleVersion, entry.ServiceID, entry.Method,
		entry.RouteTemplate, entry.Summary, string(changesJSON), formatTime(entry.Timestamp),
	)
	return err
}

func (s *SQLStore) ListRulesetHistory(ctx context.Context, limit int, serviceID, ruleID string) ([]schemas.RulesetHistoryEntry, error) {
	unlock := s.lockIfSQLite()
	defer unlock()

	if limit <= 0 {
		limit = 100
	}
	if limit > 500 {
		limit = 500
	}

	var conds []string
	var args []any
	if serviceID != "" {
		conds = append(conds, "service_id = ?")
		args = append(args, serviceID)
	}
	if ruleID != "" {
		conds = append(conds, "rule_id = ?")
		args = append(args, ruleID)
	}

	q := `
		SELECT id, ruleset_version, action, actor, rule_id, rule_version,
		       service_id, method, route_template, summary, changes_json, timestamp
		FROM ruleset_history
	`
	if len(conds) > 0 {
		q += " WHERE " + strings.Join(conds, " AND ")
	}
	q += " ORDER BY ruleset_version DESC, timestamp DESC LIMIT ?"
	args = append(args, limit)

	rows, err := s.db.QueryContext(ctx, s.rebind(q), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]schemas.RulesetHistoryEntry, 0)
	for rows.Next() {
		var e schemas.RulesetHistoryEntry
		var changesJSON, ts string
		if err := rows.Scan(
			&e.ID, &e.RulesetVersion, &e.Action, &e.Actor,
			&e.RuleID, &e.RuleVersion, &e.ServiceID, &e.Method,
			&e.RouteTemplate, &e.Summary, &changesJSON, &ts,
		); err != nil {
			return nil, err
		}
		e.Timestamp = parseTime(ts)
		if changesJSON != "" && changesJSON != "[]" {
			_ = json.Unmarshal([]byte(changesJSON), &e.Changes)
		}
		if e.Changes == nil {
			e.Changes = []schemas.RulesetFieldChange{}
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// --- Helpers ---

func formatTime(t time.Time) string {
	if t.IsZero() {
		t = time.Now().UTC()
	}
	return t.UTC().Format(time.RFC3339Nano)
}

func parseTime(s string) time.Time {
	if s == "" {
		return time.Time{}
	}
	if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
		return t
	}
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t
	}
	return time.Time{}
}

func nonNilStrings(in []string) []string {
	if in == nil {
		return []string{}
	}
	return in
}
