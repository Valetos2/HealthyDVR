# HealthyDVR — test branch

Experimental update **0.0.6-test1**, based on the Legacy CCTV Bridge 0.0.5 source distribution.

- Persistent `10 fps limit` preference.
- Full-rate archive decoding with relative presentation timestamps.
- Automatically bypass the display limiter at archive playback speeds with absolute value <= 0.5; restore the manual preference afterward.
- MP4 export remains unchanged.

## Current repository status

The initial 0.0.5 source tree is not yet in this repository. This branch contains the incremental source transformation, not a standalone application.

To reproduce the changes using the original 0.0.5 public source package, extract its `source/` directory here, run `python patches/apply-fps-preview.py source`, then format and build:

```sh
cd source
gofmt -w main.go settings.go clip.go
go test ./...
GOOS=windows GOARCH=amd64 go build -trimpath -ldflags "-s -w -H windowsgui" -o ../Bridge.exe .
```

The already-patched 0.0.6-test1 source package does not need the patch applied again.

The limiter controls display cadence only, not the underlying FFmpeg decode/JPEG workload. Archive timestamps are relative to the requested clip start; exact cross-camera wall-clock alignment remains experimental.

Do not commit runtime settings, credentials, packet captures, camera recordings, or diagnostic logs. The main branch is not changed.
