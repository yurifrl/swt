// Package queue stores the small amount of state required across pod restarts.
// The single Recreate deployment owns this database and can reclaim all work on open.
package queue

import (
	"context"
	"database/sql"
	"errors"
	"net/url"
	"path/filepath"
	"strings"
	"time"

	"github.com/yurifrl/swt/internal/core"
	_ "modernc.org/sqlite"
)

type Store struct{ db *sql.DB }

const firstRunWindow = 24 * time.Hour

const schema = `
PRAGMA busy_timeout=5000;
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
	cutoff := now.Add(-firstRunWindow).Unix()
	for _, n := range entries {
		if n.ID == "" || n.Recycled {
			continue
		}
		skip := initial && n.Created < cutoff
		if skip {
			// Keep the time of the scan. Done clears it after actual delivery,
			// so a restore can never reopen an acknowledged recording.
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

// Restore resumes one already transcribed job from an earlier first scan.
// Use a separate connection to the existing queue. Open is reserved for
// worker startup because it reclaims in-flight jobs after a crash.
func Restore(ctx context.Context, path string, j core.Job) error {
	if j.ID == "" || j.Recycled || j.Status != "completed" || j.DurationMS <= 0 ||
		j.Created <= 0 || j.Created > j.Seen.Unix() || j.Created < j.Seen.Add(-firstRunWindow).Unix() ||
		strings.TrimSpace(j.Text) == "" || strings.TrimSpace(j.Model) == "" || strings.ContainsAny(j.Model, "\r\n") {
		return errors.New("invalid or ineligible staged recording")
	}
	file, err := filepath.Abs(path)
	if err != nil {
		return err
	}
	u := url.URL{Scheme: "file", Path: filepath.ToSlash(file), RawQuery: "mode=rw&_pragma=busy_timeout(5000)"}
	db, err := sql.Open("sqlite", u.String())
	if err != nil {
		return err
	}
	defer db.Close()
	result, err := db.ExecContext(ctx, `UPDATE jobs
        SET done=0,title=?,created=?,duration=?,seen=?,model=?,transcript=?
        WHERE id=? AND done=1 AND running=0 AND created=0 AND seen>?
        AND seen/1000=(SELECT first_scan FROM baseline) AND ? < seen/1000-?`,
		j.Title, j.Created, j.DurationMS, j.Seen.UnixMilli(), j.Model, j.Text,
		j.ID, j.Seen.UnixMilli(), j.Created, int64(firstRunWindow/time.Second))
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return errors.New("recording was not skipped on the first scan or has already been restored")
	}
	return nil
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
