CREATE TABLE IF NOT EXISTS categories (
  id           INTEGER PRIMARY KEY,
  type         TEXT NOT NULL CHECK(type IN ('vod','series')),
  name         TEXT NOT NULL,
  parent_id    INTEGER,
  fetched_at   INTEGER
);

CREATE TABLE IF NOT EXISTS vods (
  stream_id            INTEGER PRIMARY KEY,
  category_id          INTEGER NOT NULL,
  name                 TEXT NOT NULL,
  year                 INTEGER,
  plot                 TEXT,
  stream_icon_url      TEXT,
  container_extension  TEXT,
  added                INTEGER,
  rating               REAL,
  fetched_at           INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS series (
  series_id           INTEGER PRIMARY KEY,
  category_id         INTEGER NOT NULL,
  name                TEXT NOT NULL,
  year                INTEGER,
  plot                 TEXT,
  cover_url            TEXT,
  backdrop_url         TEXT,
  fetched_at           INTEGER NOT NULL,
  details_fetched_at   INTEGER
);

CREATE TABLE IF NOT EXISTS seasons (
  series_id      INTEGER NOT NULL,
  season_number  INTEGER NOT NULL,
  name           TEXT,
  overview       TEXT,
  cover_url      TEXT,
  PRIMARY KEY(series_id, season_number)
);

CREATE TABLE IF NOT EXISTS episodes (
  episode_id           INTEGER PRIMARY KEY,
  series_id            INTEGER NOT NULL,
  season_number        INTEGER NOT NULL,
  episode_num          INTEGER NOT NULL,
  title                TEXT,
  plot                 TEXT,
  container_extension  TEXT,
  duration_secs        INTEGER
);

CREATE TABLE IF NOT EXISTS jobs (
  id              INTEGER PRIMARY KEY AUTOINCREMENT,
  source          TEXT NOT NULL DEFAULT 'iptv' CHECK(source IN ('iptv','mediathek','disc')),
  kind            TEXT NOT NULL CHECK(kind IN ('vod','episode')),
  source_id       INTEGER NOT NULL,
  content_type    TEXT NOT NULL DEFAULT 'unknown' CHECK(content_type IN ('movie','series_episode','unknown')),
  series_id       INTEGER,
  season_number   INTEGER,
  episode_number  INTEGER,
  status          TEXT NOT NULL CHECK(status IN
                    ('pending','active','completed','failed','cancelled')),
  dest_path       TEXT,
  progress_bytes  INTEGER NOT NULL DEFAULT 0,
  total_bytes     INTEGER,
  attempts        INTEGER NOT NULL DEFAULT 0,
  last_error      TEXT,
  created_at      INTEGER NOT NULL,
  started_at      INTEGER,
  completed_at    INTEGER,
  queue_position  INTEGER NOT NULL DEFAULT 0,
  phase           TEXT NOT NULL DEFAULT 'queued',
  phase_started_at INTEGER,
  overwrite_allowed INTEGER NOT NULL DEFAULT 0
);

CREATE TABLE IF NOT EXISTS mediathek_items (
  id              INTEGER PRIMARY KEY AUTOINCREMENT,
  external_key    TEXT NOT NULL UNIQUE,
  content_type    TEXT NOT NULL DEFAULT 'unknown'
                  CHECK(content_type IN ('movie','series_episode','unknown')),
  channel         TEXT NOT NULL DEFAULT '',
  topic           TEXT NOT NULL DEFAULT '',
  title           TEXT NOT NULL,
  description     TEXT NOT NULL DEFAULT '',
  series_title    TEXT NOT NULL DEFAULT '',
  season_number   INTEGER,
  episode_number  INTEGER,
  timestamp       INTEGER,
  duration        INTEGER,
  size            INTEGER,
  url_video_hd    TEXT NOT NULL DEFAULT '',
  url_video       TEXT NOT NULL DEFAULT '',
  url_video_low   TEXT NOT NULL DEFAULT '',
  url_website     TEXT NOT NULL DEFAULT '',
  url_subtitle    TEXT NOT NULL DEFAULT '',
  raw_metadata    TEXT NOT NULL DEFAULT '',
  first_seen_at   INTEGER NOT NULL,
  last_seen_at    INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS mediathek_subscriptions (
  id               INTEGER PRIMARY KEY AUTOINCREMENT,
  search_json      TEXT NOT NULL UNIQUE,
  title            TEXT NOT NULL,
  active           INTEGER NOT NULL DEFAULT 1 CHECK(active IN (0,1)),
  created_at       INTEGER NOT NULL,
  last_synced_at   INTEGER
);

CREATE TABLE IF NOT EXISTS pause_rules (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  scope TEXT NOT NULL CHECK(scope IN ('downloads','iptv','both')),
  mode TEXT NOT NULL CHECK(mode IN ('indefinite','duration','at','schedule')),
  starts_at INTEGER,
  ends_at INTEGER,
  days_mask INTEGER NOT NULL DEFAULT 0,
  start_time TEXT,
  end_time TEXT,
  created_at INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS disc_preferences (
  id   INTEGER PRIMARY KEY CHECK(id = 1),
  mode TEXT NOT NULL CHECK(mode IN ('batch','quick','selective'))
);

INSERT OR IGNORE INTO disc_preferences(id, mode) VALUES (1, 'batch');

CREATE TABLE IF NOT EXISTS disc_title_previews (
  disc_key       TEXT PRIMARY KEY,
  drive_id       TEXT NOT NULL,
  volume_name    TEXT NOT NULL DEFAULT '',
  media_type     TEXT NOT NULL DEFAULT 'unknown'
                 CHECK(media_type IN ('dvd','bluray','unknown')),
  titles_json    TEXT NOT NULL,
  recognition_json TEXT NOT NULL DEFAULT '',
  selected_json  TEXT NOT NULL DEFAULT '[]',
  metadata_only  INTEGER NOT NULL DEFAULT 0 CHECK(metadata_only IN (0,1)),
  status         TEXT NOT NULL CHECK(status IN ('awaiting_selection','selected','reading')),
  last_error     TEXT NOT NULL DEFAULT '',
  created_at     INTEGER NOT NULL,
  updated_at     INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS disc_read_jobs (
  disc_key       TEXT PRIMARY KEY,
  drive_id       TEXT NOT NULL,
  volume_name    TEXT NOT NULL DEFAULT '',
  media_type     TEXT NOT NULL DEFAULT 'unknown'
                 CHECK(media_type IN ('dvd','bluray','unknown')),
  status         TEXT NOT NULL CHECK(status IN ('reading','staged','failed')),
  phase          TEXT NOT NULL DEFAULT 'inspect',
  progress_bytes INTEGER NOT NULL DEFAULT 0,
  total_bytes    INTEGER NOT NULL DEFAULT 0,
  last_error     TEXT NOT NULL DEFAULT '',
  created_at     INTEGER NOT NULL,
  updated_at     INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS disc_reread_requests (
  id                  INTEGER PRIMARY KEY AUTOINCREMENT,
  disc_key            TEXT NOT NULL UNIQUE,
  drive_id            TEXT NOT NULL,
  request_type        TEXT NOT NULL DEFAULT 'read' CHECK(request_type IN ('read','metadata')),
  expected_media_id   TEXT NOT NULL DEFAULT '',
  volume_name         TEXT NOT NULL DEFAULT '',
  status              TEXT NOT NULL CHECK(status IN ('pending','active','completed','failed')),
  last_error          TEXT NOT NULL DEFAULT '',
  created_at          INTEGER NOT NULL,
  updated_at          INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS disc_jobs (
  id              INTEGER PRIMARY KEY AUTOINCREMENT,
  disc_key        TEXT NOT NULL,
  media_type      TEXT NOT NULL CHECK(media_type IN ('dvd','bluray','unknown')),
  mode            TEXT NOT NULL CHECK(mode IN ('batch','quick')),
  item_type       TEXT NOT NULL CHECK(item_type IN ('movie','episode','extra','unknown')),
  title           TEXT NOT NULL DEFAULT '',
  parent_title    TEXT NOT NULL DEFAULT '',
  extra_scope     TEXT NOT NULL DEFAULT '',
  extra_category  TEXT NOT NULL DEFAULT '',
  year            INTEGER,
  series_title    TEXT NOT NULL DEFAULT '',
  season_number   INTEGER,
  episode_number  INTEGER,
  recognition_json TEXT NOT NULL DEFAULT '',
  excluded        INTEGER NOT NULL DEFAULT 0 CHECK(excluded IN (0,1)),
  manifest_path   TEXT NOT NULL DEFAULT '',
  source_path     TEXT NOT NULL,
  dest_path       TEXT NOT NULL DEFAULT '',
  status          TEXT NOT NULL CHECK(status IN ('pending','active','failed','cancelled','completed')),
  phase           TEXT NOT NULL CHECK(phase IN ('staged','metadata','remux','transfer','completed','failed')),
  progress_bytes  INTEGER NOT NULL DEFAULT 0,
  total_bytes     INTEGER NOT NULL DEFAULT 0,
  last_error      TEXT NOT NULL DEFAULT '',
  created_at      INTEGER NOT NULL,
  updated_at      INTEGER NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_disc_jobs_status ON disc_jobs(status, created_at, id);

CREATE TABLE IF NOT EXISTS app_preferences (
  key   TEXT PRIMARY KEY,
  value TEXT NOT NULL
);

-- Series the user has queued in full. The catalog refresh fetches fresh
-- get_series_info for each row, diffs against the cached episodes, and
-- auto-enqueues anything new.
CREATE TABLE IF NOT EXISTS series_subscriptions (
  series_id        INTEGER PRIMARY KEY,
  created_at       INTEGER NOT NULL,
  last_checked_at  INTEGER
);

CREATE INDEX IF NOT EXISTS idx_jobs_status      ON jobs(status);
CREATE INDEX IF NOT EXISTS idx_mediathek_type_channel ON mediathek_items(content_type,channel);
CREATE INDEX IF NOT EXISTS idx_categories_type  ON categories(type);
CREATE INDEX IF NOT EXISTS idx_vods_category    ON vods(category_id);
CREATE INDEX IF NOT EXISTS idx_series_category  ON series(category_id);
CREATE INDEX IF NOT EXISTS idx_episodes_series  ON episodes(series_id, season_number);

CREATE UNIQUE INDEX IF NOT EXISTS idx_jobs_active_unique
  ON jobs(kind, source_id) WHERE status IN ('pending','active');
