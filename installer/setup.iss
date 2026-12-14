; NekoBeacon Per-User Windows Installer (Inno Setup 6)
; Compiles cleanly without administrator privileges (no UAC prompt).

#ifndef AppVersion
  #define AppVersion "1.0.0"
#endif

[Setup]
AppId={{8F9C6E42-6C5B-4B9E-8C2A-9D5E6A14F701}
AppName=NekoBeacon
AppVersion={#AppVersion}
AppPublisher=NekoBeacon Contributors
AppPublisherURL=https://github.com/Munshade/NekoBeacon
AppSupportURL=https://github.com/Munshade/NekoBeacon/issues
DefaultDirName={localappdata}\Programs\NekoBeacon
DefaultGroupName=NekoBeacon
DisableProgramGroupPage=yes
PrivilegesRequired=lowest
ArchitecturesAllowed=x64compatible
ArchitecturesInstallIn64BitMode=x64compatible
OutputDir=..\dist
OutputBaseFilename=NekoBeacon-Setup-v{#AppVersion}
SetupIconFile=nekobeacon.ico
UninstallDisplayIcon={app}\nekobeacon.ico
Compression=lzma2/ultra64
SolidCompression=yes
WizardStyle=modern
CloseApplications=force
RestartApplications=no
AppMutex=Local\NekoBeaconDaemonMutex
UninstallDisplayName=NekoBeacon

[Languages]
Name: "english"; MessagesFile: "compiler:Default.isl"

[Tasks]
Name: "autostart"; Description: "Start NekoBeacon automatically when signing into Windows"; GroupDescription: "Startup:"

[Files]
Source: "..\bin\nekobeacon.exe"; DestDir: "{app}"; Flags: ignoreversion
Source: "..\bin\nekobeacon-nm-host.exe"; DestDir: "{app}"; Flags: ignoreversion restartreplace
Source: "..\bin\nekobeacon-setup.exe"; DestDir: "{app}"; Flags: ignoreversion
Source: "nekobeacon.ico"; DestDir: "{app}"; Flags: ignoreversion
Source: "..\LICENSE"; DestDir: "{app}"; Flags: ignoreversion
Source: "..\THIRD_PARTY_NOTICES.txt"; DestDir: "{app}"; Flags: ignoreversion

[Icons]
Name: "{userprograms}\NekoBeacon"; Filename: "{app}\nekobeacon.exe"; IconFilename: "{app}\nekobeacon.ico"
Name: "{userprograms}\NekoBeacon Settings"; Filename: "{app}\nekobeacon.exe"; Parameters: "--settings"; IconFilename: "{app}\nekobeacon.ico"

[Run]
Filename: "{app}\nekobeacon-setup.exe"; Parameters: "--register-all"; Flags: runhidden waituntilterminated
Filename: "{app}\nekobeacon-setup.exe"; Parameters: "--autostart on"; Tasks: autostart; Flags: runhidden waituntilterminated
Filename: "{app}\nekobeacon-setup.exe"; Parameters: "--autostart off"; Tasks: not autostart; Flags: runhidden waituntilterminated
Filename: "{app}\nekobeacon.exe"; Description: "Launch NekoBeacon now"; Flags: nowait postinstall skipifsilent

[UninstallRun]
Filename: "{app}\nekobeacon-setup.exe"; Parameters: "--autostart off"; Flags: runhidden waituntilterminated; RunOnceId: "RemoveAutostart"
Filename: "{app}\nekobeacon-setup.exe"; Parameters: "--unregister-all"; Flags: runhidden waituntilterminated; RunOnceId: "UnregisterBrowsers"
