[CmdletBinding()]
param()

Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'
. (Join-Path $PSScriptRoot 'scripts\intermind-common.ps1')

function Stop-VerifiedInterMindPort {
    param(
        [int]$Port,
        [string]$Label,
        [scriptblock]$Verifier
    )
    $Listeners = @(Get-InterMindListeners -Port $Port)
    foreach ($Listener in $Listeners) {
        $ProcessInfo = Get-InterMindProcess -ProcessId $Listener.OwningProcess
        if (-not $ProcessInfo -or -not (& $Verifier $ProcessInfo)) {
            throw "Refusing to stop unexpected $Label process $($Listener.OwningProcess) on port $Port."
        }
        Stop-Process -Id $ProcessInfo.ProcessId -Force -ErrorAction Stop
        for ($Attempt = 0; $Attempt -lt 20; $Attempt++) {
            if (-not (Get-InterMindListeners -Port $Port)) {
                break
            }
            Start-Sleep -Milliseconds 500
        }
        Write-Output "STOPPED $Label port=$Port pid=$($ProcessInfo.ProcessId)"
    }
}

Stop-VerifiedInterMindPort -Port 13024 -Label 'InterMind frontend' -Verifier {
    param($ProcessInfo)
    return $ProcessInfo -and $ProcessInfo.CommandLine -and
        $ProcessInfo.CommandLine.IndexOf($script:InterMindFrontendDir, [System.StringComparison]::OrdinalIgnoreCase) -ge 0 -and
        $ProcessInfo.CommandLine.IndexOf('13024', [System.StringComparison]::Ordinal) -ge 0
}

Stop-VerifiedInterMindPort -Port 28895 -Label 'InterMind backend' -Verifier {
    param($ProcessInfo)
    return Test-InterMindProcessPath -Process $ProcessInfo -ExpectedPath $script:InterMindBackendExe
}

$RedisExe = Resolve-InterMindRedis
Stop-VerifiedInterMindPort -Port 26381 -Label 'InterMind Redis' -Verifier {
    param($ProcessInfo)
    return (Test-InterMindProcessPath -Process $ProcessInfo -ExpectedPath $RedisExe) -and
        $ProcessInfo.CommandLine -and
        $ProcessInfo.CommandLine.IndexOf('redis.conf', [System.StringComparison]::OrdinalIgnoreCase) -ge 0
}

foreach ($PidName in @('frontend.pid', 'backend.pid', 'redis.pid')) {
    $PidPath = Join-Path $script:InterMindPids $PidName
    if (Test-Path -LiteralPath $PidPath -PathType Leaf) {
        Remove-Item -LiteralPath $PidPath -Force
    }
}

Write-Output 'Shared MySQL, Ollama, Milvus and the legacy interview deployment were not stopped.'
