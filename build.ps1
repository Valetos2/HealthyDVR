$ErrorActionPreference = 'Stop'
Push-Location "$PSScriptRoot\source"
try {
    & python make_icon.py
    if ($LASTEXITCODE -ne 0) { throw 'Icon generation failed' }
    & go test ./...
    if ($LASTEXITCODE -ne 0) { throw 'Go tests failed' }
    $previous = @($env:GOOS, $env:GOARCH, $env:CGO_ENABLED)
    try {
        $env:GOOS = 'windows'; $env:GOARCH = 'amd64'; $env:CGO_ENABLED = '0'
        & go build -trimpath -ldflags '-s -w -H windowsgui' -o "$PSScriptRoot\HealthyDVR.exe" .
        if ($LASTEXITCODE -ne 0) { throw 'Windows build failed' }
    } finally {
        $env:GOOS = $previous[0]; $env:GOARCH = $previous[1]; $env:CGO_ENABLED = $previous[2]
    }
} finally { Pop-Location }
Get-FileHash "$PSScriptRoot\HealthyDVR.exe" -Algorithm SHA256
