<div align="center">

<img src="docs/images/icon.svg" width="88" alt="">

# preamp

**A minimal Subsonic server for your own music, with real single sign-on.**

**Work in progress.** It is deployed and in use, but not in its final state.

[![CI](https://github.com/BenRachmiel/preamp/actions/workflows/ci.yaml/badge.svg)](https://github.com/BenRachmiel/preamp/actions/workflows/ci.yaml)
[![License: GPL v3](https://img.shields.io/badge/license-GPLv3-blue.svg)](LICENSE)

16 MB binary &nbsp;·&nbsp; 7 MB image &nbsp;·&nbsp; 34 MB of RAM &nbsp;·&nbsp; serving in under a second

</div>

One static binary in a scratch container. It indexes a music folder, streams it to any Subsonic client, and does nothing else. For a web interface with playback, tag editing, imports and statistics, pair it with [Rig](https://github.com/BenRachmiel/rig).

## Why

Navidrome is great, but:

- No OIDC/OAuth2 support -- Subsonic's MD5 token auth makes native SSO impossible without a bridge
- The built-in web UI and auth system go unused when you only care about the API
- A purpose-built server can be leaner and tailored to the exact feature set needed

preamp solves this with a credential minting model: authenticate via OIDC, mint short-lived Subsonic credentials, hand them to your client. Real SSO without breaking any Subsonic client.

![Minting, renewing and revoking a login for each client](docs/images/credentials.webp)

```mermaid
flowchart LR
    you([You]) -- "sign in" --> oidc[OIDC provider<br/>Keycloak, Dex, Authelia]
    oidc --> manage[Management UI]
    manage -- "mints a login with an expiry" --> client([Subsonic client])
    client --> api[Subsonic API]
    api --> db[(SQLite)]
    api -- "read-only" --> music[(Music folder)]
```

## Quick Start

```bash
# Run locally with test data
just dev

# Or manually
PREAMP_MUSIC_DIR=/path/to/music \
PREAMP_DATA_DIR=/tmp/preamp \
PREAMP_NO_AUTH=1 \
go run ./cmd/preamp/
```

Subsonic API on `:4533`, admin API on `:4534`. Point your client at `http://localhost:4533`.

Outside `PREAMP_NO_AUTH`, preamp starts only if you say who is in charge: `PREAMP_SUPERADMINS` to name them, or
`PREAMP_OPEN=1` to trust everyone who can sign in. See [Users](#users).

### Docker

```bash
echo "admin:yourpassword" > admin-secret
MUSIC_DIR=/path/to/music docker compose up --build
```

Sign in at `http://localhost:4533/manage/` to mint a login for your player. Change the example
`PREAMP_ENCRYPTION_KEY` in `docker-compose.yml` before you keep anything in it.

Or use the published image:

```bash
docker pull ghcr.io/benrachmiel/preamp/images/preamp-core:latest
```

### Helm

```bash
helm install preamp chart/preamp/ -f my-values.yaml
```

The smallest values file that brings up the web UI behind your OIDC provider:

```yaml
config:
  superadmins: ["your-oidc-sub"]   # or: open: true
ui:
  oauthProxy:
    issuerURL: https://auth.example.com
    clientID: preamp
    extraArgs: ["--email-domain=*"]  # oauth2-proxy needs to be told whom to let in
secrets:
  encryptionKey: ""      # openssl rand -hex 32
  oidcClientSecret: ""
  oauthCookieSecret: ""  # openssl rand -hex 16
ingress:
  enabled: true
  host: preamp.example.com
persistence:
  music:
    existingClaim: my-music
```

Register `https://preamp.example.com/oauth2/callback` with the provider. To find your subject, start with any value,
sign in, and copy it from the `new user` line in the log.

Chart includes deployment, service, ingress, HTTPRoute (Gateway API), secrets, PVCs, and optional oauth2-proxy sidecar.

## Metrics

| Metric | Value |
|--------|-------|
| Binary size | 16 MB |
| Image size (compressed) | 7 MB |
| RAM after indexing 1,500 tracks | 34 MB |
| First scan of 1,500 tracks | 0.8 s |
| Startup to serving | < 1 s |
| Direct dependencies | 6 (all pure Go) |

Measured on a desktop with the music on a local disk. Later scans only read files that changed.

## Client Compatibility

Tested with (pickiest first):

| Client | Platform | Status | Notes |
|--------|----------|--------|-------|
| Symfonium | Android | Working | Fast sync via search3, Content-Length on streams |
| Feishin | Electron | Working | Heavy getAlbumList2 usage, Open Subsonic probing |
| Supersonic | Desktop | Working | Conservative, core Subsonic only |

## Subsonic API

34 endpoints, plus v1 aliases of three of them, over GET and POST and with or without `.view`. Responses come as XML or JSON.

| Category | Endpoints |
|----------|-----------|
| System | ping, getLicense, getOpenSubsonicExtensions, getUser, getMusicFolders |
| Browsing | getArtists, getArtist, getAlbum, getSong, getGenres |
| Search | search3 -- FTS5 full-text, unicode61 tokenizer, diacritics removal, empty-query bulk fetch with offset pagination |
| Media | stream (Range/206, zero-copy sendfile; optional `startTime` and `duration` in seconds cut a clip without transcoding), download, getCoverArt (lazy resize + disk cache; albums and artists) |
| Lists | getAlbumList2 (9 sort types), getRandomSongs, getStarred2, getSongsByGenre |
| Annotation | star, unstar, scrobble (batch), setRating |
| Playlists | full CRUD |
| Lyrics | getLyricsBySongId (OpenSubsonic `songLyrics`), synced or plain, from ID3v2 tags |
| Info | getArtistInfo/2, getAlbumInfo/2, getSimilarSongs/2, getTopSongs |
| Scanning | startScan, getScanStatus |

### Admin API

A separate port (`:4534`) serves [Rig](https://github.com/BenRachmiel/rig): users, credentials, scans, listening statistics, play history, and the gaps in the library (missing art, years, genres and synced lyrics). It also serves `/rest/` for whoever the trusted headers name, so a front end needs no credential of its own. It is internal only; see [Auth](#auth).

### Users

The library is shared. Credentials, stars, ratings, playlists, plays and listening statistics belong to a user, who is
created the first time they sign in.

| Role | Can |
|------|-----|
| Listener | Play, and keep their own stars, ratings, playlists and credentials |
| Admin | Also scan, approve, disable and remove listeners, see and revoke listeners' credentials, and see anyone's plays and listening statistics |
| Superadmin | Also grant and remove the admin role. Listed in `PREAMP_SUPERADMINS`, so nobody can demote them in the app |

A new account waits as *pending* until an admin approves it. With `PREAMP_OPEN=1` and no superadmins, nobody waits and
everyone is one.

A user is identified by their sign-in **subject**: the OIDC `sub`, or the login name with
`PREAMP_ADMIN_SECRET_FILE`. To find yours, sign in once and look for `new user` in the log, then put it in
`PREAMP_SUPERADMINS` and restart.

Clients that sign in with a token or password use the user's name as the username; API keys need none. A credential
can also record no plays, or change no stars, ratings or playlists.

Upgrading from a single-user release changes the database for good, so back it up first and read
[Upgrading](docs/multi-user.md#upgrading). The rest of the design is in [docs/multi-user.md](docs/multi-user.md).

## Auth

Three Subsonic auth methods, checked in order:

1. **API Key** (Open Subsonic) -- `apiKey=<key>`, stored hashed (bcrypt, plus a SHA-256 lookup digest of the generated secret)
2. **Token** -- `t=md5(password+salt)&s=salt`, AES-GCM encrypted password
3. **Legacy** -- `p=<password>`, plaintext or hex-encoded

Credentials are minted via the management UI with configurable TTL (default 7 days), per-client labels, and instant revocation. Failed attempts are limited to 10 per 5 minutes per peer address (forwarding headers are ignored). The limit applies to guessable secrets only: a request presenting a generated secret is always accepted, so clients behind a shared reverse proxy cannot lock each other out.

The admin port trusts the `Remote-User` header as the user's subject, with `Remote-Name` and `Remote-Email` (percent-encoded). Whoever reaches it can act as anyone. The Helm chart's NetworkPolicy limits it to the pods in `networkPolicy.adminClients`; on Cilium clusters that already allow all in-cluster traffic, also set `networkPolicy.ciliumDeny=true`.

## Management UI

Two options for credential lifecycle management:

| Mode | Stack | Auth |
|------|-------|------|
| Built-in | Go templates + HTMX at `/manage/` | OIDC or file-secret |
| SPA (`ui/`) | Preact container + oauth2-proxy sidecar (Helm) | OIDC via oauth2-proxy |

Both mint, renew and revoke your own credentials, including ones that record no plays or are read-only. Admins also get
a list of users there, to approve, disable and remove accounts; superadmins can grant and remove the admin role.
Seeing or revoking other people's credentials takes the admin API or [Rig](https://github.com/BenRachmiel/rig).

## Configuration

| Variable | Default | Description |
|----------|---------|-------------|
| `PREAMP_MUSIC_DIR` | *required* | Path to music library |
| `PREAMP_DATA_DIR` | `./data` | Database and cover art cache |
| `PREAMP_LISTEN` | `:4533` | Subsonic API listen address |
| `PREAMP_ADMIN_LISTEN` | `:4534` | Admin API listen address |
| `PREAMP_DEBUG_LISTEN` | -- | Serve pprof here, e.g. `127.0.0.1:6060`. It has no auth |
| `PREAMP_SCAN_EXCLUDE` | -- | Folders under the music dir, comma-separated, not to index, such as a download inbox (chart: `config.scanExclude`) |
| `PREAMP_ENCRYPTION_KEY` | *required* | 32/64-char hex key for credential encryption |
| `PREAMP_NO_AUTH` | -- | Disable auth (dev only) |
| `PREAMP_DEV_USERNAME` | -- | Seed a dev credential on startup |
| `PREAMP_DEV_PASSWORD` | -- | Password for dev credential |
| `PREAMP_CREDENTIAL_TTL` | `168h` | Credential lifetime |
| `PREAMP_COLLECTOR_TOKEN` | -- | Bearer token for `/admin/playhistory` on the admin port |
| `PREAMP_ADMIN_SECRET_FILE` | -- | File-secret auth (`username:password`) |
| `PREAMP_OIDC_ISSUER` | -- | OIDC provider URL |
| `PREAMP_OIDC_CLIENT_ID` | -- | OIDC client ID |
| `PREAMP_OIDC_CLIENT_SECRET` | -- | OIDC client secret |
| `PREAMP_OIDC_REDIRECT_URI` | -- | OIDC callback URL |
| `PREAMP_LISTENBRAINZ_TOKEN` | -- | ListenBrainz user token; enables scrobble forwarding |
| `PREAMP_LISTENBRAINZ_USER` | -- | Forward the plays of this sign-in subject; required with superadmins (open mode: everyone) |
| `PREAMP_LISTENBRAINZ_URL` | `https://api.listenbrainz.org` | ListenBrainz API base URL |
| `PREAMP_SUPERADMINS` | -- | Sign-in subjects, comma-separated, of those who decide who is an admin (chart: `config.superadmins`) |
| `PREAMP_OPEN` | -- | `1` to run without superadmins (chart: `config.open`) |
| `PREAMP_MERGE_USERS` | -- | `from=to` by subject: move one user's data to another at startup (chart: `config.mergeUsers`) |

### ListenBrainz scrobbling

Plays recorded by the Subsonic `scrobble` endpoint (`submission=true`, the default) are forwarded to
ListenBrainz in batches every 30 s: those of `PREAMP_LISTENBRAINZ_USER`, or everyone's in open mode. Now-playing pings (`submission=false`) are not plays and are ignored.
A cursor in SQLite advances only after ListenBrainz accepts a batch, so restarts and outages lose nothing.
Enabling it never replays existing history: forwarding starts after the newest play already recorded.
A 401 (bad token) or 5xx is retried with backoff; a listen ListenBrainz rejects with 400 is logged and skipped.

## Development

```bash
just              # list all recipes
just dev          # run with test data, no auth
just test         # run all tests
just test-pkg api # test a single package
just test-race    # tests with race detector
just bench        # scanner benchmarks
just push-check   # vet + test + build + helm lint
just up / down    # docker compose
just clean        # remove /tmp/preamp
```

Tests sit next to the code they cover, and most run against a real SQLite database and real files. CI runs them on every push.

## Tech Stack

| Concern | Choice |
|---------|--------|
| Language | Go (single static binary, `CGO_ENABLED=0`) |
| Database | SQLite with WAL mode, FTS5 for search |
| SQLite driver | `zombiezen.com/go/sqlite` (pure Go) |
| Tag reading | Own ID3v2 reader for MP3, `github.com/dhowden/tag` for the rest |
| OIDC | `github.com/coreos/go-oidc/v3` + `golang.org/x/oauth2` |
| Image resize | `github.com/disintegration/imaging` |
| HTTP routing | `net/http` stdlib (Go 1.22+) |
| Encryption | `crypto/aes` stdlib (AES-GCM) |

No ORM. No web framework. No config library. Streaming uses `http.ServeContent` for native Range request and sendfile(2) support.

## Not in Scope

- **Transcoding** -- clients get original files. If needed, ffmpeg as a sidecar, not in the binary.
- **Video, podcasts, chat, radio, jukebox** -- not a media center.
- **Separate libraries, groups or quotas** -- everyone shares one library.

## License

GPLv3 -- see [LICENSE](LICENSE).
