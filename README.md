# HealthyDVR — test branch

Experimental version **0.0.6-test6**.

- Scroll and zoom the archive timeline across midnight; fetch adjacent-day recording indexes, and select the new day only on seek.
- Enter archive mode paused, preview still frames on seek.
- Round-robin prefetch in five-second clips, at most one active clip request per camera. This is not GOP-aligned fetching.
- Precisely aligned speed labels and explicit FPS limiter state/action.
- Display the installed FFmpeg version.
- Two-color HealthyDVR Windows EXE and tray icon, with a reproducible Python generator (16/32/48/64 px).

## Repository status and build

The full baseline source distribution is not yet committed. This branch contains incremental transformations; use the **public 0.0.6-test5 source ZIP** as the baseline for test6.

Inspect the verified transformation before applying:

```sh
python patches/apply-test6.py --print-patch
python patches/apply-test6.py source
cd source
gofmt -w main.go tray_windows.go
go test ./...
GOOS=windows GOARCH=amd64 go build -trimpath -ldflags "-s -w -H windowsgui" -o ../Bridge.exe .
```

The already-patched test6 source ZIP does not need the patch applied again. The icon generator produces the ICO and Windows AMD64 resource object with only Python's standard library.

The test6 changes were checked with Go tests, a Windows cross-build, PE resource inspection, and Chromium with simulated DVR responses. Actual DVR performance, Windows tray appearance, and other browsers remain to be tested. Export and manual marked-range caching still operate within a single day; absolute frame-level synchronization remains experimental.

Do not commit settings, credentials, packet captures, camera recordings, or diagnostic logs. The main branch is unchanged.
