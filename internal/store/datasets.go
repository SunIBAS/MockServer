package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

const datasetsSchema = `
CREATE TABLE IF NOT EXISTS datasets (
	id              TEXT PRIMARY KEY,
	group_id        TEXT NOT NULL DEFAULT '',
	name            TEXT NOT NULL,
	id_field        TEXT NOT NULL DEFAULT 'id',
	seed_template   TEXT NOT NULL DEFAULT '[]',
	unique_fields   TEXT NOT NULL DEFAULT '[]',
	required_fields TEXT NOT NULL DEFAULT '[]',
	search_fields   TEXT NOT NULL DEFAULT '[]',
	config          TEXT NOT NULL DEFAULT '{}',
	created_at      INTEGER NOT NULL,
	updated_at      INTEGER NOT NULL,
	UNIQUE(group_id, name)
);

CREATE TABLE IF NOT EXISTS dataset_records (
	dataset_id TEXT NOT NULL,
	record_id  TEXT NOT NULL,
	seq        INTEGER NOT NULL,
	data       TEXT NOT NULL,
	PRIMARY KEY (dataset_id, record_id),
	FOREIGN KEY (dataset_id) REFERENCES datasets(id) ON DELETE CASCADE
);

CREATE INDEX IF NOT EXISTS idx_dataset_records_seq ON dataset_records(dataset_id, seq);
`

func initDatasetsSchema(db *sql.DB) error {
	if _, err := db.Exec(datasetsSchema); err != nil {
		return err
	}
	hasConfig, err := tableHasColumn(db, "datasets", "config")
	if err != nil {
		return err
	}
	if !hasConfig {
		if _, err := db.Exec(`ALTER TABLE datasets ADD COLUMN config TEXT NOT NULL DEFAULT '{}'`); err != nil {
			return err
		}
	}
	return nil
}

func tableHasColumn(db *sql.DB, table, column string) (bool, error) {
	rows, err := db.Query(`PRAGMA table_info(` + table + `)`)
	if err != nil {
		return false, err
	}
	defer rows.Close()
	for rows.Next() {
		var cid int
		var name, ctype string
		var notnull, pk int
		var dflt any
		if err := rows.Scan(&cid, &name, &ctype, &notnull, &dflt, &pk); err != nil {
			return false, err
		}
		if strings.EqualFold(name, column) {
			return true, nil
		}
	}
	return false, rows.Err()
}

func datasetConfigJSON(d *Dataset) string {
	cfg := struct {
		FieldRules        map[string]DatasetFieldRule `json:"field_rules,omitempty"`
		UniqueConstraints [][]string                  `json:"unique_constraints,omitempty"`
		PatchFields       []string                    `json:"patch_fields,omitempty"`
		Conventions       *DatasetConventions         `json:"conventions,omitempty"`
		DerivedFields     []DatasetDerivedRule        `json:"derived_fields,omitempty"`
	}{
		FieldRules:        d.FieldRules,
		UniqueConstraints: d.UniqueConstraints,
		PatchFields:       d.PatchFields,
		Conventions:       d.Conventions,
		DerivedFields:     d.DerivedFields,
	}
	b, err := json.Marshal(cfg)
	if err != nil {
		return "{}"
	}
	return string(b)
}

func parseDatasetConfig(raw string, d *Dataset) {
	raw = strings.TrimSpace(raw)
	if raw == "" || raw == "{}" {
		return
	}
	var cfg struct {
		FieldRules        map[string]DatasetFieldRule `json:"field_rules,omitempty"`
		UniqueConstraints [][]string                  `json:"unique_constraints,omitempty"`
		PatchFields       []string                    `json:"patch_fields,omitempty"`
		Conventions       *DatasetConventions         `json:"conventions,omitempty"`
		DerivedFields     []DatasetDerivedRule        `json:"derived_fields,omitempty"`
	}
	if err := json.Unmarshal([]byte(raw), &cfg); err != nil {
		return
	}
	d.FieldRules = cfg.FieldRules
	d.UniqueConstraints = cfg.UniqueConstraints
	d.PatchFields = cfg.PatchFields
	d.Conventions = cfg.Conventions
	d.DerivedFields = cfg.DerivedFields
}

func (s *Store) ListDatasets(groupID string) ([]Dataset, error) {
	q := `
		SELECT d.id, d.group_id, COALESCE(g.slug,''), d.name, d.id_field,
		       d.seed_template, d.unique_fields, d.required_fields, d.search_fields, d.config,
		       d.created_at, d.updated_at,
		       (SELECT COUNT(*) FROM dataset_records r WHERE r.dataset_id = d.id)
		FROM datasets d
		LEFT JOIN groups g ON g.id = d.group_id
	`
	var args []any
	if strings.TrimSpace(groupID) != "" {
		q += ` WHERE d.group_id = ?`
		args = append(args, strings.TrimSpace(groupID))
	}
	q += ` ORDER BY d.created_at ASC, d.name ASC`
	rows, err := s.db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Dataset{}
	for rows.Next() {
		d, err := scanDataset(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *d)
	}
	return out, rows.Err()
}

