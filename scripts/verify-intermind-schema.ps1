[CmdletBinding()]
param()

Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'
. (Join-Path $PSScriptRoot 'intermind-common.ps1')

$MysqlBin = 'D:\Liuhongyu\others\miashiba\deploy-opt123-20261219\tools\mysql\bin'
$Mysql = Join-Path $MysqlBin 'mysql.exe'
$AppCnf = Join-Path $script:InterMindRuntime 'mysql\app.cnf'
if (-not (Test-Path -LiteralPath $Mysql -PathType Leaf)) {
    throw "MySQL client is missing: $Mysql"
}
if (-not (Test-Path -LiteralPath $AppCnf -PathType Leaf)) {
    throw "InterMind MySQL app configuration is missing: $AppCnf"
}

[System.IO.Directory]::CreateDirectory($script:InterMindLogs) | Out-Null
$SqlPath = Join-Path $script:InterMindRuntime 'mysql\schema-verification.sql'
$OutPath = Join-Path $script:InterMindLogs 'schema-verification.stdout.log'
$ErrPath = Join-Path $script:InterMindLogs 'schema-verification.stderr.log'
$RequiredTables = @(
    'user',
    'user_model',
    'interview_record',
    'interview_dialogues',
    'interview_evaluation',
    'answer_report',
    'resume',
    'prediction_record',
    'prediction_question',
    'interview_state_sessions',
    'interview_question_publications',
    'interview_assessment_runs',
    'interview_state_events',
    'interview_verification_details',
    'opt2_projects',
    'opt2_project_versions',
    'opt2_project_files',
    'opt2_symbols',
    'opt2_occurrences',
    'opt2_chunks',
    'opt2_import_jobs',
    'opt2_project_topics',
    'opt2_interview_plans',
    'opt2_question_bases'
)
$QuotedTables = ($RequiredTables | ForEach-Object { "'$_'" }) -join ','
$Sql = @"
SELECT DATABASE();
SELECT COUNT(*) FROM information_schema.tables WHERE table_schema='intermind' AND table_type='BASE TABLE' AND table_name IN ($QuotedTables);
SELECT COUNT(*) FROM information_schema.referential_constraints WHERE constraint_schema='intermind' AND table_name='interview_question_publications' AND referenced_table_name='interview_assessment_runs' AND delete_rule='RESTRICT' AND constraint_name IN ('fk_publication_source','fk_publication_canonical','fk_publication_terminal');
SELECT COUNT(*) FROM information_schema.columns WHERE table_schema='intermind' AND table_name='interview_verification_details';
SELECT COUNT(*) FROM information_schema.referential_constraints WHERE constraint_schema='intermind' AND table_name='interview_verification_details' AND referenced_table_name='interview_assessment_runs' AND constraint_name='fk_verification_run';
SELECT COALESCE(GROUP_CONCAT(COLUMN_NAME ORDER BY SEQ_IN_INDEX), '') FROM information_schema.statistics WHERE table_schema='intermind' AND table_name='interview_dialogues' AND index_name='uq_dialogue_question' AND non_unique=0;
SELECT CURRENT_USER();
SELECT @@server_uuid;
"@
Write-InterMindTextFile -Path $SqlPath -Text $Sql

$Process = Start-Process -FilePath $Mysql `
    -ArgumentList @("--defaults-extra-file=$AppCnf", '--batch', '--skip-column-names') `
    -WorkingDirectory $MysqlBin -WindowStyle Hidden -Wait -PassThru `
    -RedirectStandardInput $SqlPath `
    -RedirectStandardOutput $OutPath `
    -RedirectStandardError $ErrPath
if ($Process.ExitCode -ne 0) {
    throw "MySQL schema verification query failed with exit code $($Process.ExitCode)."
}

$Lines = @(Get-Content -LiteralPath $OutPath -Encoding UTF8 | ForEach-Object { $_.Trim() } | Where-Object { $_ })
if ($Lines.Count -ne 8 -or
    $Lines[0] -ne 'intermind' -or
    $Lines[1] -ne [string]$RequiredTables.Count -or
    $Lines[2] -ne '3' -or
    $Lines[3] -ne '8' -or
    $Lines[4] -ne '1' -or
    $Lines[5] -ne 'report_id,question_index' -or
    $Lines[6] -notlike 'opt123_intermind_app@*' -or
    $Lines[7] -notmatch '^[0-9a-fA-F-]{36}$') {
    throw "InterMind schema verification failed: $($Lines -join ' | ')"
}

Write-Output 'SCHEMA_VERIFICATION=OK'
Write-Output 'SCHEMA_NAME=intermind'
Write-Output "REQUIRED_TABLES=$($Lines[1])"
Write-Output "VERIFICATION_DETAIL_COLUMNS=$($Lines[3])"
Write-Output "VERIFICATION_FOREIGN_KEYS=$($Lines[4])"
Write-Output "DIALOGUE_UNIQUE_INDEX=$($Lines[5])"
Write-Output "MYSQL_SERVER_UUID=$($Lines[7])"
