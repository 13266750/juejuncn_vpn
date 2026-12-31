# Windows PowerShell 5.1. Run through Taskfile.yml. Never launch a payload.
[CmdletBinding()]
param(
    [Parameter(Mandatory)][ValidateSet('Build','Portable','Installer')][string]$Action,
    [Parameter(Mandatory)][ValidatePattern('^\d+\.\d+\.\d+$')][string]$Version,
    [ValidateSet('amd64','arm64','386')][string]$Arch,
    [string]$WixBin
)

Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'
$root = (Get-Item -LiteralPath $PSScriptRoot).Parent.Parent.FullName
$exe = 'juejuncn_vpn.exe'
$title = 'juejuncn VPN'
$binary = Join-Path $root "bin/$exe"
$utf8 = [Text.UTF8Encoding]::new($false, $true)
$prefix = "juejuncn_vpn-$Version-windows-amd64"
$dist = Join-Path $root 'dist'
$work = Join-Path ([IO.Path]::GetTempPath()) ("juejuncn-build-" + [Guid]::NewGuid().ToString('N'))

function Build-Desktop {
    if (!$Arch) { throw 'Missing native architecture.' }
    $syso = Join-Path $root "candidate_windows_$Arch.syso"
    $info = @{
        fixed = @{ file_version = "$Version.0"; product_version = "$Version.0" }
        info = @{ '0409' = @{
            ProductName = $title; FileDescription = $title; OriginalFilename = $exe
            ProductVersion = $Version; FileVersion = "$Version.0"; InternalName = 'juejuncn_vpn'
        }}
    }
    [IO.File]::WriteAllText("$work/info.json", ($info | ConvertTo-Json -Depth 5), $utf8)
    $xml = [IO.File]::ReadAllText("$PSScriptRoot/app.manifest", $utf8)
    [IO.File]::WriteAllText("$work/app.manifest", $xml.Replace('@VERSION@', $Version), $utf8)

    # A plain neutral tile, without a third-party logo or a product mark.
    Add-Type -AssemblyName System.Drawing
    $bitmap = [Drawing.Bitmap]::new(256, 256)
    $graphics = [Drawing.Graphics]::FromImage($bitmap)
    try {
        $graphics.Clear([Drawing.Color]::SlateGray)
        $bitmap.Save("$work/placeholder.png", [Drawing.Imaging.ImageFormat]::Png)
    } finally {
        $graphics.Dispose()
        $bitmap.Dispose()
    }
    wails3 generate icons -input "$work/placeholder.png" -windowsfilename "$work/icon.ico" -macfilename "$work/icon.icns"
    if ($LASTEXITCODE) { throw 'Icon generation failed.' }
    wails3 generate syso -arch $Arch -icon "$work/icon.ico" -manifest "$work/app.manifest" -info "$work/info.json" -out "$work/app.syso"
    if ($LASTEXITCODE) { throw 'Resource generation failed.' }

    # Fail on an existing resource instead of removing another build's file.
    [IO.File]::Copy("$work/app.syso", $syso, $false)
    try {
        go build -tags production -trimpath -buildvcs=false -ldflags="-H windowsgui -s -w" -o "bin/$exe" .
        if ($LASTEXITCODE) { throw 'Desktop build failed.' }
    } finally {
        [IO.File]::Delete($syso)
    }
    $meta = [Diagnostics.FileVersionInfo]::GetVersionInfo($binary)
    if ($meta.ProductName -ne $title -or $meta.ProductVersion -ne $Version -or
        $meta.FileVersion -ne "$Version.0" -or $meta.OriginalFilename -ne $exe) {
        throw 'Unexpected version resource.'
    }
    Write-Output ("{0} {1} ({2} bytes)" -f $exe, $Version, (Get-Item -LiteralPath $binary).Length)
}

function Get-Digest([string]$File) {
    return (Get-FileHash -LiteralPath $File -Algorithm SHA256).Hash.ToLowerInvariant()
}

function New-Portable([string]$File) {
    Add-Type -AssemblyName System.IO.Compression
    Add-Type -AssemblyName System.IO.Compression.FileSystem
    $zip = [IO.Compression.ZipFile]::Open($File, [IO.Compression.ZipArchiveMode]::Create)
    try {
        foreach ($name in $payload) {
            $entry = $zip.CreateEntry($name)
            $entry.LastWriteTime = [DateTimeOffset]::new(2000, 1, 1, 0, 0, 0, [TimeSpan]::Zero)
            $source = [IO.File]::OpenRead("$work/$name")
            try {
                $stream = $entry.Open()
                try { $source.CopyTo($stream) } finally { $stream.Dispose() }
            } finally { $source.Dispose() }
        }
    } finally { $zip.Dispose() }

    $zip = [IO.Compression.ZipFile]::OpenRead($File)
    try {
        if ($zip.Entries.Count -ne $payload.Count) { throw 'Unexpected ZIP entry count.' }
        foreach ($name in $payload) {
            $entry = $zip.GetEntry($name)
            if (!$entry) { throw "Missing $name." }
            [IO.Compression.ZipFileExtensions]::ExtractToFile($entry, "$work/test-$name")
            if ((Get-Digest "$work/test-$name") -ne (Get-Digest "$work/$name")) {
                throw "Invalid ZIP content for $name."
            }
            Write-Output ("Verified {0} ({1} bytes)" -f $name, $entry.Length)
        }
    } finally { $zip.Dispose() }
}

