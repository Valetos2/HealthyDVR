# HealthyDVR — test branch

Experimental version **0.0.6-test7**.

- Fixed HH:MM:SS clock editor: permanent separators, overwrite digits, selection, deletion, paste, 24-hour validation and Enter to seek.
- Manual time seek keeps the scale and positions the cursor at 25% of the visible timeline.
- Earliest recording date across discovered channels, using binary existence queries over 1970-01-01 through today. A failed search is reported, not silently treated as an empty archive. Clicking the date selects the corresponding day and adds the recording's channel if necessary, with playback paused.
- Windows executable is now named HealthyDVR.exe.

## Repository status and build

The full baseline source distribution is not yet committed. This branch contains incremental transformations; use the **public 0.0.6-test6 source ZIP** as the baseline for test7.

Inspect the verified transformation before applying:

```sh
python patches/apply-test7.py --print-patch
python patches/apply-test7.py source
cd source
gofmt -w main.go archive.go oldest.go oldest_test.go
go test ./...
GOOS=windows GOARCH=amd64 go build -trimpath -ldflags "-s -w -H windowsgui" -o ../HealthyDVR.exe .
```

The already-patched test7 source ZIP does not need the patch applied again. The Windows build and Go tests passed, including archives dating to 1970, 1998, and 2003. The actual interface was tested in Chromium with in-page simulated DVR API responses. Real devices may reject wide date ranges or provide incomplete recording indexes; oldest-date lookup on real firmware is not yet verified.

Export and manual marked-range caching still operate within a single day; absolute frame-level synchronization remains experimental.

Do not commit settings, credentials, packet captures, camera recordings, or diagnostic logs. The main branch is unchanged.
