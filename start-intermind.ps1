[CmdletBinding()]
param()

Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'
. (Join-Path $PSScriptRoot 'scripts\intermind-common.ps1')

foreach ($Directory in @(
    $script:InterMindLogs,
    $script:InterMindPids,
    $script:InterMindRedisDir,
    $script:InterMindRedisData
)) {
    [System.IO.Directory]::CreateDirectory($Directory) | Out-Null
}

$SharedPorts = [ordered]@{
    mysql  = 23316
    ollama = 21434
    milvus = 29530
}
foreach ($Entry in $SharedPorts.GetEnumerator()) {
    $Listener = Get-InterMindListeners -Port $Entry.Value | Select-Object -First 1
    if (-not $Listener) {
        throw "Shared dependency '$($Entry.Key)' is not listening on loopback port $($Entry.Value). InterMind will not start or replace shared infrastructure."
    }
    Assert-InterMindLoopback -Port $Entry.Value -Label "shared $($Entry.Key)"
}

foreach ($Required in @(
    $script:InterMindBackendConfig,
    $script:InterMindBackendEnv,
    $script:InterMindRedisConf
)) {
    if (-not (Test-Path -LiteralPath $Required -PathType Leaf)) {
        throw "InterMind runtime is not initialized ($Required is missing). Run scripts\initialize-intermind.ps1 first."
    }
}

$NeedBackendBuild = -not (Test-Path -LiteralPath $script:InterMindBackendExe -PathType Leaf) -or
    -not (Test-Path -LiteralPath $script:InterMindMilvusProvisionExe -PathType Leaf) -or
    -not (Test-Path -LiteralPath $script:InterMindStorageProbeExe -PathType Leaf)
$NeedFrontendBuild = -not (Test-Path -LiteralPath (Join-Path $script:InterMindFrontendDir 'node_modules\next\dist\bin\next') -PathType Leaf) -or
    -not (Test-Path -LiteralPath (Join-Path $script:InterMindFrontendDir '.next\BUILD_ID') -PathType Leaf)
if ($NeedBackendBuild -or $NeedFrontendBuild) {
    Write-Output '[InterMind] Building missing runtime artifacts...'
    $BuildArgs = @{
        SkipBackend = -not $NeedBackendBuild
        SkipFrontend = -not $NeedFrontendBuild
    }
    & (Join-Path $PSScriptRoot 'scripts\build-intermind.ps1') @BuildArgs
}

