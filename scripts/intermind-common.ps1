Set-StrictMode -Version Latest

$script:InterMindRoot = [System.IO.Path]::GetFullPath((Join-Path $PSScriptRoot '..'))
$script:InterMindRuntime = Join-Path $script:InterMindRoot 'runtime'
$script:InterMindBackendDir = Join-Path $script:InterMindRoot 'backend'
$script:InterMindFrontendDir = Join-Path $script:InterMindRoot 'frontend'
$script:InterMindLogs = Join-Path $script:InterMindRuntime 'logs'
$script:InterMindPids = Join-Path $script:InterMindRuntime 'pids'
$script:InterMindSecretsDir = Join-Path $script:InterMindRuntime 'secrets'
$script:InterMindRedisDir = Join-Path $script:InterMindRuntime 'redis'
$script:InterMindRedisData = Join-Path $script:InterMindRedisDir 'data'
$script:InterMindRedisConf = Join-Path $script:InterMindRedisDir 'redis.conf'
$script:InterMindBackendExe = Join-Path $script:InterMindRuntime 'bin\intermind-backend.exe'
$script:InterMindMilvusProvisionExe = Join-Path $script:InterMindRuntime 'bin\intermind-milvus-provision.exe'
$script:InterMindStorageProbeExe = Join-Path $script:InterMindRuntime 'bin\intermind-storage-probe.exe'
$script:InterMindBackendConfig = Join-Path $script:InterMindBackendDir 'config.yaml'
$script:InterMindBackendEnv = Join-Path $script:InterMindBackendDir '.env'
$script:InterMindSecretsFile = Join-Path $script:InterMindSecretsDir 'intermind-secrets.json'
$script:InterMindUtf8NoBom = New-Object System.Text.UTF8Encoding($false)

function Get-InterMindListeners {
    param([int]$Port)
    return @(Get-NetTCPConnection -State Listen -LocalPort $Port -ErrorAction SilentlyContinue)
}

function Assert-InterMindLoopback {
    param([int]$Port, [string]$Label)
    $Listeners = Get-InterMindListeners -Port $Port
    foreach ($Listener in $Listeners) {
        if ($Listener.LocalAddress -notin @('127.0.0.1', '::1')) {
            throw "$Label port $Port is bound to non-loopback address $($Listener.LocalAddress); refusing to continue."
        }
    }
}

function Wait-InterMindPort {
    param(
        [int]$Port,
        [int]$TimeoutSeconds,
        [string]$Label,
        $Process
    )
    for ($Attempt = 0; $Attempt -lt $TimeoutSeconds * 2; $Attempt++) {
        $Listener = Get-InterMindListeners -Port $Port | Select-Object -First 1
        if ($Listener) {
            Assert-InterMindLoopback -Port $Port -Label $Label
            return $Listener
        }
        if ($Process -and $Process.HasExited) {
            throw "$Label exited before listening on loopback port $Port (exit $($Process.ExitCode))."
        }
        Start-Sleep -Milliseconds 500
    }
    throw "Timed out waiting for $Label on loopback port $Port."
}

function Get-InterMindHttpStatus {
    param([string]$Url)
    try {
        $Response = Invoke-WebRequest -UseBasicParsing -Uri $Url -Method Get -TimeoutSec 5 -ErrorAction Stop
        return [int]$Response.StatusCode
    }
    catch {
        if ($_.Exception.Response) {
            return [int]$_.Exception.Response.StatusCode
        }
        return 0
    }
}

function Read-InterMindDotEnv {
    param([string]$Path)
    if (-not (Test-Path -LiteralPath $Path -PathType Leaf)) {
        throw "Required local environment file is missing: $Path"
    }
    $Values = [ordered]@{}
    foreach ($Line in Get-Content -LiteralPath $Path -Encoding UTF8) {
        if ($Line -notmatch '^\s*([A-Za-z_][A-Za-z0-9_]*)\s*=\s*(.*)$') {
            continue
        }
        $Value = $Matches[2].Trim()
        if (($Value.StartsWith('"') -and $Value.EndsWith('"')) -or
            ($Value.StartsWith("'") -and $Value.EndsWith("'"))) {
            $Value = $Value.Substring(1, $Value.Length - 2)
        }
        $Values[$Matches[1]] = $Value
    }
    return $Values
}

