#Requires -Version 5.1
[CmdletBinding()]
param(
    [string]$ThronePath,
    [switch]$ProbeThrone
)

$ErrorActionPreference = 'Stop'
$script:blocked = $false

function Write-Check([string]$Name, [bool]$OK, [string]$Summary) {
    if (!$OK) { $script:blocked = $true }
    Write-Output ("{0} ok={1} {2}" -f $Name, $OK, $Summary)
}

function Test-WebViewRuntime {
    $clients = 'HKLM:\SOFTWARE\WOW6432Node\Microsoft\EdgeUpdate\Clients',
        'HKLM:\SOFTWARE\Microsoft\EdgeUpdate\Clients', 'HKCU:\SOFTWARE\Microsoft\EdgeUpdate\Clients'
    foreach ($key in $clients) {
        if (!(Test-Path -LiteralPath $key)) { continue }
        foreach ($entry in (Get-ChildItem -LiteralPath $key)) {
            $version = [string]$entry.GetValue('pv')
            if ($entry.GetValue('name') -notmatch 'WebView2' -or $version -notmatch '^[1-9]\d*(\.\d+){3}$') { continue }
            foreach ($folder in 'ProgramFilesX86','ProgramFiles','LocalApplicationData') {
                $root = [Environment]::GetFolderPath($folder)
                if ($root -and [IO.File]::Exists((Join-Path $root "Microsoft\EdgeWebView\Application\$version\msedgewebview2.exe"))) {
                    return $true
                }
            }
        }
    }
    return $false
}

function Invoke-LocalProbe([string]$File, [string]$Arguments, [string]$Directory) {
    # Never inherit the console for probe output. Only invoke a tool or a
    # specifically authorised Throne probe, never the desktop or daemon.
    $p = [Diagnostics.Process]::new()
    try {
        $p.StartInfo.FileName = $File
        $p.StartInfo.WorkingDirectory = $Directory
        $p.StartInfo.Arguments = $Arguments
        $p.StartInfo.CreateNoWindow = $true
        $p.StartInfo.UseShellExecute = $false
        $p.StartInfo.RedirectStandardOutput = $true
        $p.StartInfo.RedirectStandardError = $true
        if (!$p.Start()) { throw 'probe_not_started' }
        $stdout = $p.StandardOutput.ReadToEndAsync()
        $stderr = $p.StandardError.ReadToEndAsync()
        if (!$p.WaitForExit(15000)) {
            $p.Kill()
            throw 'probe_timeout'
        }
        if (!$stdout.Wait(1000) -or !$stderr.Wait(1000)) { throw 'probe_output_timeout' }
        if ($stdout.Result.Length -gt 65536 -or $stderr.Result.Length -gt 65536) { throw 'probe_overflow' }
        return @{ Code = $p.ExitCode; Out = $stdout.Result; Err = $stderr.Result }
    } finally {
        $p.Dispose()
    }
}

function Write-ToolVersion([string]$Name, [string]$Argument, [string]$Pattern) {
    $tool = Get-Command "$Name.exe" -CommandType Application -ErrorAction SilentlyContinue | Select-Object -First 1
    if (!$tool) {
        Write-Check $Name $false 'missing'
        return
    }
    try {
        # Resolve Go's selected toolchain against the project's go.mod.
        $result = Invoke-LocalProbe $tool.Source $Argument $projectRoot
        if ($result.Code -eq 0 -and ($result.Out + [Environment]::NewLine + $result.Err) -match '(?m)^(?:go version go|git version |gh version |v?)(\d{1,4}\.\d{1,4}\.\d{1,4})\b') {
            $version = $Matches[1]
            Write-Check $Name ($version -match $Pattern) "version=$version"
            return
        }
    } catch {}
    Write-Check $Name $false 'version_unknown'
}

