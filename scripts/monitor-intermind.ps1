[CmdletBinding()]
param(
    [int]$IntervalSeconds = 15
)

$ErrorActionPreference = "Stop"
$projectRoot = Split-Path -Parent (Split-Path -Parent $MyInvocation.MyCommand.Path)
$frontendDir = Join-Path $projectRoot "frontend"
$stateDir = Join-Path $projectRoot ".tmp\monitoring"
$statusPath = Join-Path $stateDir "status.json"
$samplesPath = Join-Path $stateDir "samples.jsonl"
$eventsPath = Join-Path $stateDir "events.log"
$pidPath = Join-Path $stateDir "monitor.pid"
$stdoutPath = Join-Path $stateDir "monitor.out.log"
$stderrPath = Join-Path $stateDir "monitor.err.log"
$appOutPath = Join-Path $projectRoot "runtime\logs\frontend.stdout.log"
$appErrPath = Join-Path $projectRoot "runtime\logs\frontend.stderr.log"
$buildIdPath = Join-Path $frontendDir ".next\BUILD_ID"
$backendExe = $null

if (-not (Test-Path -LiteralPath $stateDir)) {
    New-Item -ItemType Directory -Path $stateDir -Force | Out-Null
}

$utf8NoBom = New-Object System.Text.UTF8Encoding($false)
[System.IO.File]::WriteAllText($pidPath, [string]$PID, $utf8NoBom)

function Get-FileLength {
    param([string]$Path)
    if (Test-Path -LiteralPath $Path) {
        return (Get-Item -LiteralPath $Path).Length
    }
    return 0
}

function Get-HttpProbe {
    param(
        [string]$Name,
        [string]$Url
    )
    $stopwatch = [System.Diagnostics.Stopwatch]::StartNew()
    try {
        $response = Invoke-WebRequest -Uri $Url -UseBasicParsing -TimeoutSec 10
        $stopwatch.Stop()
        return [ordered]@{
            name = $Name
            url = $Url
            status = [int]$response.StatusCode
            latency_ms = [math]::Round($stopwatch.Elapsed.TotalMilliseconds, 1)
            error = $null
        }
    }
    catch {
        $stopwatch.Stop()
        $status = 0
        if ($_.Exception.Response) {
            try {
                $status = [int]$_.Exception.Response.StatusCode
            }
            catch {
                $status = 0
            }
        }
        return [ordered]@{
            name = $Name
            url = $Url
            status = $status
            latency_ms = [math]::Round($stopwatch.Elapsed.TotalMilliseconds, 1)
            error = $_.Exception.Message
        }
    }
}

function Get-Listener {
    param([int]$Port)
    return Get-NetTCPConnection -LocalPort $Port -State Listen -ErrorAction SilentlyContinue |
        Select-Object -First 1
}

function Get-ProcessInfo {
    param([int]$ProcessId)
    if ($ProcessId -le 0) {
        return $null
    }
    $process = Get-CimInstance Win32_Process -Filter "ProcessId = $ProcessId" -ErrorAction SilentlyContinue
    if (-not $process) {
        return $null
    }
    $runtime = Get-Process -Id $ProcessId -ErrorAction SilentlyContinue
    return [ordered]@{
        pid = $ProcessId
        name = $process.Name
        executable = $process.ExecutablePath
        command_line = $process.CommandLine
        working_set_mb = if ($runtime) { [math]::Round($runtime.WorkingSet64 / 1MB, 1) } else { $null }
        cpu_seconds = if ($runtime) { [math]::Round($runtime.TotalProcessorTime.TotalSeconds, 2) } else { $null }
        start_time = if ($runtime) { $runtime.StartTime.ToString("o") } else { $null }
    }
}

function Add-Event {
    param(
        [string]$Level,
        [string]$Component,
        [string]$Message,
        [hashtable]$Data = @{}
    )
    $event = [ordered]@{
        timestamp = (Get-Date).ToString("o")
        level = $Level
        component = $Component
        message = $Message
        data = $Data
    }
    Add-Content -LiteralPath $eventsPath -Value ($event | ConvertTo-Json -Compress -Depth 6) -Encoding UTF8
}

$baselineOutLength = Get-FileLength $appOutPath
$baselineErrLength = Get-FileLength $appErrPath
$backendHash = $null

