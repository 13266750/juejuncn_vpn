#Requires -Version 5.1
[CmdletBinding()]
param([switch]$ReadOnly)

$ErrorActionPreference = 'Stop'
try {
    . (Join-Path $PSScriptRoot 'Acceptance.Common.ps1')
    if (!$ReadOnly) {
        Write-Host 'REAL WRITE: temporarily replaces the current WinINet proxy and restores it.'
        Write-Host 'Use a disposable clean Windows account/VM only. Snapshot first. No PAC, auto-detect, policy, other proxy, active client or pending recovery.'
        Write-Host 'Stop other traffic. Do not interrupt. Type ROUNDTRIP to confirm, or press Enter to cancel.'
        if ([Console]::ReadLine() -cne 'ROUNDTRIP') {
            Write-Output 'SKIP not_confirmed'
            exit 2
        }
        $baseline = Get-SessionBaseline
        if ($baseline.ClientFound -or $baseline.Pending) {
            Write-Output 'SKIP client_or_recovery_present'
            exit 2
        }
    }
    $summary = Invoke-ProxyTest -ReadOnly:$ReadOnly
    Write-Output ("{0} {1}" -f $summary.Status, $summary.Reason)
    exit $summary.Exit
} catch {
    Write-Output 'FAIL invocation_error'
    exit 1
}