function Write-ThroneChecks([string]$DataDir) {
    $found = @()
    foreach ($folder in 'ProgramFiles','ProgramFilesX86','LocalApplicationData') {
        $root = [Environment]::GetFolderPath($folder)
        if (!$root) { continue }
        if ($folder -eq 'LocalApplicationData') { $root = Join-Path $root 'Programs' }
        $candidate = Join-Path $root 'Throne\Throne.exe'
        if ([IO.File]::Exists($candidate) -and $candidate -notin $found) { $found += $candidate }
    }
    Write-Output ("Throne standard_candidates={0} explicit={1}" -f $found.Count, [bool]$ThronePath)
    if ($ThronePath) {
        $file = $ThronePath
    } elseif ($found.Count -eq 1) {
        $file = $found[0]
    } else {
        $reason = if ($found.Count) { 'multiple' } else { 'missing' }
        Write-Check 'Throne' $false "$reason check=not_run health=not_run"
        return
    }
    if (!(Test-LocalPath $file) -or [IO.Path]::GetFileName($file) -ine 'Throne.exe' -or ![IO.File]::Exists($file)) {
        Write-Check 'Throne' $false 'invalid_candidate'
        return
    }
    $core = Join-Path ([IO.Path]::GetDirectoryName($file)) 'ThroneCore.exe'
    if (!(Test-LocalPath $core) -or ![IO.File]::Exists($core)) {
        Write-Check 'Throne' $false 'missing_or_unsafe_core'
        return
    }
    if (!$ProbeThrone) {
        Write-Check 'Throne' $false 'verify_source_first check=not_run health=not_run'
        return
    }
    if (!(Test-LocalPath (Join-Path $DataDir 'config') -AllowMissing)) {
        Write-Check 'Throne' $false 'unsafe_data_directory'
        return
    }
    $options = ' --data-dir "' + $DataDir + '" --api-listen 127.0.0.1:9095 --restart-mode exit --no-resume'
    $directory = [IO.Path]::GetDirectoryName($file)
    $check = Invoke-LocalProbe $file ('--check' + $options) $directory
    $matchVersion = $check.Out -match '(?m)^\[(?: OK |INFO)\]\s*build:\s*Throne\s+v?1\.5\.0(?:,|\s*$)'
    $free = $check.Out -match '(?m)^\[ OK \]\s*instance: none(?: \([^\r\n]*\))?\s*$'
    $clean = $check.Code -eq 0 -and $matchVersion -and $free -and $check.Out -notmatch '(?m)^\[(FAIL|WARN)\]'
    Write-Check 'Throne --check' $clean "exit=$($check.Code) version_match=$matchVersion instance_free=$free"

    $health = Invoke-LocalProbe $file ('--health' + $options) $directory
    $state = switch ($health.Code) {
        2 { 'no_answer' }
        1 { 'not_ready' }
        0 {
            $body = $health.Out | ConvertFrom-Json
            if ($body.ok -eq $true -and $body.ready -eq $true -and $body.api -eq 'listening') {
                'ready'
            } else { 'not_ready' }
        }
        default { 'unknown' }
    }
    # This is a PRE-launch gate. A listening instance needs an ownership check.
    Write-Check 'Throne --health' ($free -and $health.Code -eq 2) "exit=$($health.Code) state=$state"
}

Write-Output 'Pre-launch only. Use an isolated Windows 11 x64 account/VM with a snapshot and test data.'
try {
    . (Join-Path $PSScriptRoot 'Acceptance.Common.ps1')
    $os = Get-AcceptanceOS
    Write-Check 'Windows' $os.Supported "version=$($os.Version) arch=$($os.Arch)"
    try {
        Write-Check 'WebView2' (Test-WebViewRuntime) 'runtime'
    } catch {
        Write-Check 'WebView2' $false 'runtime_unknown'
    }
    Write-ToolVersion go version '^1\.26\.'
    Write-ToolVersion node --version '^24\.'
    Write-ToolVersion wails3 version '^3\.0\.0$'
    Write-ToolVersion git --version '.'
    Write-ToolVersion gh --version '.'

    try {
        $proxy = Invoke-ProxyTest -ReadOnly
        Write-Check 'WinINet' ($proxy.Exit -eq 0) "clean_direct=$($proxy.Exit -eq 0) result=$($proxy.Status) reason=$($proxy.Reason)"
    } catch {
        Write-Check 'WinINet' $false 'clean_direct=False result=FAIL reason=preflight_unavailable'
    }
    $baseline = Get-SessionBaseline
    Write-Check 'Clients' (!$baseline.ClientFound) "present=$($baseline.ClientFound)"
    Write-Check 'Recovery' (!$baseline.Pending) "pending=$($baseline.Pending)"
    Write-ThroneChecks $baseline.DataDir
} catch {
    Write-Check 'Preflight' $false 'check_unavailable'
}
if ($script:blocked) {
    Write-Output 'BLOCKED Read-only review only. Do not change system settings to pass this gate.'
    exit 1
}
Write-Output 'READY Verify isolation and obtain consent for each real action.'
exit 0
