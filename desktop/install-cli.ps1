[CmdletBinding(DefaultParameterSetName='Install')]
param(
    [Parameter(ParameterSetName='Install')][switch]$Install,
    [Parameter(ParameterSetName='Status')][switch]$Status,
    [Parameter(ParameterSetName='Uninstall')][switch]$Uninstall,
    [Parameter(ParameterSetName='Refresh')][switch]$Refresh
)
$ErrorActionPreference = 'Stop'
if ($env:OS -ne 'Windows_NT') { throw 'Use install-cli.sh on macOS or Linux.' }
$bin = Join-Path $env:LOCALAPPDATA 'Programs\FlitKinCLI'
$exe = Join-Path $bin 'flitkin.exe'
$record = Join-Path $bin 'install.json'
$installed = Test-Path -LiteralPath $record -PathType Leaf
if (!$installed -and $Refresh) { return }
if (!$installed -and $Uninstall) { return }
if (!$installed -and $Status) { throw 'FlitKin CLI is not installed by this script.' }

$arch = $env:PROCESSOR_ARCHITEW6432
if (!$arch) { $arch = $env:PROCESSOR_ARCHITECTURE }
if ($arch -notin 'AMD64','ARM64') { throw 'Only AMD64 and ARM64 are supported.' }
$name = 'flitkinctl-windows-' + $arch.ToLowerInvariant() + '.exe'
$source = Join-Path (Split-Path -Parent $PSScriptRoot) "dist\$name"
$state = $null
if ($installed) {
    $state = Get-Content -LiteralPath $record -Raw -Encoding UTF8 | ConvertFrom-Json
    if ($state.source -ne $source) {
        if ($Refresh) { return }
        if (Test-Path -LiteralPath $state.source) { throw 'Another checkout manages this installation.' }
    }
}
$exists = Test-Path -LiteralPath $exe
if ($exists -and (!$installed -or (Get-FileHash -LiteralPath $exe).Hash -ne $state.hash)) {
    throw 'Refusing to replace or delete an unmanaged flitkin.exe.'
}
$current = Get-Command flitkin -ErrorAction SilentlyContinue
if ($Status) {
    if (!$exists -or $current.Path -ne $exe -or $state.source -ne $source) { throw 'Check installation and PATH in a new terminal.' }
    Write-Output "Ready: $exe"
    return
}
if (!$Uninstall -and $current -and $current.Path -ne $exe) { throw 'Another flitkin command is on PATH.' }

# Preserve unexpanded variables and the original registry type.
function Update-UserPath([bool]$add) {
    $key = [Microsoft.Win32.Registry]::CurrentUser.OpenSubKey('Environment', $true)
    try {
        $path = $key.GetValue('Path', $null, 'DoNotExpandEnvironmentNames')
        $kind = if ($null -eq $path) { 'ExpandString' } else { $key.GetValueKind('Path') }
        if ($add) {
            if ($path -split ';' -contains $bin) { return $false }
            $path = if ($path) { "$path;$bin" } else { $bin }
        } else {
            if ($path -split ';' -notcontains $bin) { return $false }
            $path = (($path -split ';') | Where-Object { $_ -ne $bin }) -join ';'
        }
        $key.SetValue('Path', $path, $kind)
        return $true
    } finally { $key.Close() }
}
if ($Uninstall) {
    if ($exists) { Remove-Item -LiteralPath $exe }
    if ($state.addedPath) {
        $null = Update-UserPath $false
        $env:Path = (($env:Path -split ';') | Where-Object { $_ -ne $bin }) -join ';'
    }
    Remove-Item -LiteralPath $record
    Write-Output 'Removed FlitKin CLI. Sign out and back in to refresh PATH.'
    return
}
if (!(Test-Path -LiteralPath $source -PathType Leaf)) { throw "Missing $name. Build the Windows target first." }
$null = [IO.Directory]::CreateDirectory($bin)
$tmp = Join-Path $bin ([IO.Path]::GetRandomFileName())
try {
    [IO.File]::Copy($source, $tmp)
    $hash = (Get-FileHash -LiteralPath $tmp).Hash
    if ($exists) { [IO.File]::Replace($tmp, $exe, [NullString]::Value) } else { [IO.File]::Move($tmp, $exe) }
} finally { [IO.File]::Delete($tmp) }
$added = $state.addedPath
if (!$Refresh -and ($env:Path -split ';' -notcontains $bin)) {
    if (Update-UserPath $true) { $added = $true }
    $env:Path += ";$bin"
    Write-Output 'Updated user PATH. Other sessions may require signing out and back in.'
}
@{source=$source; hash=$hash; addedPath=[bool]$added} | ConvertTo-Json | Set-Content -LiteralPath $record -Encoding UTF8
Write-Output "Installed: $exe"
