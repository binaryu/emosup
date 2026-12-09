package store

import "database/sql"

const schema = `
CREATE TABLE IF NOT EXISTS config (
  id INTEGER PRIMARY KEY CHECK (id = 1),
  data TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS scans (
  id TEXT PRIMARY KEY,
  bt_hash TEXT DEFAULT '',
  source TEXT NOT NULL DEFAULT '',
  path TEXT NOT NULL DEFAULT '',
  tmdb_id INTEGER NOT NULL DEFAULT 0,
  video_type TEXT NOT NULL DEFAULT '',
  status TEXT NOT NULL DEFAULT '',
  total_count INTEGER NOT NULL DEFAULT 0,
  matched_count INTEGER NOT NULL DEFAULT 0,
  unmatched_count INTEGER NOT NULL DEFAULT 0,
  created_at TEXT NOT NULL,
  updated_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS scan_items (
  id TEXT PRIMARY KEY,
  bt_file_index INTEGER,
  scan_session_id TEXT NOT NULL,
  openlist_path TEXT NOT NULL DEFAULT '',
  file_name TEXT NOT NULL DEFAULT '',
  file_size INTEGER NOT NULL DEFAULT 0,
  raw_url TEXT NOT NULL DEFAULT '',
  is_video INTEGER NOT NULL DEFAULT 1,
  has_media INTEGER, -- NULL / 0 / 1
  parsed_json TEXT NOT NULL DEFAULT '{}',
  match_status TEXT NOT NULL DEFAULT '',
  match_reason TEXT NOT NULL DEFAULT '',
  match_candidates_json TEXT NOT NULL DEFAULT '[]',
  selected_item_type TEXT NOT NULL DEFAULT '',
  selected_item_id INTEGER NOT NULL DEFAULT 0,
  selected_title TEXT NOT NULL DEFAULT '',
  confirmed INTEGER NOT NULL DEFAULT 0,
  created_at TEXT NOT NULL,
  updated_at TEXT NOT NULL,
  FOREIGN KEY (scan_session_id) REFERENCES scans(id) ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS idx_scan_items_scan ON scan_items(scan_session_id);

CREATE TABLE IF NOT EXISTS tasks (
  id TEXT PRIMARY KEY,
  source_bt_hash TEXT DEFAULT '',
  source_bt_file_index INTEGER,
  scan_session_id TEXT NOT NULL DEFAULT '',
  scan_item_id TEXT NOT NULL DEFAULT '',
  status TEXT NOT NULL DEFAULT '',
  paused INTEGER NOT NULL DEFAULT 0,
  retry_count INTEGER NOT NULL DEFAULT 0,
  keep_local_file INTEGER NOT NULL DEFAULT 0,
  source_type TEXT NOT NULL DEFAULT '',
  source_path TEXT NOT NULL DEFAULT '',
  source_raw_url TEXT NOT NULL DEFAULT '',
  source_file_name TEXT NOT NULL DEFAULT '',
  source_file_size INTEGER NOT NULL DEFAULT 0,
  parsed_season INTEGER,
  parsed_episode INTEGER,
  parsed_is_special INTEGER NOT NULL DEFAULT 0,
  target_tmdb_id INTEGER NOT NULL DEFAULT 0,
  target_item_type TEXT NOT NULL DEFAULT '',
  target_item_id INTEGER NOT NULL DEFAULT 0,
  target_title TEXT NOT NULL DEFAULT '',
  dl_etag TEXT NOT NULL DEFAULT '',
  dl_save_dir TEXT NOT NULL DEFAULT '',
  dl_local_path TEXT NOT NULL DEFAULT '',
  dl_status TEXT NOT NULL DEFAULT '',
  dl_total_bytes INTEGER NOT NULL DEFAULT 0,
  dl_completed_bytes INTEGER NOT NULL DEFAULT 0,
  dl_progress REAL NOT NULL DEFAULT 0,
  dl_speed INTEGER NOT NULL DEFAULT 0,
  ul_storage TEXT NOT NULL DEFAULT '',
  ul_file_id TEXT NOT NULL DEFAULT '',
  ul_upload_url TEXT NOT NULL DEFAULT '',
  ul_upload_type TEXT NOT NULL DEFAULT '',
  ul_source_mtime_ns INTEGER NOT NULL DEFAULT 0,
  ul_multipart_size_min INTEGER NOT NULL DEFAULT 0,
  ul_multipart_size_max INTEGER NOT NULL DEFAULT 0,
  ul_multipart_presigns TEXT NOT NULL DEFAULT '[]',
  ul_multipart_parts TEXT NOT NULL DEFAULT '[]',
  ul_media_id TEXT NOT NULL DEFAULT '',
  ul_total_bytes INTEGER NOT NULL DEFAULT 0,
  ul_uploaded_bytes INTEGER NOT NULL DEFAULT 0,
  ul_progress REAL NOT NULL DEFAULT 0,
  ul_speed INTEGER NOT NULL DEFAULT 0,
  ul_status TEXT NOT NULL DEFAULT '',
  ul_save_retry_count INTEGER NOT NULL DEFAULT 0,
  ul_last_save_error TEXT NOT NULL DEFAULT '',
  result_error_message TEXT NOT NULL DEFAULT '',
  result_error_stage TEXT NOT NULL DEFAULT '',
  result_error_code TEXT NOT NULL DEFAULT '',
  result_last_error_at TEXT,
  created_at TEXT NOT NULL,
  updated_at TEXT NOT NULL,
  finished_at TEXT
);
CREATE INDEX IF NOT EXISTS idx_tasks_status ON tasks(status);
CREATE INDEX IF NOT EXISTS idx_tasks_created ON tasks(created_at DESC);

CREATE TABLE IF NOT EXISTS task_logs (
  id TEXT PRIMARY KEY,
  task_id TEXT NOT NULL,
  level TEXT NOT NULL DEFAULT 'info',
  message TEXT NOT NULL DEFAULT '',
  time TEXT NOT NULL,
  FOREIGN KEY (task_id) REFERENCES tasks(id) ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS idx_task_logs_task ON task_logs(task_id, time);
`

