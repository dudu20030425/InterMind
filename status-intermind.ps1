[CmdletBinding()]
param()

Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'
. (Join-Path $PSScriptRoot 'scripts\intermind-common.ps1')

$Ports = [ordered]@{
    shared_mysql         = 23316
    shared_ollama        = 21434
    shared_milvus        = 29530
    intermind_redis      = 26381
    intermind_backend    = 28895
    intermind_frontend   = 13024
    legacy_frontend_13023 = 13023
    legacy_backend_28894  = 28894
}

$CoreUp = $true
foreach ($Entry in $Ports.GetEnumerator()) {
    $Listener = Get-InterMindListeners -Port $Entry.Value | Select-Object -First 1
    if (-not $Listener) {
        Write-Output "DOWN $($Entry.Key) port=$($Entry.Value)"
        if ($Entry.Key -in @('shared_mysql', 'shared_ollama', 'shared_milvus', 'intermind_redis', 'intermind_backend', 'intermind_frontend')) {
            $CoreUp = $false
        }
        continue
    }
    $ProcessInfo = Get-InterMindProcess -ProcessId $Listener.OwningProcess
    $ProcessName = if ($ProcessInfo) { $ProcessInfo.Name } else { 'unknown' }
    Write-Output "UP $($Entry.Key) address=$($Listener.LocalAddress) port=$($Entry.Value) pid=$($Listener.OwningProcess) process=$ProcessName"
    if ($Listener.LocalAddress -notin @('127.0.0.1', '::1')) {
        Write-Output "WARN $($Entry.Key) is not bound to loopback"
        if ($Entry.Key -in @('intermind_redis', 'intermind_backend', 'intermind_frontend')) {
            $CoreUp = $false
        }
    }
}

$LoginHttp = Get-InterMindHttpStatus -Url 'http://127.0.0.1:13024/login'
$BackendHttp = Get-InterMindHttpStatus -Url 'http://127.0.0.1:28895/api/projects'
$ProxyHttp = Get-InterMindHttpStatus -Url 'http://127.0.0.1:13024/api/projects'
Write-Output "HTTP login=$LoginHttp backend_api=$BackendHttp proxy_api=$ProxyHttp"

$HealthOk = $LoginHttp -eq 200 -and $BackendHttp -ne 0 -and $BackendHttp -ne 404 -and
    $BackendHttp -lt 500 -and $ProxyHttp -ne 0 -and $ProxyHttp -ne 404 -and $ProxyHttp -lt 500
if ($CoreUp -and $HealthOk) {
    Write-Output 'INTERMIND_STATUS=READY'
    Write-Output 'ENTRY http://127.0.0.1:13024/login'
    exit 0
}

Write-Output 'INTERMIND_STATUS=DEGRADED'
exit 1
