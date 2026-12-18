package app

import (
	"database/sql"
	"encoding/json"
	"path/filepath"
	"strings"

	"track-tagger/internal/catalog"
)

func (s *Store) copyTarget(completion, source, ordinary string) (string, error) {
	var target string
	err := s.db.QueryRow("SELECT target FROM copy_targets WHERE completion=? AND source=?", completion, source).Scan(&target)
	if err == sql.ErrNoRows {
		known, err := s.known(ordinary)
		if err != nil || known == "" {
			return "", err
		}
		return ordinary, nil
	}
	return target, err
}

func (s *Store) copyFingerprintTargets(recording, root string) ([]string, error) {
	prefix := strings.TrimRight(root, string(filepath.Separator)) + string(filepath.Separator)
	rows, err := s.db.Query(`SELECT DISTINCT f.target FROM jobs j
		JOIN files f ON f.job=j.id
		JOIN outputs o ON o.path=f.target AND o.hash=f.after_hash
		WHERE j.recording=? AND f.status='committed' AND lower(substr(f.target,-4))='.ffp'
		AND substr(f.target,1,length(?))=?
		AND NOT EXISTS (SELECT 1 FROM files newer WHERE newer.target=f.target AND newer.id>f.id AND newer.status='committed')
		ORDER BY f.target`, recording, prefix, prefix)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var targets []string
	for rows.Next() {
		var target string
		if err := rows.Scan(&target); err != nil {
			return nil, err
		}
		targets = append(targets, target)
	}
	return targets, rows.Err()
}

// rewrittenManifest checks whether an owned output contains a derived manifest.
func (s *Store) rewrittenManifest(target string) (bool, error) {
	hash, err := s.known(target)
	if err != nil || hash == "" {
		return false, err
	}
	var rewritten bool
	err = s.db.QueryRow(`SELECT coalesce((SELECT source_hash<>? AND after_hash=? AND file_id IS NOT NULL
		FROM files LEFT JOIN companion_details ON file_id=id
		WHERE target=? AND status IN ('committed','undo') ORDER BY id DESC LIMIT 1),0)`,
		hash, hash, target).Scan(&rewritten)
	return rewritten, err
}

