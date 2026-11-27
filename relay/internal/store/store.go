package store

import (
	"database/sql"
	"errors"
	"fmt"

	_ "modernc.org/sqlite"
)

type Side string

const (
	Local  Side = "local"
	Remote Side = "remote"
)

type Field string

const (
	FieldTitle       Field = "title"
	FieldStatus      Field = "status"
	FieldPriority    Field = "priority"
	FieldDescription Field = "description"
	FieldDueDate     Field = "due_date"
)

const mappingColumns = `local_task_id, remote_task_id, title, status, priority, description, due_date`

type Mapping struct {
	LocalID     string
	RemoteID    string
	Title       string
	Status      string
	Priority    string
	Description string
	DueDate     string
}

func (m Mapping) ID(side Side) string {
	if side == Local {
		return m.LocalID
	}
	return m.RemoteID
}

func (m *Mapping) SetID(side Side, id string) {
	if side == Local {
		m.LocalID = id
		return
	}
	m.RemoteID = id
}

type Store struct {
	db *sql.DB
}

func Open(path string) (*Store, error) {
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	for _, stmt := range []string{
		`CREATE TABLE IF NOT EXISTS mappings (
			local_task_id TEXT PRIMARY KEY,
			remote_task_id TEXT NOT NULL UNIQUE,
			title TEXT NOT NULL DEFAULT '',
			status TEXT NOT NULL DEFAULT '',
			priority TEXT NOT NULL DEFAULT '',
			description TEXT NOT NULL DEFAULT '',
			due_date TEXT NOT NULL DEFAULT ''
		)`,
		`CREATE TABLE IF NOT EXISTS posted_comments (
			local_task_id TEXT NOT NULL,
			content TEXT NOT NULL
		)`,
	} {
		if _, err := db.Exec(stmt); err != nil {
			return nil, err
		}
	}
	return &Store{db: db}, nil
}

func (s *Store) Close() error {
	return s.db.Close()
}

func (s *Store) Get(side Side, id string) (Mapping, bool, error) {
	var m Mapping
	err := s.db.QueryRow(
		fmt.Sprintf(`SELECT %s FROM mappings WHERE %s = ?`, mappingColumns, idColumn(side)), id,
	).Scan(&m.LocalID, &m.RemoteID, &m.Title, &m.Status, &m.Priority, &m.Description, &m.DueDate)
	if errors.Is(err, sql.ErrNoRows) {
		return Mapping{}, false, nil
	}
	return m, err == nil, err
}

func (s *Store) List() ([]Mapping, error) {
	rows, err := s.db.Query(`SELECT ` + mappingColumns + ` FROM mappings`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Mapping
	for rows.Next() {
		var m Mapping
		if err := rows.Scan(&m.LocalID, &m.RemoteID, &m.Title, &m.Status, &m.Priority, &m.Description, &m.DueDate); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

func (s *Store) Put(m Mapping) error {
	_, err := s.db.Exec(
		`INSERT OR REPLACE INTO mappings (`+mappingColumns+`) VALUES (?, ?, ?, ?, ?, ?, ?)`,
		m.LocalID, m.RemoteID, m.Title, m.Status, m.Priority, m.Description, m.DueDate,
	)
	return err
}

func (s *Store) SetField(localID string, field Field, value string) error {
	_, err := s.db.Exec(fmt.Sprintf(`UPDATE mappings SET %s = ? WHERE local_task_id = ?`, field), value, localID)
	return err
}

func (s *Store) Delete(localID string) error {
	if _, err := s.db.Exec(`DELETE FROM posted_comments WHERE local_task_id = ?`, localID); err != nil {
		return err
	}
	_, err := s.db.Exec(`DELETE FROM mappings WHERE local_task_id = ?`, localID)
	return err
}

func (s *Store) AddComment(localID, content string) error {
	_, err := s.db.Exec(`INSERT INTO posted_comments (local_task_id, content) VALUES (?, ?)`, localID, content)
	return err
}

func (s *Store) ConsumeComment(localID, content string) (bool, error) {
	res, err := s.db.Exec(
		`DELETE FROM posted_comments WHERE rowid = (
			SELECT rowid FROM posted_comments WHERE local_task_id = ? AND content = ? LIMIT 1
		)`, localID, content)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

func idColumn(side Side) string {
	if side == Local {
		return "local_task_id"
	}
	return "remote_task_id"
}
