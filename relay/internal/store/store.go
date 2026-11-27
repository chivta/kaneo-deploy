package store

import (
	"database/sql"
	"errors"

	_ "modernc.org/sqlite"
)

type Store struct {
	db *sql.DB
}

func Open(path string) (*Store, error) {
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	_, err = db.Exec(`CREATE TABLE IF NOT EXISTS mirrors (
		source_task_id TEXT PRIMARY KEY,
		mirror_task_id TEXT NOT NULL
	)`)
	if err != nil {
		return nil, err
	}
	return &Store{db: db}, nil
}

func (s *Store) Close() error {
	return s.db.Close()
}

func (s *Store) Get(sourceID string) (string, bool, error) {
	var mirrorID string
	err := s.db.QueryRow(`SELECT mirror_task_id FROM mirrors WHERE source_task_id = ?`, sourceID).Scan(&mirrorID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	return mirrorID, err == nil, err
}

func (s *Store) Put(sourceID, mirrorID string) error {
	_, err := s.db.Exec(`INSERT OR REPLACE INTO mirrors (source_task_id, mirror_task_id) VALUES (?, ?)`, sourceID, mirrorID)
	return err
}

func (s *Store) Delete(sourceID string) error {
	_, err := s.db.Exec(`DELETE FROM mirrors WHERE source_task_id = ?`, sourceID)
	return err
}
