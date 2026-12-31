#Requires -Version 5.1
[CmdletBinding()]
param(
    [string]$OutputDirectory,
    [switch]$Preview,
    [string]$FrontendResult = 'NOT_RUN',
    [string]$GoResult = 'NOT_RUN',
    [string]$RaceResult = 'NOT_RUN',
    [string]$SysproxyResult = 'NOT_RUN'
)

$ErrorActionPreference = 'Stop'

function Test-EvidenceDirectory([string]$Path) {
    # Caller supplies an existing empty directory. Never create a directory,
    # follow a link, accept a filename, or open an existing file for writing.
    if (!(Test-LocalPath $Path) -or ![IO.Directory]::Exists($Path)) { return $false }
    $dir = Get-Item -Force -LiteralPath $Path
    if (!$dir.Parent -or [IO.Directory]::GetFileSystemEntries($dir.FullName).Length) { return $false }
    $temp = [IO.Path]::GetTempPath().TrimEnd('\') + '\'
    $underTemp = $dir.FullName.StartsWith($temp, [StringComparison]::OrdinalIgnoreCase)
    for ($p = $dir; $null -ne $p; $p = $p.Parent) {
        if ($p.FullName -eq $projectRoot -or (Test-Path -LiteralPath (Join-Path $p.FullName '.git'))) {
            return $false
        }
        if (($p.Name -eq 'AppData' -and !$underTemp) -or
            $p.Name -match '^(\.|Windows$|Program Files|ProgramData$|OneDrive|juejuncn_vpn$|Throne$)' -or
            $p.Name -match '\.(key|pem|pfx|p12|thrbackup|log|db|zip|msi|exe)$') { return $false }
    }
    return $true
}

try {
    . (Join-Path $PSScriptRoot 'Acceptance.Common.ps1')
    if ($Preview -and $OutputDirectory) { throw 'choose_one_mode' }
    if (!$Preview -and (!$OutputDirectory -or !(Test-EvidenceDirectory $OutputDirectory))) {
        throw 'unsafe_destination'
    }
    foreach ($value in $FrontendResult,$GoResult,$RaceResult,$SysproxyResult) {
        if ($value -cnotin 'NOT_RUN','BLOCKED','SKIP','FAIL','PASS') { throw 'unknown_result' }
    }
    $os = Get-AcceptanceOS
    $exe = Join-Path $projectRoot 'bin\juejuncn_vpn.exe'
    $size = 'unknown'
    if ((Test-LocalPath $exe) -and [IO.File]::Exists($exe)) { $size = [IO.FileInfo]::new($exe).Length }
    $template = [IO.File]::ReadAllText((Join-Path $PSScriptRoot 'evidence-template.md'), [Text.Encoding]::UTF8)
    $report = $template -f [DateTime]::UtcNow.ToString('yyyy-MM-dd'), $os.Version, $os.Arch, $size,
        $FrontendResult, $GoResult, $RaceResult, $SysproxyResult
    if ($Preview) {
        Write-Output $report
        exit 0
    }
    $target = Join-Path $OutputDirectory 'acceptance.md'
    $stream = [IO.File]::Open($target, [IO.FileMode]::CreateNew, [IO.FileAccess]::Write, [IO.FileShare]::None)
    try {
        $bytes = [Text.UTF8Encoding]::new($false).GetBytes($report)
        $stream.Write($bytes, 0, $bytes.Length)
    } finally {
        $stream.Dispose()
    }
    Write-Output 'CREATED acceptance.md'
    exit 0
} catch {
    Write-Output 'BLOCKED Check result labels and supply an empty, private local directory outside any repository, or use -Preview.'
    exit 1
}
