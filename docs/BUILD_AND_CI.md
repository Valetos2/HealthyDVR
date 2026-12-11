# HealthyDVR — Git, build and CI handoff

Updated 2026-12-08. Baseline: 0.1.3 TEST, commit 174f0e40dc33b4a4ae1539796969048a86a79a4f76885e8e14c4a6df0e9db32a. [Build 48139288973](https://github.com/Valetos2/HealthyDVR/actions/runs/48139288973) completed successfully, with a Node 20 deprecation annotation. The user is testing this binary; do not change its version or republish it just to silence an annotation.

## Mandatory Git handling

- Repository object format is SHA-256, not SHA-1. Git object IDs are 64 hexadecimal characters. Obtain actual commit, tree and blob IDs from the repository/API; do not calculate SHA-1 locally or confuse Git object IDs with raw file checksums.
- When using the GitHub API, read the current branch head and base tree, create changed blobs/tree and commit with the actual parent, then advance only the intended branch using its expected previous SHA. Never force-push or overwrite concurrent changes. A single-file update needs its actual current blob SHA.
- In CI use a Git version supporting SHA-256 and the explicit working checkout below. Do not replace it with a default SHA-1 init or unverified checkout action.

```powershell
git init --object-format=sha256
if ($LASTEXITCODE -ne 0) { throw 'Git initialization failed' }
git remote add origin "https://github.com/$env:GITHUB_REPOSITORY.git"
if ($LASTEXITCODE -ne 0) { throw 'Git remote setup failed' }
git -c protocol.version=2 fetch --no-tags --depth=1 origin "$env:GITHUB_SHA"
if ($LASTEXITCODE -ne 0) { throw 'Git fetch failed' }
git checkout --detach FETCH_HEAD
if ($LASTEXITCODE -ne 0) { throw 'Git checkout failed' }
$actual = git rev-parse HEAD
if ($LASTEXITCODE -ne 0 -or $actual -ne $env:GITHUB_SHA) { throw 'Wrong revision' }
```

For local work use a fresh directory, a SHA-256-capable Git, and verify `git rev-parse --show-object-format` and the selected branch/commit. Never reuse an accidentally initialized SHA-1 checkout.

## Windows build and packaging

- Keep test builds on test; do not publish stable releases from test. main uses release.yml; test uses test.yml. A test update must not move main.
- Synchronize source/main.go version, UI label, project.json, README, AGENTS.md and test artifact name when bumping versions.
- On windows-latest use source/go.mod for Go selection, cache false, and Node for inline JavaScript syntax checking. Extract actual script blocks and run node --check; fail if none. Run build.ps1, which runs go test ./... and builds GOOS=windows GOARCH=amd64 CGO_ENABLED=0, with -trimpath and -ldflags '-s -w -H windowsgui'. Do not bypass tests when they fail. An older default-logging test once failed after logging was disabled by default; update assertions to the intended behavior, not by skipping tests.
- Package HealthyDVR.exe, LICENSE, LICENSE-MIT, README.md, expand the ZIP and compare executable SHA-256 to original; generate SHA256SUMS.txt for ZIPs. Verify build success and existence of the exact versioned artifact. FFmpeg is not bundled.
- Let CI build binaries. Do not send EXEs through Base64 or commit generated binaries manually. Test artifact is HealthyDVR-<version>-TEST-Win64 with the ZIP HealthyDVR_v<version>_TEST_Win64.zip inside. Stable workflow has its own release names and refuses overwriting an existing version.
- Inspect actual failed job step/log, not just the final annotation; a deprecation warning is distinct from a compile or test failure.

## Node 24 action runtimes — migrated in 0.1.4 TEST

0.1.3 had a successful build but the runner warned about actions/setup-go@v5, actions/setup-node@v4 and actions/upload-artifact@v4, whose declared runtime is Node 20. GitHub now forces them onto Node 24. This is unrelated to Git SHA-256, and unrelated to the Node version installed for node --check.

Use these documented Node 24 runtime versions (not necessarily latest):
- actions/setup-go@v5 -> @v6
- actions/setup-node@v4 -> @v5
- actions/upload-artifact@v4 -> @v6 (v5 still defaulted to Node 20)

Keep node-version: '22' for the actual syntax-check command unless there is a separate reason to change it. Node 24 actions require runner >= 2.327.1; use the existing hosted windows-latest runner. Verify both test and future release workflow changes, keep the explicit SHA-256 checkout. Test migration in test first. Do not suppress the warning with an environment override or weaken test/package validation. Confirm the new job completes and the annotation is gone. The migration is committed in 0.1.4 TEST; verify CI and absence of the annotation before promoting to main.

Official references:
- https://github.com/actions/setup-go/releases/tag/v6.0.0
- https://github.com/actions/setup-node/releases/tag/v5.0.0
- https://github.com/actions/upload-artifact/releases/tag/v6.0.0
- https://github.blog/changelog/2026-09-23-node-20-is-no-longer-available-in-github-actions/

## macOS ARM64 (0.2.1 TEST)

Separate .github/workflows/macos-test.yml uses macos-26 ARM64 runner, same explicit SHA-256 Git checkout; verifies architecture, installs Homebrew FFmpeg if absent, runs Go tests, builds .app via build-macos.sh, verifies ad-hoc signature, checks loopback startup and authenticated local UI/API with synthetic temporary HOME, packages with ditto and SHA256SUMS. No FFmpeg or SDK bundled, no Developer ID or notarization. Windows CI remains independent. See docs/MACOS.md.

## 0.3.2 promotion (2026-12-11)

Owner approved main release after testing 0.3.1. Both 0.3.1 CI workflows passed (Windows 48773823661, macOS 48773823605). Main advances from 0.0.9 to 0.3.2, preserving test history, all new UI regressions included in release.yml. macos-test.yml additionally runs on main and uploads a main artifact (experimental platform; no automatic macOS Release asset). Windows publication remains versioned and immutable. Mini-player speed scale shares the full player's rate list. Future test development must start from the main release, not revert the UI or version.
