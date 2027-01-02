# Windows PowerShell 5.1 x64, disposable standard-user VMware desktop only.
# Independently verify both MSI digests. Neither desktop application is launched.
[CmdletBinding()]
param(
    [Parameter(Mandatory)][string]$Previous,
    [Parameter(Mandatory)][string]$Candidate,
    [Parameter(Mandatory)][ValidatePattern('^[0-9a-fA-F]{64}$')][string]$PreviousHash,
    [Parameter(Mandatory)][ValidatePattern('^[0-9a-fA-F]{64}$')][string]$CandidateHash
)

$ErrorActionPreference = 'Stop'
Set-StrictMode -Version Latest
$identity = [Security.Principal.WindowsIdentity]::GetCurrent()
$bios = Get-ItemProperty -LiteralPath 'HKLM:\HARDWARE\DESCRIPTION\System\BIOS'
if (!$bios.SystemProductName.Contains('VMware') -or ![Environment]::Is64BitProcess -or
    ([Security.Principal.WindowsPrincipal]$identity).IsInRole([Security.Principal.WindowsBuiltinRole]::Administrator)) {
    throw 'Expected a disposable VMware desktop with a non-elevated 64-bit session.'
}
$upgrade = '{B91FA852-BDBA-4C42-B47D-8E06B5FF1AE0}'
$folder = Join-Path ([Environment]::GetFolderPath('LocalApplicationData')) 'juejuncn_vpn-app'
$program = Join-Path $folder 'juejuncn_vpn.exe'
$readme = Join-Path $folder 'README.txt'
$shortcut = Join-Path ([Environment]::GetFolderPath('Programs')) 'juejuncn VPN.lnk'
$marker = 'HKCU:\Software\juejuncn_vpn\Installer'
$installer = New-Object -ComObject WindowsInstaller.Installer
$shell = New-Object -ComObject WScript.Shell

function Read-Package([string]$Path, [string]$Hash) {
    $file = Get-Item -LiteralPath $Path
    if ($file.Extension -ne '.msi' -or (Get-FileHash -LiteralPath $file.FullName).Hash -ne $Hash) {
        throw 'Package verification failed.'
    }
    $db = $installer.OpenDatabase($file.FullName, 0)
    $values = @{}
    $view = $db.OpenView('SELECT * FROM `Property`')
    $null = $view.Execute()
    while ($row = $view.Fetch()) { $values[$row.StringData(1)] = $row.StringData(2) }
    $null = $view.Close()
    if ($values.UpgradeCode -ne $upgrade -or $values.ProductName -ne 'juejuncn VPN') {
        throw 'Unexpected product.'
    }
    [pscustomobject]@{ Path = $file.FullName; Version = $values.ProductVersion; Code = $values.ProductCode }
}

function Assert-Installation($Package, $Expected = $null) {
    $related = @($installer.RelatedProducts($upgrade))
    if (!$Package) {
        if ($related.Count -or (Test-Path -LiteralPath $shortcut) -or (Test-Path -LiteralPath $marker) -or
            ((Test-Path -LiteralPath $folder) -and @(Get-ChildItem -LiteralPath $folder -Force).Count)) {
            throw 'Unexpected installation residue.'
        }
        return
    }
    if ($related.Count -ne 1 -or $related[0] -ne $Package.Code -or $installer.ProductState($Package.Code) -ne 5 -or
        $installer.ProductInfo($Package.Code, 'VersionString') -ne $Package.Version -or
        (Get-ItemProperty -LiteralPath $marker).Version -ne $Package.Version -or
        @(Get-ChildItem -LiteralPath $folder -Force).Count -ne 2 -or
        [Diagnostics.FileVersionInfo]::GetVersionInfo($program).ProductVersion -ne $Package.Version -or
        !(Test-Path -LiteralPath $shortcut -PathType Leaf) -or $shell.CreateShortcut($shortcut).TargetPath -ne $program) {
        throw 'Installed identity mismatch.'
    }
    $hashes = (Get-FileHash -LiteralPath $program).Hash + (Get-FileHash -LiteralPath $readme).Hash
    if ($Expected -and $hashes -ne $Expected) { throw 'Payload changed.' }
    return $hashes
}

# Execute through InstallFiles, then fail before shortcuts and registration.
# The test transform keeps fault injection out of both shipping packages.
function New-FailureTransform([string]$Source, [string]$Directory) {
    $copy = Join-Path $Directory 'fault.msi'
    $mst = Join-Path $Directory 'fault.mst'
    [IO.File]::Copy($Source, $copy)
    $db = $installer.OpenDatabase($copy, 1)
    if ($db.TablePersistent('CustomAction') -eq 2) {
        $view = $db.OpenView('CREATE TABLE `CustomAction` (`Action` CHAR(72) NOT NULL, `Type` SHORT NOT NULL, `Source` CHAR(72), `Target` CHAR(0) LOCALIZABLE, `ExtendedType` LONG PRIMARY KEY `Action`)')
        $null = $view.Execute()
        $null = $view.Close()
    }
    foreach ($sql in @(
        "INSERT INTO ``CustomAction`` (``Action``, ``Type``, ``Target``) VALUES ('AcceptanceFailure', 19, 'Expected test failure')",
        "UPDATE ``InstallExecuteSequence`` SET ``Sequence`` = 4200 WHERE ``Action`` = 'InstallExecute'",
        "INSERT INTO ``InstallExecuteSequence`` (``Action``, ``Condition``, ``Sequence``) VALUES ('AcceptanceFailure', 'NOT Installed', 4210)"
    )) {
        $view = $db.OpenView($sql)
        $null = $view.Execute()
        $null = $view.Close()
    }
    $null = $db.Commit()
    $original = $installer.OpenDatabase($Source, 0)
    $null = $db.GenerateTransform($original, $mst)
    $null = $db.CreateTransformSummaryInfo($original, $mst, 0, 0)
    foreach ($object in $view,$db,$original) {
        $null = [Runtime.InteropServices.Marshal]::FinalReleaseComObject($object)
    }
    return $mst
}

