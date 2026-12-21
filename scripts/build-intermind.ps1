[CmdletBinding()]
param(
    [switch]$SkipBackend,
    [switch]$SkipFrontend
)

Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'
. (Join-Path $PSScriptRoot 'intermind-common.ps1')

[System.IO.Directory]::CreateDirectory((Split-Path -Parent $script:InterMindBackendExe)) | Out-Null
[System.IO.Directory]::CreateDirectory($script:InterMindLogs) | Out-Null

if (-not $SkipBackend) {
    if (Get-InterMindListeners -Port 28895) {
        throw 'InterMind backend is listening on port 28895. Run stop-intermind.ps1 before rebuilding.'
    }
    $Go = Resolve-InterMindGo
    Push-Location $script:InterMindBackendDir
    try {
        & $Go build -trimpath -o $script:InterMindBackendExe .
        if ($LASTEXITCODE -ne 0) {
            throw "Backend build failed with exit code $LASTEXITCODE."
        }
        & $Go build -trimpath -o $script:InterMindMilvusProvisionExe .\cmd\latencymilvusprovision
        if ($LASTEXITCODE -ne 0) {
            throw "Milvus provisioning helper build failed with exit code $LASTEXITCODE."
        }
        & $Go build -trimpath -o $script:InterMindStorageProbeExe .\cmd\intermindstorageprobe
        if ($LASTEXITCODE -ne 0) {
            throw "InterMind storage probe build failed with exit code $LASTEXITCODE."
        }
    }
    finally {
        Pop-Location
    }
    $BackendHash = (Get-FileHash -LiteralPath $script:InterMindBackendExe -Algorithm SHA256).Hash
    $ProvisionHash = (Get-FileHash -LiteralPath $script:InterMindMilvusProvisionExe -Algorithm SHA256).Hash
    $ProbeHash = (Get-FileHash -LiteralPath $script:InterMindStorageProbeExe -Algorithm SHA256).Hash
    Write-Output "BUILT backend=$script:InterMindBackendExe sha256=$BackendHash"
    Write-Output "BUILT milvus_provision=$script:InterMindMilvusProvisionExe sha256=$ProvisionHash"
    Write-Output "BUILT storage_probe=$script:InterMindStorageProbeExe sha256=$ProbeHash"
}

if (-not $SkipFrontend) {
    $Node = Get-Command node.exe -ErrorAction SilentlyContinue
    $Npm = Get-Command npm.cmd -ErrorAction SilentlyContinue
    if (-not $Node -or -not $Npm) {
        throw 'Node.js and npm are required to build the frontend.'
    }
    if (Test-Path -LiteralPath (Join-Path $script:InterMindFrontendDir '.env.local')) {
        Import-InterMindDotEnv -Path (Join-Path $script:InterMindFrontendDir '.env.local')
    }
    if (-not $env:NEXT_PUBLIC_API_BASE_URL) {
        $env:NEXT_PUBLIC_API_BASE_URL = '/api'
    }
    if (-not $env:INTERNAL_API_URL) {
        $env:INTERNAL_API_URL = 'http://127.0.0.1:28895'
    }
    Push-Location $script:InterMindFrontendDir
    try {
        if (-not (Test-Path -LiteralPath (Join-Path $script:InterMindFrontendDir 'node_modules\next\dist\bin\next'))) {
            & $Npm.Source ci
            if ($LASTEXITCODE -ne 0) {
                throw "Frontend dependency installation failed with exit code $LASTEXITCODE."
            }
        }
        & $Npm.Source run build
        if ($LASTEXITCODE -ne 0) {
            throw "Frontend production build failed with exit code $LASTEXITCODE."
        }
    }
    finally {
        Pop-Location
    }
    $BuildId = (Get-Content -LiteralPath (Join-Path $script:InterMindFrontendDir '.next\BUILD_ID') -Raw).Trim()
    Write-Output "BUILT frontend_build_id=$BuildId"
}
