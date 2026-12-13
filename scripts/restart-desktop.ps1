#Requires -Version 7.0

[CmdletBinding()]
param(
    [ValidateRange(1, 65535)][int]$Port = 4779,
    [ValidateNotNullOrEmpty()][string]$DataDir = $(if ($env:LEVER_DATA_DIR) { $env:LEVER_DATA_DIR } else { '.lever' }),
    [Alias('f')][switch]$Force,
    [switch]$Wait
)

$ErrorActionPreference = 'Stop'
if (-not $IsWindows) { throw 'This script requires Windows.' }

$root = Split-Path -Parent $PSScriptRoot
$binDir = Join-Path $root 'bin/desktop'
$dataDir = [IO.Path]::GetFullPath($DataDir, $root)
$address = "127.0.0.1:$Port"
$node = (Get-Command node.exe -CommandType Application -TotalCount 1).Source
$pnpm = Get-Command pnpm.cmd, pnpm.exe -CommandType Application -ErrorAction SilentlyContinue |
    Select-Object -First 1
if (-not $pnpm) { throw 'pnpm is required.' }

# Find the processes using the target database lock and desktop log.
if (-not ('LeverRestartFiles' -as [type])) {
    Add-Type -TypeDefinition @'
using System;
using System.ComponentModel;
using System.Linq;
using System.Runtime.InteropServices;
using System.Text;

public static class LeverRestartFiles {
    [StructLayout(LayoutKind.Sequential, CharSet = CharSet.Unicode)]
    struct ProcessInfo {
        public int ProcessId;
        public System.Runtime.InteropServices.ComTypes.FILETIME StartTime;
        [MarshalAs(UnmanagedType.ByValTStr, SizeConst = 256)] public string Name;
        [MarshalAs(UnmanagedType.ByValTStr, SizeConst = 64)] public string ServiceName;
        public uint ApplicationType, Status, SessionId;
        public int Restartable;
    }

    [DllImport("rstrtmgr.dll", CharSet = CharSet.Unicode)]
    static extern int RmStartSession(out uint session, int flags, StringBuilder key);
    [DllImport("rstrtmgr.dll", CharSet = CharSet.Unicode)]
    static extern int RmRegisterResources(uint session, uint count, string[] files, int apps, IntPtr processes, int services, IntPtr names);
    [DllImport("rstrtmgr.dll")]
    static extern int RmGetList(uint session, out uint needed, ref uint count, [In, Out] ProcessInfo[] processes, out uint reasons);
    [DllImport("rstrtmgr.dll")]
    static extern int RmEndSession(uint session);

    static void Check(int result) {
        if (result != 0) throw new Win32Exception(result);
    }

    public static int[] ProcessIds(string file) {
        Check(RmStartSession(out uint session, 0, new StringBuilder(33)));
        try {
            Check(RmRegisterResources(session, 1, new[] { file }, 0, IntPtr.Zero, 0, IntPtr.Zero));
            uint count = 0;
            ProcessInfo[] processes = null;
            int result;
            const int MoreData = 234;
            while ((result = RmGetList(session, out uint needed, ref count, processes, out _)) == MoreData) {
                processes = new ProcessInfo[needed];
                count = needed;
            }
            Check(result);
            return count == 0 ? Array.Empty<int>() : processes.Take((int)count).Select(p => p.ProcessId).ToArray();
        } finally {
            RmEndSession(session);
        }
    }
}
'@
}

function Get-FileProcesses([string]$Path) {
    if (Test-Path -LiteralPath $Path -PathType Leaf) {
        $owners = [LeverRestartFiles]::ProcessIds($Path)
        if ($owners.Count) { Get-Process -Id $owners -ErrorAction SilentlyContinue }
    }
}

function Test-CheckoutDesktop([string]$Executable) {
    if (-not $Executable) { return $false }
    if ($Executable -eq (Join-Path $root 'bin/lever.exe')) { return $true }
    if ($Executable -eq (Join-Path $root 'desktop/resources/bin/lever.exe')) { return $true }
    $desktopNodeModules = Join-Path $root 'desktop/node_modules'
    if ($Executable.StartsWith($desktopNodeModules, [StringComparison]::OrdinalIgnoreCase) -and
        [IO.Path]::GetFileName($Executable) -ieq 'electron.exe') {
        return $true
    }
    $winUnpacked = Join-Path $root 'desktop/dist/win-unpacked'
    if ($Executable -ieq (Join-Path $winUnpacked 'Lever.exe') -or
        $Executable -ieq (Join-Path $winUnpacked 'resources/bin/lever.exe')) {
        return $true
    }
    $dir = [IO.Path]::GetDirectoryName($Executable)
    $name = [IO.Path]::GetFileName($Executable)
    return ($dir -eq $binDir -and $name -imatch '^lever(?:-dev-[0-9a-f]{32})?\.exe$')
}