# Return IDCANCEL only after the new executable is visible on disk.
# Never kill msiexec or delete payload files.
Add-Type -TypeDefinition '
using System;
using System.Diagnostics;
using System.IO;
using System.Runtime.InteropServices;
public static class InstallerProbe {
    private delegate int Handler(IntPtr ctx, uint type, IntPtr message);
    [DllImport("msi.dll")] static extern uint MsiSetInternalUI(uint level, IntPtr window);
    [DllImport("msi.dll", CharSet=CharSet.Unicode)]
    static extern IntPtr MsiSetExternalUI(Handler handler, uint filter, IntPtr ctx);
    [DllImport("msi.dll", CharSet=CharSet.Unicode)]
    static extern uint MsiInstallProduct(string path, string arguments);
    public static bool SawPayload;
    public static uint Run(string path, string args, string program, string version, bool cancel) {
        SawPayload = false;
        Handler progress = delegate(IntPtr ctx, uint type, IntPtr msg) {
            if ((type & 0xff000000) == 0x0a000000 && !SawPayload && File.Exists(program)) {
                try {
                    SawPayload = FileVersionInfo.GetVersionInfo(program).ProductVersion == version;
                    if (SawPayload && cancel) return 2;
                } catch (IOException) {}
            }
            return 0;
        };
        uint old = MsiSetInternalUI(2, IntPtr.Zero);
        MsiSetExternalUI(progress, 1 << 10, IntPtr.Zero);
        try { return MsiInstallProduct(path, "REBOOT=ReallySuppress " + args); }
        finally {
            MsiSetExternalUI(null, 0, IntPtr.Zero);
            MsiSetInternalUI(old, IntPtr.Zero);
            GC.KeepAlive(progress);
        }
    }
}'

function Invoke-Package($Package, [string]$Step, [uint32]$Expected, [string]$Options = '') {
    $result = [InstallerProbe]::Run($Package.Path, $Options, $program, $Package.Version, ($Expected -eq 1602))
    Write-Output "$Step,$result,$([int][InstallerProbe]::SawPayload)"
    if ($result -ne $Expected -or ($Expected -ne 0 -and ![InstallerProbe]::SawPayload)) {
        throw 'Unexpected transaction result.'
    }
}

$old = Read-Package $Previous $PreviousHash
$new = Read-Package $Candidate $CandidateHash
if ([version]$new.Version -le [version]$old.Version -or $old.Code -eq $new.Code) { throw 'Expected a major upgrade.' }
if ((Test-Path -LiteralPath $folder) -or (Get-Process -Name juejuncn_vpn -ErrorAction SilentlyContinue)) {
    throw 'Use a clean VM without an existing application.'
}
Assert-Installation $null
$work = Join-Path ([IO.Path]::GetTempPath()) ('installer-check-' + [guid]::NewGuid().ToString('N'))
$null = New-Item -ItemType Directory -Path $work
try {
    $transform = New-FailureTransform $new.Path $work
    $null = New-Item -ItemType Directory -Path $folder
    $newHashes = $null
    foreach ($mode in 'empty', 'upgrade') {
        $prior = $null
        $priorHashes = $null
        if ($mode -eq 'upgrade') {
            Invoke-Package $old 'baseline' 0
            $prior = $old
            $priorHashes = Assert-Installation $old
        }
        Invoke-Package $new "$mode-cancel" 1602
        $null = Assert-Installation $prior $priorHashes
        Invoke-Package $new "$mode-fail" 1603 ('TRANSFORMS="' + $transform + '"')
        $null = Assert-Installation $prior $priorHashes
        Invoke-Package $new "$mode-retry" 0
        $newHashes = Assert-Installation $new $newHashes
        Invoke-Package $new "$mode-remove" 0 'REMOVE=ALL'
        Assert-Installation $null
        if ($prior) {
            Invoke-Package $old 'restore' 0
            $null = Assert-Installation $old $priorHashes
            Invoke-Package $old 'cleanup' 0 'REMOVE=ALL'
            Assert-Installation $null
        }
        Write-Output "$mode-pass"
    }
} finally {
    try {
        foreach ($file in 'fault.msi','fault.mst') { [IO.File]::Delete((Join-Path $work $file)) }
        [IO.Directory]::Delete($work)
    } catch {
        Write-Warning 'Test transform still in use. Retain the test directory for inspection.'
    }
}