func migrate(db *sql.DB) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(schema); err != nil {
		return err
	}
	for _, c := range []struct{ table, name, definition string }{
		{"tasks", "dl_etag", "TEXT NOT NULL DEFAULT ''"},
		{"tasks", "ul_upload_type", "TEXT NOT NULL DEFAULT ''"},
		{"tasks", "ul_source_mtime_ns", "INTEGER NOT NULL DEFAULT 0"},
		{"tasks", "ul_multipart_size_min", "INTEGER NOT NULL DEFAULT 0"},
		{"tasks", "ul_multipart_size_max", "INTEGER NOT NULL DEFAULT 0"},
		{"tasks", "ul_multipart_presigns", "TEXT NOT NULL DEFAULT '[]'"},
		{"tasks", "ul_multipart_parts", "TEXT NOT NULL DEFAULT '[]'"},
		{"tasks", "keep_local_file", "INTEGER NOT NULL DEFAULT 0"},
		{"scans", "bt_hash", "TEXT DEFAULT ''"},
		{"scan_items", "bt_file_index", "INTEGER"},
		{"tasks", "source_bt_hash", "TEXT DEFAULT ''"},
		{"tasks", "source_bt_file_index", "INTEGER"},
	} {
		var exists bool
		if err := tx.QueryRow(columnExistsSQL, c.table, c.name).Scan(&exists); err != nil {
			return err
		}
		if !exists {
			if _, err := tx.Exec("ALTER TABLE " + c.table + " ADD COLUMN " + c.name + " " + c.definition); err != nil {
				return err
			}
		}
	}
	if _, err := tx.Exec(`CREATE INDEX IF NOT EXISTS idx_tasks_bt_source_target
ON tasks(source_bt_hash COLLATE NOCASE, source_bt_file_index, target_item_type, target_item_id)`); err != nil {
		return err
	}
	var legacy bool
	if err := tx.QueryRow(columnExistsSQL, "tasks", "dl_aria2_gid").Scan(&legacy); err != nil {
		return err
	}
	if legacy {
		if _, err := tx.Exec("ALTER TABLE tasks DROP COLUMN dl_aria2_gid"); err != nil {
			return err
		}
	}
	return tx.Commit()
}

const columnExistsSQL = "SELECT EXISTS(SELECT 1 FROM pragma_table_info(?) WHERE name = ?)"