function Import-InterMindDotEnv {
    param([string]$Path)
    $Values = Read-InterMindDotEnv -Path $Path
    foreach ($Entry in $Values.GetEnumerator()) {
        [Environment]::SetEnvironmentVariable($Entry.Key, $Entry.Value, 'Process')
    }
}

function Protect-InterMindFile {
    param([string]$Path)
    $CurrentSid = [System.Security.Principal.WindowsIdentity]::GetCurrent().User.Value
    & icacls.exe $Path /inheritance:r /grant:r "*${CurrentSid}:(F)" '*S-1-5-18:(F)' '*S-1-5-32-544:(F)' 2>&1 | Out-Null
    if ($LASTEXITCODE -ne 0) {
        throw "Failed to restrict ACL for $Path."
    }
}

function Write-InterMindTextFile {
    param(
        [string]$Path,
        [string]$Text,
        [switch]$Protect
    )
    $Parent = Split-Path -Parent $Path
    [System.IO.Directory]::CreateDirectory($Parent) | Out-Null
    [System.IO.File]::WriteAllText($Path, $Text, $script:InterMindUtf8NoBom)
    if ($Protect) {
        Protect-InterMindFile -Path $Path
    }
}

function New-InterMindRandomHex {
    param([int]$Bytes)
    $Buffer = New-Object byte[] $Bytes
    $Rng = [System.Security.Cryptography.RandomNumberGenerator]::Create()
    try {
        $Rng.GetBytes($Buffer)
    }
    finally {
        $Rng.Dispose()
    }
    return (-join ($Buffer | ForEach-Object { $_.ToString('x2') }))
}

function Resolve-InterMindGo {
    $Candidates = New-Object System.Collections.Generic.List[string]
    if ($env:INTERMIND_GO_EXE) {
        $Candidates.Add($env:INTERMIND_GO_EXE)
    }
    $Command = Get-Command go.exe -ErrorAction SilentlyContinue
    if ($Command) {
        $Candidates.Add($Command.Source)
    }
    $Candidates.Add('D:\Liuhongyu\others\miashiba\deploy-opt123-20261219\tools\go\bin\go.exe')
    foreach ($Candidate in $Candidates) {
        if (Test-Path -LiteralPath $Candidate -PathType Leaf) {
            return (Resolve-Path -LiteralPath $Candidate).Path
        }
    }
    throw 'Go 1.24 is unavailable. Set INTERMIND_GO_EXE to a verified go.exe.'
}

function Resolve-InterMindRedis {
    $Candidates = New-Object System.Collections.Generic.List[string]
    if ($env:INTERMIND_REDIS_EXE) {
        $Candidates.Add($env:INTERMIND_REDIS_EXE)
    }
    $Command = Get-Command redis-server.exe -ErrorAction SilentlyContinue
    if ($Command) {
        $Candidates.Add($Command.Source)
    }
    $Candidates.Add('D:\Liuhongyu\others\miashiba\deploy-opt123-20261219\tools\redis\redis-server.exe')
    foreach ($Candidate in $Candidates) {
        if (Test-Path -LiteralPath $Candidate -PathType Leaf) {
            return (Resolve-Path -LiteralPath $Candidate).Path
        }
    }
    throw 'redis-server.exe is unavailable. Set INTERMIND_REDIS_EXE to an existing binary.'
}

function Get-InterMindProcess {
    param([int]$ProcessId)
    return Get-CimInstance Win32_Process -Filter "ProcessId=$ProcessId" -ErrorAction SilentlyContinue
}

function Test-InterMindProcessPath {
    param($Process, [string]$ExpectedPath)
    if (-not $Process -or -not $Process.ExecutablePath -or -not $ExpectedPath) {
        return $false
    }
    return [string]::Equals(
        [System.IO.Path]::GetFullPath($Process.ExecutablePath),
        [System.IO.Path]::GetFullPath($ExpectedPath),
        [System.StringComparison]::OrdinalIgnoreCase
    )
}
