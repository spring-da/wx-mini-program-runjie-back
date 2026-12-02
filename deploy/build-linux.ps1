param(
    [ValidateSet('amd64', 'arm64')]
    [string]$Architecture = 'amd64'
)

$ErrorActionPreference = 'Stop'
$buildEnvironment = @{
    GOTOOLCHAIN = 'go1.27.4'
    GOOS = 'linux'
    GOARCH = $Architecture
    CGO_ENABLED = '0'
}
$previousEnvironment = @{}

Push-Location (Split-Path -Parent $PSScriptRoot)
try {
    foreach ($name in $buildEnvironment.Keys) {
        $previousEnvironment[$name] = [Environment]::GetEnvironmentVariable($name, 'Process')
        [Environment]::SetEnvironmentVariable($name, $buildEnvironment[$name], 'Process')
    }

    New-Item -ItemType Directory -Force -Path 'deploy/bin' | Out-Null
    go build -mod=readonly -tags timetzdata -trimpath -ldflags '-s -w' -o 'deploy/bin/server' ./cmd/server
    if ($LASTEXITCODE -ne 0) {
        throw "Go build failed with exit code $LASTEXITCODE."
    }
    Write-Output "Built Linux/$Architecture binary at deploy/bin/server"
}
finally {
    foreach ($name in $previousEnvironment.Keys) {
        [Environment]::SetEnvironmentVariable($name, $previousEnvironment[$name], 'Process')
    }
    Pop-Location
}
