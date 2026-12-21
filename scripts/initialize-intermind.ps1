[CmdletBinding()]
param(
    [string]$SharedSecretsPath = 'D:\Liuhongyu\others\miashiba\deploy-opt123-20261219\runtime\secrets\opt123-secrets.json'
)

Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'
. (Join-Path $PSScriptRoot 'intermind-common.ps1')

$SharedPorts = [ordered]@{
    mysql  = 23316
    ollama = 21434
    milvus = 29530
}
foreach ($Entry in $SharedPorts.GetEnumerator()) {
    $Listener = Get-InterMindListeners -Port $Entry.Value | Select-Object -First 1
    if (-not $Listener) {
        throw "Shared dependency '$($Entry.Key)' is not listening on loopback port $($Entry.Value). Start the existing shared infrastructure first; initialization will not modify it."
    }
    Assert-InterMindLoopback -Port $Entry.Value -Label "shared $($Entry.Key)"
}
if (-not (Test-Path -LiteralPath $SharedSecretsPath -PathType Leaf)) {
    throw "Existing MySQL/Milvus root secret file is missing: $SharedSecretsPath"
}
foreach ($Existing in @(
    $script:InterMindBackendConfig,
    $script:InterMindBackendEnv,
    $script:InterMindSecretsFile,
    $script:InterMindRedisConf
)) {
    if (Test-Path -LiteralPath $Existing) {
        throw "InterMind runtime already exists or is partially initialized ($Existing). Refusing to overwrite."
    }
}

$MysqlBin = 'D:\Liuhongyu\others\miashiba\deploy-opt123-20261219\tools\mysql\bin'
$Mysql = Join-Path $MysqlBin 'mysql.exe'
if (-not (Test-Path -LiteralPath $Mysql -PathType Leaf)) {
    throw "MySQL client is missing: $Mysql"
}
foreach ($Directory in @(
    $script:InterMindLogs,
    $script:InterMindPids,
    $script:InterMindSecretsDir,
    $script:InterMindRedisDir,
    $script:InterMindRedisData,
    (Join-Path $script:InterMindRuntime 'mysql'),
    (Join-Path $script:InterMindRuntime 'bin')
)) {
    [System.IO.Directory]::CreateDirectory($Directory) | Out-Null
}

$SharedSecrets = Get-Content -LiteralPath $SharedSecretsPath -Raw -Encoding UTF8 | ConvertFrom-Json
$MysqlRootPassword = [string]$SharedSecrets.mysql_root_password
if (-not $MysqlRootPassword) {
    throw 'Existing MySQL root credential is unavailable.'
}

$RootCnf = Join-Path $script:InterMindSecretsDir '.mysql-root-bootstrap.cnf'
$AppCnf = Join-Path $script:InterMindRuntime 'mysql\app.cnf'
$BootstrapSql = Join-Path $script:InterMindSecretsDir '.bootstrap.sql'
$InitSchemaSql = Join-Path $script:InterMindSecretsDir '.init-schema.sql'

function Invoke-MySqlFile {
    param(
        [string]$ConfigFile,
        [string]$SqlFile,
        [string]$Name,
        [string[]]$ExtraArguments = @()
    )
    $OutPath = Join-Path $script:InterMindLogs "mysql-$Name.stdout.log"
    $ErrPath = Join-Path $script:InterMindLogs "mysql-$Name.stderr.log"
    $Arguments = @("--defaults-extra-file=$ConfigFile", '--batch') + $ExtraArguments
    $Process = Start-Process -FilePath $Mysql -ArgumentList $Arguments `
        -WorkingDirectory $MysqlBin -WindowStyle Hidden -Wait -PassThru `
        -RedirectStandardInput $SqlFile `
        -RedirectStandardOutput $OutPath `
        -RedirectStandardError $ErrPath
    if ($Process.ExitCode -ne 0) {
        throw "MySQL command '$Name' failed with exit code $($Process.ExitCode)."
    }
    return $OutPath
}

