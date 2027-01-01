# Shared functions only. Do not forward native output, error objects or paths.
$projectRoot = [IO.Path]::GetFullPath((Join-Path $PSScriptRoot '..\..'))

function Get-AcceptanceOS {
    $os = Get-CimInstance -ClassName Win32_OperatingSystem -Property Version,ProductType
    $version = [version]$os.Version
    $arch = [Runtime.InteropServices.RuntimeInformation]::OSArchitecture
    [pscustomobject]@{
        Version = $version.ToString()
        Arch = $arch.ToString()
        Supported = ($os.ProductType -eq 1 -and $version.Major -eq 10 -and
            $version.Build -ge 22000 -and $arch -eq 'X64' -and [Environment]::Is64BitProcess)
    }
}

function Test-LocalPath {
    param([string]$Path, [switch]$AllowMissing)
    # Only normal absolute paths on fixed disks. Inspect each existing ancestor.
    if ($Path -notmatch '^[a-z]:\\[^:*?"<>|/]+$' -or $Path -match '[. ](\\|$)') { return $false }
    $drive = [IO.DriveInfo]::new($Path.Substring(0, 3))
    if ($drive.DriveType -ne 'Fixed') { return $false }
    $part = $drive.RootDirectory.FullName
    foreach ($name in $Path.Substring(3).TrimEnd('\').Split('\')) {
        if (!$name) { return $false }
        $part = Join-Path $part $name
        try { $attrs = [IO.File]::GetAttributes($part) }
        catch [IO.FileNotFoundException] { return [bool]$AllowMissing }
        catch [IO.DirectoryNotFoundException] { return [bool]$AllowMissing }
        if ($attrs -band [IO.FileAttributes]::ReparsePoint) { return $false }
    }
    return $true
}

function Get-SessionBaseline {
    $local = [Environment]::GetFolderPath('LocalApplicationData')
    if (!$local) { throw 'local_data_unavailable' }
    $root = Join-Path $local 'juejuncn_vpn'
    $journal = Join-Path $root 'state\proxy-transaction.json'
    $tunJournal = Join-Path $root 'state\tun-transaction.json'
    $pending = Join-Path $projectRoot 'bin\sysproxyreal'
    $processes = @(Get-Process | Where-Object { $_.ProcessName -in 'juejuncn_vpn','smoke','sing-box','xray','Throne','ThroneCore' })
    [pscustomobject]@{
        ClientFound = ($processes.Count -gt 0)
        Pending = (!(Test-LocalPath $journal -AllowMissing) -or (Test-Path -LiteralPath $journal) -or
            !(Test-LocalPath $tunJournal -AllowMissing) -or (Test-Path -LiteralPath $tunJournal) -or
            !(Test-LocalPath $pending -AllowMissing) -or (Test-Path -LiteralPath $pending))
    }
}

function Get-ProxyTestSummary {
    param([string]$Report, [int]$Code, [string]$TestName)
    $result = @{ Status = 'FAIL'; Reason = 'test_or_tool_error'; Exit = 1 }
    if ($Code -ne 0 -or $Report -notmatch '(?m)^ok\s+\S+/internal/platform/sysproxy\s') {
        if ($Report -match 'journal retained|journal not removed|previous run pending') {
            $result.Reason = 'review_recovery_record'
        } elseif ($Report -match 'fallback recovery|restore failed|original equality=false') {
            $result.Reason = 'restore_failed'
        } elseif ($Report -match 'test window exceeded') {
            $result.Reason = 'window_exceeded'
        } elseif ($Report -match 'read-only WinINet query failed') {
            $result.Reason = 'read_failed'
        }
        return $result
    }
    if ($Report -match "(?m)^--- SKIP: $TestName ") {
        $reason = 'guard'
        if ($Report -match 'read-only guard: (pac_configured|policy_locked|auto_detect_or_auth_unsupported|irreversible_state|unsupported_platform|invalid_target); no write') {
            $reason = $Matches[1]
        } elseif ($Report -match 'not a clean direct connection') {
            $reason = 'not_clean_direct'
        } elseif ($Report -match 'preflight changed') {
            $reason = 'preflight_changed'
        } elseif ($Report -match 'reserved test port|target unavailable') {
            $reason = 'target_unavailable'
        }
        return @{ Status = 'SKIP'; Reason = $reason; Exit = 2 }
    }
    if ($Report -match "(?m)^--- PASS: $TestName ") {
        if ($TestName -eq 'TestWindowsRealPreflight' -and
            $Report -match 'read-only direct connection verified; no write') {
            return @{ Status = 'PASS'; Reason = 'clean_direct'; Exit = 0 }
        }
        if ($TestName -eq 'TestWindowsRealRoundTrip' -and
            $Report -match 'takeover equality=true, original equality=true, journal removed=true') {
            return @{ Status = 'PASS'; Reason = 'takeover_verified_restore_verified_journal_removed'; Exit = 0 }
        }
    }
    return $result
}

function Invoke-ProxyTest {
    param([switch]$ReadOnly)
    $testName = if ($ReadOnly) { 'TestWindowsRealPreflight' } else { 'TestWindowsRealRoundTrip' }
    $go = (Get-Command go.exe -CommandType Application -ErrorAction Stop | Select-Object -First 1).Source
    Push-Location -LiteralPath $projectRoot
    try {
        # PowerShell 5.1 wraps stderr as error records. Capture both streams privately.
        $ErrorActionPreference = 'Continue'
        $lines = & $go test ./internal/platform/sysproxy -run "^$testName$" -tags sysproxyreal -count=1 -v 2>&1
        $code = $LASTEXITCODE
    } finally {
        Pop-Location
    }
    return Get-ProxyTestSummary ($lines -join [Environment]::NewLine) $code $testName
}
