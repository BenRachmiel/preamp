# Multi-user design

Status: designed, not built. The local `multiuser` branches (preamp, rig, talos-cluster) hold an earlier
version that keys users by login name; nothing from them is pushed.

## Aim

preamp stays small and fast and owns users and their data. rig builds features on its API.

## Decided

### Users are records in preamp

```
user(id, subject UNIQUE, name UNIQUE, disabled_at, created_at)
```

- `id` is preamp's own. `credential`, `play_history`, `star`, `rating` and `playlist` refer to it.
- `subject` is the sign-in provider's permanent id for the person (OIDC `sub`). It identifies them.
- `name` is the login shown in the UI and used as the Subsonic `u=`. It follows a rename at the provider.
- A user is created the first time they are seen; the sign-in proxy decides who gets that far.

### rig acts for the signed-in user

The internal port serves `/rest/` as well, trusting the same headers as `/admin/`: the subject and the name.
rig then needs no API key per person, and `rig-reverb` credentials go away. The public port is unchanged and
ignores these headers.

Whoever reaches the internal port can act as anyone, so only rig should. Drop `gain-downloader` from the
chart's `networkPolicy.adminClients`.

### Roles: preamp decides, each side enforces what it performs

| Action | Enforced by |
|--------|-------------|
| Rescan (`/admin/scan`, Subsonic `startScan`), managing users | preamp |
| Editing, moving, deleting and uploading files; imports and the inbox; Discover changes | rig |
| Own stars, ratings, plays, playlists and credentials | anyone, on their own data only |

preamp never sees rig's file changes: its music volume is read-only. rig asks preamp who the caller is
(`/admin/whoami`: name, admin, disabled) and treats no answer as "not an admin".

## Proposed, to confirm before building

### Admins come from config

`PREAMP_ADMINS` lists subjects (a name could be taken over after a rename). The role is worked out per
request, not stored. Unset means everyone is an admin, as today. `getUser` reports the real role, and only
for the caller unless they are an admin. Roles from provider groups can replace the list later.

### Disabling and removing

Leaving the GitHub org stops web sign-in but not existing Subsonic credentials. So admins can:

- **disable** a user: credentials and web requests are refused (rig refuses all of its API to them), data stays;
- **remove** a user: their credentials and data are deleted.

### A name already taken

If a new subject arrives with a name another user holds, the holder keeps it and the newcomer gets a suffixed
name. They never inherit data.

### Deleting a file keeps people's data

Today a vanished file takes everyone's plays, stars and playlist entries with it. Instead:

- remember the song (`id, fingerprint, path, title, artist, album`) and keep the rows that refer to it;
- hide it everywhere while it is gone; give it the old id when the same audio returns.

To handle when building:

- `play_history` and `playlist_song` lose their foreign key to `song`.
- Playlist edits are by position, so hidden entries must not shift the positions a client sends.
- Album and artist stars are not restored by this: a returning album gets a new id.
- A different rip has different audio. Matching by tags is left for later.

### Credential limits

A credential can be marked to record no plays (so nothing reaches stats or ListenBrainz), or to be unable to
change stars, ratings and playlists.

### API for rig

- One new primitive: the caller's plays since a position (`seq`), for features built in rig.
- Totals stay in preamp's SQL; add an index on `play_history(user_id, played_at)`.
- List other users' public playlists.

## Moving the existing data

1. Each distinct username becomes a user, with that string as both `subject` and `name`. Data filed under the
   owner's opaque id then already has the right subject, and the name is corrected at first sign-in.
2. Plays, stars and ratings the web player filed under `rig` are merged into the owner by a one-time setting.
3. The built-in `/manage/` UI must identify people by `sub`, not `preferred_username`.

Back up the database first. Release rig's changes in the same merge as the preamp version bump: an old rig
against the new preamp would create a user called `rig` again.

## Not doing

Groups, separate libraries per user, quotas.