func (s *Store) startRename(b *renameBatch) error {
	data, err := json.Marshal(b)
	if err != nil {
		return err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if !b.Undo {
		summary := "metadata update"
		if renameMovesAudio(b.Item, b.Outputs) {
			summary = "filename and metadata update"
		}
		if b.Item.FFP != nil && b.Item.FFP.Action != "Keep" {
			if b.Item.FFPOnly {
				summary = "FLAC fingerprint update"
			} else {
				summary += " with FLAC fingerprint update"
			}
		}
		if _, err = tx.Exec("INSERT INTO jobs VALUES(?,?,?,?)", b.Job, b.Item.ID, "running", summary); err != nil {
			return err
		}
	}
	if _, err = tx.Exec("INSERT INTO rename_batches VALUES(?,?,?,?,?,?)", b.Key, b.Job, b.Source, b.Destination, b.Mode, data); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) updateRename(b *renameBatch) error {
	data, err := json.Marshal(b)
	if err != nil {
		return err
	}
	_, err = s.db.Exec("UPDATE rename_batches SET plan=? WHERE id=?", data, b.Key)
	return err
}

func (s *Store) pendingRenames(source, destination string, mode Mode, job string) ([]renameBatch, error) {
	q := "SELECT plan FROM rename_batches WHERE source=? AND mode=? AND (mode!='copy' OR destination=?) ORDER BY id"
	args := []any{source, mode, destination}
	if job != "" {
		q = "SELECT plan FROM rename_batches WHERE job=? ORDER BY id"
		args = []any{job}
	}
	rows, err := s.db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var batches []renameBatch
	for rows.Next() {
		var data []byte
		var b renameBatch
		if err = rows.Scan(&data); err != nil {
			return nil, err
		}
		if err = json.Unmarshal(data, &b); err != nil {
			return nil, err
		}
		batches = append(batches, b)
	}
	return batches, rows.Err()
}

// completeRename publishes completion only after the backup files are removed.
func (s *Store) completeRename(b *renameBatch, completion string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.Exec("DELETE FROM rename_batches WHERE id=?", b.Key); err != nil {
		return err
	}
	status := "completed"
	if b.Undo {
		status = "undone"
	} else if b.CompletionEvidence != "" {
		// Record unchanged outputs with the completion, after their final check.
		for _, o := range b.Outputs {
			if o.Stage == "" && !o.Remove {
				if err = upsertOutput(tx, o.Target, o.After); err != nil {
					return err
				}
			}
		}
		if _, err = tx.Exec("INSERT INTO completions VALUES(?,?) ON CONFLICT(id) DO UPDATE SET evidence=excluded.evidence", completion, b.CompletionEvidence); err != nil {
			return err
		}
	} else {
		// A legacy committed batch already published its completion under the
		// original options. Recover that evidence when Write mode restarted
		// with a different saved Copy destination.
		prior := string(b.Mode) + "|" + b.Destination + "|" + b.Item.ID
		if prior != completion {
			if _, err = tx.Exec("INSERT OR IGNORE INTO completions SELECT ?,evidence FROM completions WHERE id=?", completion, prior); err != nil {
				return err
			}
		}
	}
	if _, err = tx.Exec("UPDATE jobs SET status=? WHERE id=?", status, b.Job); err != nil {
		return err
	}
	return tx.Commit()
}

type pendingRename struct {
	key                               string
	job, summary, source, destination string
	mode                              Mode
}

// Recording IDs identify absolute recording folders, even when the user
// opens a different parent folder. An empty ID lists all jobs for History.
func (s *Store) pendingRenameJobs(recording string) ([]pendingRename, error) {
	query := `SELECT rename_batches.id, jobs.id,
		CASE WHEN rename_batches.id = 'undo-' || jobs.id THEN 'Undo changes' ELSE jobs.summary END,
		rename_batches.source, rename_batches.mode, rename_batches.destination
		FROM rename_batches JOIN jobs ON rename_batches.job = jobs.id`
	var args []any
	if recording != "" {
		query += " WHERE jobs.recording = ?"
		args = append(args, recording)
	}
	rows, err := s.db.Query(query+" ORDER BY rename_batches.id", args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var pending []pendingRename
	for rows.Next() {
		var job pendingRename
		if err := rows.Scan(&job.key, &job.job, &job.summary, &job.source, &job.mode, &job.destination); err != nil {
			return nil, err
		}
		pending = append(pending, job)
	}
	return pending, rows.Err()
}

func (s *Store) manifestUndoInputs(job string) (map[string]string, error) {
	var data []byte
	err := s.db.QueryRow("SELECT inputs FROM manifest_undo_inputs WHERE job=?", job).Scan(&data)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var inputs map[string]string
	err = json.Unmarshal(data, &inputs)
	return inputs, err
}

func (s *Store) renameLocation(job string) (string, string, error) {
	var source, path string
	err := s.db.QueryRow("SELECT source,path FROM rename_history WHERE job=?", job).Scan(&source, &path)
	if err == sql.ErrNoRows {
		err = nil
	}
	return source, path, err
}

func (s *Store) copyRenameHistory(job string) (source, destination string, priors map[string]string, err error) {
	var data []byte
	err = s.db.QueryRow("SELECT source,destination,priors FROM rename_copy_history WHERE job=?", job).Scan(&source, &destination, &data)
	if err == sql.ErrNoRows {
		err = nil
	} else if err == nil {
		err = json.Unmarshal(data, &priors)
	}
	return
}

func (s *Store) finishRename(b *renameBatch, fresh catalog.Recording) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, o := range b.Outputs {
		if o.Prior == "" || o.Prior == o.Target {
			continue
		}
		if _, err = tx.Exec("DELETE FROM outputs WHERE path=?", o.Prior); err != nil {
			return err
		}
	}
	for _, o := range b.Outputs {
		if !b.Undo && o.Stage == "" && !o.Remove {
			continue
		}
		if err = upsertOutput(tx, o.Target, o.After); err != nil {
			return err
		}
	}

	if b.Undo {
		if b.Mode == Copy {
			completion := string(b.Mode) + "|" + b.Destination + "|" + b.Item.ID
			for _, o := range b.Outputs {
				if o.Remove {
					_, err = tx.Exec("DELETE FROM copy_targets WHERE completion=? AND source=?", completion, o.Source)
				} else {
					_, err = tx.Exec("UPDATE copy_targets SET target=? WHERE completion=? AND source=?", o.Target, completion, o.Source)
				}
				if err != nil {
					return err
				}
			}
			if _, err = tx.Exec("DELETE FROM completions WHERE id=?", completion); err != nil {
				return err
			}
		}
		if _, err = tx.Exec("UPDATE files SET status='undone' WHERE job=? AND status='committed' AND (? OR length(metadata)>0 OR id IN (SELECT file_id FROM companion_details))", b.Job, b.Mode == Copy); err != nil {
			return err
		}
		if _, err = tx.Exec("INSERT OR IGNORE INTO holds VALUES(?)", b.Item.ID); err != nil {
			return err
		}
	} else {
		if err = s.finishRenameApply(tx, b, fresh); err != nil {
			return err
		}
	}
	b.Phase = "committed"
	data, err := json.Marshal(b)
	if err != nil {
		return err
	}
	if _, err = tx.Exec("UPDATE rename_batches SET plan=? WHERE id=?", data, b.Key); err != nil {
		return err
	}
	return tx.Commit()
}

func saveManifestUndoInputs(store interface {
	Exec(string, ...any) (sql.Result, error)
}, job string, inputs map[string]string) error {
	if len(inputs) == 0 {
		return nil
	}
	data, err := json.Marshal(inputs)
	if err != nil {
		return err
	}
	_, err = store.Exec("INSERT INTO manifest_undo_inputs VALUES(?,?)", job, data)
	return err
}

func (s *Store) finishRenameApply(tx *sql.Tx, b *renameBatch, fresh catalog.Recording) error {
	if err := saveManifestUndoInputs(tx, b.Job, b.ManifestUndoInputs); err != nil {
		return err
	}
	item := b.Item
	completion := string(b.Mode) + "|" + b.Destination + "|" + item.ID
	actualPaths := make(map[string]string)
	for _, t := range fresh.Tracks {
		actualPaths[renamePathKey(t.Path)] = t.Path
	}
	targets := make(map[string]string, len(b.Outputs))
	var cleanup []string
	priors := make(map[string]string)
	namesMoving := renameMovesAudio(item, b.Outputs)
	for _, o := range b.Outputs {
		targets[o.Source] = o.Target
		if o.Remove && !o.ManagedFFP {
			cleanup = append(cleanup, (manifestDecision{Path: o.Source, Stale: o.StaleManifest}).cleanupLine(item.Path, namesMoving))
		}
		if o.Stage != "" || o.Remove {
			priors[o.Target] = o.Prior
			before := o.Before
			if b.CopyMetadataOnly && !(o.Remove && o.Prior == "" && len(o.Metadata) == 0) {
				// Keep each copy at its current name. For newly copied tracks and
				// companions Undo restores the original source content.
				priors[o.Target] = o.Target
				if before == "" && (o.Companion || len(o.Metadata) > 0) {
					before = o.SourceHash
				}
			}
			if o.Companion && !o.Remove && !o.ManagedFFP && before == "" {
				// Undo restores the original source notes into a newly tagged copy.
				before = hashBytes(o.Metadata)
			}
			j := FileJournal{JobID: b.Job, Source: o.Source, Target: o.Target, BeforeHash: before, AfterHash: o.After, Metadata: o.Metadata, Companion: o.Companion, Mode: o.FileMode, SourceHash: o.SourceHash}
			if _, err := journalFile(tx, j, "committed"); err != nil {
				return err
			}
		}
		if b.Mode == Copy {
			if _, err := tx.Exec("INSERT INTO copy_targets VALUES(?,?,?) ON CONFLICT(completion,source) DO UPDATE SET target=excluded.target", completion, o.Source, o.Target); err != nil {
				return err
			}
		}
	}
	if b.Mode == Copy && (b.CopyMetadataOnly || b.restoresCopyState()) {
		data, err := json.Marshal(priors)
		if err != nil {
			return err
		}
		if _, err := tx.Exec("INSERT INTO rename_copy_history VALUES(?,?,?,?)", b.Job, b.Source, b.Destination, data); err != nil {
			return err
		}
	}
	if b.Mode == Write {
		item.Tracks = append([]catalog.Track(nil), item.Tracks...)
		for i, t := range item.Tracks {
			path := actualPaths[renamePathKey(targets[t.Path])]
			item.Tracks[i].Path = path
			item.Tracks[i].RelativePath, _ = filepath.Rel(b.Source, path)
		}
		if _, err := tx.Exec("INSERT INTO rename_history VALUES(?,?,?)", b.Job, b.Source, item.Path); err != nil {
			return err
		}
	}
	item.Fingerprint, item.Evidence = fresh.Fingerprint, fresh.Evidence
	ev := evidence(fresh)
	if item.Reviewed {
		item.FFP, item.FFPOnly = nil, false
		data, err := json.Marshal(item)
		if err != nil {
			return err
		}
		if _, err = tx.Exec("INSERT INTO reviews VALUES(?,?,?) ON CONFLICT(id) DO UPDATE SET evidence=excluded.evidence,plan=excluded.plan", item.ID, ev, data); err != nil {
			return err
		}
	}
	b.CompletionEvidence = ev
	suffix := ""
	if len(cleanup) > 0 {
		suffix = " " + strings.Join(cleanup, " ")
	}
	_, err := tx.Exec("UPDATE jobs SET summary=summary || ? WHERE id=?", suffix, b.Job)
	return err
}
