; Talon node + desktop settings installer (Inno Setup 6).
; Build from the repository root:
;   iscc deploy\install-windows.iss
; The script expects talon.exe at the repo root and talon-ui.exe under
; cmd\talon-ui\build\bin (both produced by the build commands in UI.md).

#define MyAppName "Talon"
#define MyAppVersion "0.5.0"
#define MyAppPublisher "Talon"
#define MyAppExeName "talon.exe"
#define MyAppUIExeName "talon-ui.exe"

[Setup]
AppId={{8F3C2B1A-6E4D-4B7A-9C21-5D0E8A7B3F42}
AppName={#MyAppName}
AppVersion={#MyAppVersion}
AppPublisher={#MyAppPublisher}
DefaultDirName=C:\Programs\talon
DefaultGroupName=Talon
DisableProgramGroupPage=yes
PrivilegesRequired=admin
ArchitecturesAllowed=x64
ArchitecturesInstallIn64BitMode=x64
OutputDir=..\dist\installer
OutputBaseFilename=talon-setup-{#MyAppVersion}
Compression=lzma2
SolidCompression=yes
WizardStyle=modern
UninstallDisplayName={#MyAppName}
UninstallDisplayIcon={app}\{#MyAppExeName}
CloseApplications=yes
RestartApplications=no
SetupLogging=yes

[Languages]
Name: "chinesesimplified"; MessagesFile: "compiler:Languages\ChineseSimplified.isl"
Name: "english"; MessagesFile: "compiler:Default.isl"

[Tasks]
Name: "autostart"; Description: "开机自启（当前用户登录后自动运行 talon node）"; GroupDescription: "启动选项："; Flags: checkedonce

[Dirs]
Name: "{app}\logs"

[Files]
Source: "..\{#MyAppExeName}"; DestDir: "{app}"; Flags: ignoreversion restartreplace
Source: "..\cmd\talon-ui\build\bin\{#MyAppUIExeName}"; DestDir: "{app}"; Flags: ignoreversion restartreplace
Source: "..\deploy\talon-version.json"; DestDir: "{app}"; Flags: ignoreversion

[Icons]
Name: "{group}\打开节点设置"; Filename: "{app}\{#MyAppExeName}"; Parameters: "ui --data-dir ""{app}"""; WorkingDir: "{app}"; IconFilename: "{app}\{#MyAppUIExeName}"
Name: "{group}\打开 Hub 管理"; Filename: "{app}\{#MyAppExeName}"; Parameters: "ui --role hub --data-dir ""{app}"""; WorkingDir: "{app}"; IconFilename: "{app}\{#MyAppUIExeName}"
Name: "{group}\重启节点"; Filename: "{app}\{#MyAppExeName}"; Parameters: "restart --data-dir ""{app}"""; WorkingDir: "{app}"; Flags: runminimized
Name: "{group}\查看日志"; Filename: "{sys}\explorer.exe"; Parameters: """{app}\logs"""
Name: "{group}\卸载 Talon"; Filename: "{uninstallexe}"

[Registry]
; The task specification fixes this value: "node --data-dir" for the current
; user, value name TalonNode, no administrator rights required.
Root: HKCU; Subkey: "Software\Microsoft\Windows\CurrentVersion\Run"; ValueType: string; ValueName: "TalonNode"; ValueData: """{app}\{#MyAppExeName}"" node --data-dir ""{app}"""; Flags: uninsdeletevalue; Tasks: autostart

[Run]
Filename: "{app}\{#MyAppExeName}"; Parameters: "ui --data-dir ""{app}"""; Description: "打开 Talon 设置"; Flags: postinstall nowait skipifsilent
Filename: "{app}\{#MyAppExeName}"; Parameters: "node --data-dir ""{app}"""; Description: "立即启动节点"; Flags: postinstall nowait skipifsilent unchecked

[UninstallRun]
Filename: "{sys}\schtasks.exe"; Parameters: "/End /TN TalonNode"; Flags: runhidden; RunOnceId: "StopTalonTask"