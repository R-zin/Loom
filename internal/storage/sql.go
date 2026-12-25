package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	_ "github.com/jackc/pgx/v5/stdlib" // registers the "pgx" driver
	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"

	"github.com/R-zin/Loom/internal/domain"
)

// SQL is a Repository backed by SQLite or PostgreSQL. Identity and concurrency
// columns are relational; nested configuration is stored as a JSON document.
type SQL struct {
	db       *sql.DB
	postgres bool
}

// Open connects to "memory", "sqlite:<path>" or "postgres://…" and applies
// pending migrations.
func Open(ctx context.Context, dsn string) (Repository, error) {
	if dsn == "memory" {
		return NewMemory(), nil
	}
	s := &SQL{}
	var err error
	switch {
	case strings.HasPrefix(dsn, "sqlite:"):
		q := url.Values{
			"_pragma": {"journal_mode(WAL)", "synchronous(NORMAL)", "foreign_keys(1)", "busy_timeout(5000)"},
			"_txlock": {"immediate"},
		}
		path := strings.NewReplacer("%", "%25", "?", "%3f", "#", "%23").Replace(strings.TrimPrefix(dsn, "sqlite:"))
		s.db, err = sql.Open("sqlite", "file:"+path+"?"+q.Encode())
	case strings.HasPrefix(dsn, "postgres://"), strings.HasPrefix(dsn, "postgresql://"):
		s.postgres = true
		s.db, err = sql.Open("pgx", dsn)
	default:
		return nil, errors.New("storage: database URL must be memory, sqlite:<path> or postgres://…")
	}
	if err != nil {
		return nil, errors.New("storage: invalid database URL") // the driver error may echo the DSN
	}
	s.db.SetMaxOpenConns(16)
	s.db.SetMaxIdleConns(8)
	s.db.SetConnMaxIdleTime(5 * time.Minute)
	if err := s.migrate(ctx); err != nil {
		_ = s.db.Close()
		return nil, fmt.Errorf("storage: migrate: %w", err)
	}
	return s, nil
}

// migrations are append-only. BLOB becomes BYTEA on PostgreSQL.
var migrations = []string{
	`CREATE TABLE services (
		id TEXT PRIMARY KEY,
		tenant TEXT NOT NULL,
		name TEXT NOT NULL,
		doc TEXT NOT NULL,
		revision BIGINT NOT NULL,
		created_at BIGINT NOT NULL,
		updated_at BIGINT NOT NULL,
		UNIQUE (tenant, name)
	);
	CREATE TABLE keys (
		id TEXT PRIMARY KEY,
		service_id TEXT NOT NULL REFERENCES services(id) ON DELETE CASCADE,
		label TEXT NOT NULL,
		doc TEXT NOT NULL,
		kek_id TEXT NOT NULL,
		wrapped_dek BLOB NOT NULL,
		ciphertext BLOB NOT NULL,
		revision BIGINT NOT NULL,
		created_at BIGINT NOT NULL,
		updated_at BIGINT NOT NULL,
		UNIQUE (service_id, label)
	);`,
	`CREATE TABLE operations (
		service_id TEXT NOT NULL REFERENCES services(id) ON DELETE CASCADE,
		name TEXT NOT NULL,
		spec TEXT NOT NULL,
		updated_at BIGINT NOT NULL,
		PRIMARY KEY (service_id, name)
	);`,
	`CREATE TABLE callers (
		id TEXT PRIMARY KEY,
		tenant TEXT NOT NULL,
		name TEXT NOT NULL,
		doc TEXT NOT NULL,
		token_hash BLOB NOT NULL,
		revision BIGINT NOT NULL,
		created_at BIGINT NOT NULL,
		updated_at BIGINT NOT NULL,
		UNIQUE (tenant, name)
	);`,
}