$previousState = @{
    intermind_front = "unknown"
    proxy_api = "unknown"
    api_service = "unknown"
    build_sync = "unknown"
    app_logs = "unknown"
    backend_binary = "unknown"
}
$lastAppOutLength = $baselineOutLength
$lastAppErrLength = $baselineErrLength
$cycle = 0

Add-Event -Level "INFO" -Component "monitor" -Message "Monitor started" -Data @{
    pid = $PID
    interval_seconds = $IntervalSeconds
    backend_binary_sha256 = $backendHash
}

while ($true) {
    $cycle += 1
    $now = Get-Date
    $issues = New-Object System.Collections.Generic.List[string]
    $warnings = New-Object System.Collections.Generic.List[string]

    $frontListener = Get-Listener 13024
    $backendListener = Get-Listener 28895

    $frontInfo = if ($frontListener) { Get-ProcessInfo ([int]$frontListener.OwningProcess) } else { $null }
    $backendInfo = if ($backendListener) { Get-ProcessInfo ([int]$backendListener.OwningProcess) } else { $null }

    $loginProbe = Get-HttpProbe -Name "intermind_login" -Url "http://127.0.0.1:13024/login"
    $proxyProbe = Get-HttpProbe -Name "intermind_proxy_api" -Url "http://127.0.0.1:13024/api/projects"
    $backendProbe = Get-HttpProbe -Name "api_service_auth" -Url "http://127.0.0.1:28895/api/user/model/check"

    $frontCommandOk = $frontInfo -and
        $frontInfo.name -eq "node.exe" -and
        $frontInfo.command_line -like "*InterMind*frontend*" -and
        $frontInfo.command_line -like "*13024*"
    $backendCommandOk = $backendInfo -and $backendInfo.executable

    $intermindFrontOk = $frontCommandOk -and $loginProbe.status -eq 200
    $proxyApiOk = $intermindFrontOk -and $proxyProbe.status -eq 401
    $apiServiceOk = $backendCommandOk -and $backendProbe.status -eq 401

    if (-not $intermindFrontOk) {
        $issues.Add("InterMind frontend unhealthy on 13024")
    }
    if (-not $proxyApiOk) {
        $issues.Add("InterMind /api proxy did not return expected 401")
    }
    if (-not $apiServiceOk) {
        $issues.Add("API service unhealthy on 28895")
    }
    if ($loginProbe.latency_ms -gt 5000) {
        $warnings.Add("InterMind login latency > 5s")
    }
    if ($backendProbe.latency_ms -gt 5000) {
        $warnings.Add("API service probe latency > 5s")
    }

    if ($frontInfo -and $frontInfo.working_set_mb -gt 1500) {
        $warnings.Add("InterMind process memory > 1.5 GiB")
    }
    if ($frontInfo -and $frontInfo.working_set_mb -gt 2500) {
        $issues.Add("InterMind process memory > 2.5 GiB")
    }
    if ($backendInfo -and $backendInfo.working_set_mb -gt 3000) {
        $warnings.Add("API service memory > 3 GiB")
    }

    if (-not $backendExe -and $backendInfo -and $backendInfo.executable) {
        $backendExe = $backendInfo.executable
    }
    $backendProcessCount = if ($backendInfo) { 1 } else { 0 }
    if ($backendProcessCount -ne 1) {
        $issues.Add("Expected one API service process, found $backendProcessCount")
    }

    $buildSynced = $true
    if (-not (Test-Path -LiteralPath $buildIdPath)) {
        $buildSynced = $false
        $issues.Add("Production BUILD_ID is missing")
    }
    else {
        $buildTime = (Get-Item -LiteralPath $buildIdPath).LastWriteTimeUtc
        $newestSource = Get-ChildItem -LiteralPath (Join-Path $frontendDir "src") -Recurse -File |
            Sort-Object LastWriteTimeUtc -Descending |
            Select-Object -First 1
        if ($newestSource -and $newestSource.LastWriteTimeUtc -gt $buildTime.AddSeconds(2)) {
            $buildSynced = $false
            $warnings.Add("Frontend source is newer than production build")
        }
    }

    $currentOutLength = Get-FileLength $appOutPath
    $currentErrLength = Get-FileLength $appErrPath
    $logsOk = $true
    if ($currentErrLength -gt $lastAppErrLength) {
        $logsOk = $false
        $warnings.Add("InterMind stderr log grew by $($currentErrLength - $lastAppErrLength) bytes")
    }
    if ($currentOutLength -gt $lastAppOutLength + 20000) {
        $warnings.Add("InterMind stdout log grew by $($currentOutLength - $lastAppOutLength) bytes")
    }
    $lastAppOutLength = $currentOutLength
    $lastAppErrLength = $currentErrLength

    $binaryOk = $true
    if (($cycle -eq 1) -or (($cycle % 20) -eq 0)) {
        if (-not $backendExe -or -not (Test-Path -LiteralPath $backendExe)) {
            $binaryOk = $false
            $issues.Add("API service executable is missing")
        }
        else {
            $currentHash = (Get-FileHash -LiteralPath $backendExe -Algorithm SHA256).Hash.ToLowerInvariant()
            if (-not $backendHash) {
                $backendHash = $currentHash
            }
            elseif ($currentHash -ne $backendHash) {
                $binaryOk = $false
                $issues.Add("API service executable hash changed while running")
            }
        }
    }

    $currentState = @{
        intermind_front = if ($intermindFrontOk) { "ok" } else { "failed" }
        proxy_api = if ($proxyApiOk) { "ok" } else { "failed" }
        api_service = if ($apiServiceOk) { "ok" } else { "failed" }
        build_sync = if ($buildSynced) { "ok" } else { "warning" }
        app_logs = if ($logsOk) { "ok" } else { "warning" }
        backend_binary = if ($binaryOk) { "ok" } else { "failed" }
    }

    foreach ($component in $currentState.Keys) {
        if ($currentState[$component] -ne $previousState[$component]) {
            $level = if ($currentState[$component] -eq "ok") { "INFO" } else { "ALERT" }
            $message = if ($currentState[$component] -eq "ok") {
                "Component recovered or is healthy"
            }
            else {
                "Component state changed to $($currentState[$component])"
            }
            Add-Event -Level $level -Component $component -Message $message -Data @{
                previous = $previousState[$component]
                current = $currentState[$component]
                issues = @($issues)
                warnings = @($warnings)
            }
            $previousState[$component] = $currentState[$component]
        }
        elseif ($currentState[$component] -ne "ok" -and (($cycle % 4) -eq 0)) {
            Add-Event -Level "ALERT" -Component $component -Message "Persistent unhealthy state" -Data @{
                current = $currentState[$component]
                issues = @($issues)
                warnings = @($warnings)
            }
        }
    }

    $status = [ordered]@{
        timestamp = $now.ToString("o")
        cycle = $cycle
        interval_seconds = $IntervalSeconds
        status = if ($issues.Count -eq 0) { "healthy" } else { "unhealthy" }
        issues = @($issues)
        warnings = @($warnings)
        checks = [ordered]@{
            intermind_front = $currentState.intermind_front
            proxy_api = $currentState.proxy_api
            api_service = $currentState.api_service
            build_sync = $currentState.build_sync
            app_logs = $currentState.app_logs
            backend_binary = $currentState.backend_binary
            backend_process_count = $backendProcessCount
        }
        processes = [ordered]@{
            intermind_front = $frontInfo
            api_service = $backendInfo
        }
        probes = [ordered]@{
            intermind_login = $loginProbe
            intermind_proxy_api = $proxyProbe
            api_service_auth = $backendProbe
        }
        logs = [ordered]@{
            app_stdout_bytes = $currentOutLength
            app_stderr_bytes = $currentErrLength
        }
        backend_binary_sha256 = $backendHash
    }

    $statusJson = $status | ConvertTo-Json -Depth 8
    [System.IO.File]::WriteAllText($statusPath, $statusJson, $utf8NoBom)

    $sample = $status | ConvertTo-Json -Compress -Depth 8
    Add-Content -LiteralPath $samplesPath -Value $sample -Encoding UTF8
    if ((Get-FileLength $samplesPath) -gt 5242880) {
        $rotated = "$samplesPath.1"
        if (Test-Path -LiteralPath $rotated) {
            Remove-Item -LiteralPath $rotated -Force
        }
        Move-Item -LiteralPath $samplesPath -Destination $rotated -Force
    }

    Start-Sleep -Seconds $IntervalSeconds
}