function New-Installer([string]$File) {
    if (!$WixBin) { throw 'Provide a trusted directory of WiX 3.14.1 tools.' }
    foreach ($tool in 'candle.exe','light.exe','dark.exe') {
        $path = (Get-Item -LiteralPath (Join-Path $WixBin $tool)).FullName
        if ([Diagnostics.FileVersionInfo]::GetVersionInfo($path).FileVersion -notlike '3.14.1.*') {
            throw 'Expected WiX 3.14.1.'
        }
    }
    & "$WixBin/candle.exe" -nologo -arch x64 "-dAppVersion=$Version" "-dPayload=$work" -out "$work/ui.wixobj" "$PSScriptRoot/installer.wxs"
    if ($LASTEXITCODE) { throw 'WiX compilation failed.' }
    # ICE checks require the installer service. Leave them to a disposable Windows runner.
    & "$WixBin/light.exe" -nologo -sval -spdb -out $File "$work/ui.wixobj"
    if ($LASTEXITCODE -or !(Test-Path -LiteralPath $File -PathType Leaf)) { throw 'WiX linking failed.' }

    # Unpack only the MSI just linked. Never invoke msiexec or run the application.
    & "$WixBin/dark.exe" -nologo -x "$work/extracted" -o "$work/unpacked.wxs" $File
    if ($LASTEXITCODE) { throw 'WiX extraction failed.' }
    $entries = @(Get-ChildItem -LiteralPath "$work/extracted" -Recurse -File -Force)
    if ($entries.Count -ne 2 -or
        (Get-Digest "$work/extracted/File/DesktopExe") -ne (Get-Digest "$work/$exe") -or
        (Get-Digest "$work/extracted/File/Readme") -ne (Get-Digest "$work/README.txt")) {
        throw 'Unexpected MSI payload.'
    }
    Write-Output 'Verified both embedded MSI files.'
}

Push-Location -LiteralPath $root
try {
    if ((Get-Content -LiteralPath 'frontend/package.json' -Raw -Encoding UTF8 | ConvertFrom-Json).version -ne $Version) {
        throw 'Taskfile and frontend versions disagree.'
    }
    [void][IO.Directory]::CreateDirectory($work)
    if ($Action -eq 'Build') {
        Build-Desktop
        return
    }

    $buildInfo = go version -m $binary
    if ($LASTEXITCODE -or !($buildInfo -match '^\s*build\s+-tags=production$') -or
        !($buildInfo -match '^\s*build\s+-trimpath=true$') -or
        !($buildInfo -match '^\s*build\s+GOARCH=amd64$') -or
        !($buildInfo -match '^\s*build\s+GOOS=windows$') -or
        [Diagnostics.FileVersionInfo]::GetVersionInfo($binary).ProductVersion -ne $Version) {
        throw 'Expected a matching Windows amd64 production build.'
    }
    $payload = @($exe, 'README.txt')
    [IO.File]::Copy($binary, "$work/$exe")
    [IO.File]::Copy("$PSScriptRoot/README.txt", "$work/README.txt")
    $zipName = "$prefix.zip"
    $msiName = "$prefix-installer.msi"
    $sums = 'SHA256SUMS.txt'
    New-Portable "$work/$zipName"
    $files = @($zipName)
    if ($Action -eq 'Installer') {
        New-Installer "$work/$msiName"
        $files += $msiName
    }
    $lines = @(foreach ($name in $files) { "$(Get-Digest "$work/$name")  $name" })
    # Re-running the ZIP task must not silently bless a stale installer.
    if ($Action -eq 'Portable' -and (Test-Path -LiteralPath "$dist/$msiName")) {
        $old = [IO.File]::ReadAllLines("$dist/$sums")
        $msiLine = "$(Get-Digest "$dist/$msiName")  $msiName"
        if ($old -cnotcontains $lines[0] -or $old -cnotcontains $msiLine) {
            throw 'The existing MSI is from another build. Archive that candidate or rebuild both packages.'
        }
        $lines += $msiLine
    }
    [IO.File]::WriteAllLines("$work/$sums", [string[]]$lines, $utf8)
    [void][IO.Directory]::CreateDirectory($dist)
    foreach ($name in ($files + $sums)) {
        [IO.File]::Copy("$work/$name", "$dist/$name", $true)
        if ((Get-Digest "$dist/$name") -ne (Get-Digest "$work/$name")) { throw "Copy failed for $name." }
        Write-Output ("dist/{0} ({1} bytes)" -f $name, (Get-Item -LiteralPath "$dist/$name").Length)
    }
} finally {
    Pop-Location
    if ([IO.Path]::GetDirectoryName([IO.Path]::GetFullPath($work)) -eq [IO.Path]::GetTempPath().TrimEnd('\') -and
        [IO.Path]::GetFileName($work) -match '^juejuncn-build-[0-9a-f]{32}$' -and [IO.Directory]::Exists($work)) {
        [IO.Directory]::Delete($work, $true)
    }
}
