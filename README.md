# HealthyDVR — test branch

Experimental version **0.0.6-test5**.

## Changes in test5

- Press Enter in the password field to connect.
- Up to 32 channels returned by the supported recorder API.
- Horizontally scrollable channel selector with fading edges, drag-to-scroll and mouse-wheel scrolling.
- Rectangular 16:9 camera wall for 1–32 cameras, shared with the mosaic exporter.
- Statistics sidebar matches the video wall height.
- Probe the installed FFmpeg before downloading recordings. Prefer `-/filter_complex` and fall back to `-filter_complex_script` on older versions.
- Tests: full-coverage geometry for 1–32 tiles at 1080p and 4K, actual software mosaic encode using FFmpeg 7.1.5, simulated legacy option, browser with 32 simulated channels.

## Repository status and build

The full baseline source distribution is not yet in this repository. This branch contains incremental source transformations. Use the public **0.0.6-test4 source ZIP** as the baseline, not 0.0.5 or test1. Extract its `source/` directory, then run:

```sh
python patches/apply-test5.py source
cd source
gofmt -w main.go mosaic.go mosaic_test.go
go test ./...
GOOS=windows GOARCH=amd64 go build -trimpath -ldflags "-s -w -H windowsgui" -o ../Bridge.exe .
```

The already-patched 0.0.6-test5 source distribution does not need the patch applied again. The older apply-fps-preview.py script is retained for historical reference.

The Windows binary has been cross-compiled. Real 32-channel streaming, hardware encoders, and the specific FFmpeg build on the target Windows computer still need testing. Frame-level absolute archive synchronization remains experimental.

Do not commit settings, credentials, packet captures, camera recordings, or diagnostic logs. The main branch is unchanged.