func (s *Store) GetDataset(id string) (*Dataset, error) {
	row := s.db.QueryRow(`
		SELECT d.id, d.group_id, COALESCE(g.slug,''), d.name, d.id_field,
		       d.seed_template, d.unique_fields, d.required_fields, d.search_fields, d.config,
		       d.created_at, d.updated_at,
		       (SELECT COUNT(*) FROM dataset_records r WHERE r.dataset_id = d.id)
		FROM datasets d
		LEFT JOIN groups g ON g.id = d.group_id
		WHERE d.id = ?
	`, strings.TrimSpace(id))
	d, err := scanDataset(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return d, err
}

func (s *Store) GetDatasetByName(groupID, name string) (*Dataset, error) {
	row := s.db.QueryRow(`
		SELECT d.id, d.group_id, COALESCE(g.slug,''), d.name, d.id_field,
		       d.seed_template, d.unique_fields, d.required_fields, d.search_fields, d.config,
		       d.created_at, d.updated_at,
		       (SELECT COUNT(*) FROM dataset_records r WHERE r.dataset_id = d.id)
		FROM datasets d
		LEFT JOIN groups g ON g.id = d.group_id
		WHERE d.group_id = ? AND d.name = ?
	`, strings.TrimSpace(groupID), strings.TrimSpace(name))
	d, err := scanDataset(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return d, err
}

func (s *Store) CreateDataset(d *Dataset) error {
	now := time.Now().Unix()
	if d.ID == "" {
		d.ID = newID()
	}
	d.Name = strings.TrimSpace(d.Name)
	if d.Name == "" {
		return fmt.Errorf("dataset name required")
	}
	if strings.TrimSpace(d.IDField) == "" {
		d.IDField = "id"
	}
	if d.CreatedAt == 0 {
		d.CreatedAt = now
	}
	d.UpdatedAt = now
	seedText := strings.TrimSpace(string(d.SeedTemplate))
	if seedText == "" {
		seedText = "[]"
	}
	_, err := s.db.Exec(`
		INSERT INTO datasets (id, group_id, name, id_field, seed_template, unique_fields, required_fields, search_fields, config, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, d.ID, d.GroupID, d.Name, d.IDField, seedText,
		stringSliceJSON(d.UniqueFields), stringSliceJSON(d.RequiredFields), stringSliceJSON(d.SearchFields),
		datasetConfigJSON(d), d.CreatedAt, d.UpdatedAt)
	return err
}

func (s *Store) UpdateDataset(d *Dataset) error {
	d.UpdatedAt = time.Now().Unix()
	if strings.TrimSpace(d.IDField) == "" {
		d.IDField = "id"
	}
	seedText := strings.TrimSpace(string(d.SeedTemplate))
	if seedText == "" {
		seedText = "[]"
	}
	res, err := s.db.Exec(`
		UPDATE datasets
		SET group_id = ?, name = ?, id_field = ?, seed_template = ?,
		    unique_fields = ?, required_fields = ?, search_fields = ?, config = ?, updated_at = ?
		WHERE id = ?
	`, d.GroupID, strings.TrimSpace(d.Name), d.IDField, seedText,
		stringSliceJSON(d.UniqueFields), stringSliceJSON(d.RequiredFields), stringSliceJSON(d.SearchFields),
		datasetConfigJSON(d), d.UpdatedAt, d.ID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *Store) DeleteDataset(id string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`DELETE FROM dataset_records WHERE dataset_id = ?`, id); err != nil {
		return err
	}
	res, err := tx.Exec(`DELETE FROM datasets WHERE id = ?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return tx.Commit()
}

func (s *Store) ListDatasetRecords(datasetID string) ([]DatasetRecord, error) {
	rows, err := s.db.Query(`
		SELECT dataset_id, record_id, seq, data
		FROM dataset_records
		WHERE dataset_id = ?
		ORDER BY seq ASC
	`, datasetID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []DatasetRecord{}
	for rows.Next() {
		var r DatasetRecord
		var raw string
		if err := rows.Scan(&r.DatasetID, &r.RecordID, &r.Seq, &raw); err != nil {
			return nil, err
		}
		r.Data = json.RawMessage(raw)
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *Store) GetDatasetRecord(datasetID, recordID string) (*DatasetRecord, error) {
	var r DatasetRecord
	var raw string
	err := s.db.QueryRow(`
		SELECT dataset_id, record_id, seq, data
		FROM dataset_records
		WHERE dataset_id = ? AND record_id = ?
	`, datasetID, recordID).Scan(&r.DatasetID, &r.RecordID, &r.Seq, &raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	r.Data = json.RawMessage(raw)
	return &r, nil
}

func (s *Store) PutDatasetRecord(datasetID, recordID string, data json.RawMessage) error {
	return s.putDatasetRecord(datasetID, recordID, data, false)
}

// PutDatasetRecordFront 新建记录时放到列表最前面（seq 小于当前最小值）。
func (s *Store) PutDatasetRecordFront(datasetID, recordID string, data json.RawMessage) error {
	return s.putDatasetRecord(datasetID, recordID, data, true)
}

func (s *Store) putDatasetRecord(datasetID, recordID string, data json.RawMessage, front bool) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	var existingSeq int64
	err = tx.QueryRow(`SELECT seq FROM dataset_records WHERE dataset_id = ? AND record_id = ?`, datasetID, recordID).Scan(&existingSeq)
	if errors.Is(err, sql.ErrNoRows) {
		if front {
			var minSeq int64
			_ = tx.QueryRow(`SELECT COALESCE(MIN(seq), 0) FROM dataset_records WHERE dataset_id = ?`, datasetID).Scan(&minSeq)
			existingSeq = minSeq - 1
		} else {
			var maxSeq int64
			_ = tx.QueryRow(`SELECT COALESCE(MAX(seq), 0) FROM dataset_records WHERE dataset_id = ?`, datasetID).Scan(&maxSeq)
			existingSeq = maxSeq + 1
		}
	} else if err != nil {
		return err
	}

	if _, err := tx.Exec(`
		INSERT INTO dataset_records (dataset_id, record_id, seq, data)
		VALUES (?, ?, ?, ?)
		ON CONFLICT(dataset_id, record_id) DO UPDATE SET data = excluded.data
	`, datasetID, recordID, existingSeq, string(data)); err != nil {
		return err
	}
	_, _ = tx.Exec(`UPDATE datasets SET updated_at = ? WHERE id = ?`, time.Now().Unix(), datasetID)
	return tx.Commit()
}

func (s *Store) DeleteDatasetRecord(datasetID, recordID string) error {
	res, err := s.db.Exec(`DELETE FROM dataset_records WHERE dataset_id = ? AND record_id = ?`, datasetID, recordID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	_, _ = s.db.Exec(`UPDATE datasets SET updated_at = ? WHERE id = ?`, time.Now().Unix(), datasetID)
	return nil
}

func (s *Store) ReplaceDatasetRecords(datasetID string, records []DatasetRecord) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`DELETE FROM dataset_records WHERE dataset_id = ?`, datasetID); err != nil {
		return err
	}
	stmt, err := tx.Prepare(`INSERT INTO dataset_records (dataset_id, record_id, seq, data) VALUES (?, ?, ?, ?)`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	for i, rec := range records {
		seq := rec.Seq
		if seq <= 0 {
			seq = int64(i + 1)
		}
		if _, err := stmt.Exec(datasetID, rec.RecordID, seq, string(rec.Data)); err != nil {
			return err
		}
	}
	_, _ = tx.Exec(`UPDATE datasets SET updated_at = ? WHERE id = ?`, time.Now().Unix(), datasetID)
	return tx.Commit()
}

func scanDataset(row interface{ Scan(...any) error }) (*Dataset, error) {
	var d Dataset
	var seedStr, uniqStr, reqStr, searchStr, configStr string
	if err := row.Scan(
		&d.ID, &d.GroupID, &d.GroupSlug, &d.Name, &d.IDField,
		&seedStr, &uniqStr, &reqStr, &searchStr, &configStr,
		&d.CreatedAt, &d.UpdatedAt, &d.RecordCount,
	); err != nil {
		return nil, err
	}
	if strings.TrimSpace(seedStr) != "" {
		d.SeedTemplate = json.RawMessage(seedStr)
	}
	_ = json.Unmarshal([]byte(uniqStr), &d.UniqueFields)
	_ = json.Unmarshal([]byte(reqStr), &d.RequiredFields)
	_ = json.Unmarshal([]byte(searchStr), &d.SearchFields)
	parseDatasetConfig(configStr, &d)
	return &d, nil
}

func stringSliceJSON(ss []string) string {
	if len(ss) == 0 {
		return "[]"
	}
	b, err := json.Marshal(ss)
	if err != nil {
		return "[]"
	}
	return string(b)
}
