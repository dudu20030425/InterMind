[CmdletBinding()]
param()
$ErrorActionPreference = 'Stop'
$Python = Get-Command python -ErrorAction Stop
& $Python.Source (Join-Path $PSScriptRoot 'scripts/local.py') status
exit $LASTEXITCODE
