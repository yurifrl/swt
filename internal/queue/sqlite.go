// Package queue stores the small amount of state required across pod restarts.
// The single Recreate deployment owns this database and can reclaim all work on open.
package queue

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/yurifrl/swt/internal/core"
	_ "modernc.org/sqlite"
)

type Store struct{ db *sql.DB }

const schema = `
PRAGMA journal_mode=WAL;
PRAGMA synchronous=FULL;
PRAGMA secure_delete=ON;
PRAGMA foreign_keys=ON;

CREATE TABLE IF NOT EXISTS baseline (first_scan INTEGER NOT NULL);
CREATE TABLE IF NOT EXISTS jobs (
    id TEXT PRIMARY KEY,
    title TEXT NOT NULL DEFAULT '',
    created INTEGER NOT NULL DEFAULT 0,
    duration INTEGER NOT NULL DEFAULT 0,
    seen INTEGER NOT NULL DEFAULT 0,
    running INTEGER NOT NULL DEFAULT 0,
    done INTEGER NOT NULL DEFAULT 0,
    attempts INTEGER NOT NULL DEFAULT 0,
    next INTEGER NOT NULL DEFAULT 0,
    model TEXT NOT NULL DEFAULT '',
    transcript TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS waiting ON jobs (next,seen) WHERE done=0 AND running=0;
CREATE TABLE IF NOT EXISTS parts (
    job TEXT NOT NULL REFERENCES jobs(id),
    source TEXT NOT NULL,
    part INTEGER NOT NULL,
    transcript TEXT NOT NULL,
    PRIMARY KEY(job,source,part)
);
UPDATE jobs SET running=0 WHERE running=1;
`

func Open(path string) (*Store, error) {
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if _, err = db.Exec(schema); err != nil {
		db.Close()
		return nil, err
	}
	return &Store{db: db}, nil
}

func (s *Store) Close() error { return s.db.Close() }

// Discover receives a complete first listing. Record all older IDs as seen once.
// Later uploads can have old device timestamps, so do not apply a sliding cutoff.
func (s *Store) Discover(ctx context.Context, entries []core.Recording, now time.Time) (int, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	var initial bool
	if err = tx.QueryRowContext(ctx, "SELECT NOT EXISTS (SELECT 1 FROM baseline)").Scan(&initial); err != nil {
		return 0, err
	}
	added := 0
	insert, err := tx.PrepareContext(ctx, `INSERT INTO jobs(id,title,created,duration,seen,done)
        VALUES(?,?,?,?,?,?) ON CONFLICT(id) DO NOTHING`)
	if err != nil {
		return 0, err
	}
	defer insert.Close()
	cutoff := now.Add(-24 * time.Hour).Unix()
	for _, n := range entries {
		if n.ID == "" || n.Recycled {
			continue
		}
		skip := initial && n.Created < cutoff
		if skip {
			n = core.Recording{ID: n.ID}
		} else if n.Status != "completed" {
			continue
		}
		r, err := insert.ExecContext(ctx, n.ID, n.Title, n.Created, n.DurationMS, now.UnixMilli(), skip)
		if err != nil {
			return 0, err
		}
		if !skip {
			count, err := r.RowsAffected()
			if err != nil {
				return 0, err
			}
			added += int(count)
		}
	}
	if initial {
		if _, err = tx.ExecContext(ctx, "INSERT INTO baseline VALUES(?)", now.Unix()); err != nil {
			return 0, err
		}
	}
	return added, tx.Commit()
}

func (s *Store) Take(ctx context.Context, now time.Time) (*core.Job, error) {
	var j core.Job
	var seen int64
	err := s.db.QueryRowContext(ctx, `UPDATE jobs SET running=1 WHERE id=(
        SELECT id FROM jobs WHERE done=0 AND running=0 AND next<=?
        ORDER BY (transcript!='') DESC, seen DESC, created DESC LIMIT 1)
        RETURNING id,title,created,duration,seen,attempts,model,transcript`, now.UnixMilli()).
		Scan(&j.ID, &j.Title, &j.Created, &j.DurationMS, &seen, &j.Attempts, &j.Model, &j.Text)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	j.Seen = time.UnixMilli(seen)
	return &j, nil
}

func (s *Store) Part(ctx context.Context, id, source string, index int) (string, bool, error) {
	var text string
	err := s.db.QueryRowContext(ctx, "SELECT transcript FROM parts WHERE job=? AND source=? AND part=?", id, source, index).Scan(&text)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	return text, err == nil, err
}

func (s *Store) SavePart(ctx context.Context, id, source string, index int, text string) error {
	_, err := s.db.ExecContext(ctx, "INSERT OR REPLACE INTO parts VALUES(?,?,?,?)", id, source, index, text)
	return err
}

// Stage commits the complete transcript before attempting a vault write.
func (s *Store) Stage(ctx context.Context, j core.Job) error {
	if j.Text == "" {
		return errors.New("cannot stage empty transcript")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, "UPDATE jobs SET model=?,transcript=?,attempts=0 WHERE id=?", j.Model, j.Text, j.ID); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, "DELETE FROM parts WHERE job=?", j.ID); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) Retry(ctx context.Context, id string, when time.Time) error {
	_, err := s.db.ExecContext(ctx, "UPDATE jobs SET running=0,attempts=attempts+1,next=? WHERE id=?", when.UnixMilli(), id)
	return err
}

func (s *Store) Done(ctx context.Context, id string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE jobs SET done=1,running=0,title='',transcript='',model='',created=0,duration=0,seen=0,attempts=0,next=0 WHERE id=?`, id)
	return err
}

// Healthy flags stuck deliveries without making transient failures fatal.
func (s *Store) Healthy(ctx context.Context) bool {
	var ok bool
	return s.db.QueryRowContext(ctx, "SELECT NOT EXISTS(SELECT 1 FROM jobs WHERE done=0 AND attempts>=5)").Scan(&ok) == nil && ok
}
