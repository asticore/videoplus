; Built by the release workflow: iscc /DVersion=1.2.3 /DSource=<folder> setup.iss
[Setup]
AppId={{6B0E3C1F-6E0B-4B7B-9C55-7D9B3A1E8990}
AppName=Video Plus
AppVersion={#Version}
AppPublisher=Video Plus
DefaultDirName={autopf}\Video Plus
DisableProgramGroupPage=yes
DisableDirPage=yes
PrivilegesRequired=admin
ArchitecturesAllowed=x64compatible
ArchitecturesInstallIn64BitMode=x64compatible
MinVersion=10.0
SetupIconFile=..\..\cmd\videoplus-tray\icon.ico
UninstallDisplayIcon={app}\videoplus-tray.exe
OutputBaseFilename=videoplus-{#Version}-windows-x64-setup
Compression=lzma2
SolidCompression=yes
WizardStyle=modern
CloseApplications=no

[Tasks]
Name: folders; Description: "Let Video Plus read and sort my Videos, Music and Pictures folders"
Name: network; Description: "Let other devices on my home network connect"

[Files]
Source: "{#Source}\*"; DestDir: "{app}"; Flags: ignoreversion recursesubdirs

[Dirs]
Name: "{commonappdata}\VideoPlus"

[Icons]
Name: "{autoprograms}\Video Plus"; Filename: "{app}\videoplus-tray.exe"

[Registry]
Root: HKLM; Subkey: "Software\Microsoft\Windows\CurrentVersion\Run"; ValueType: string; ValueName: "VideoPlus"; ValueData: """{app}\videoplus-tray.exe"" -background"; Flags: uninsdeletevalue

[Run]
; The service has its own account, so a fault in the server cannot reach the rest of the computer.
Filename: "{sys}\sc.exe"; Parameters: "create VideoPlus binPath= ""\""{app}\videoplus.exe\"""" start= delayed-auto obj= ""NT SERVICE\VideoPlus"" DisplayName= ""Video Plus"""; Flags: runhidden; Check: not ServiceExists
Filename: "{sys}\sc.exe"; Parameters: "description VideoPlus ""Plays and organises your media."""; Flags: runhidden
Filename: "{sys}\sc.exe"; Parameters: "failure VideoPlus reset= 86400 actions= restart/5000/restart/30000/restart/60000"; Flags: runhidden
Filename: "{sys}\sc.exe"; Parameters: "failureflag VideoPlus 1"; Flags: runhidden
; The data folder holds sign-in details, so other Windows users cannot open it.
; Someone may have made it before the install, so their ownership and rights go first.
Filename: "{sys}\icacls.exe"; Parameters: """{commonappdata}\VideoPlus"" /setowner *S-1-5-32-544 /t /c /l"; Flags: runhidden
Filename: "{sys}\icacls.exe"; Parameters: """{commonappdata}\VideoPlus"" /reset /t /c /l"; Flags: runhidden
Filename: "{sys}\icacls.exe"; Parameters: """{commonappdata}\VideoPlus"" /inheritance:r /grant ""*S-1-5-18:(OI)(CI)F"" ""*S-1-5-32-544:(OI)(CI)F"" ""NT SERVICE\VideoPlus:(OI)(CI)F"""; Flags: runhidden
Filename: "{sys}\icacls.exe"; Parameters: """{%USERPROFILE}\Videos"" /grant ""NT SERVICE\VideoPlus:(OI)(CI)M"""; Flags: runhidden; Tasks: folders
Filename: "{sys}\icacls.exe"; Parameters: """{%USERPROFILE}\Music"" /grant ""NT SERVICE\VideoPlus:(OI)(CI)M"""; Flags: runhidden; Tasks: folders
Filename: "{sys}\icacls.exe"; Parameters: """{%USERPROFILE}\Pictures"" /grant ""NT SERVICE\VideoPlus:(OI)(CI)M"""; Flags: runhidden; Tasks: folders
Filename: "{sys}\netsh.exe"; Parameters: "advfirewall firewall delete rule name=""Video Plus"""; Flags: runhidden
Filename: "{sys}\netsh.exe"; Parameters: "advfirewall firewall add rule name=""Video Plus"" dir=in action=allow program=""{app}\videoplus.exe"" profile=private,domain"; Flags: runhidden; Tasks: network
; An update the server downloaded runs from the data folder, and needs the same.
Filename: "{sys}\netsh.exe"; Parameters: "advfirewall firewall add rule name=""Video Plus"" dir=in action=allow program=""{commonappdata}\VideoPlus\updates\current\videoplus.exe"" profile=private,domain"; Flags: runhidden; Tasks: network
Filename: "{sys}\net.exe"; Parameters: "start VideoPlus"; Flags: runhidden; StatusMsg: "Starting Video Plus..."
Filename: "{app}\videoplus-tray.exe"; Flags: nowait runasoriginaluser skipifsilent
Filename: "http://localhost:8990"; Description: "Open Video Plus"; Flags: shellexec nowait postinstall skipifsilent

[UninstallRun]
Filename: "{sys}\taskkill.exe"; Parameters: "/F /IM videoplus-tray.exe"; Flags: runhidden; RunOnceId: "tray"
Filename: "{sys}\net.exe"; Parameters: "stop VideoPlus"; Flags: runhidden; RunOnceId: "stop"
Filename: "{sys}\sc.exe"; Parameters: "delete VideoPlus"; Flags: runhidden; RunOnceId: "delete"
Filename: "{sys}\netsh.exe"; Parameters: "advfirewall firewall delete rule name=""Video Plus"""; Flags: runhidden; RunOnceId: "firewall"

[Code]
function ServiceExists: Boolean;
begin
  Result := RegKeyExists(HKLM, 'SYSTEM\CurrentControlSet\Services\VideoPlus');
end;

{ An upgrade cannot replace files that are running. }
function PrepareToInstall(var NeedsRestart: Boolean): String;
var
  Code: Integer;
begin
  Exec(ExpandConstant('{sys}\taskkill.exe'), '/F /IM videoplus-tray.exe', '', SW_HIDE, ewWaitUntilTerminated, Code);
  if ServiceExists then
    Exec(ExpandConstant('{sys}\net.exe'), 'stop VideoPlus', '', SW_HIDE, ewWaitUntilTerminated, Code);
  Result := '';
end;
