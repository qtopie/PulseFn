package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	_ "github.com/lib/pq"
	"github.com/qtopierw/cloudnative-devops/pkg/workflow"
	_ "modernc.org/sqlite"
)

// Store abstracts persistent storage for ControlPlane functions and workflows.
type Store interface {
	SaveFunction(ctx context.Context, fn FunctionSpec) error
	GetFunction(ctx context.Context, name string) (FunctionSpec, bool, error)
	ListFunctions(ctx context.Context) ([]FunctionSpec, error)
	UpdateFunctionTraffic(ctx context.Context, name string, targets []TrafficTarget) error
	SaveWorkflow(ctx context.Context, wf workflow.WorkflowSpec) error
	GetWorkflow(ctx context.Context, name string) (workflow.WorkflowSpec, bool, error)
	Close() error
}

// SQLStore implements Store using database/sql for SQLite (local) and PostgreSQL (prod).
type SQLStore struct {
	db *sql.DB
}

// OpenSQLStore opens a SQLite or PostgreSQL database and ensures the schema exists.
func OpenSQLStore(driver, dsn string) (*SQLStore, error) {
	switch driver {
	case "", "sqlite", "sqlite3":
		driver = "sqlite"
		if dsn == "" {
			dsn = "file:pulsefn-controlplane.db?_pragma=journal_mode(WAL)"
		}
	case "postgres", "postgresql":
		driver = "postgres"
		if dsn == "" {
			return nil, errors.New("postgres driver requires non-empty DSN")
		}
	default:
		return nil, fmt.Errorf("unsupported db driver %q: must be 'sqlite' or 'postgres'", driver)
	}

	db, err := sql.Open(driver, dsn)
	if err != nil {
		return nil, fmt.Errorf("open %s store: %w", driver, err)
	}
	if driver == "sqlite" {
		// Prevent SQLITE_BUSY under concurrent writes.
		db.SetMaxOpenConns(1)
	}
	if err := db.Ping(); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("ping %s store: %w", driver, err)
	}

	s := &SQLStore{db: db}
	if err := s.migrate(); err != nil {
		_ = db.Close()
		return nil, err
	}
	return s, nil
}

func (s *SQLStore) migrate() error {
	stmts := []string{
		`CREATE TABLE IF NOT EXISTS functions (
			name TEXT PRIMARY KEY,
			spec_json TEXT NOT NULL,
			updated_at TEXT NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS workflows (
			name TEXT PRIMARY KEY,
			spec_json TEXT NOT NULL,
			updated_at TEXT NOT NULL
		)`,
	}
	for _, stmt := range stmts {
		if _, err := s.db.Exec(stmt); err != nil {
			return fmt.Errorf("migrate schema: %w", err)
		}
	}
	return nil
}

// SaveFunction upserts a FunctionSpec by name.
func (s *SQLStore) SaveFunction(ctx context.Context, fn FunctionSpec) error {
	return s.upsertJSON(ctx, "functions", fn.Name, fn)
}

// GetFunction retrieves a FunctionSpec by name.
func (s *SQLStore) GetFunction(ctx context.Context, name string) (FunctionSpec, bool, error) {
	var raw string
	err := s.db.QueryRowContext(ctx, `SELECT spec_json FROM functions WHERE name = $1`, name).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return FunctionSpec{}, false, nil
	}
	if err != nil {
		return FunctionSpec{}, false, err
	}
	var fn FunctionSpec
	if err := json.Unmarshal([]byte(raw), &fn); err != nil {
		return FunctionSpec{}, false, err
	}
	return fn, true, nil
}

// ListFunctions returns all persisted FunctionSpecs ordered by name.
func (s *SQLStore) ListFunctions(ctx context.Context) ([]FunctionSpec, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT spec_json FROM functions ORDER BY name ASC`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var out []FunctionSpec
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		var fn FunctionSpec
		if err := json.Unmarshal([]byte(raw), &fn); err != nil {
			return nil, err
		}
		out = append(out, fn)
	}
	return out, rows.Err()
}

// UpdateFunctionTraffic atomically updates a function's traffic split inside a transaction.
func (s *SQLStore) UpdateFunctionTraffic(ctx context.Context, name string, targets []TrafficTarget) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	var raw string
	err = tx.QueryRowContext(ctx, `SELECT spec_json FROM functions WHERE name = $1`, name).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("function %q not found", name)
	}
	if err != nil {
		return err
	}

	var fn FunctionSpec
	if err := json.Unmarshal([]byte(raw), &fn); err != nil {
		return err
	}
	fn.Traffic = targets
	updatedRaw, err := json.Marshal(fn)
	if err != nil {
		return err
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	if _, err := tx.ExecContext(ctx,
		`UPDATE functions SET spec_json = $1, updated_at = $2 WHERE name = $3`,
		string(updatedRaw), now, name,
	); err != nil {
		return err
	}
	return tx.Commit()
}

// SaveWorkflow upserts a WorkflowSpec by name.
func (s *SQLStore) SaveWorkflow(ctx context.Context, wf workflow.WorkflowSpec) error {
	return s.upsertJSON(ctx, "workflows", wf.Name, wf)
}

// GetWorkflow retrieves a WorkflowSpec by name.
func (s *SQLStore) GetWorkflow(ctx context.Context, name string) (workflow.WorkflowSpec, bool, error) {
	var raw string
	err := s.db.QueryRowContext(ctx, `SELECT spec_json FROM workflows WHERE name = $1`, name).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return workflow.WorkflowSpec{}, false, nil
	}
	if err != nil {
		return workflow.WorkflowSpec{}, false, err
	}
	var wf workflow.WorkflowSpec
	if err := json.Unmarshal([]byte(raw), &wf); err != nil {
		return workflow.WorkflowSpec{}, false, err
	}
	return wf, true, nil
}

func (s *SQLStore) upsertJSON(ctx context.Context, table, name string, v any) error {
	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	query := fmt.Sprintf(
		`INSERT INTO %s (name, spec_json, updated_at) VALUES ($1, $2, $3)
		 ON CONFLICT(name) DO UPDATE SET spec_json = excluded.spec_json, updated_at = excluded.updated_at`,
		table,
	)
	_, err = s.db.ExecContext(ctx, query, name, string(raw), now)
	return err
}

// Close closes the underlying database connection pool.
func (s *SQLStore) Close() error {
	return s.db.Close()
}