func (s *SQL) migrate(ctx context.Context) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if s.postgres { // serialize replicas that start together
		if _, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(5570193)`); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS schema_migrations (version INTEGER PRIMARY KEY)`); err != nil {
		return err
	}
	var done int
	if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(version), 0) FROM schema_migrations`).Scan(&done); err != nil {
		return err
	}
	if done > len(migrations) {
		return fmt.Errorf("database is at version %d but this binary only knows %d", done, len(migrations))
	}
	for i := done; i < len(migrations); i++ {
		stmt := migrations[i]
		if s.postgres {
			stmt = strings.ReplaceAll(stmt, " BLOB ", " BYTEA ")
		}
		if _, err := tx.ExecContext(ctx, stmt); err != nil {
			return fmt.Errorf("version %d: %w", i+1, err)
		}
		if _, err := tx.ExecContext(ctx, s.bind(`INSERT INTO schema_migrations (version) VALUES (?)`), i+1); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// bind rewrites ? placeholders to $1, $2… for PostgreSQL. No query contains a
// literal question mark.
func (s *SQL) bind(q string) string {
	if !s.postgres {
		return q
	}
	var b strings.Builder
	n := 0
	for _, r := range q {
		if r == '?' {
			n++
			b.WriteString("$" + strconv.Itoa(n))
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

func (s *SQL) exec(ctx context.Context, q string, args ...any) (int64, error) {
	res, err := s.db.ExecContext(ctx, s.bind(q), args...)
	if err != nil {
		return 0, translate(err)
	}
	return res.RowsAffected()
}

func translate(err error) error {
	if errors.Is(err, sql.ErrNoRows) {
		return domain.ErrNotFound
	}
	if pg, ok := errors.AsType[*pgconn.PgError](err); ok {
		switch pg.Code {
		case "23505": // unique_violation
			return domain.ErrConflict
		case "23503": // foreign_key_violation
			return domain.ErrNotFound
		}
	}
	if lite, ok := errors.AsType[*sqlite.Error](err); ok {
		switch lite.Code() {
		case sqlite3.SQLITE_CONSTRAINT_UNIQUE, sqlite3.SQLITE_CONSTRAINT_PRIMARYKEY:
			return domain.ErrConflict
		case sqlite3.SQLITE_CONSTRAINT_FOREIGNKEY:
			return domain.ErrNotFound
		}
	}
	return err
}

// updated explains an UPDATE that matched no row: the row is either gone or at
// another revision.
func (s *SQL) updated(ctx context.Context, n int64, err error, table, id string) error {
	if err != nil || n > 0 {
		return err
	}
	var one int
	err = s.db.QueryRowContext(ctx, s.bind(`SELECT 1 FROM `+table+` WHERE id = ?`), id).Scan(&one)
	if err != nil {
		return translate(err)
	}
	return domain.ErrConflict
}

func deleted(n int64, err error) error {
	if err == nil && n == 0 {
		return domain.ErrNotFound
	}
	return err
}

type scanner interface{ Scan(dest ...any) error }

func collect[T any](rows *sql.Rows, err error, scan func(scanner) (T, error)) ([]T, error) {
	if err != nil {
		return nil, translate(err)
	}
	defer func() { _ = rows.Close() }()
	out := []T{}
	for rows.Next() {
		v, err := scan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

func micros(t time.Time) int64     { return t.UnixMicro() }
func fromMicros(v int64) time.Time { return time.UnixMicro(v).UTC() }

const serviceCols = `id, tenant, name, doc, revision, created_at, updated_at`

func scanService(r scanner) (domain.Service, error) {
	var (
		s                domain.Service
		id, tenant, name string
		doc              []byte
		rev, created, up int64
	)
	if err := r.Scan(&id, &tenant, &name, &doc, &rev, &created, &up); err != nil {
		return s, translate(err)
	}
	if err := json.Unmarshal(doc, &s); err != nil {
		return s, fmt.Errorf("storage: decode service %s: %w", id, err)
	}
	s.ID, s.Tenant, s.Name, s.Revision = id, tenant, name, rev
	s.CreatedAt, s.UpdatedAt = fromMicros(created), fromMicros(up)
	return s, nil
}

// CreateService implements Repository.
func (s *SQL) CreateService(ctx context.Context, svc domain.Service) error {
	doc, err := json.Marshal(svc)
	if err != nil {
		return err
	}
	_, err = s.exec(ctx, `INSERT INTO services (`+serviceCols+`) VALUES (?, ?, ?, ?, ?, ?, ?)`,
		svc.ID, svc.Tenant, svc.Name, string(doc), svc.Revision, micros(svc.CreatedAt), micros(svc.UpdatedAt))
	return err
}

// GetService implements Repository.
func (s *SQL) GetService(ctx context.Context, tenant, name string) (domain.Service, error) {
	return scanService(s.db.QueryRowContext(ctx,
		s.bind(`SELECT `+serviceCols+` FROM services WHERE tenant = ? AND name = ?`), tenant, name))
}

// ListServices implements Repository.
func (s *SQL) ListServices(ctx context.Context, tenant string) ([]domain.Service, error) {
	rows, err := s.db.QueryContext(ctx,
		s.bind(`SELECT `+serviceCols+` FROM services WHERE tenant = ? ORDER BY name`), tenant)
	return collect(rows, err, scanService)
}

// UpdateService implements Repository.
func (s *SQL) UpdateService(ctx context.Context, svc domain.Service) error {
	doc, err := json.Marshal(svc)
	if err != nil {
		return err
	}
	n, err := s.exec(ctx, `UPDATE services SET doc = ?, revision = revision + 1, updated_at = ? WHERE id = ? AND revision = ?`,
		string(doc), micros(svc.UpdatedAt), svc.ID, svc.Revision)
	return s.updated(ctx, n, err, "services", svc.ID)
}

// DeleteService implements Repository.
func (s *SQL) DeleteService(ctx context.Context, id string) error {
	return deleted(s.exec(ctx, `DELETE FROM services WHERE id = ?`, id))
}

const keyCols = `id, service_id, label, doc, kek_id, wrapped_dek, ciphertext, revision, created_at, updated_at`

func scanKey(r scanner) (domain.KeyCredential, error) {
	var (
		k                  domain.KeyCredential
		id, service, label string
		doc                []byte
		sealed             domain.SealedSecret
		rev, created, up   int64
	)
	if err := r.Scan(&id, &service, &label, &doc, &sealed.KEKID, &sealed.WrappedDEK, &sealed.Ciphertext, &rev, &created, &up); err != nil {
		return k, translate(err)
	}
	if err := json.Unmarshal(doc, &k); err != nil {
		return k, fmt.Errorf("storage: decode key %s: %w", id, err)
	}
	k.ID, k.ServiceID, k.Label, k.Sealed, k.Revision = id, service, label, sealed, rev
	k.CreatedAt, k.UpdatedAt = fromMicros(created), fromMicros(up)
	return k, nil
}

// CreateKey implements Repository.
func (s *SQL) CreateKey(ctx context.Context, k domain.KeyCredential) error {
	doc, err := json.Marshal(k)
	if err != nil {
		return err
	}
	_, err = s.exec(ctx, `INSERT INTO keys (`+keyCols+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		k.ID, k.ServiceID, k.Label, string(doc), k.Sealed.KEKID, k.Sealed.WrappedDEK, k.Sealed.Ciphertext,
		k.Revision, micros(k.CreatedAt), micros(k.UpdatedAt))
	return err
}

// GetKey implements Repository.
func (s *SQL) GetKey(ctx context.Context, serviceID, id string) (domain.KeyCredential, error) {
	return scanKey(s.db.QueryRowContext(ctx,
		s.bind(`SELECT `+keyCols+` FROM keys WHERE service_id = ? AND id = ?`), serviceID, id))
}

// ListKeys implements Repository.
func (s *SQL) ListKeys(ctx context.Context, serviceID string) ([]domain.KeyCredential, error) {
	rows, err := s.db.QueryContext(ctx,
		s.bind(`SELECT `+keyCols+` FROM keys WHERE service_id = ? ORDER BY created_at, id`), serviceID)
	return collect(rows, err, scanKey)
}

// ListAllKeys implements Repository.
func (s *SQL) ListAllKeys(ctx context.Context) ([]domain.KeyCredential, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+keyCols+` FROM keys ORDER BY created_at, id`)
	return collect(rows, err, scanKey)
}

// UpdateKey implements Repository.
func (s *SQL) UpdateKey(ctx context.Context, k domain.KeyCredential) error {
	doc, err := json.Marshal(k)
	if err != nil {
		return err
	}
	n, err := s.exec(ctx, `UPDATE keys SET label = ?, doc = ?, kek_id = ?, wrapped_dek = ?, ciphertext = ?,
		revision = revision + 1, updated_at = ? WHERE id = ? AND service_id = ? AND revision = ?`,
		k.Label, string(doc), k.Sealed.KEKID, k.Sealed.WrappedDEK, k.Sealed.Ciphertext,
		micros(k.UpdatedAt), k.ID, k.ServiceID, k.Revision)
	return s.updated(ctx, n, err, "keys", k.ID)
}

// DeleteKey implements Repository.
func (s *SQL) DeleteKey(ctx context.Context, serviceID, id string) error {
	return deleted(s.exec(ctx, `DELETE FROM keys WHERE service_id = ? AND id = ?`, serviceID, id))
}

const opCols = `service_id, name, spec, updated_at`

func scanOperation(r scanner) (domain.Operation, error) {
	var (
		op   domain.Operation
		spec []byte
		up   int64
	)
	if err := r.Scan(&op.ServiceID, &op.Name, &spec, &up); err != nil {
		return op, translate(err)
	}
	op.UpdatedAt = fromMicros(up)
	if err := json.Unmarshal(spec, &op.Spec); err != nil {
		return op, fmt.Errorf("storage: decode operation %s: %w", op.Name, err)
	}
	return op, nil
}

// PutOperation implements Repository.
func (s *SQL) PutOperation(ctx context.Context, op domain.Operation) error {
	spec, err := json.Marshal(op.Spec)
	if err != nil {
		return err
	}
	_, err = s.exec(ctx, `INSERT INTO operations (`+opCols+`) VALUES (?, ?, ?, ?)
		ON CONFLICT (service_id, name) DO UPDATE SET spec = excluded.spec, updated_at = excluded.updated_at`,
		op.ServiceID, op.Name, string(spec), micros(op.UpdatedAt))
	return err
}

// GetOperation implements Repository.
func (s *SQL) GetOperation(ctx context.Context, serviceID, name string) (domain.Operation, error) {
	return scanOperation(s.db.QueryRowContext(ctx,
		s.bind(`SELECT `+opCols+` FROM operations WHERE service_id = ? AND name = ?`), serviceID, name))
}

// ListOperations implements Repository.
func (s *SQL) ListOperations(ctx context.Context, serviceID string) ([]domain.Operation, error) {
	rows, err := s.db.QueryContext(ctx,
		s.bind(`SELECT `+opCols+` FROM operations WHERE service_id = ? ORDER BY name`), serviceID)
	return collect(rows, err, scanOperation)
}

// DeleteOperation implements Repository.
func (s *SQL) DeleteOperation(ctx context.Context, serviceID, name string) error {
	return deleted(s.exec(ctx, `DELETE FROM operations WHERE service_id = ? AND name = ?`, serviceID, name))
}

const callerCols = `id, tenant, name, doc, token_hash, revision, created_at, updated_at`

func scanCaller(r scanner) (domain.Caller, error) {
	var (
		c                domain.Caller
		id, tenant, name string
		doc, hash        []byte
		rev, created, up int64
	)
	if err := r.Scan(&id, &tenant, &name, &doc, &hash, &rev, &created, &up); err != nil {
		return c, translate(err)
	}
	if err := json.Unmarshal(doc, &c); err != nil {
		return c, fmt.Errorf("storage: decode caller %s: %w", id, err)
	}
	c.ID, c.Tenant, c.Name, c.TokenHash, c.Revision = id, tenant, name, hash, rev
	c.CreatedAt, c.UpdatedAt = fromMicros(created), fromMicros(up)
	return c, nil
}

// CreateCaller implements Repository.
func (s *SQL) CreateCaller(ctx context.Context, c domain.Caller) error {
	doc, err := json.Marshal(c)
	if err != nil {
		return err
	}
	_, err = s.exec(ctx, `INSERT INTO callers (`+callerCols+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		c.ID, c.Tenant, c.Name, string(doc), c.TokenHash, c.Revision, micros(c.CreatedAt), micros(c.UpdatedAt))
	return err
}

// GetCaller implements Repository.
func (s *SQL) GetCaller(ctx context.Context, id string) (domain.Caller, error) {
	return scanCaller(s.db.QueryRowContext(ctx, s.bind(`SELECT `+callerCols+` FROM callers WHERE id = ?`), id))
}

// ListCallers implements Repository.
func (s *SQL) ListCallers(ctx context.Context, tenant string) ([]domain.Caller, error) {
	rows, err := s.db.QueryContext(ctx, s.bind(`SELECT `+callerCols+` FROM callers WHERE tenant = ? ORDER BY name`), tenant)
	return collect(rows, err, scanCaller)
}

// UpdateCaller implements Repository.
func (s *SQL) UpdateCaller(ctx context.Context, c domain.Caller) error {
	doc, err := json.Marshal(c)
	if err != nil {
		return err
	}
	n, err := s.exec(ctx, `UPDATE callers SET doc = ?, token_hash = ?, revision = revision + 1, updated_at = ? WHERE id = ? AND revision = ?`,
		string(doc), c.TokenHash, micros(c.UpdatedAt), c.ID, c.Revision)
	return s.updated(ctx, n, err, "callers", c.ID)
}

// DeleteCaller implements Repository.
func (s *SQL) DeleteCaller(ctx context.Context, id string) error {
	return deleted(s.exec(ctx, `DELETE FROM callers WHERE id = ?`, id))
}

// Ping implements Repository.
func (s *SQL) Ping(ctx context.Context) error { return s.db.PingContext(ctx) }

// Close implements Repository.
func (s *SQL) Close() error { return s.db.Close() }
