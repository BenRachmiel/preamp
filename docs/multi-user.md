# Multi-user design

Status: a work in progress. It is merged and deployed, but not in its final state.
Still open: the Dex changes under "More sign-in providers", and the
[true multi-user checklist](https://github.com/BenRachmiel/rig/issues/8).

## Aim

preamp stays small and fast and owns users and their data. rig builds features on its API.

## Users

```
user(id INTEGER, subject UNIQUE, name UNIQUE NOCASE, email, status, role, created_at)
```

- `id` is preamp's own number, never reused. `credential`, `play_history`, `star`, `rating` and `playlist` refer to it
  by foreign key, so removing a user removes their rows, and nothing can be written for one who is gone. The APIs
  give it as a string, and rig keys on it rather than on names.
- `subject` is the sign-in provider's permanent id (OIDC `sub`). It identifies the person.
- `name` is what they are called, and the Subsonic `u=`, so it is set once: from the provider's username, else the
  start of the email address. A rename there does not break anyone's player. If another user holds it, whatever
  the case, the newcomer gets a suffix.
- A user is created the first time they are seen. preamp logs it, with the subject.

## Access

- `status`: `pending`, `active` or `disabled`. Only active users can do anything besides learn their status.
- `role`: `admin` or `listener`, stored and set on the Users page of rig or of preamp's own UIs.
- **Superadmin** is not stored: `PREAMP_SUPERADMINS` lists the subjects. Nothing in the UI can demote, disable or
  remove them. preamp refuses to start with none unless `PREAMP_OPEN=1`, where everyone is one and nobody waits.
- A new user is `pending` until an admin approves them. At most 100 can wait.
- **Disable** refuses their credentials and web requests at once (rig reuses an answer for 10 s) and keeps their
  data. **Remove** deletes it. Signing in again after removal makes a new pending account.

| | Listener | Admin | Superadmin |
|---|---|---|---|
| Play, and keep own stars, ratings, playlists and credentials | yes | yes | yes |
| Change the library, scan, imports, the inbox, Discover (rig; preamp for scans) | | yes | yes |
| Approve, disable and remove listeners; see all credentials; revoke listeners' | | yes | yes |
| Grant and remove admin; manage admins and their credentials | | | yes |

Nobody changes their own account, nobody creates or renews another's credential, and everyone's play history is
for admins. preamp never sees rig's file changes (its music volume is read-only), so rig enforces those, using
`/admin/whoami`. No answer means no access. rig names what a listener may read; anything else is for admins, so a
new route starts closed.

The download inbox is not part of the library: preamp does not index it (`PREAMP_SCAN_EXCLUDE`), and rig shows it
only to admins.

preamp logs who approved, disabled, promoted, removed or revoked whom.

## rig acts for the signed-in user

The internal port serves `/rest/` as well as `/admin/`, trusting `Remote-User` (the subject), `Remote-Name` and
`Remote-Email`. rig holds no API keys. The public port ignores these headers. Whoever reaches the internal port
can act as anyone, so the NetworkPolicy lets only rig in.

## Credential limits

A credential can be private (its plays are not recorded, so they reach neither statistics nor ListenBrainz) or
read-only (no changes to stars, ratings or playlists).

## Plays

A play is one user, song and second. Sending it again succeeds and records nothing, so a client can retry.

## Deleted files keep people's data

A vanished song that someone's plays, stars, ratings or playlists refer to is remembered in `missing_song`. It
is hidden meanwhile, and gets its id back when a file with the same audio appears. Starred or rated albums and
artists are remembered by name in `missing_group` and get theirs back likewise. Not covered: a different rip of the
same track. Stars and ratings on things that do not exist are refused.

## Schema versions

`schema_version` counts the steps in `internal/db/migrate.go` that have run. They run once, in one transaction, and
preamp refuses a database newer than itself.

## For building on in rig

- `GET /admin/history?since=<rowid>`: the caller's plays after a position. Not yet forwarded by rig.
- `getPlaylists` includes other users' public playlists.

## More sign-in providers

Approval works with whatever signs people in; what is missing is a way for strangers to get that far.
oauth2-proxy takes one provider, so the choice belongs in Dex, as more connectors.

Dex serves every app on the cluster, and most trust anyone it signs in. So before adding an open connector,
limit **every other client** to `allowedConnectors: [github]`, and leave rig's unrestricted. GitHub sign-in is
limited to one org today, which rig would need a second, unrestricted connector (or provider) to get past.
The same person signing in through two connectors is two users; there is no account linking.

## Upgrading

1. Once, every username that data was filed under becomes an active user, with that string as subject and name.
   What was filed under an OIDC `sub` therefore already belongs to that person, and gets their name at next
   sign-in.
   Password and token clients set up with that string keep working: the subject is accepted as `u=` too.
2. `PREAMP_MERGE_USERS="rig=<sub>"` moves what the old web player filed under `rig`. The built-in `/manage/` UI
   used to file data under the login name when it signed in with OIDC; add `<login>=<sub>` for anyone who used it.

**Back up the database first.** The schema change is not reversible: an older preamp cannot read it.

Check that the subject in `PREAMP_SUPERADMINS` is right before deploying (it is the value the old database files your
web credentials under). If it is wrong, you sign in as a pending user: take the subject from preamp's log and
fix the setting.

Deploy rig and preamp together. The new rig cannot use an old preamp (nobody would be let in), and an old rig
against the new preamp would create a user called `rig` again. So: release preamp, then merge rig's changes
into the `preamp-update` pull request and merge that once.

## Not doing

Groups, separate libraries per user, quotas.
