#ifndef AppVersion
  #define AppVersion "2.1.0"
#endif
#ifndef BundleDir
  #define BundleDir "..\release-bundle"
#endif
#ifndef OutputDir
  #define OutputDir ".."
#endif
#ifndef OutputBaseName
  #define OutputBaseName "reversetether-windows-amd64-setup"
#endif

[Setup]
AppId={{B7E4F312-9C4A-4D81-A2E5-8F1C3A7E9042}
AppName=ReverseTether
AppVersion={#AppVersion}
AppVerName=ReverseTether {#AppVersion}
AppPublisher=Escapedurance
AppPublisherURL=https://github.com/Escapedurance/reversetether
AppSupportURL=https://github.com/Escapedurance/reversetether/issues
DefaultDirName={autopf}\ReverseTether
DefaultGroupName=ReverseTether
PrivilegesRequired=lowest
PrivilegesRequiredOverridesAllowed=dialog
ArchitecturesAllowed=x64compatible
ArchitecturesInstallIn64BitMode=x64compatible
SetupIconFile=..\winres\icon.ico
UninstallDisplayIcon={app}\rvt.exe
Compression=lzma2/ultra64
SolidCompression=yes
WizardStyle=modern
CloseApplications=force
RestartApplications=no
OutputDir={#OutputDir}
OutputBaseFilename={#OutputBaseName}

[Languages]
Name: "english"; MessagesFile: "compiler:Default.isl"

[Tasks]
Name: "desktopicon"; Description: "{cm:CreateDesktopIcon}"; GroupDescription: "{cm:AdditionalIcons}"; Flags: unchecked

[Files]
Source: "{#BundleDir}\*"; DestDir: "{app}"; Flags: ignoreversion recursesubdirs createallsubdirs

[Icons]
Name: "{group}\ReverseTether"; Filename: "{app}\rvt.exe"
Name: "{group}\{cm:UninstallProgram,ReverseTether}"; Filename: "{uninstallexe}"
Name: "{autodesktop}\ReverseTether"; Filename: "{app}\rvt.exe"; Tasks: desktopicon

[Run]
Filename: "{app}\rvt.exe"; Description: "{cm:LaunchProgram,ReverseTether}"; Flags: nowait postinstall skipifsilent
