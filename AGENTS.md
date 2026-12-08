# HealthyDVR — developer / AI handoff

Read `README.md` and `project.json` before editing. The repository is a local DVR client, not a universal camera driver or a browser plugin. The version is 0.0.9, a live-stream resilience and logging-default update. The source of truth is the Go and browser code in `source/`, not historical incremental patch scripts.

## Architecture

- `live_framing.go`: bounded IMKH resynchronization, two consecutive plausible RTP packets and opt-in bounded diagnostics. `main.go`: loopback HTTP routing, per-slot live sessions, HTTP SDK login and transport, RTP unpacking, codec selection, FFmpeg processes and diagnostic log. `probe.go`: credential validation and channel enumeration with logout. `archive.go`: ISAPI calendar and recording intervals. `oldest.go`: sparse range existence search for archive boundaries. `clip.go`: archive MPEG-PS decode to timestamped JPEG + G.711. `psaudio.go`, `audio_spool.go`: audio extraction and alignment. `picture.go`: SAR/DAR handling. `export.go`, `stitch.go`: export requests, keyframe-aware video stream copy or H.264 transcode, continuous audio and MP4 remux. `mosaic.go`: shared rectangular tile geometry and synchronized multichannel export. `ffupdate.go`: explicit verified FFmpeg installation/rollback. `lifecycle.go`, `tray_windows.go`, `proc_windows.go`: local instance, browser lease, tray and hidden child process. `settings.go`: non-secret preferences. `ui.html`: embedded CSS/JS and UI; no framework or external CDN. `make_icon.py`: deterministic icon resources.
- Known recorder protocol: session-based ISAPI authentication, proprietary HTTP GET with binary body to `/SDK/play` (live) and `/SDK/playback` (archive), live IMKH framed RTP, archive framed MPEG-PS. H.264/HEVC and G.711 µ-law 8 kHz have been investigated. Do not assume generic RTSP, ONVIF or another vendor protocol is implemented. Keep raw traffic details restricted to authorized devices and synthetic fixtures.
- `archive.go` currently interprets timestamps as UTC-like recorder wall-clock values; validate actual firmware timezone semantics before changing this. PTS are relative to requested start, not a verified absolute timestamp for every frame.

## Invariants

- First launch must not write diagnostic logs by default; preserve explicit saved logging preference. Live resynchronization never assumes undocumented control packet layouts; retry at most three times after failed recovery, cancel on Stop, never retry rejected authentication. Keep media samples bounded and gated by logging.
- Explicit connection failure must release UI busy state; the user can correct credentials without restarting. Reconnect stops old streams and clears session-specific indexes.
- Loopback only; authenticated local API; no passwords in settings, no secrets/logs/recordings in commits. Avoid credential logging, even with detailed diagnostics. Do not publish private fixture captures. Use RFC 5737 addresses and synthetic images.
- Selecting a day or seeking while paused never starts the playback clock. Initial archive navigation immediately opens today, with a five-minute lead-in on its loaded recordings, clamped to midnight. Boundary search is independent, single-worker, paced, cancellable, and must never navigate automatically. Server-owned settings store per-channel confirmed date hints; they are not proof of current archive bounds. Date search errors are not evidence of an empty archive. Keep timeline zoom, viewport and cursor separate.
- Each camera has independent source parameters, cache keys and aspect modes; at most one active preview clip per channel; round-robin priorities. Keep cached seeking and export source data separate.
- Default export removes gaps. In mosaic mode remove only common gaps; keep channel alignment. Copy mode never silently re-encodes video. Fail on missing significant source data rather than presenting a partial export as complete. Preserve the old/new FFmpeg filter-file compatibility probe.
- Keep `main` for published versions and `test` for experiments. Update version strings, README, manifest and build docs together. Do not rewrite branch history or release binaries without user approval. Future releases and changes use HealthyDVR Free Distribution License 1.0 (LICENSE); preserve attribution and free-distribution notices. Previously published versions through 0.0.7 retain their original MIT grant (LICENSE-MIT). Include the applicable license in future ZIPs. Keep the prominent README download link current.

## Test and build

Use `cd source && go test ./...` with FFmpeg available where possible, extract inline JS and run `node --check`, run browser regression tests with mocked API and actual test-device verification only with permission. Build GUI Windows AMD64 as documented. Verify executable format, resources, archive CRC and SHA-256. Test empty and sparse archive indexes, rejected login then corrected login, date boundaries, cursor clicks in row gaps, first archive entry, cached seeking, 1–32 tile geometry, H.264/HEVC stitch, AAC duration, and real software mosaic decode. Hardware encoding and behavior on untested DVRs must be stated as unverified. Keep sensitive captures and credentials out of all test code and artifacts.

## Future extensions

- Earliest archive search uses recent-first disjoint expanding ranges, saved hints and an isolated epoch-day probe; never stop at a gap. Releases are built by GitHub Actions; do not transfer binary data through AI context.

Prefer a protocol adapter interface before adding another vendor. Add profiles only with a deliberate credential-storage policy (no plaintext password in settings). Prefer synthetic fixtures before using any device data. Do not silently relax validation to make a test pass.
