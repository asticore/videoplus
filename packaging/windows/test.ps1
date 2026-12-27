# Installs, upgrades and removes the finished installer on a throwaway Windows machine.
$ErrorActionPreference = 'Stop'
$setup = (Get-Item dist\release\*setup.exe).FullName

function Install {
  $p = Start-Process $setup '/VERYSILENT /SUPPRESSMSGBOXES /NORESTART /LOG=setup.log' -Wait -PassThru
  if ($p.ExitCode) { Get-Content setup.log -Tail 60; throw "setup ended with $($p.ExitCode)" }
  for ($i = 0; $i -lt 40; $i++) {
    try { return Invoke-RestMethod http://localhost:8990/api/status } catch { Start-Sleep 1 }
  }
  Get-Content setup.log -Tail 80
  Get-Content C:\ProgramData\VideoPlus\videoplus.log -ErrorAction Continue
  Get-CimInstance Win32_Service -Filter "Name='VideoPlus'" | Format-List *
  throw 'the server did not answer'
}

Install
$service = Get-CimInstance Win32_Service -Filter "Name='VideoPlus'"
if ($service.StartName -ne 'NT SERVICE\VideoPlus') { throw "the service runs as $($service.StartName)" }
$acl = (icacls C:\ProgramData\VideoPlus) -join "`n"
$acl
if ($acl -match 'BUILTIN\\Users|Everyone' -or $acl -notmatch 'VideoPlus:\(OI\)\(CI\)\(F\)') { throw 'the data folder has the wrong permissions' }
if ((icacls "$env:USERPROFILE\Videos") -join '' -notmatch 'NT SERVICE\\VideoPlus') { throw 'the Videos folder is not shared with the service' }
if (-not (Get-NetFirewallRule -DisplayName 'Video Plus' -ErrorAction SilentlyContinue)) { throw 'the firewall rule is missing' }
if (-not (Select-String 'Video Plus is running' C:\ProgramData\VideoPlus\videoplus.log -Quiet)) { throw 'the log is empty' }

Install # over the top, as an upgrade does

Start-Process "$env:ProgramFiles\Video Plus\unins000.exe" '/VERYSILENT /SUPPRESSMSGBOXES' -Wait
Start-Sleep 3
if (Get-Service VideoPlus -ErrorAction SilentlyContinue) { throw 'the service is still there' }
if (-not (Test-Path C:\ProgramData\VideoPlus\videoplus.db)) { throw 'removing the app deleted its data' }
'The installer works.'