$StartedProcesses = New-Object System.Collections.Generic.List[object]
try {
    $RedisConf = [System.IO.Path]::GetFullPath($script:InterMindRedisConf)
    $RedisListener = Get-InterMindListeners -Port 26381 | Select-Object -First 1
    if ($RedisListener) {
        Assert-InterMindLoopback -Port 26381 -Label 'InterMind Redis'
        $RedisProcessInfo = Get-InterMindProcess -ProcessId $RedisListener.OwningProcess
        $RedisExe = Resolve-InterMindRedis
        $RedisPathMatches = Test-InterMindProcessPath -Process $RedisProcessInfo -ExpectedPath $RedisExe
        $RedisCommandMatches = $RedisProcessInfo -and $RedisProcessInfo.CommandLine -and
            $RedisProcessInfo.CommandLine.IndexOf('redis.conf', [System.StringComparison]::OrdinalIgnoreCase) -ge 0
        if (-not $RedisPathMatches -or -not $RedisCommandMatches) {
            throw 'Port 26381 is occupied by an unexpected process; refusing to reuse or stop it.'
        }
    }
    else {
        $RedisExe = Resolve-InterMindRedis
        $RedisProcess = Start-Process -FilePath $RedisExe -ArgumentList @('redis.conf') `
            -WorkingDirectory $script:InterMindRedisDir -WindowStyle Hidden -PassThru `
            -RedirectStandardOutput (Join-Path $script:InterMindLogs 'redis.stdout.log') `
            -RedirectStandardError (Join-Path $script:InterMindLogs 'redis.stderr.log')
        $StartedProcesses.Add($RedisProcess)
        $RedisListener = Wait-InterMindPort -Port 26381 -TimeoutSeconds 20 -Label 'InterMind Redis' -Process $RedisProcess
        Write-InterMindTextFile -Path (Join-Path $script:InterMindPids 'redis.pid') -Text ([string]$RedisListener.OwningProcess)
    }
    Write-Output "UP intermind_redis address=$($RedisListener.LocalAddress) port=26381 pid=$($RedisListener.OwningProcess)"

    $BackendListener = Get-InterMindListeners -Port 28895 | Select-Object -First 1
    if ($BackendListener) {
        Assert-InterMindLoopback -Port 28895 -Label 'InterMind backend'
        $BackendProcessInfo = Get-InterMindProcess -ProcessId $BackendListener.OwningProcess
        if (-not (Test-InterMindProcessPath -Process $BackendProcessInfo -ExpectedPath $script:InterMindBackendExe)) {
            throw "Port 28895 is occupied by an unexpected process (PID $($BackendListener.OwningProcess))."
        }
    }
    else {
        Import-InterMindDotEnv -Path $script:InterMindBackendEnv
        $env:INTERMIND_CONFIG_PATH = $script:InterMindBackendConfig
        $env:PWD = $script:InterMindBackendDir
        $PopplerBin = 'D:\Liuhongyu\others\miashiba\deploy-opt123-20261219\tools\poppler\Library\bin'
        if (Test-Path -LiteralPath $PopplerBin -PathType Container) {
            $env:PATH = "$PopplerBin;$env:PATH"
        }
        $BackendProcess = Start-Process -FilePath $script:InterMindBackendExe `
            -WorkingDirectory $script:InterMindBackendDir -WindowStyle Hidden -PassThru `
            -RedirectStandardOutput (Join-Path $script:InterMindLogs 'backend.stdout.log') `
            -RedirectStandardError (Join-Path $script:InterMindLogs 'backend.stderr.log')
        $StartedProcesses.Add($BackendProcess)
        $BackendListener = Wait-InterMindPort -Port 28895 -TimeoutSeconds 60 -Label 'InterMind backend' -Process $BackendProcess
        Write-InterMindTextFile -Path (Join-Path $script:InterMindPids 'backend.pid') -Text ([string]$BackendListener.OwningProcess)
    }
    $BackendHttp = Get-InterMindHttpStatus -Url 'http://127.0.0.1:28895/api/projects'
    if ($BackendHttp -eq 0 -or $BackendHttp -eq 404 -or $BackendHttp -ge 500) {
        throw "InterMind backend API probe failed with HTTP $BackendHttp."
    }
    Write-Output "UP intermind_backend address=$($BackendListener.LocalAddress) port=28895 pid=$($BackendListener.OwningProcess) api_http=$BackendHttp"

    $FrontendListener = Get-InterMindListeners -Port 13024 | Select-Object -First 1
    if ($FrontendListener) {
        Assert-InterMindLoopback -Port 13024 -Label 'InterMind frontend'
        $FrontendProcessInfo = Get-InterMindProcess -ProcessId $FrontendListener.OwningProcess
        $FrontendCommandMatches = $FrontendProcessInfo -and $FrontendProcessInfo.CommandLine -and
            $FrontendProcessInfo.CommandLine.IndexOf($script:InterMindFrontendDir, [System.StringComparison]::OrdinalIgnoreCase) -ge 0 -and
            $FrontendProcessInfo.CommandLine.IndexOf('13024', [System.StringComparison]::Ordinal) -ge 0
        if (-not $FrontendCommandMatches) {
            throw "Port 13024 is occupied by an unexpected process (PID $($FrontendListener.OwningProcess))."
        }
    }
    else {
        $Node = Get-Command node.exe -ErrorAction SilentlyContinue
        if (-not $Node) {
            $NodePath = 'C:\Program Files\nodejs\node.exe'
            if (-not (Test-Path -LiteralPath $NodePath -PathType Leaf)) {
                throw 'node.exe is unavailable.'
            }
        }
        else {
            $NodePath = $Node.Source
        }
        $NextCli = Join-Path $script:InterMindFrontendDir 'node_modules\next\dist\bin\next'
        foreach ($SecretName in @(
            'MIANSHI_OPT1_MODE',
            'MIANSHI_OPT1_DB_SERVER_UUID',
            'USER_MODEL_API_KEY_SECRET',
            'OPT123_PRIVATE_MILVUS_PASSWORD',
            'INTERMIND_DB_PASSWORD',
            'INTERMIND_REDIS_PASSWORD',
            'INTERMIND_JWT_SECRET',
            'INTERMIND_CONFIG_PATH'
        )) {
            Remove-Item -Path "Env:$SecretName" -ErrorAction SilentlyContinue
        }
        $env:NEXT_PUBLIC_API_BASE_URL = '/api'
        $env:INTERNAL_API_URL = 'http://127.0.0.1:28895'
        $FrontendProcess = Start-Process -FilePath $NodePath `
            -ArgumentList @($NextCli, 'start', '--hostname', '127.0.0.1', '--port', '13024') `
            -WorkingDirectory $script:InterMindFrontendDir -WindowStyle Hidden -PassThru `
            -RedirectStandardOutput (Join-Path $script:InterMindLogs 'frontend.stdout.log') `
            -RedirectStandardError (Join-Path $script:InterMindLogs 'frontend.stderr.log')
        $StartedProcesses.Add($FrontendProcess)
        $FrontendListener = Wait-InterMindPort -Port 13024 -TimeoutSeconds 45 -Label 'InterMind frontend' -Process $FrontendProcess
        Write-InterMindTextFile -Path (Join-Path $script:InterMindPids 'frontend.pid') -Text ([string]$FrontendListener.OwningProcess)
    }

    $LoginStatus = 0
    for ($Attempt = 0; $Attempt -lt 30; $Attempt++) {
        $LoginStatus = Get-InterMindHttpStatus -Url 'http://127.0.0.1:13024/login'
        $ProxyStatus = Get-InterMindHttpStatus -Url 'http://127.0.0.1:13024/api/projects'
        if ($LoginStatus -eq 200 -and $ProxyStatus -ne 0 -and $ProxyStatus -ne 404 -and $ProxyStatus -lt 500) {
            break
        }
        Start-Sleep -Seconds 1
    }
    if ($LoginStatus -ne 200 -or $ProxyStatus -eq 0 -or $ProxyStatus -eq 404 -or $ProxyStatus -ge 500) {
        throw "InterMind frontend health failed: login=$LoginStatus proxy_api=$ProxyStatus"
    }

    Write-Output "UP intermind_frontend address=$($FrontendListener.LocalAddress) port=13024 pid=$($FrontendListener.OwningProcess) login=$LoginStatus proxy_api=$ProxyStatus"
    Write-Output 'ENTRY http://127.0.0.1:13024/login'
    Write-Output 'SHARED mysql=23316 ollama=21434 milvus=29530 were checked and left untouched.'
}
catch {
    $ProcessesToStop = $StartedProcesses.ToArray()
    [Array]::Reverse($ProcessesToStop)
    foreach ($Process in $ProcessesToStop) {
        if ($Process -and -not $Process.HasExited) {
            Stop-Process -Id $Process.Id -Force -ErrorAction SilentlyContinue
        }
    }
    throw
}