$null = [IO.Directory]::CreateDirectory($binDir)
$restartLock = [IO.File]::Open((Join-Path $binDir 'restart-windows.lock'), 'OpenOrCreate', 'Write', 'None')
$previousDataDir = $env:LEVER_DATA_DIR
Push-Location -LiteralPath $root
try {
    Write-Host '==> Installing dependencies and building the Go sidecar and Electron shell'
    & $pnpm.Source --dir web install --frozen-lockfile
    if ($LASTEXITCODE -ne 0) { throw "pnpm web install exited with code $LASTEXITCODE." }
    & $pnpm.Source --dir desktop install --frozen-lockfile
    if ($LASTEXITCODE -ne 0) { throw "pnpm desktop install exited with code $LASTEXITCODE." }
    & $pnpm.Source --dir desktop build
    if ($LASTEXITCODE -ne 0) { throw "pnpm desktop build exited with code $LASTEXITCODE." }

    # The previous backend and its run workers can still be using their executable.
    $buildName = 'lever-dev-' + [Guid]::NewGuid().ToString('N')
    $executable = Join-Path $binDir "$buildName.exe"
    & go.exe build -tags dev -o $executable ./cmd/lever
    if ($LASTEXITCODE -ne 0) { throw "go build exited with code $LASTEXITCODE." }

    $forceRestart = [bool]$Force
    $announced = $false
    $backendLock = Join-Path $dataDir 'lever.lock'
    $holders = @(Get-FileProcesses $backendLock)
    foreach ($holder in $holders) {
        if (-not $holder.HasExited -and -not (Test-CheckoutDesktop $holder.Path)) {
            throw "$dataDir is in use by another Lever server (PID $($holder.Id))."
        }
    }
    if ($holders.Count -gt 0) {
        if ($forceRestart) {
            Write-Host '==> Force restart enabled; active runs will be interrupted.'
        } else {
            while ($holders = @(Get-FileProcesses $backendLock)) {
                foreach ($holder in $holders) {
                    if (-not $holder.HasExited -and -not (Test-CheckoutDesktop $holder.Path)) {
                        throw "$dataDir is in use by another Lever server (PID $($holder.Id))."
                    }
                }
                $blockers = @(& $executable --data-dir $dataDir --print-restart-blockers)
                if ($LASTEXITCODE -ne 0) { throw "Could not check active runs in $dataDir." }
                if ($blockers.Count -eq 0) { break }
                $interactive = -not [Console]::IsInputRedirected
                if (-not $interactive -and -not $Wait) {
                    $detail = $blockers -join [Environment]::NewLine
                    throw "Active runs are still using ${dataDir}:`n$detail`nRerun with -Force (-f) to stop the current backend and restart now, or -Wait to wait for them to finish."
                }
                if (-not $announced) {
                    Write-Host "==> Active runs are still using ${dataDir}:"
                    foreach ($line in $blockers) { Write-Host $line }
                    if ($interactive) {
                        Write-Host '==> Waiting for them to finish. Press [f] to force restart now, or Ctrl+C to cancel.'
                    } else {
                        Write-Host '==> Waiting for them to finish (Ctrl+C cancels the restart).'
                    }
                    $announced = $true
                }
                if ($interactive) {
                    $waitUntil = [DateTime]::UtcNow.AddSeconds(1)
                    while ([DateTime]::UtcNow -lt $waitUntil) {
                        if ([Console]::KeyAvailable) {
                            $key = [Console]::ReadKey($true)
                            if ($key.KeyChar -eq 'f' -or $key.KeyChar -eq 'F') {
                                $forceRestart = $true
                                Write-Host '==> Force restart requested.'
                                break
                            }
                        }
                        Start-Sleep -Milliseconds 100
                    }
                    if ($forceRestart) { break }
                } else {
                    Start-Sleep -Seconds 1
                }
            }
        }
    }

    Write-Host "==> Quitting desktop for $dataDir"
    $checkoutDesktops = @(Get-FileProcesses (Join-Path $dataDir 'desktop.log') |
        Where-Object { Test-CheckoutDesktop $_.Path })
    $quitTimeoutMs = if ($forceRestart) { 10000 } else { 120000 }
    $quitHint = 'Choose Quit Lever from the system tray and rerun this script, or use -Force to interrupt active runs.'
    foreach ($desktop in $checkoutDesktops) {
        if ($desktop.HasExited) { continue }
        $request = Join-Path $dataDir "desktop-quit-$($desktop.Id)"
        if (Test-Path -LiteralPath $request -PathType Leaf) {
            try {
                $signal = [IO.File]::Open($request, 'Open', 'Write', 'ReadWrite')
                try { $signal.WriteByte(1) } finally { $signal.Dispose() }
            } catch {
                if (-not $desktop.HasExited -and -not $forceRestart) { throw }
            }
        } elseif (-not $desktop.CloseMainWindow() -and -not $desktop.HasExited) {
            if ($forceRestart) {
                Stop-Process -Id $desktop.Id -Force -ErrorAction SilentlyContinue
            } else {
                throw "Could not quit the development desktop (PID $($desktop.Id)). $quitHint"
            }
        }
    }
    $closing = [Diagnostics.Stopwatch]::StartNew()
    foreach ($desktop in $checkoutDesktops) {
        if (-not $desktop.WaitForExit([Math]::Max(0, $quitTimeoutMs - $closing.ElapsedMilliseconds))) {
            if ($forceRestart) {
                Stop-Process -Id $desktop.Id -Force -ErrorAction SilentlyContinue
                $null = $desktop.WaitForExit(5000)
            } else {
                throw "Timed out quitting the development desktop (PID $($desktop.Id)). $quitHint"
            }
        }
    }

    if ($forceRestart) {
        $backendHolders = @(Get-FileProcesses $backendLock)
        foreach ($holder in $backendHolders) {
            if (-not $holder.HasExited -and -not (Test-CheckoutDesktop $holder.Path)) {
                throw "$dataDir is in use by another Lever server (PID $($holder.Id))."
            }
        }
        $checkoutBackends = @($backendHolders | Where-Object { -not $_.HasExited -and (Test-CheckoutDesktop $_.Path) })
        if ($checkoutBackends.Count -gt 0) {
            $ids = ($checkoutBackends | ForEach-Object Id) -join ' '
            Write-Host "==> Stopping running backend (PID $ids)"
            foreach ($backend in $checkoutBackends) {
                Stop-Process -Id $backend.Id -Force -ErrorAction SilentlyContinue
                $null = $backend.WaitForExit(5000)
            }
        }
    }

    $null = [IO.Directory]::CreateDirectory($dataDir)
    $env:LEVER_DATA_DIR = $dataDir
    $stdout = Join-Path $dataDir 'dev-desktop.out.log'
    $stderr = Join-Path $dataDir 'dev-desktop.err.log'
    $launchOptions = @{
        FilePath = $node
        WorkingDirectory = $root
        ArgumentList = @('web/scripts/dev-desktop.mjs', "--prebuilt=bin/desktop/$buildName.exe",
            '--fresh-backend', '--listen', $address)
        RedirectStandardOutput = $stdout
        RedirectStandardError = $stderr
        WindowStyle = 'Hidden'
        PassThru = $true
    }
    Write-Host '==> Starting the newly built Go backend and desktop with Vite hot updates'
    $launcher = Start-Process @launchOptions
    $startup = [Diagnostics.Stopwatch]::StartNew()
    while (-not $launcher.HasExited -and $startup.Elapsed.TotalSeconds -lt 60) {
        $window = @(Get-FileProcesses (Join-Path $dataDir 'desktop.log') |
            Where-Object { (Test-CheckoutDesktop $_.Path) -and $_.MainWindowHandle -ne [IntPtr]::Zero })
        if ($window.Count -gt 0) {
            $runningExecutables = @(Get-Process -Name 'lever-dev-*' -ErrorAction SilentlyContinue | ForEach-Object Path)
            foreach ($oldBuild in Get-ChildItem -LiteralPath $binDir -File -Filter 'lever-dev-*.exe') {
                if ($oldBuild.BaseName -imatch '^lever-dev-[0-9a-f]{32}$' -and
                    $oldBuild.FullName -ne $executable -and $oldBuild.FullName -notin $runningExecutables) {
                    Remove-Item -LiteralPath $oldBuild.FullName -ErrorAction SilentlyContinue
                }
            }
            Write-Host "Lever Desktop is running at http://$address"
            return
        }
        Start-Sleep -Milliseconds 200
    }
    if ($launcher.HasExited) {
        throw "Lever Desktop exited during startup with code $($launcher.ExitCode). See $stderr."
    }
    throw "Timed out waiting for the Lever Desktop window. See $stderr."
}
finally {
    $env:LEVER_DATA_DIR = $previousDataDir
    Pop-Location
    $restartLock.Dispose()
}
