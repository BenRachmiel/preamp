package db

// userData are the tables whose rows belong to a user.
var userData = []string{"credential", "play_history", "playlist", "star", "rating"}

// searchTables hold no content of their own: rowids refer to song, artist and album.
const searchTables = `
CREATE VIRTUAL TABLE IF NOT EXISTS song_fts USING fts5(
	title, artist_name, album_name,
	content='', tokenize='unicode61 remove_diacritics 2'
);
CREATE VIRTUAL TABLE IF NOT EXISTS artist_fts USING fts5(
	name,
	content='', tokenize='unicode61 remove_diacritics 2'
);
CREATE VIRTUAL TABLE IF NOT EXISTS album_fts USING fts5(
	name, artist_name,
	content='', tokenize='unicode61 remove_diacritics 2'
);
`

const schema = `
CREATE TABLE IF NOT EXISTS artist (
	id        TEXT PRIMARY KEY,
	name      TEXT NOT NULL UNIQUE,
	cover_art TEXT  -- path to a picture, else to an album cover
);
CREATE INDEX IF NOT EXISTS idx_artist_name ON artist(name);

CREATE TABLE IF NOT EXISTS album (
	id         TEXT PRIMARY KEY,
	artist_id  TEXT NOT NULL REFERENCES artist(id),
	name       TEXT NOT NULL,
	year       INTEGER,
	genre      TEXT,
	cover_art  TEXT,  -- path to an image, or to a track with one embedded
	song_count INTEGER NOT NULL DEFAULT 0,
	duration   INTEGER NOT NULL DEFAULT 0,  -- total seconds
	created_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%S', 'now'))
);
CREATE INDEX IF NOT EXISTS idx_album_artist ON album(artist_id);
CREATE UNIQUE INDEX IF NOT EXISTS idx_album_artist_name ON album(artist_id, name);
CREATE INDEX IF NOT EXISTS idx_album_created ON album(created_at);

CREATE TABLE IF NOT EXISTS song (
	id           TEXT PRIMARY KEY,
	album_id     TEXT NOT NULL REFERENCES album(id),
	artist_id    TEXT NOT NULL REFERENCES artist(id),
	title        TEXT NOT NULL,
	track        INTEGER,
	disc         INTEGER,
	year         INTEGER,
	genre        TEXT,
	duration     INTEGER NOT NULL DEFAULT 0,  -- seconds
	size         INTEGER NOT NULL DEFAULT 0,  -- bytes
	suffix       TEXT NOT NULL,               -- mp3, flac, etc.
	bitrate      INTEGER NOT NULL DEFAULT 0,  -- kbps
	content_type TEXT NOT NULL,               -- audio/mpeg, etc.
	path         TEXT NOT NULL UNIQUE,        -- absolute fs path
	file_mtime   INTEGER NOT NULL DEFAULT 0, -- stat ModTime().UnixNano()
	rg_track_gain REAL, -- ReplayGain dB; NULL when untagged
	rg_track_peak REAL,
	rg_album_gain REAL,
	rg_album_peak REAL,
	created_at   TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%S', 'now')),
	fingerprint  TEXT NOT NULL DEFAULT '', -- of the audio, tags excluded; see scanner
	lyrics       TEXT  -- synced, plain, instrumental or none; NULL: format not read for them
);
CREATE INDEX IF NOT EXISTS idx_song_album ON song(album_id);
CREATE INDEX IF NOT EXISTS idx_song_title ON song(title);
CREATE INDEX IF NOT EXISTS idx_song_genre ON song(genre);

` + searchTables + `
CREATE TABLE IF NOT EXISTS user (
	id         INTEGER PRIMARY KEY AUTOINCREMENT, -- never reused
	subject    TEXT NOT NULL UNIQUE, -- the sign-in provider's permanent id
	name       TEXT NOT NULL UNIQUE COLLATE NOCASE,
	email      TEXT NOT NULL DEFAULT '',
	status     TEXT NOT NULL CHECK(status IN ('pending', 'active', 'disabled')),
	role       TEXT NOT NULL CHECK(role IN ('admin', 'listener')),
	created_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%S', 'now'))
);

-- Songs whose files are gone but that someone's plays, stars or playlists refer
-- to. A file with the same audio gets the id back.
CREATE TABLE IF NOT EXISTS missing_song (
	id            TEXT PRIMARY KEY,
	fingerprint   TEXT NOT NULL,
	path          TEXT NOT NULL,
	title         TEXT NOT NULL,
	artist        TEXT NOT NULL,
	album         TEXT NOT NULL,
	missing_since TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%S', 'now'))
);

-- Albums and artists with no songs left that someone starred or rated. They get
-- their id back when music by that name returns.
CREATE TABLE IF NOT EXISTS missing_group (
	id        TEXT PRIMARY KEY,
	artist_id TEXT NOT NULL, -- the album's artist; empty for an artist
	name      TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS credential (
	id                 TEXT PRIMARY KEY,
	user_id            INTEGER NOT NULL REFERENCES user(id) ON DELETE CASCADE,
	hashed_api_key     BLOB NOT NULL,
	encrypted_password BLOB,
	client_name        TEXT NOT NULL DEFAULT '',
	legacy_auth        INTEGER NOT NULL DEFAULT 0,
	expires_at         TEXT,
	created_at         TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%S', 'now')),
	api_key_digest     BLOB,  -- sha256 of a generated secret; NULL: verify with hashed_api_key
	no_history         INTEGER NOT NULL DEFAULT 0, -- its plays are not recorded
	read_only          INTEGER NOT NULL DEFAULT 0  -- cannot change stars, ratings or playlists
);
CREATE INDEX IF NOT EXISTS idx_credential_user ON credential(user_id);
CREATE INDEX IF NOT EXISTS idx_credential_key_digest ON credential(api_key_digest);

CREATE TABLE IF NOT EXISTS star (
	id        TEXT PRIMARY KEY,
	user_id   INTEGER NOT NULL REFERENCES user(id) ON DELETE CASCADE,
	item_id   TEXT NOT NULL,
	item_type TEXT NOT NULL,  -- artist, album, song
	created_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%S', 'now')),
	UNIQUE(user_id, item_id, item_type)
);
CREATE INDEX IF NOT EXISTS idx_star_user_type ON star(user_id, item_type);

-- seq is the rowid; AUTOINCREMENT keeps a deleted play's number from being reused,
-- which the ListenBrainz cursor and the collector's since= depend on.
CREATE TABLE IF NOT EXISTS play_history (
	seq       INTEGER PRIMARY KEY AUTOINCREMENT,
	id        TEXT NOT NULL UNIQUE,
	song_id   TEXT NOT NULL,  -- may be in missing_song, so no foreign key
	user_id   INTEGER NOT NULL REFERENCES user(id) ON DELETE CASCADE,
	played_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%S', 'now'))
);
CREATE INDEX IF NOT EXISTS idx_play_history_played ON play_history(played_at);
-- A play sent twice counts once.
CREATE UNIQUE INDEX IF NOT EXISTS idx_play_history_once ON play_history(user_id, song_id, played_at);
CREATE INDEX IF NOT EXISTS idx_play_history_user_played ON play_history(user_id, played_at);

-- Single-row cursor: the last play_history rowid forwarded to ListenBrainz.
CREATE TABLE IF NOT EXISTS listenbrainz_cursor (
	id         INTEGER PRIMARY KEY CHECK (id = 1),
	last_rowid INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS playlist (
	id         TEXT PRIMARY KEY,
	user_id    INTEGER NOT NULL REFERENCES user(id) ON DELETE CASCADE,
	name       TEXT NOT NULL,
	comment    TEXT NOT NULL DEFAULT '',
	public     INTEGER NOT NULL DEFAULT 0,
	created_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%S', 'now')),
	updated_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%S', 'now'))
);
CREATE INDEX IF NOT EXISTS idx_playlist_user ON playlist(user_id);

CREATE TABLE IF NOT EXISTS playlist_song (
	playlist_id TEXT NOT NULL REFERENCES playlist(id) ON DELETE CASCADE,
	song_id     TEXT NOT NULL,  -- may be in missing_song, so no foreign key
	position    INTEGER NOT NULL,
	PRIMARY KEY (playlist_id, position)
);

CREATE TABLE IF NOT EXISTS rating (
	user_id INTEGER NOT NULL REFERENCES user(id) ON DELETE CASCADE,
	item_id TEXT NOT NULL,
	rating  INTEGER NOT NULL CHECK(rating BETWEEN 1 AND 5),
	PRIMARY KEY(user_id, item_id)
);
`
