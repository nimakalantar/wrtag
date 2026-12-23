# wrtag-native ports of beets plugins and library linting

Status: design plan
Related: [sentriz/wrtag#209 — library linting](https://github.com/sentriz/wrtag/issues/209)

This plan ports a selected set of beets plugins to wrtag without importing
beets' database/query model. wrtag's filesystem is the library: tags and paths
are the source of truth. Diagnostic checks live in a shared check subsystem and
can run either over an existing library (`wrtag lint`) or during import
(`import-check`).

The previous standalone addon PR
[sentriz/wrtag#279 — feat(addon): add flacdetective addon](https://github.com/sentriz/wrtag/pull/279)
was closed. FLAC Detective is reworked as a shared check (lint + import time)
rather than an addon-only feature.

## Scope

### Included

| beets plugin | wrtag shape |
| --- | --- |
| `fromfilename` | Pre-match tag enricher |
| `chroma` | AcoustID candidate provider, post-tag addon, commands |
| `subsonicupdate` | Client + batch import hook + command |
| `mbcollection` | MusicBrainz digest-auth client + batch import hook + command |
| `mbsubmit` | Track-list formatter + command + wrtagweb needs-input output |
| `duplicates` | Shared check: `wrtag lint -check duplicate`, import-time check |
| `badfiles` | Shared check: `wrtag lint -check badfiles`, import-time check |
| FLAC Detective (community beets plugin) | Shared check: `wrtag lint -check transcode`, import-time check |

Also covered by the lint subsystem (from #209): missing/unrecognised tags,
unknown/orphan files, and path-format mismatches.

### Dropped

- `autobpm`
- `keyfinder`
- `lastgenre`

`musicdesc` already covers BPM/key extraction via Essentia in wrtag.

---

## Shared architecture

### 1. Check subsystem and `wrtag lint`

New `lint` / shared check package plus a `wrtag lint` subcommand. A thin
`wrtaglint` wrapper over the same package can be added later if a standalone
tool is preferred.

```console
wrtag lint [options] [path...]
```

- Walks the library root from `path-format` (or supplied paths).
- Emits findings: `{check, severity, path, message, data}`.
- Deterministic ordering, human or `-json`/`-jsonl` output.
- Default read-only; exits non-zero on error findings (configurable).
- Selectable checks, e.g. `-check duplicate,badfiles,transcode,tags,orphan,path`.
- `-fix` is opt-in and dry-runnable; only safe/deterministic fixes are allowed.
- `wrtag sync` remains the tag/path fixer. Lint may expose helpers or an
  explicit lint-fixer that delegates to `wrtag.ProcessDir`; lint is not coupled
  to sync by default, though a future `sync -lint`/`sync --lint` option can
  reuse the same check package.

Shared check interface:

```go
type Check interface {
    Name() string
    Check(ctx context.Context, subject Subject) ([]Finding, error)
}
```

All three checks below share their implementation and options between lint and
import mode.

### 2. Import-time checks

Import-time checking uses one stackable hook rather than three one-off addons:

```text
# config keys (stackable)
import-check badfiles warn
import-check duplicates warn
import-check transcode deep sample-duration 30
```

- CLI: `-import-check <name> [options...]`
- Env: `WRTAG_IMPORT_CHECK`
- Config file key: `import-check`

Import checks run inside `ProcessDir` **before destructive file operations**,
so `warn` / `skip-release` / `abort` policies leave source files untouched.
Results may be cached and applied after tagging where a check writes tags (for
example FLAC Detective verdict tags on the destination files).

Policies:

- `warn` — default: log findings and continue.
- `skip-release` — skip the whole release; do not partially import.
- `abort` — fail the operation/command.

No import check deletes, merges, or repairs files. Import checks never auto-fix.

### 3. Addon extension points

Existing `addon.Addon` remains post-tag. Add optional interfaces for checks that
need earlier phases:

- `MatchEnricher` — mutate in-memory tags before MB query/diff (`fromfilename`).
- `CandidateProvider` — supply candidate MusicBrainz releases (`chroma`).
- `Flush(ctx)` batch lifecycle — one network call per batch, not per release
  (`subsonicupdate`, `mbcollection`).
- Release/file context carrying source → destination path mapping so `chroma`
  does not fingerprint the same file twice.

### 4. Shared library walker and service flags

- Extract reusable library walkers from `sync` for lint and commands.
- Global service flags/config, following existing flagconf style:
  - `-acoustid-api-key`
  - `-mb-user`, `-mb-pass`, `-mb-collection`
  - `-subsonic-url`, `-subsonic-user`, `-subsonic-pass`, `-subsonic-auth`
- Error policy: explicit commands fail non-zero; a background hook/addon that
  fails after files are already written logs a warning/error but does not roll
  back a successful import.

---

## Matching / tagging pipeline

### `fromfilename`

Port beets' filename-based metadata guessing as a `MatchEnricher`.

- Trigger when at least one track has an empty title.
- Parse every audio basename in the release directory using the ordered beets
  pattern list:
  - `track - artist - title [- tag]`
  - `artist - title [- tag]`
  - `track title`
  - `title by artist`
  - `track ...`
  - `title`
- Require every file to match the same pattern; handle uniform artist vs
  swapped artist/title and abort if both vary; ignore inconsistent `tag`.
- Fill missing `TITLE`, `ARTIST`, `TRACKNUMBER` **in memory only**, before
  sorting/query/diff. Never write source tags.
- Enriched tags feed `ReleaseQuery` and `DiffRelease`. If matching succeeds,
  normal `WriteRelease` overwrites them; if matching fails, sources are
  unchanged.
- Config: `addon fromfilename` (no options initially).

### `chroma`

AcoustID/Chromaprint support: pre-match candidate provider, post-tag addon,
and explicit commands.

Packages/wrappers:

- `chromaprint` wrapper around `fpcalc`, checked at startup.
- AcoustID HTTP client reusing `clientutil` retry/logging/User-Agent.
- Candidate accounting follows beets:
  1. Fingerprint each source file with `fpcalc`.
  2. Look up AcoustID (`meta=recordings+releases`), threshold score `0.5`.
  3. Collect recording and release IDs; keep releases present in more than 60%
     of tracks; fetch up to 5 MB candidates.
  4. Merge with tag-based MB search candidates, score all with `DiffRelease`
     plus a recording-ID match weight (beets uses weight 10), pick best.

- Post-tag: write `ACOUSTID_FINGERPRINT` and `ACOUSTID_ID` (both already in
  `defaultKeepConfig`). Cache import fingerprints in memory to avoid repeating.
- Config: `addon chroma`, global `-acoustid-api-key` required for lookup/submit.

Commands:

- `wrtag fingerprint [-force] [path...]` — write fingerprints for existing files.
- `wrtag submit [path...]` — chunk 64 submissions using the user API key; send
  `MUSICBRAINZ_TRACKID` or textual metadata.
- `wrtag chromasearch --search FINGERPRINT [-count 5] [--full] [--write] [path...]`
  — compare against stored or computed fingerprints while walking the library.
  No persistent index; documented as O(library); `--write` stores computed
  fingerprints in tags.

---

## State-sync commands and helpers

### `subsonicupdate`

- New `subsonic` client with `token` (default) or `password` auth.
  - Token auth: random salt, send `s=<salt>` + `t=md5(password+salt)`.
  - Password supports `enc:<hex>`.
  - Calls `/rest/startScan.view` with `u`, `v=1.16.1`, `c=wrtag`, `f=json`.
- Flags: `-subsonic-url` (default `http://localhost:4040`), `-subsonic-user`,
  `-subsonic-pass`, `-subsonic-auth`.
- Import hook `subsonicupdate` marks the batch dirty; `Flush` sends one
  `startScan` per batch (one scan per `sync`, one per `wrtagweb` job, one per
  single move/copy), not one per release.
- Manual `wrtag subsonicupdate` always triggers a scan.
- Failures warn; existing plain `notification-uri` remains available for
  non-token setups.

### `mbcollection`

- Extend `musicbrainz` with an authenticated user client using digest auth.
- Flags: `-mb-user`, `-mb-pass`, `-mb-collection` (optional MBID; default is
  the first release collection found on the account, validated UUID).
- Import hook `mbcollection`: reads `MUSICBRAINZ_ALBUMID` from imported files,
  queues IDs, and flushes in chunks of 200
  (`PUT /collection/<id>/releases/<id1>;<id2>...`).
- Command `wrtag mbupdate [-remove] [-dry-run] [path...]`:
  - Scans leaf dirs for release IDs; filesystem snapshot replaces the beets DB.
  - Compares with collection releases (paged 100), adds missing releases.
  - `-remove` removes collection releases no longer present locally.
- Addon-mode failures warn; explicit command exits non-zero.

### `mbsubmit`

- New `mbsubmit` formatter over a source release directory, sorted by
  disc/track/path. Default format matches beets:
  `01. Title - Artist (3:37)`.
- Local track Go template fields: track, disc, title, artist, length, path;
  helpers include `pad0` and duration formatting.
- Command: `wrtag mbsubmit [--format FMT] [--picard] <dir>`.
  - `--picard` launches `-mbsubmit-picard-path` (default `picard`) with the
    files.
- Low-confidence imports:
  - CLI logs a hint to run `wrtag mbsubmit <dir>` (wrtag's CLI is
    non-interactive).
  - `wrtagweb` needs-input page can display the formatted track list
    server-side; Picard launch is less useful remotely.
- No automatic submission; MusicBrainz has no album submission API.

---

## Shared checks (lint + import time)

### `duplicates`

Adapt beets' duplicates plugin to filesystem scanning.

Default keys:

- Tracks: `MUSICBRAINZ_ALBUMID` + `MUSICBRAINZ_TRACKID`
- Albums (`--album`): `MUSICBRAINZ_ALBUMID`

Options:

- `--duplicate-key <normtag>` (repeatable)
- `--strict` (skip empty keys)
- `--count`
- `--checksum PROG` — shell-like split; replace `{file}` or append path; entire
  stdout is checksum; in-memory only, no DB cache
- `--json`

Lint mode:

- Walk release directories and group matching tracks/albums.
- Findings include all paths in a group.
- Report-only by default. Optional `-fix` may move non-keeper copies to a
  quarantine directory using a deterministic keeper (path-format match + tag
  completeness). No implicit delete/merge.

Import mode:

- After MB match, before moving/copying into the library, compare the matched
  release/tracks against an in-process snapshot of the path-format root.
- Snapshot scanned once per command/batch and shared across concurrent imports;
  not persisted to a DB.
- Policies: `warn` (default), `skip-release`, `abort`. Never delete or merge
  existing library files at import time.

### `badfiles`

Per-extension external checkers:

- Default `.mp3`: `mp3val <path>` (treat `WARNING:` lines as warnings, matching
  beets).
- Default `.flac`: `flac --test --warnings-as-errors --silent <path>`.
- Custom: `-lint-check <ext> "<command>"` — shlex-split with path appended as
  last argument (beets `badfiles.commands` equivalent).
- Missing checker for an extension logs an informational finding / skips.
- Non-zero exit or warning output becomes a `corrupt` finding with captured
  output.
- Per-file timeout and worker pool; extension filtering.

Lint mode:

- Scan files, report corrupt files and checker output; optional quarantine fixer.
- Does not auto-repair; actual re-encoding/repair is out of scope and unsafe.

Import mode:

- Check source files after `ReadReleaseDir`, before match/placement (or after
  match before move), allowing safe policies without mutating sources.
- Policies: `warn` (default), `skip-release`, `abort`.
- No partial-release skipping; import or abort/skip the whole release.

### `transcode` (FLAC Detective)

Shared `flacdetective` package wraps `flac-detective --format json`, selects
analysable formats (`flac`, `wav`, `ape`, ALAC MP4), parses verdict/score/reason,
and classifies `SUSPICIOUS` / `FAKE_CERTAIN`.

Options (shared):

- `deep`
- `no-write`
- `sample-duration` (5–120 sec, default 30)

Lint mode:

- `wrtag lint -check transcode` (opt-in; not in default lint set because it
  requires the external binary and is expensive).
- Emits findings for `SUSPICIOUS` and `FAKE_CERTAIN`; clean files silent unless
  verbose.
- Reuses existing `FLACDETECTIVE_VERDICT` / `FLACDETECTIVE_SCORE` tags unless
  `-force`/`--force`; read-only by default.
- Optional explicit actions only: `--write-tags` to persist verdicts, or `-fix`
  quarantine; no auto-repair.

Import mode:

- Analyse incoming lossless files; default policy `warn`, optional
  `skip-release`/`abort` before placement.
- Writes `FLACDETECTIVE_VERDICT` and `FLACDETECTIVE_SCORE` on successful import
  unless `no-write`.
- Verdict tags survive later retags only when preserved with
  `tag-config keep flacdetective_verdict` / `keep flacdetective_score` (or a
  future decision to add them to the default keep list).

> Implementation note: one `flacdetective` package is used by both modes; no
> addon-only implementation remains.

### Additional lint-only checks (#209)

- Missing tags: required core tags such as `MUSICBRAINZ_ALBUMID`,
  `MUSICBRAINZ_TRACKID`, title, artist, track number.
- Unrecognised tags: normalized keys not in `normtag.KnownTags()` and not
  allowed by `tag-config keep` / lint ignore configuration.
- Orphan/unknown files: non-audio, non-cover files not matching `keep-file`
  patterns (things `trimDestDir` would remove on sync).
- Path-format mismatch: recompute expected paths via stored release MBID +
  `pathformat.Execute`, caching per release; `--offline` skips MB-dependent
  checks.
- Fixes for tags/paths delegate to `wrtag sync`/`ProcessDir`, not custom rewrite
  logic.

---

## Incremental delivery: PR stacks

Delivery is split into three PR stacks. Each stack is a linear chain of small,
reviewable PRs. Stack 1 lands the shared foundation first; Stacks 2 and 3 can
then be developed/reviewed in parallel. Any stack working on `ProcessDir`,
`cmd/wrtag/main.go`, or `cmd/internal/wrtagflag` should branch from the merged
foundation tip and rebase as earlier PRs land.

### Stack 1 — library checks and lint foundation (merge first)

Base: `main`. Branch names are illustrative (`lint-*`).

| PR | Title | Changes | Depends on | Tests / done when |
| --- | --- | --- | --- | --- |
| 1.1 | `feat(lint): add shared check framework and wrtag lint command` | New shared check package: `Check` interface, `Subject`/`Finding`, registry, runner, library walker, deterministic ordering, human/`-json`/`-jsonl` output, `-check` selection, exit status, read-only default. Add `wrtag lint` dispatch and flags. No concrete checks or fixers. | — | Framework unit tests with a fake check; fixture walker test; `wrtag lint` smoke test |
| 1.2 | `feat(lint): add tag, orphan, and path-format checks` | #209 lint-only checks: missing/unrecognised tags (normtag known + `tag-config keep` + ignore config), orphan/unknown files vs `keep-file`/covers, path-format mismatch via stored MBID + `pathformat.Execute` with per-release cache and `--offline`. Read-only. | 1.1 | Fixture library covering all findings; offline/network-error behavior; no mutation |
| 1.3 | `feat(checks): add import-time check hook` | `-import-check`/`WRTAG_IMPORT_CHECK`/`import-check` stackable config; run selected checks in `ProcessDir` before destructive file ops; policies `warn`, `skip-release`, `abort`; pre-apply snapshot/result cache and post-tag apply hook for tag-writing checks. No concrete checks. | 1.1 | Fake check proves `abort`/`skip-release` leave source untouched; policy parsing tests; batch result caching tests |
| 1.4 | `feat(checks): add badfiles check` | Shared `badfiles` checker: defaults `mp3val`/`flac --test --warnings-as-errors --silent`, custom `-lint-check`, timeout/workers, output capture. Wire lint check and import mode. No quarantine yet. | 1.3 | Stub checker fixtures for pass/warn/error/missing; mp3val warning parsing; import abort/skip leaves source untouched |
| 1.5 | `feat(checks): add duplicates check` | Shared duplicate grouping: track/album keys, `--duplicate-key`, `--strict`, `--count`, `--checksum`, JSON data; in-process library snapshot. Wire lint check and import mode (matched release vs snapshot). No destructive actions. | 1.3 | Duplicate fixtures for default/custom keys, strict, checksum; snapshot shared across batch; import `warn`/`skip-release`/`abort` do not modify existing library |
| 1.6 | `feat(checks): add FLAC Detective transcode check` | Shared `flacdetective` package (format filter, `flac-detective --format json`, verdict/score/reason). Lint `-check transcode` (cached verdict tags unless `--force`, optional `--write-tags`); import mode with verdict tags on success, `deep`/`no-write`/`sample-duration`. Replace/remove the closed #279 addon-only implementation; keep one package. | 1.3 | Fake `flac-detective` JSON fixtures for clean/suspicious/fake-certain/unsupported formats; `no-write` test; import tags applied after success; no addon implementation remains |
| 1.7 | `feat(lint): add opt-in fixers and quarantine` | Generic `-fix`/dry-run machinery and safe fixers: duplicate keeper selection + quarantine, badfiles/transcode quarantine, tag/path fixes delegated to `ProcessDir`/sync logic. Default remains report-only. | 1.4–1.6 | Dry-run produces no filesystem changes; quarantine moves only chosen files; keeper determinism tests |

**Stack 1 merge checkpoints**

1. Land 1.1–1.3 first: lint framework + #209 checks + import-check hook. This
   is the shared foundation other stacks branch from.
2. Land 1.4–1.6: three independent check implementations. Each adds its own
   package plus small lint/import registrations, so review/merge can be
   sequential with straightforward rebases.
3. Land 1.7 only after all checks are merged.

### Stack 2 — matching enrichers and mbsubmit

Base: `main` after Stack 1 PR 1.3 has merged (prefer Stack 1 fully merged if
convenient). Can proceed in parallel with Stack 3; rebase `wrtag.go` and
`cmd/wrtag/main.go` changes as foundation/checks land.

| PR | Title | Changes | Depends on | Tests / done when |
| --- | --- | --- | --- | --- |
| 2.1 | `feat(addon): pre-match extension points and fromfilename` | Optional addon `MatchEnricher` interface; run before sorting/query/diff in `ProcessDir`; source→dest release context; `fromfilename` parser using ordered beets patterns and uniform-artist/swapped-field rules, in-memory only. | Stack 1 PR 1.3 | Table tests for every pattern, mixed-pattern abort, swapped artist/title, trailing tag, track numbers, multi-disc; source tags never written |
| 2.2 | `feat(chroma): AcoustID fingerprinting and autotag candidates` | `chromaprint` (`fpcalc`) wrapper, AcoustID client, `CandidateProvider` / candidate scoring merge with recording-ID weight, post-tag addon writes `ACOUSTID_FINGERPRINT`/`ACOUSTID_ID`, import fingerprint cache, `-acoustid-api-key`. | 2.1 | Fake `fpcalc` + `httptest` AcoustID/MB fixtures; threshold/60% release consensus; cache avoids double fingerprinting |
| 2.3 | `feat(chroma): add fingerprint, submit, and chromasearch commands` | `wrtag fingerprint`, `wrtag submit` (chunked), `wrtag chromasearch` (library walk, stored/computed fingerprints, `--write`, `--full`). | 2.2 | Command tests with stub binaries/server; submit chunking/auth params; chromasearch top-N/exact-match behavior |
| 2.4 | `feat(mbsubmit): MusicBrainz track parser output` | Local track formatter (default `01. Title - Artist (3:37)`), `wrtag mbsubmit [--format] [--picard] <dir>`, low-confidence CLI hint, wrtagweb needs-input track list; `-mbsubmit-picard-path`. | 2.1 (independent of 2.2/2.3; may be split into its own one-PR stack) | Formatter/sort tests including multi-disc; command output parseable; Picard launch test with stub; web rendering test |

### Stack 3 — service sync

Base: `main` after Stack 1 PR 1.3 has merged (or latest main). Independent of
Stack 2; both edit addon/config/CLI surfaces, so rebase as needed.

| PR | Title | Changes | Depends on | Tests / done when |
| --- | --- | --- | --- | --- |
| 3.1 | `feat(addon): batch Flush lifecycle and subsonicupdate` | Optional addon `Flush(ctx)` interface and batch completion call sites (move/copy/reflink, sync, wrtagweb); `subsonic` client with token/password (`enc:`) auth; import addon marks dirty + one `startScan` per batch; `wrtag subsonicupdate` command; `-subsonic-*` flags. | Stack 1 PR 1.3 | `httptest` Subsonic token/password requests; one scan per batch across sync/multiple releases; manual command always scans |
| 3.2 | `feat(mbcollection): MusicBrainz collection sync` | `musicbrainz` user client with digest auth; collection discovery/validation; addon queues `MUSICBRAINZ_ALBUMID` and flushes chunks of 200; `wrtag mbupdate [-remove] [-dry-run] [path...]` comparing filesystem snapshot to collection. | 3.1 | `httptest` MB digest-auth/collection API; chunking; `-remove` diff; `-dry-run`; explicit command errors non-zero |

**Stack 3 progress**

- Branch: `stack3/service-sync`
- Completed:
  - 3.1 — split into atomic commits `6aab072` `feat(addon): add batch Flush lifecycle`, `29d210c` `feat(subsonic): add subsonic client`, `3e11424` `feat(addon): add subsonicupdate addon`, `e5fb643` `feat(wrtag): add subsonicupdate command and subsonic flags`, `ed78345` `docs: document subsonicupdate addon, command, and flags`.
  - 3.2 — `6530988` `feat(musicbrainz): add MusicBrainz collection user client`, `3209204` `feat(addon): add mbcollection addon`, `6d6da84` `feat(wrtag): add mbupdate command and MusicBrainz collection flags`, `4b3220f` `docs: document mbcollection addon, mbupdate command, and flags`.
- Remaining: none.

### Cross-stack integration

- **Merge order:** Stack 1 PRs 1.1–1.3 first → Stacks 2 and 3 in parallel → Stack 1 checks 1.4–1.6 and fixer 1.7 (or land 1.4–1.6 alongside review of Stacks 2/3). Stack 2 PR 2.4 can land any time after 2.1.
- **Shared hotspots:** `wrtag.go` (`ProcessDir` matching and check phases), `addon/` interfaces, `cmd/wrtag/main.go` dispatch, `cmd/internal/wrtagflag` config. Keep each PR's edits localized and rebase after foundation lands.
- **Docs/tests per PR:** each PR updates README/config example for its user-facing options and adds fixtures/tests; no stack leaves a newly introduced flag undocumented.
- **Compatibility:** all import checks stay opt-in; lint remains read-only by default; no existing wrtag defaults change.

## Tests and fixtures

- Lint fixture libraries covering duplicates, corrupt files, orphan files,
  unknown/missing tags, and path mismatches.
- Fake/stub external binaries (`fpcalc`, `mp3val`, `flac`, `flac-detective`)
  in `testdata` or temp PATH.
- `httptest` servers for AcoustID, MusicBrainz collection API, and Subsonic
  `startScan`.
- `fromfilename` table tests for every pattern, mixed-pattern abort, swapped
  artist/title handling, trailing tags, track numbers, and multi-disc releases.
- Concurrency tests for batch `Flush` (single request per batch), library
  snapshots, and worker pools.