try {
    $RootCnfText = @"
[client]
host=127.0.0.1
port=23316
protocol=TCP
user=root
password=$MysqlRootPassword
"@
    Write-InterMindTextFile -Path $RootCnf -Text $RootCnfText -Protect

    $PrecheckSql = Join-Path $script:InterMindSecretsDir '.precheck.sql'
    Write-InterMindTextFile -Path $PrecheckSql -Text @"
SELECT COUNT(*) FROM information_schema.schemata WHERE schema_name='intermind';
SELECT @@server_uuid;
"@
    $PrecheckOut = Invoke-MySqlFile -ConfigFile $RootCnf -SqlFile $PrecheckSql `
        -Name 'intermind-precheck' -ExtraArguments @('--skip-column-names')
    $PrecheckLines = @(Get-Content -LiteralPath $PrecheckOut -Encoding UTF8 |
        ForEach-Object { $_.Trim() } | Where-Object { $_ })
    if ($PrecheckLines.Count -ne 2 -or $PrecheckLines[0] -ne '0' -or
        $PrecheckLines[1] -notmatch '^[0-9a-fA-F-]{36}$') {
        throw 'The independent intermind schema is not absent or MySQL server identity is invalid.'
    }
    $MysqlServerUuid = $PrecheckLines[1]

    $Secrets = [ordered]@{
        mysql_app_password        = New-InterMindRandomHex -Bytes 32
        redis_password            = New-InterMindRandomHex -Bytes 32
        jwt_secret                = New-InterMindRandomHex -Bytes 48
        user_model_api_key_secret = New-InterMindRandomHex -Bytes 16
        milvus_app_password       = New-InterMindRandomHex -Bytes 32
    }
    $MysqlAppUser = 'opt123_intermind_app'
    $BootstrapSqlText = @"
CREATE DATABASE ``intermind`` CHARACTER SET utf8mb4 COLLATE utf8mb4_0900_ai_ci;
CREATE USER '$MysqlAppUser'@'127.0.0.1' IDENTIFIED BY '$($Secrets.mysql_app_password)';
CREATE USER '$MysqlAppUser'@'localhost' IDENTIFIED BY '$($Secrets.mysql_app_password)';
GRANT ALL PRIVILEGES ON ``intermind``.* TO '$MysqlAppUser'@'127.0.0.1';
GRANT ALL PRIVILEGES ON ``intermind``.* TO '$MysqlAppUser'@'localhost';
FLUSH PRIVILEGES;
"@
    Write-InterMindTextFile -Path $BootstrapSql -Text $BootstrapSqlText -Protect
    Invoke-MySqlFile -ConfigFile $RootCnf -SqlFile $BootstrapSql -Name 'intermind-bootstrap' | Out-Null

    $AppCnfText = @"
[client]
host=127.0.0.1
port=23316
protocol=TCP
user=$MysqlAppUser
password=$($Secrets.mysql_app_password)
database=intermind
"@
    Write-InterMindTextFile -Path $AppCnf -Text $AppCnfText -Protect

    $InitSqlPath = Join-Path $script:InterMindBackendDir 'deploy\init.sql'
    if (-not (Test-Path -LiteralPath $InitSqlPath -PathType Leaf)) {
        throw "Backend init SQL is missing: $InitSqlPath"
    }
    $InitSqlText = [System.IO.File]::ReadAllText($InitSqlPath)
    $InitSqlText = [regex]::Replace($InitSqlText, '(?im)^\s*CREATE\s+DATABASE\b[^\r\n]*\r?\n?', '')
    $InitSqlText = [regex]::Replace($InitSqlText, '(?im)^\s*USE\s+`?interview_agent`?\s*;\s*\r?\n?', '')
    Write-InterMindTextFile -Path $InitSchemaSql -Text $InitSqlText -Protect
    Invoke-MySqlFile -ConfigFile $AppCnf -SqlFile $InitSchemaSql -Name 'schema-init' | Out-Null

    # Opt78 init.sql already contains the 20261123_bug01 fix. Down migrations
    # are intentionally not applied to a fresh isolated schema.
    $AppliedMigrations = @(
        '20261128_optimization01_state_v1.up.sql',
        'optimization01_stage58_verification.sql',
        'optimization02_project_v1.up.sql',
        'optimization02_project_topics_v1.up.sql',
        'optimization02_interview_plans_v1.up.sql',
        'optimization02_question_bases_v1.up.sql'
    )
    foreach ($Migration in $AppliedMigrations) {
        $MigrationPath = Join-Path $script:InterMindRoot "migrations\$Migration"
        if (-not (Test-Path -LiteralPath $MigrationPath -PathType Leaf)) {
            throw "Required Opt78 migration is missing: $MigrationPath"
        }
        Invoke-MySqlFile -ConfigFile $AppCnf -SqlFile $MigrationPath `
            -Name ("migration-" + ($Migration -replace '\.sql$', '')) | Out-Null
    }

    $ConfigTemplate = Join-Path $script:InterMindRoot 'config\config.template.yaml'
    Write-InterMindTextFile -Path $script:InterMindBackendConfig `
        -Text ([System.IO.File]::ReadAllText($ConfigTemplate)) -Protect
    $BackendEnvText = @"
MIANSHI_OPT1_MODE=core
MIANSHI_OPT1_DB_SERVER_UUID=$MysqlServerUuid
USER_MODEL_API_KEY_SECRET=$($Secrets.user_model_api_key_secret)
OPT123_PRIVATE_MILVUS_PASSWORD=$($Secrets.milvus_app_password)
INTERMIND_DB_PASSWORD=$($Secrets.mysql_app_password)
INTERMIND_REDIS_PASSWORD=$($Secrets.redis_password)
INTERMIND_JWT_SECRET=$($Secrets.jwt_secret)
"@
    Write-InterMindTextFile -Path $script:InterMindBackendEnv -Text $BackendEnvText -Protect

    $RedisDirForConfig = ($script:InterMindRedisData -replace '\\', '/')
    $RedisLogForConfig = ((Join-Path $script:InterMindLogs 'redis.log') -replace '\\', '/')
    $RedisPidForConfig = ((Join-Path $script:InterMindPids 'redis.pid') -replace '\\', '/')
    $RedisConfText = @"
bind 127.0.0.1
protected-mode yes
port 26381
requirepass $($Secrets.redis_password)
daemonize no
dir "$RedisDirForConfig"
dbfilename dump.rdb
appendonly yes
appendfilename "appendonly.aof"
appenddirname "appendonlydir"
logfile "$RedisLogForConfig"
pidfile "$RedisPidForConfig"
maxmemory 256mb
maxmemory-policy allkeys-lru
"@
    Write-InterMindTextFile -Path $script:InterMindRedisConf -Text $RedisConfText -Protect

    $SecretFileText = ($Secrets | ConvertTo-Json -Depth 4) + "`n"
    Write-InterMindTextFile -Path $script:InterMindSecretsFile -Text $SecretFileText -Protect

    & (Join-Path $PSScriptRoot 'verify-intermind-schema.ps1')

    if (-not (Test-Path -LiteralPath $script:InterMindMilvusProvisionExe -PathType Leaf)) {
        & (Join-Path $PSScriptRoot 'build-intermind.ps1') -SkipFrontend
    }
    $ProvisionOut = Join-Path $script:InterMindLogs 'milvus-provision.stdout.log'
    $ProvisionErr = Join-Path $script:InterMindLogs 'milvus-provision.stderr.log'
    $ProvisionProcess = Start-Process -FilePath $script:InterMindMilvusProvisionExe `
        -ArgumentList @(
            "--config=$script:InterMindBackendConfig",
            "--root-secrets=$SharedSecretsPath",
            "--app-secrets=$script:InterMindSecretsFile",
            '--role=intermind_private_role'
        ) `
        -WorkingDirectory $script:InterMindBackendDir -WindowStyle Hidden -Wait -PassThru `
        -RedirectStandardOutput $ProvisionOut -RedirectStandardError $ProvisionErr
    if ($ProvisionProcess.ExitCode -ne 0) {
        throw "Milvus namespace provisioning failed with exit code $($ProvisionProcess.ExitCode). See $ProvisionErr."
    }
    Get-Content -LiteralPath $ProvisionOut -Encoding UTF8 | Write-Output

    $State = [ordered]@{
        initialized_at = (Get-Date).ToString('o')
        source_baseline = 'frozen-opt78-20261221'
        mysql = [ordered]@{
            port = 23316
            schema = 'intermind'
            app_user = $MysqlAppUser
            server_uuid = $MysqlServerUuid
        }
        redis = [ordered]@{ port = 26381; database = 0 }
        backend = [ordered]@{ host = '127.0.0.1'; port = 28895 }
        frontend = [ordered]@{ host = '127.0.0.1'; port = 13024 }
        milvus = [ordered]@{
            address = '[::1]:29530'
            database = 'opt123_intermind'
            collection = 'private_code_intermind'
            user = 'opt123_intermind_rw'
            role = 'intermind_private_role'
        }
        applied_migrations = $AppliedMigrations
        intentionally_skipped = @(
            '20261123_bug01.sql (already included by deploy/init.sql)',
            '*.down.sql'
        )
    }
    Write-InterMindTextFile -Path (Join-Path $script:InterMindRuntime 'initialization-state.json') `
        -Text (($State | ConvertTo-Json -Depth 6) + "`n")

    Write-Output 'INTERMIND_INITIALIZATION=OK'
    Write-Output 'MYSQL_SCHEMA=intermind'
    Write-Output 'REDIS_PORT=26381'
    Write-Output 'BACKEND_PORT=28895'
    Write-Output 'FRONTEND_PORT=13024'
    Write-Output 'MILVUS_DATABASE=opt123_intermind'
    Write-Output 'MILVUS_COLLECTION=private_code_intermind'
}
finally {
    foreach ($TemporaryPath in @(
        $RootCnf,
        $BootstrapSql,
        $InitSchemaSql,
        (Join-Path $script:InterMindSecretsDir '.precheck.sql')
    )) {
        $Resolved = [System.IO.Path]::GetFullPath($TemporaryPath)
        $AllowedRoot = [System.IO.Path]::GetFullPath($script:InterMindSecretsDir) + '\'
        if ($Resolved.StartsWith($AllowedRoot, [System.StringComparison]::OrdinalIgnoreCase) -and
            (Test-Path -LiteralPath $Resolved)) {
            Remove-Item -LiteralPath $Resolved -Force
        }
    }
}
