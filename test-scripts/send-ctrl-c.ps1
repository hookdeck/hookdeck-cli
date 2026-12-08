# Windows-only helper for npm-shim.test.js: start the shim in its own console, wait for the
# fake CLI's "ready" marker, deliver a real console CTRL_C_EVENT to that console, and print
# the shim's exit code. Node's `detached: true` would give the child *no* console
# (DETACHED_PROCESS), so there would be nothing to send Ctrl-C to; Start-Process gives it a
# new one.
param(
  [Parameter(Mandatory)][string]$Node,
  [Parameter(Mandatory)][string]$Shim,
  [Parameter(Mandatory)][string]$Fixture,
  [Parameter(Mandatory)][string]$ReadyFile,
  [int]$TimeoutSec = 30
)
$ErrorActionPreference = 'Stop'
Add-Type -TypeDefinition @'
using System.Runtime.InteropServices;
public static class Con {
  [DllImport("kernel32.dll")] public static extern bool FreeConsole();
  [DllImport("kernel32.dll", SetLastError = true)] public static extern bool AttachConsole(uint pid);
  [DllImport("kernel32.dll")] public static extern bool SetConsoleCtrlHandler(System.IntPtr handler, bool add);
  [DllImport("kernel32.dll")] public static extern bool GenerateConsoleCtrlEvent(uint evt, uint group);
}
'@
$p = Start-Process -FilePath $Node -ArgumentList "`"$Shim`"", "`"$Fixture`"" -PassThru -WindowStyle Hidden
$null = $p.Handle  # keep the handle so ExitCode is readable after exit
Write-Output "PID=$($p.Id)"
try {
  $deadline = (Get-Date).AddSeconds($TimeoutSec)
  while (-not (Test-Path $ReadyFile) -and (Get-Date) -lt $deadline) { Start-Sleep -Milliseconds 100 }
  if (-not (Test-Path $ReadyFile)) { Write-Output 'ERROR=not-ready'; return }
  Start-Sleep -Milliseconds 500  # let the shim finish installing its handlers
  # Join the shim's console, ignore Ctrl-C ourselves, then send CTRL_C_EVENT (0) to every
  # process on that console: the shim and the fake CLI, as a real keypress would.
  [void][Con]::FreeConsole()
  if (-not [Con]::AttachConsole([uint32]$p.Id)) { Write-Output "ERROR=attach-$([Runtime.InteropServices.Marshal]::GetLastWin32Error())"; return }
  [void][Con]::SetConsoleCtrlHandler([IntPtr]::Zero, $true)
  Write-Output "SENT=$([Con]::GenerateConsoleCtrlEvent(0, 0))"
  [void][Con]::FreeConsole()
  if ($p.WaitForExit($TimeoutSec * 1000)) { Write-Output "EXIT=$($p.ExitCode)" } else { Write-Output 'ERROR=timeout' }
} finally {
  if (-not $p.HasExited) { & taskkill /T /F /PID $p.Id | Out-Null }
}
